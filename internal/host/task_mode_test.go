package host

import (
	"net/http"
	"path/filepath"
	"strings"
	"testing"
)

func TestTaskModesPersistAndKeepMessagesSeparate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mika.sqlite")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	seedUser(t, store, "mode-user")
	seedUser(t, store, "other-user")
	work, err := store.Insert("mode-user", "工作聊天")
	if err != nil {
		t.Fatal(err)
	}
	code, err := store.InsertWithMode("mode-user", "编程聊天", taskModeCode)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.InsertWithMode("other-user", "其他账户", taskModeCode); err != nil {
		t.Fatal(err)
	}
	for _, task := range []Task{work, code} {
		if err := store.AddMessage(task.ID, "user", task.Title); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []Task{work, code} {
		listed, err := store.ListByUserMode("mode-user", want.Mode)
		if err != nil || len(listed) != 1 || listed[0].ID != want.ID {
			t.Fatalf("mode %s: tasks = %#v, err = %v", want.Mode, listed, err)
		}
		got, err := store.Get(want.ID)
		if err != nil || got.Mode != want.Mode {
			t.Fatalf("detail = %#v, err = %v", got, err)
		}
		got, err = store.TaskByToken(want.Token)
		if err != nil || got.Mode != want.Mode {
			t.Fatalf("token lookup = %#v, err = %v", got, err)
		}
		messages, err := store.Messages(want.ID)
		if err != nil || len(messages) != 1 || messages[0].Content != want.Title {
			t.Fatalf("messages = %#v, err = %v", messages, err)
		}
	}
	if _, err := store.InsertWithMode("mode-user", "无效", "unknown"); err == nil {
		t.Fatal("invalid mode was accepted")
	}
}

func TestTaskModeMigrationPreservesLegacyChat(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mika.sqlite")
	createLegacyTask(t, path, "abc12345")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.migrate(); err != nil {
		t.Fatal(err)
	}
	legacy, err := store.Get("abc12345")
	if err != nil || legacy.Mode != taskModeWork || legacy.Title != "旧任务" || legacy.Token != "tok" {
		t.Fatalf("legacy chat = %#v, err = %v", legacy, err)
	}
	seedUser(t, store, "mode-user")
	if _, err := store.db.Exec(`UPDATE tasks SET user_id = ? WHERE id = ?`, "mode-user", legacy.ID); err != nil {
		t.Fatal(err)
	}
	work, err := store.ListByUserMode("mode-user", taskModeWork)
	if err != nil || len(work) != 1 || work[0].ID != legacy.ID {
		t.Fatalf("legacy work list = %#v, err = %v", work, err)
	}
	code, err := store.ListByUserMode("mode-user", taskModeCode)
	if err != nil || len(code) != 0 {
		t.Fatalf("legacy chat leaked into code mode: %#v, %v", code, err)
	}
}

func TestTaskModeAPICreatesAndListsByMode(t *testing.T) {
	s, handler := activityServer(t)
	user, cookie := activityUser(t, s)
	if err := s.saveGitHub(user.ID, sessionKey(cookie.Value), "", "mode-fixture-token", "oauth", githubConnection{Login: "mode-user", ID: 1}); err != nil {
		t.Fatal(err)
	}
	created := make(map[string]taskView)
	for _, mode := range []string{taskModeWork, taskModeCode} {
		rec := authed(handler, http.MethodPost, "/api/tasks", strings.NewReader(`{"mode":"`+mode+`"}`), cookie)
		view := decodeTaskResponse(t, rec, http.StatusServiceUnavailable)
		if view.Mode != mode {
			t.Fatalf("created mode = %q, want %q", view.Mode, mode)
		}
		created[mode] = view
	}
	for _, mode := range []string{taskModeWork, taskModeCode} {
		rec := authed(handler, http.MethodGet, "/api/tasks?mode="+mode, nil, cookie)
		views := decodeTasks(t, rec)
		if len(views) != 1 || views[created[mode].ID].Mode != mode {
			t.Fatalf("mode %s: views = %#v", mode, views)
		}
		rec = authed(handler, http.MethodGet, "/api/tasks/"+created[mode].ID, nil, cookie)
		if view := decodeTaskResponse(t, rec, http.StatusOK); view.Mode != mode {
			t.Fatalf("detail mode = %q, want %q", view.Mode, mode)
		}
	}
	views := decodeTasks(t, authed(handler, http.MethodGet, "/api/tasks", nil, cookie))
	if len(views) != 1 || views[created[taskModeWork].ID].Mode != taskModeWork {
		t.Fatalf("default mode list = %#v", views)
	}
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		rec := authed(handler, method, "/api/tasks?mode=unknown", strings.NewReader(`{"mode":"unknown"}`), cookie)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid mode: status = %d, body = %s", rec.Code, rec.Body.String())
		}
	}
	all, err := s.store.List()
	if err != nil || len(all) != 2 {
		t.Fatalf("invalid request created a task: %#v, %v", all, err)
	}
}
