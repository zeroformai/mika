package host

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func TestGitHubRepositorySelectionUsesOwnerAndPersists(t *testing.T) {
	s, handler := securityServer(t)
	owner := securityAccount(t, s, "repo-owner@example.com", "valid-password")
	other := securityAccount(t, s, "repo-other@example.com", "valid-password")
	cookie, otherCookie := securitySession(t, s, owner), securitySession(t, s, other)
	if err := s.saveGitHub(owner.ID, sessionKey(cookie.Value), "", "repo-owner-secret", "oauth", githubConnection{Login: "alice", ID: 1}); err != nil {
		t.Fatal(err)
	}
	if rec := authed(handler, "GET", "/api/me/github/repositories", nil, nil); rec.Code != 401 {
		t.Fatal(rec.Code)
	}
	if rec := authed(handler, "GET", "/api/me/github/repositories", nil, otherCookie); rec.Code != 403 {
		t.Fatal(rec.Code)
	}
	s.githubHTTP = &http.Client{Transport: githubTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "api.github.com" || r.Header.Get("Authorization") != "Bearer repo-owner-secret" {
			t.Fatal("incorrect repository identity")
		}
		switch r.URL.Path {
		case "/user/repos":
			if r.URL.Query().Get("page") != "2" || r.URL.Query().Get("per_page") != "100" {
				t.Fatal(r.URL)
			}
			return githubReply(200, `[{"full_name":"alice/private","private":true,"permissions":{"push":true}}, {"full_name":"alice/readonly","permissions":{"push":false}}, {"full_name":"alice/archive","archived":true,"permissions":{"push":true}}]`), nil
		case "/repos/alice/private":
			return githubReply(200, `{"full_name":"alice/private","private":true,"permissions":{"push":true}}`), nil
		case "/repos/alice/readonly":
			return githubReply(200, `{"full_name":"alice/readonly","permissions":{"push":false}}`), nil
		default:
			return githubReply(404, `{"message":"repo-owner-secret"}`), nil
		}
	})}
	rec := authed(handler, "GET", "/api/me/github/repositories?page=2", nil, cookie)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "alice/private") || strings.Contains(rec.Body.String(), "alice/readonly") || strings.Contains(rec.Body.String(), "alice/archive") || strings.Contains(rec.Body.String(), "secret") {
		t.Fatalf("list: %d %s", rec.Code, rec.Body.String())
	}
	for _, tc := range []struct {
		body   string
		status int
	}{
		{`{"mode":"code","repository":"alice/readonly"}`, 403},
		{`{"mode":"code","repository":"alice/missing"}`, 404},
		{`{"mode":"code","repository":"https://evil.test/repo"}`, 400},
		{`{"mode":"work","repository":"alice/private"}`, 400},
	} {
		rec := authed(handler, "POST", "/api/tasks", strings.NewReader(tc.body), cookie)
		if rec.Code != tc.status || strings.Contains(rec.Body.String(), "secret") {
			t.Fatalf("create %s: %d %s", tc.body, rec.Code, rec.Body.String())
		}
	}
	if tasks, _ := s.store.List(); len(tasks) != 0 {
		t.Fatal("invalid repository created tasks")
	}
	// Docker is absent in this fixture, but a valid selection must be stored so
	// retrying/reopening the task keeps the project.
	rec = authed(handler, "POST", "/api/tasks", strings.NewReader(`{"mode":"code","repository":"alice/private"}`), cookie)
	if rec.Code != 503 || !strings.Contains(rec.Body.String(), `"repository":"alice/private"`) {
		t.Fatalf("valid selection: %d %s", rec.Code, rec.Body.String())
	}
	tasks, err := s.store.ListByUserMode(owner.ID, taskModeCode)
	if err != nil || len(tasks) != 1 || tasks[0].Repository != "alice/private" {
		t.Fatalf("stored: %+v %v", tasks, err)
	}
	task := tasks[0]
	if rec := authed(handler, "GET", "/api/tasks?mode=code", nil, cookie); !strings.Contains(rec.Body.String(), `"repository":"alice/private"`) {
		t.Fatal(rec.Body.String())
	}
	path := "/api/tasks/" + task.ID + "/repository"
	if rec := authed(handler, "PUT", path, strings.NewReader(`{"repository":""}`), otherCookie); rec.Code != 404 {
		t.Fatal("other account changed project", rec.Code)
	}
	if rec := authed(handler, "PUT", path, strings.NewReader(`{"repository":"alice/readonly"}`), cookie); rec.Code != 403 {
		t.Fatal(rec.Code)
	}
	if rec := authed(handler, "PUT", path, strings.NewReader(`{"repository":""}`), cookie); rec.Code != 200 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	updated, _ := s.store.Get(task.ID)
	if updated.Repository != "" {
		t.Fatal("clearing project was not persisted")
	}
	if rec := authed(handler, "PUT", path, strings.NewReader(`{"repository":"alice/private"}`), cookie); rec.Code != 200 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	if _, err := s.store.InsertWithMode(owner.ID, "bad", taskModeWork, "alice/private"); err == nil {
		t.Fatal("work repository accepted by store")
	}
}

func TestGitHubRepositoryContextAndBusySwitch(t *testing.T) {
	s, handler := securityServer(t)
	owner := securityAccount(t, s, "repo-context@example.com", "valid-password")
	cookie := securitySession(t, s, owner)
	if err := s.saveGitHub(owner.ID, sessionKey(cookie.Value), "", "context-secret", "oauth", githubConnection{Login: "alice", ID: 1}); err != nil {
		t.Fatal(err)
	}
	task, err := s.store.InsertWithMode(owner.ID, "context", taskModeCode, "alice/private")
	if err != nil {
		t.Fatal(err)
	}
	agent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+task.Token {
			t.Error("missing task auth")
		}
		if r.URL.Path == "/health" {
			fmt.Fprint(w, `{"busy":true}`)
			return
		}
		var body map[string]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if body["content"] != "修复登录" || body["repository"] != "alice/private" || body["model"] != "gpt-6.2-sol" {
			t.Errorf("context not forwarded: %+v", body)
		}
		w.WriteHeader(202)
	}))
	defer agent.Close()
	s.quick = agent.Client()
	port, _ := strconv.Atoi(strings.Split(strings.TrimPrefix(agent.URL, "http://"), ":")[1])
	task.HostPort = port
	code, err := s.forwardMessage(context.Background(), task, "修复登录", "gpt-6.2-sol")
	if err != nil || code != 202 {
		t.Fatalf("forward %d %v", code, err)
	}
	if _, err := s.store.db.Exec(`UPDATE tasks SET status='running', host_port=? WHERE id=?`, port, task.ID); err != nil {
		t.Fatal(err)
	}
	rec := authed(handler, "PUT", "/api/tasks/"+task.ID+"/repository", strings.NewReader(`{"repository":""}`), cookie)
	if rec.Code != 409 {
		t.Fatalf("busy switch: %d %s", rec.Code, rec.Body.String())
	}
	updated, _ := s.store.Get(task.ID)
	if updated.Repository != "alice/private" {
		t.Fatal("busy switch changed project")
	}
}
