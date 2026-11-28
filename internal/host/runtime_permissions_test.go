package host

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"mika/internal/protocol"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

func TestRuntimeAppliesPermissionsOnlyToCodingTasks(t *testing.T) {
	for _, test := range []struct {
		mode      string
		resources *protocol.SubagentResources
	}{
		{mode: ""}, {mode: taskModeWork}, {mode: taskModeCode}, {mode: "unknown"},
		{mode: taskModeWork, resources: &protocol.SubagentResources{CPU: 2, MemoryMiB: 2048}},
	} {
		mode := test.mode
		t.Run(fmt.Sprintf("mode=%s/child=%t", mode, test.resources != nil), func(t *testing.T) {
			health := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer task-token" {
					t.Error("missing task authentication")
				}
				w.WriteHeader(http.StatusOK)
			}))
			defer health.Close()
			endpoint, _ := url.Parse(health.URL)
			var created struct {
				container.Config
				HostConfig container.HostConfig
			}
			engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case strings.HasSuffix(r.URL.Path, "/images/"+imageRef+"/json"):
					fmt.Fprint(w, `{}`)
				case r.Method == "DELETE":
					w.WriteHeader(http.StatusNoContent)
				case strings.HasSuffix(r.URL.Path, "/containers/create"):
					if err := json.NewDecoder(r.Body).Decode(&created); err != nil {
						t.Error(err)
					}
					w.WriteHeader(http.StatusCreated)
					fmt.Fprint(w, `{"Id":"sandbox"}`)
				case strings.HasSuffix(r.URL.Path, "/containers/sandbox/start"):
					w.WriteHeader(http.StatusNoContent)
				case strings.HasSuffix(r.URL.Path, "/containers/sandbox/json"):
					fmt.Fprintf(w, `{"NetworkSettings":{"Ports":{"8080/tcp":[{"HostIp":"127.0.0.1","HostPort":%q}]}}}`, endpoint.Port())
				default:
					t.Errorf("unexpected engine request: %s %s", r.Method, r.URL.Path)
					http.Error(w, "unexpected", 404)
				}
			}))
			defer engine.Close()
			cli, err := client.NewClientWithOpts(client.WithHost(engine.URL), client.WithAPIVersion("1.56"))
			if err != nil {
				t.Fatal(err)
			}
			defer cli.Close()
			rt := &Runtime{cli: cli, cfg: Config{Root: t.TempDir()}, build: make(chan struct{}, 1)}
			workspace := t.TempDir()
			if _, err := rt.Start(t.Context(), StartSpec{TaskID: "task", Mode: mode, Workspace: workspace, Token: "task-token", Resources: test.resources}); err != nil {
				t.Fatal(err)
			}
			coding := mode == taskModeCode
			if (created.User == "0:0") != coding || created.HostConfig.ReadonlyRootfs == coding {
				t.Fatalf("unexpected permissions: user=%s readonly=%v", created.User, created.HostConfig.ReadonlyRootfs)
			}
			if !coding && (created.User != "1000:1000" || len(created.HostConfig.CapAdd) != 0) {
				t.Fatal("non-coding task acquired coding privileges")
			}
			hc := created.HostConfig
			if hc.Privileged || !reflect.DeepEqual(hc.CapDrop, []string{"ALL"}) || !reflect.DeepEqual(hc.SecurityOpt, []string{"no-new-privileges:true"}) {
				t.Fatal("task isolation was relaxed")
			}
			memory, cpu := int64(512<<20), int64(500_000_000)
			if test.resources != nil {
				memory, cpu = 2048<<20, 2_000_000_000
			}
			if !reflect.DeepEqual(hc.Binds, []string{workspace + ":/workspace"}) || hc.Memory != memory || hc.MemorySwap != memory || hc.NanoCPUs != cpu {
				t.Fatal("task gained additional host access or resource limits changed")
			}
			if !strings.Contains(strings.Join(created.Env, "\n"), "MIKA_TASK_MODE="+mode+"\n") {
				t.Fatal("agent was not told its task mode")
			}
			if !strings.Contains(strings.Join(created.Env, "\n"), fmt.Sprintf("MIKA_CAN_DELEGATE=%t\n", test.resources == nil)) {
				t.Fatal("agent received incorrect delegation setting")
			}
		})
	}
}
