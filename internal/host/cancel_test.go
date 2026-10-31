package host

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"
)

func TestCancelTaskForwardsStop(t *testing.T) {
	agent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/cancel" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"stopped":true}`))
	}))
	defer agent.Close()

	store := openTestStore(t)
	seedUser(t, store, "user_test")
	task, err := store.Insert("user_test", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetContainer(task.ID, "container", "running", testPort(t, agent)); err != nil {
		t.Fatal(err)
	}
	host := &Server{store: store, quick: agent.Client()}
	rec := callCancel(t, host, task.ID)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Stopped bool `json:"stopped"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if !body.Stopped {
		t.Fatalf("body = %s", rec.Body.String())
	}
}

func TestCancelTaskReportsOldImage(t *testing.T) {
	agent := httptest.NewServer(http.NotFoundHandler())
	defer agent.Close()

	store := openTestStore(t)
	seedUser(t, store, "user_test")
	task, err := store.Insert("user_test", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetContainer(task.ID, "container", "running", testPort(t, agent)); err != nil {
		t.Fatal(err)
	}
	host := &Server{store: store, quick: agent.Client()}
	rec := callCancel(t, host, task.ID)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Error != "当前容器还没有停止功能。删除镜像 mika-agent:local 后恢复任务，会重新构建。" {
		t.Fatalf("error = %q", body.Error)
	}
}

func TestCancelTaskRequiresRunningContainer(t *testing.T) {
	store := openTestStore(t)
	seedUser(t, store, "user_test")
	task, err := store.Insert("user_test", "")
	if err != nil {
		t.Fatal(err)
	}
	host := &Server{store: store, quick: &http.Client{Timeout: time.Second}}
	rec := callCancel(t, host, task.ID)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
}

func callCancel(t *testing.T, host *Server, id string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/tasks/"+id+"/cancel", nil)
	req.SetPathValue("id", id)
	req = req.WithContext(withUser(req.Context(), SessionUser{ID: "user_test"}))
	rec := httptest.NewRecorder()
	host.cancelTask(rec, req)
	return rec
}

func testPort(t *testing.T, server *httptest.Server) int {
	t.Helper()
	_, portText, err := net.SplitHostPort(server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatal(err)
	}
	return port
}
