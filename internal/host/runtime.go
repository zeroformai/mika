package host

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"math"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"mika/internal/mcpclient"
	"mika/internal/protocol"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"
)

// Runtime talks to the local Docker engine.
type Runtime struct {
	cli   *client.Client
	cfg   Config
	err   error
	build chan struct{}
}

// StartSpec is the per-task container configuration.
type StartSpec struct {
	TaskID               string
	Mode                 string
	Workspace            string
	Token                string
	Model                string
	LLMBase              string
	MaxSteps             int
	ContextTokens        int
	WorkingContextTokens int
	BashTimeoutSec       int
	TurnTimeoutSec       int
	MCPConfigJSON        string
	GitHubEnabled        bool
	Resources            *protocol.SubagentResources
}

// StartResult identifies a running agent container.
type StartResult struct {
	ContainerID string
	HostPort    int
}

// NewRuntime connects to Docker. A connection failure does not stop the web UI.
func NewRuntime(cfg Config) *Runtime {
	cli, err := client.NewClientWithOpts(client.FromEnv, client.WithAPIVersionNegotiation())
	rt := &Runtime{cli: cli, cfg: cfg, build: make(chan struct{}, 1)}
	if err != nil {
		rt.err = fmt.Errorf("Docker 没有就绪: %w", err)
		rt.cli = nil
	}
	return rt
}

func (r *Runtime) Close() error {
	if r.cli == nil {
		return nil
	}
	return r.cli.Close()
}

func (r *Runtime) Ping(ctx context.Context) error {
	if err := r.ready(); err != nil {
		return err
	}
	if _, err := r.cli.Ping(ctx, client.PingOptions{}); err != nil {
		return fmt.Errorf("Docker 没有就绪: %w", err)
	}
	return nil
}

func (r *Runtime) Running(ctx context.Context, id string) bool {
	if strings.TrimSpace(id) == "" || r.ready() != nil {
		return false
	}
	inspected, err := r.cli.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if err != nil || inspected.Container.State == nil {
		return false
	}
	return inspected.Container.State.Running
}

func (r *Runtime) Port(ctx context.Context, id string) (int, error) {
	if err := r.ready(); err != nil {
		return 0, err
	}
	inspected, err := r.cli.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if err != nil {
		return 0, err
	}
	return publishedPort(inspected)
}

// Start builds the image when needed and launches one Linux container.
func (r *Runtime) Start(ctx context.Context, spec StartSpec) (StartResult, error) {
	memory := int64(512 << 20)
	cpu := int64(500_000_000)
	if spec.Resources != nil {
		if !spec.Resources.Valid() {
			return StartResult{}, errors.New("子 Agent 的电脑资源超出允许范围")
		}
		memory = int64(spec.Resources.MemoryMiB) << 20
		cpu = int64(math.Round(spec.Resources.CPU * 1e9))
	}
	// Read only the administrator's host configuration, never a workspace file.
	// Validate before replacing an existing container.
	mcpJSON, err := loadMCPConfig(r.cfg)
	if err != nil {
		return StartResult{}, err
	}
	mcpJSON, err = taskMCPConfig(mcpJSON, spec)
	if err != nil {
		return StartResult{}, err
	}
	spec.MCPConfigJSON = mcpJSON
	if err := r.ready(); err != nil {
		return StartResult{}, err
	}
	if err := r.ensureImage(ctx); err != nil {
		return StartResult{}, err
	}
	name := containerName(spec.TaskID)
	_, _ = r.cli.ContainerRemove(ctx, name, client.ContainerRemoveOptions{Force: true})

	workspace, err := filepath.Abs(spec.Workspace)
	if err != nil {
		return StartResult{}, err
	}
	agentPort, err := network.ParsePort("8080/tcp")
	if err != nil {
		return StartResult{}, err
	}
	pids := int64(256)
	options := client.ContainerCreateOptions{
		Name: name,
		Config: &container.Config{
			Image:        imageRef,
			User:         "1000:1000",
			WorkingDir:   "/workspace",
			Env:          containerEnv(spec),
			ExposedPorts: network.PortSet{agentPort: {}},
			Labels:       map[string]string{"mika.task": spec.TaskID},
		},
		HostConfig: &container.HostConfig{
			Binds:          []string{workspace + ":/workspace"},
			ReadonlyRootfs: true,
			Tmpfs:          map[string]string{"/tmp": "rw,nosuid,nodev,size=64m"},
			CapDrop:        []string{"ALL"},
			SecurityOpt:    []string{"no-new-privileges:true"},
			ExtraHosts:     []string{"host.docker.internal:host-gateway"},
			PortBindings: network.PortMap{
				agentPort: []network.PortBinding{{
					HostIP:   netip.MustParseAddr("127.0.0.1"),
					HostPort: "",
				}},
			},
			Resources: container.Resources{
				Memory:     memory,
				MemorySwap: memory, // Equal to Memory disables additional swap.
				NanoCPUs:   cpu,
				PidsLimit:  &pids,
			},
		},
	}
	applyTaskPermissions(&options, spec.Mode)
	created, err := r.cli.ContainerCreate(ctx, options)
	if err != nil {
		return StartResult{}, err
	}
	started := false
	defer func() {
		if !started {
			cleanup, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_, _ = r.cli.ContainerRemove(cleanup, created.ID, client.ContainerRemoveOptions{Force: true})
		}
	}()
	if _, err := r.cli.ContainerStart(ctx, created.ID, client.ContainerStartOptions{}); err != nil {
		return StartResult{}, err
	}
	port, err := r.waitPort(ctx, created.ID)
	if err != nil {
		return StartResult{}, err
	}
	if err := waitHealthy(ctx, port, spec.Token); err != nil {
		status := r.stateText(ctx, created.ID)
		return StartResult{}, fmt.Errorf("%w (%s)", err, status)
	}
	started = true
	return StartResult{ContainerID: created.ID, HostPort: port}, nil
}

