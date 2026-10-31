package host

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRenameLocksOutAutoTitle(t *testing.T) {
	store := openTestStore(t)
	seedUser(t, store, "user_test")
	task, err := store.Insert("user_test", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Rename(task.ID, "  手改标题  "); err != nil {
		t.Fatal(err)
	}
	got, err := store.Get(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "手改标题" || got.TitleAuto {
		t.Fatalf("renamed = %#v", got)
	}
	updated, err := store.SetAutoTitle(task.ID, "自动标题")
	if err != nil {
		t.Fatal(err)
	}
	if updated {
		t.Fatal("auto title replaced a manual title")
	}
	got, err = store.Get(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "手改标题" {
		t.Fatalf("title = %q", got.Title)
	}

	long := strings.Repeat("啊", 40)
	if err := store.Rename(task.ID, long); err != nil {
		t.Fatal(err)
	}
	got, err = store.Get(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != strings.Repeat("啊", titleMaxRunes) || got.TitleAuto {
		t.Fatalf("clipped = %#v", got)
	}
	if err := store.Rename(task.ID, "   "); err == nil {
		t.Fatal("blank title was accepted")
	}
}

func TestRenameTaskHandler(t *testing.T) {
	store := openTestStore(t)
	seedUser(t, store, "user_test")
	task, err := store.Insert("user_test", "")
	if err != nil {
		t.Fatal(err)
	}
	host := &Server{store: store}
	req := httptest.NewRequest(http.MethodPatch, "/api/tasks/"+task.ID, strings.NewReader(`{"title":"新名字"}`))
	req.SetPathValue("id", task.ID)
	req = req.WithContext(withUser(req.Context(), SessionUser{ID: "user_test"}))
	rec := httptest.NewRecorder()
	host.renameTask(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Task taskView `json:"task"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Task.Title != "新名字" || payload.Task.TitleAuto {
		t.Fatalf("payload = %+v", payload.Task)
	}
}
