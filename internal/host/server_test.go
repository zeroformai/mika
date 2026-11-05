package host

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mika/internal/protocol"
)

func TestTaskActivityReadsLastEvent(t *testing.T) {
	s, _ := activityServer(t)
	user, _ := activityUser(t, s)
	task := activityTask(t, s, user.ID, "任务")

	if seq, typ := s.taskActivity(task.ID); seq != 0 || typ != "" {
		t.Fatalf("no log = %d %q", seq, typ)
	}

	writeActivityLog(t, s, task.ID, []protocol.Event{
		{Seq: 1, Type: protocol.TypeUser, Text: "hi", At: "t1"},
		{Seq: 2, Type: protocol.TypeAssistant, Text: "hello", At: "t2"},
		{Seq: 3, Type: protocol.TypeDone, At: "t3"},
	})
	if seq, typ := s.taskActivity(task.ID); seq != 3 || typ != protocol.TypeDone {
		t.Fatalf("activity = %d %q", seq, typ)
	}

	// view is the client-facing mapping; toView only copies the stored fields.
	if view := s.view(task); view.LastSeq != 3 || view.LastType != protocol.TypeDone {
		t.Fatalf("view activity = %d %q", view.LastSeq, view.LastType)
	}
	if base := toView(task); base.LastSeq != 0 || base.LastType != "" {
		t.Fatalf("toView activity = %d %q", base.LastSeq, base.LastType)
	}
}

func TestListTasksReportsActivity(t *testing.T) {
	s, handler := activityServer(t)
	user, cookie := activityUser(t, s)
	busy := activityTask(t, s, user.ID, "刚完成的任务")
	idle := activityTask(t, s, user.ID, "没有事件的任务")
	broken := activityTask(t, s, user.ID, "日志损坏的任务")
	writeActivityLog(t, s, busy.ID, []protocol.Event{
		{Seq: 4, Type: protocol.TypeUser, Text: "hi", At: "t1"},
		{Seq: 5, Type: protocol.TypeDone, At: "t2"},
	})
	brokenPath := writeActivityLog(t, s, broken.ID, nil)
	if err := os.WriteFile(brokenPath, []byte(`{"seq":6,"type":`), 0o644); err != nil {
		t.Fatal(err)
	}

	rec := authed(handler, http.MethodGet, "/api/tasks", nil, cookie)
	views := decodeTasks(t, rec)
	if len(views) != 3 {
		t.Fatalf("views = %d", len(views))
	}

	done := views[busy.ID]
	if done.LastSeq != 5 || done.LastType != protocol.TypeDone {
		t.Fatalf("busy activity = %d %q", done.LastSeq, done.LastType)
	}
	if done.Title != "刚完成的任务" || done.Status != "creating" || done.UpdatedAt == "" {
		t.Fatalf("busy view = %#v", done)
	}
	for _, task := range []Task{idle, broken} {
		view := views[task.ID]
		if view.LastSeq != 0 || view.LastType != "" {
			t.Fatalf("%s activity = %d %q", task.ID, view.LastSeq, view.LastType)
		}
	}

	raw := rec.Body.String()
	if !strings.Contains(raw, `"last_seq"`) || !strings.Contains(raw, `"last_type"`) {
		t.Fatalf("task list JSON lacks activity fields: %s", raw)
	}
}

