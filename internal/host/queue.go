package host

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
)

// Queue operations use the same ownership, origin and task-token checks as messages.
func (s *Server) queuedMessage(w http.ResponseWriter, r *http.Request) {
	task, ok := s.task(w, r)
	if !ok {
		return
	}
	if r.Method == http.MethodPost && !s.allowCodeMode(w, task.UserID, task.Mode) {
		return
	}
	if task.Status != "running" || task.HostPort == 0 {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "容器没有在运行"})
		return
	}
	path := "/queue/" + url.PathEscape(r.PathValue("message"))
	if r.Method == http.MethodPost {
		path += "/steer"
	}
	req, err := http.NewRequestWithContext(r.Context(), r.Method, fmt.Sprintf("http://127.0.0.1:%d%s", task.HostPort, path), nil)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求格式不正确"})
		return
	}
	req.Header.Set("Authorization", "Bearer "+task.Token)
	resp, err := s.quick.Do(req)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	defer resp.Body.Close()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, io.LimitReader(resp.Body, 8192))
}