func (r *Runtime) removeSubagent(ctx context.Context, taskID string) error {
	if err := r.ready(); err != nil {
		return err
	}
	_, err := r.cli.ContainerRemove(ctx, containerName(taskID), client.ContainerRemoveOptions{Force: true})
	if cerrdefs.IsNotFound(err) {
		return nil
	}
	return err
}

// Stop removes the task container and leaves the workspace directory in place.
func (r *Runtime) Stop(ctx context.Context, containerID, taskID string) {
	if r.ready() != nil {
		return
	}
	timeout := 5
	targets := []string{containerID, containerName(taskID)}
	for _, target := range targets {
		if strings.TrimSpace(target) == "" {
			continue
		}
		_, _ = r.cli.ContainerStop(ctx, target, client.ContainerStopOptions{Timeout: &timeout})
		_, _ = r.cli.ContainerRemove(ctx, target, client.ContainerRemoveOptions{Force: true})
	}
}

func (r *Runtime) ready() error {
	if r.err != nil {
		return r.err
	}
	if r.cli == nil {
		return errors.New("Docker 没有就绪")
	}
	return nil
}

func (r *Runtime) ensureImage(ctx context.Context) error {
	_, err := r.cli.ImageInspect(ctx, imageRef)
	if err == nil {
		return nil
	}
	if !cerrdefs.IsNotFound(err) && !strings.Contains(err.Error(), "No such image") {
		return err
	}
	select {
	case r.build <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-r.build }()
	_, err = r.cli.ImageInspect(ctx, imageRef)
	if err == nil {
		return nil
	}
	return r.buildImage(ctx)
}

func (r *Runtime) buildImage(ctx context.Context) error {
	log.Printf("building %s", imageRef)
	contextReader, err := tarContext(r.cfg.Root)
	if err != nil {
		return err
	}
	proxy := getenv("GOPROXY", "https://proxy.golang.org,direct")
	sumdb := getenv("GOSUMDB", "sum.golang.org")
	result, err := r.cli.ImageBuild(ctx, contextReader, client.ImageBuildOptions{
		Tags:       []string{imageRef},
		Dockerfile: "Dockerfile.agent",
		Remove:     true,
		BuildArgs: map[string]*string{
			"GOPROXY": &proxy,
			"GOSUMDB": &sumdb,
		},
	})
	if err != nil {
		return err
	}
	defer result.Body.Close()
	return readBuild(result.Body)
}

func (r *Runtime) waitPort(ctx context.Context, id string) (int, error) {
	deadline := time.Now().Add(20 * time.Second)
	var last error
	for time.Now().Before(deadline) {
		port, err := r.Port(ctx, id)
		if err == nil {
			return port, nil
		}
		last = err
		if !sleep(ctx, 200*time.Millisecond) {
			return 0, ctx.Err()
		}
	}
	return 0, fmt.Errorf("容器端口未发布: %v", last)
}

func (r *Runtime) stateText(ctx context.Context, id string) string {
	inspected, err := r.cli.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if err != nil || inspected.Container.State == nil {
		return "state unavailable"
	}
	state := inspected.Container.State
	return fmt.Sprintf("status=%s exit=%d error=%s", state.Status, state.ExitCode, state.Error)
}

func containerName(id string) string { return "mika-task-" + id }

// Coding tasks can install build dependencies inside their own container.
// Keep the task-only bind mount, resource limits and privilege escalation guard.
func applyTaskPermissions(options *client.ContainerCreateOptions, mode string) {
	if mode != taskModeCode {
		return
	}
	options.Config.User = "0:0"
	options.HostConfig.ReadonlyRootfs = false
	options.HostConfig.CapAdd = []string{"CHOWN", "DAC_OVERRIDE", "FOWNER", "SETGID", "SETUID"}
}

