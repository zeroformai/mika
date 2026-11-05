package host

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"mika/internal/protocol"
)

func TestTaskSeenPersistsAcrossDevices(t *testing.T) {
	s, handler := activityServer(t)
	user, firstCookie := activityUser(t, s)
	task := activityTask(t, s, user.ID, "跨设备已读")
	writeActivityLog(t, s, task.ID, []protocol.Event{{Seq: 10, Type: protocol.TypeDone}})
	base := "/api/tasks/" + task.ID
	mark := func(cookie *http.Cookie, body string, status int) {
		t.Helper()
		rec := authed(handler, http.MethodPut, base+"/seen", strings.NewReader(body), cookie)
		if rec.Code != status {
			t.Fatalf("mark %s = %d: %s", body, rec.Code, rec.Body.String())
		}
	}
	mark(firstCookie, `{"seen_seq":8}`, http.StatusOK)

	// Log in from a second device, without sharing the first browser's storage.
	rec := httptest.NewRecorder()
	if err := s.startSession(rec, httptest.NewRequest(http.MethodPost, "/login", nil), user.ID); err != nil {
		t.Fatal(err)
	}
	secondCookie := cookieNamed(rec, sessionCookieName)
	assertSeen := func(cookie *http.Cookie, seq int64) {
		t.Helper()
		views := decodeTasks(t, authed(handler, http.MethodGet, "/api/tasks", nil, cookie))
		view := views[task.ID]
		if view.SeenSeq == nil || *view.SeenSeq != seq || view.LastSeq != 10 {
			t.Fatalf("device view = %#v, want seen %d", view, seq)
		}
		view = decodeTaskResponse(t, authed(handler, http.MethodGet, base, nil, cookie), http.StatusOK)
		if view.SeenSeq == nil || *view.SeenSeq != seq {
			t.Fatalf("detail lost seen marker: %#v", view)
		}
	}
	assertSeen(secondCookie, 8)
	mark(secondCookie, `{"seen_seq":10}`, http.StatusOK)
	mark(firstCookie, `{"seen_seq":3}`, http.StatusOK)
	assertSeen(firstCookie, 10)
	stored, err := s.store.Get(task.ID)
	if err != nil || stored.UpdatedAt != task.UpdatedAt {
		t.Fatalf("reading changed task order: %#v %v", stored, err)
	}

	// A bogus future cursor is capped, so the next message remains unread.
	mark(firstCookie, `{"seen_seq":999}`, http.StatusOK)
	assertSeen(secondCookie, 10)
	writeActivityLog(t, s, task.ID, []protocol.Event{{Seq: 11, Type: protocol.TypeAssistant}})
	view := decodeTasks(t, authed(handler, http.MethodGet, "/api/tasks", nil, secondCookie))[task.ID]
	if view.SeenSeq == nil || *view.SeenSeq != 10 || view.LastSeq != 11 {
		t.Fatalf("new event must remain unread: %#v", view)
	}
	for _, body := range []string{`{}`, `null`, `{"seen_seq":null}`, `{"seen_seq":-1}`, `{"seen_seq":1.5}`, `{"seen_seq":"10"}`, `broken`} {
		mark(firstCookie, body, http.StatusBadRequest)
	}
	if rec := authed(handler, http.MethodPut, base+"/seen", strings.NewReader(`{"seen_seq":10}`), nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous mark = %d", rec.Code)
	}
	other, err := s.store.CreateUser("other-seen@example.com", "hash")
	if err != nil {
		t.Fatal(err)
	}
	foreign := activityTask(t, s, other.ID, "private")
	if rec := authed(handler, http.MethodPut, "/api/tasks/"+foreign.ID+"/seen", strings.NewReader(`{"seen_seq":0}`), firstCookie); rec.Code != http.StatusNotFound {
		t.Fatalf("foreign mark = %d", rec.Code)
	}
}

func TestTaskSeenMigrationAndRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mika.sqlite")
	createLegacyTask(t, path, "abc12345")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { store.Close() }()
	seedUser(t, store, "seen-user")
	legacy, err := store.Get("abc12345")
	if err != nil || legacy.SeenSeq != nil {
		t.Fatalf("legacy task should require initialization: %#v %v", legacy, err)
	}
	task, err := store.Insert("seen-user", "new")
	if err != nil || task.SeenSeq == nil || *task.SeenSeq != 0 {
		t.Fatalf("new task should begin unread: %#v %v", task, err)
	}
	if _, err := store.MarkTaskSeen(task.ID, "wrong-user", 9); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign store update = %v", err)
	}
	if seen, err := store.MarkTaskSeen(task.ID, task.UserID, 9); err != nil || seen != 9 {
		t.Fatalf("mark = %d %v", seen, err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	seen, err := store.MarkTaskSeen(task.ID, task.UserID, 2)
	if err != nil || seen != 9 {
		t.Fatalf("restart or stale device reset read progress: %d %v", seen, err)
	}
	task, err = store.Get(task.ID)
	if err != nil || task.SeenSeq == nil || *task.SeenSeq != 9 {
		t.Fatalf("persisted marker = %#v %v", task, err)
	}
}
