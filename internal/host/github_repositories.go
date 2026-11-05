package host

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

var repositoryName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9_.-]{1,100}$`)

type githubRepository struct {
	FullName    string `json:"full_name"`
	Private     bool   `json:"private"`
	Archived    bool   `json:"archived"`
	Permissions struct {
		Push bool `json:"push"`
	} `json:"permissions"`
}

// Credentials are always resolved from the signed-in account and sent only to
// GitHub's fixed API origin. Neither credentials nor upstream errors escape.
func (s *Server) repositoryRequest(r *http.Request, path string, result any) (int, error) {
	user, _ := currentUser(r)
	connection, err := s.githubConnection(user.ID)
	if errors.Is(err, ErrNotFound) {
		return 403, errors.New("请先连接 GitHub")
	}
	if err != nil {
		return 503, errors.New("GitHub 连接暂不可用")
	}
	token, err := s.openGitHub("token:"+user.ID, connection.Token)
	if err != nil {
		return 503, errors.New("请重新连接 GitHub")
	}
	req, err := http.NewRequestWithContext(r.Context(), "GET", "https://api.github.com"+path, nil)
	if err != nil {
		return 500, errors.New("无法读取仓库")
	}
	req.Header.Set("Authorization", "Bearer "+string(token))
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "Mika")
	resp, err := s.githubClient().Do(req)
	if err != nil {
		return 502, errors.New("GitHub 暂时无法连接，请重试")
	}
	defer resp.Body.Close()
	if resp.StatusCode == 401 {
		return 403, errors.New("GitHub 授权已过期，请重新连接")
	}
	if resp.StatusCode == 404 {
		return 404, errors.New("仓库不存在或当前账号无权访问")
	}
	if resp.StatusCode == 403 || resp.StatusCode == 429 {
		return 429, errors.New("GitHub 暂时限制了请求，请稍后重试")
	}
	if resp.StatusCode != 200 {
		return 502, errors.New("GitHub 仓库暂时无法读取")
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(result) != nil {
		return 502, errors.New("GitHub 仓库信息无法读取")
	}
	return 200, nil
}

func (s *Server) gitHubRepositories(w http.ResponseWriter, r *http.Request) {
	page := 1
	if raw := r.URL.Query().Get("page"); raw != "" {
		var err error
		page, err = strconv.Atoi(raw)
		if err != nil || page < 1 || page > 10000 {
			writeJSON(w, 400, map[string]string{"error": "仓库页码无效"})
			return
		}
	}
	query := url.Values{"sort": {"pushed"}, "per_page": {"100"}, "page": {strconv.Itoa(page)}, "affiliation": {"owner,collaborator,organization_member"}}
	var repos []githubRepository
	code, err := s.repositoryRequest(r, "/user/repos?"+query.Encode(), &repos)
	if err != nil {
		writeJSON(w, code, map[string]string{"error": err.Error()})
		return
	}
	writable := make([]githubRepository, 0, len(repos))
	for _, repo := range repos {
		if repo.Permissions.Push && !repo.Archived && repositoryName.MatchString(repo.FullName) {
			writable = append(writable, repo)
		}
	}
	writeJSON(w, 200, map[string]any{"repositories": writable, "has_more": len(repos) == 100})
}

func (s *Server) validateRepository(r *http.Request, mode, name string) (string, int, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", 200, nil
	}
	if mode != taskModeCode || !repositoryName.MatchString(name) {
		return "", 400, errors.New("请选择有效的 GitHub 编程仓库")
	}
	var repo githubRepository
	code, err := s.repositoryRequest(r, "/repos/"+name, &repo)
	if err != nil {
		return "", code, err
	}
	if !strings.EqualFold(repo.FullName, name) || !repo.Permissions.Push || repo.Archived {
		return "", 403, errors.New("请选择有写入权限且未归档的仓库")
	}
	return repo.FullName, 200, nil
}

func (s *Server) setTaskRepository(w http.ResponseWriter, r *http.Request) {
	task, ok := s.task(w, r)
	if !ok {
		return
	}
	if task.Mode != taskModeCode {
		writeJSON(w, 400, map[string]string{"error": "仅编程聊天支持选择仓库"})
		return
	}
	if !s.allowCodeMode(w, task.UserID, task.Mode) {
		return
	}
	var body struct {
		Repository string `json:"repository"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body) != nil {
		writeJSON(w, 400, map[string]string{"error": "请求格式不正确"})
		return
	}
	unlock := s.messageLimits.lock(task.UserID)
	defer unlock()
	if task.Status == "running" {
		busy, err := s.agentBusy(r.Context(), task)
		if err != nil || busy {
			writeJSON(w, 409, map[string]string{"error": "请等待当前任务结束后切换项目"})
			return
		}
	}
	name, status, err := s.validateRepository(r, task.Mode, body.Repository)
	if err != nil {
		writeJSON(w, status, map[string]string{"error": err.Error()})
		return
	}
	if _, err := s.store.db.Exec(`UPDATE tasks SET repository = ? WHERE id = ? AND user_id = ?`, name, task.ID, task.UserID); err != nil {
		writeJSON(w, 500, map[string]string{"error": "项目保存失败，请重试"})
		return
	}
	task.Repository = name
	writeJSON(w, 200, map[string]any{"task": s.view(task)})
}