func containerEnv(spec StartSpec) []string {
	return []string{
		"MIKA_TASK_MODE=" + spec.Mode,
		"MIKA_CAN_DELEGATE=" + strconv.FormatBool(spec.Resources == nil),
		"MIKA_MCP_SERVERS=" + spec.MCPConfigJSON,
		"MIKA_LLM_BASE=" + spec.LLMBase,
		"MIKA_LLM_TOKEN=" + spec.Token,
		"MIKA_MODEL=" + spec.Model,
		fmt.Sprintf("MIKA_MAX_STEPS=%d", spec.MaxSteps),
		fmt.Sprintf("MIKA_CONTEXT_TOKENS=%d", spec.ContextTokens),
		fmt.Sprintf("MIKA_WORKING_CONTEXT_TOKENS=%d", spec.WorkingContextTokens),
		fmt.Sprintf("MIKA_BASH_TIMEOUT=%d", spec.BashTimeoutSec),
		fmt.Sprintf("MIKA_TURN_TIMEOUT=%d", spec.TurnTimeoutSec),
		"MIKA_WORKSPACE=/workspace",
		"HOME=/workspace",
		"PORT=8080",
	}
}

func loadMCPConfig(cfg Config) (string, error) {
	path := cfg.MCPConfigPath
	optional := path == ""
	if optional {
		path = "mcp.json"
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(cfg.Root, path)
	}
	servers, err := mcpclient.LoadFile(path, optional)
	if err != nil {
		return "", err
	}
	data, err := json.Marshal(servers)
	if err == nil {
		_, err = mcpclient.Parse(data)
	}
	return string(data), err
}

func publishedPort(inspected client.ContainerInspectResult) (int, error) {
	if inspected.Container.NetworkSettings == nil {
		return 0, errors.New("container has no network settings")
	}
	port, err := network.ParsePort("8080/tcp")
	if err != nil {
		return 0, err
	}
	bindings := inspected.Container.NetworkSettings.Ports[port]
	if len(bindings) == 0 || bindings[0].HostPort == "" {
		return 0, errors.New("container port is not published")
	}
	return strconv.Atoi(bindings[0].HostPort)
}

func waitHealthy(ctx context.Context, port int, token string) error {
	url := fmt.Sprintf("http://127.0.0.1:%d/health", port)
	deadline := time.Now().Add(30 * time.Second)
	client := &http.Client{Timeout: 2 * time.Second}
	var last error
	for time.Now().Before(deadline) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := client.Do(req)
		if err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
			last = fmt.Errorf("health returned %s", resp.Status)
		} else {
			last = err
		}
		if !sleep(ctx, 200*time.Millisecond) {
			return ctx.Err()
		}
	}
	return fmt.Errorf("agent 没有在容器里启动: %v", last)
}

func sleep(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func readBuild(body io.Reader) error {
	decoder := json.NewDecoder(body)
	var tail strings.Builder
	for {
		var message struct {
			Stream string `json:"stream"`
			Error  string `json:"error"`
		}
		if err := decoder.Decode(&message); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return err
		}
		if message.Stream != "" {
			log.Print(message.Stream)
			tail.WriteString(message.Stream)
			if tail.Len() > 16*1024 {
				text := tail.String()
				tail.Reset()
				tail.WriteString(text[len(text)-12*1024:])
			}
		}
		if message.Error != "" {
			return fmt.Errorf("镜像构建失败: %s", message.Error)
		}
	}
	return nil
}

func tarContext(root string) (io.Reader, error) {
	var buf bytes.Buffer
	writer := tar.NewWriter(&buf)
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if rel == "." {
			return nil
		}
		if entry.IsDir() && skipDir(rel) {
			return filepath.SkipDir
		}
		if entry.IsDir() {
			if !dirNeeded(rel) {
				return nil
			}
		} else if !fileNeeded(rel) {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		header, err := tar.FileInfoHeader(info, "")
		if err != nil {
			return err
		}
		header.Name = rel
		if entry.IsDir() && !strings.HasSuffix(header.Name, "/") {
			header.Name += "/"
		}
		if err := writer.WriteHeader(header); err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		file, err := os.Open(path)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(writer, file)
		closeErr := file.Close()
		if copyErr != nil {
			return copyErr
		}
		return closeErr
	})
	if err != nil {
		return nil, err
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	return bytes.NewReader(buf.Bytes()), nil
}

func skipDir(rel string) bool {
	switch rel {
	case "data", ".git", "static", "docs", ".cursor":
		return true
	default:
		return false
	}
}

func dirNeeded(rel string) bool {
	return rel == "cmd" || rel == "cmd/mika-agent" || rel == "internal" || strings.HasPrefix(rel, "internal/")
}

func fileNeeded(rel string) bool {
	switch rel {
	case "go.mod", "go.sum", "Dockerfile.agent":
		return true
	}
	return strings.HasPrefix(rel, "cmd/mika-agent/") || strings.HasPrefix(rel, "internal/")
}