func TestClientTaskViewsCarryActivity(t *testing.T) {
	s, handler := activityServer(t)
	user, cookie := activityUser(t, s)
	task := activityTask(t, s, user.ID, "旧标题")
	writeActivityLog(t, s, task.ID, []protocol.Event{
		{Seq: 6, Type: protocol.TypeToolCall, Name: "bash", At: "t1"},
		{Seq: 7, Type: protocol.TypeToolResult, Name: "bash", At: "t2"},
	})
	wantSeq, wantType := int64(7), protocol.TypeToolResult
	assertView := func(name string, view taskView) {
		t.Helper()
		if view.LastSeq != wantSeq || view.LastType != wantType {
			t.Fatalf("%s activity = %d %q", name, view.LastSeq, view.LastType)
		}
	}

	// The web client merges these responses into its task cache, so every one of
	// them must keep last_seq/last_type in sync with the event log.
	rec := authed(handler, http.MethodPatch, "/api/tasks/"+task.ID, strings.NewReader(`{"title":"新标题"}`), cookie)
	view := decodeTaskResponse(t, rec, http.StatusOK)
	assertView("rename", view)
	if view.Title != "新标题" {
		t.Fatalf("rename title = %q", view.Title)
	}

	rec = authed(handler, http.MethodPost, "/api/tasks/"+task.ID+"/title", nil, cookie)
	assertView("title", decodeTaskResponse(t, rec, http.StatusOK))

	rec = authed(handler, http.MethodGet, "/api/tasks/"+task.ID, nil, cookie)
	assertView("detail", decodeTaskResponse(t, rec, http.StatusOK))

	// Resume fails without Docker but still returns a consistent task view.
	rec = authed(handler, http.MethodPost, "/api/tasks/"+task.ID+"/resume", nil, cookie)
	assertView("resume", decodeTaskResponse(t, rec, http.StatusServiceUnavailable))

	// A failed create returns the freshly inserted task, which has no events yet.
	rec = authed(handler, http.MethodPost, "/api/tasks", strings.NewReader(`{"title":"新任务"}`), cookie)
	created := decodeTaskResponse(t, rec, http.StatusServiceUnavailable)
	if created.LastSeq != 0 || created.LastType != "" || !validID(created.ID) {
		t.Fatalf("create view = %#v", created)
	}
}

func activityServer(t *testing.T) (*Server, http.Handler) {
	t.Helper()
	dir := t.TempDir()
	staticDir := filepath.Join(dir, "static")
	if err := writeIndex(staticDir); err != nil {
		t.Fatal(err)
	}
	s := &Server{
		cfg:   Config{Host: "127.0.0.1", Port: "8765", DataDir: dir, StaticDir: staticDir},
		store: openTestStore(t),
		rt:    &Runtime{err: context.Canceled},
	}
	return s, s.routes()
}

func activityUser(t *testing.T, s *Server) (User, *http.Cookie) {
	t.Helper()
	// Sessions only resolve for accounts with a password hash, so create a real
	// account instead of a legacy identity.
	user, err := s.store.CreateUser("activity@example.com", "test-hash")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.store.db.Exec(`UPDATE users SET email_verified_at = ? WHERE id = ?`, now(), user.ID); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8765/login", nil)
	if err := s.startSession(rec, req, user.ID); err != nil {
		t.Fatal(err)
	}
	cookie := cookieNamed(rec, sessionCookieName)
	if cookie == nil {
		t.Fatal("missing session cookie")
	}
	return user, cookie
}

func activityTask(t *testing.T, s *Server, userID, title string) Task {
	t.Helper()
	task, err := s.store.Insert(userID, title)
	if err != nil {
		t.Fatal(err)
	}
	return task
}

// writeActivityLog writes events as a JSONL log and returns its path.
func writeActivityLog(t *testing.T, s *Server, id string, events []protocol.Event) string {
	t.Helper()
	path := filepath.Join(s.workspace(id), ".mika", "events.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	var content []byte
	for _, event := range events {
		encoded, err := json.Marshal(event)
		if err != nil {
			t.Fatal(err)
		}
		content = append(content, encoded...)
		content = append(content, '\n')
	}
	if err := os.WriteFile(path, content, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func decodeTaskResponse(t *testing.T, rec *httptest.ResponseRecorder, wantCode int) taskView {
	t.Helper()
	if rec.Code != wantCode {
		t.Fatalf("status = %d, want %d body = %s", rec.Code, wantCode, rec.Body.String())
	}
	var body struct {
		Task taskView `json:"task"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	return body.Task
}

func decodeTasks(t *testing.T, rec *httptest.ResponseRecorder) map[string]taskView {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Tasks []taskView `json:"tasks"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	views := make(map[string]taskView, len(body.Tasks))
	for _, view := range body.Tasks {
		views[view.ID] = view
	}
	return views
}
