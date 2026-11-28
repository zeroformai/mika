package host

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mika/internal/protocol"
)

func TestTaskChangesUsesMostRecentGitHubWriteTurn(t *testing.T) {
	s, handler := securityServer(t)
	owner := securityAccount(t, s, "changes@example.com", "valid-password")
	other := securityAccount(t, s, "other-changes@example.com", "valid-password")
	cookie := securitySession(t, s, owner)
	if err := s.saveGitHub(owner.ID, sessionKey(cookie.Value), "", "changes-token", "oauth", githubConnection{Login: "alice", ID: 1}); err != nil {
		t.Fatal(err)
	}
	task, err := s.store.InsertWithMode(owner.ID, "change stats", taskModeCode, "alice/project")
	if err != nil {
		t.Fatal(err)
	}
	path := "/api/tasks/" + task.ID + "/changes"
	if rec := authed(handler, "GET", path, nil, securitySession(t, s, other)); rec.Code != http.StatusNotFound {
		t.Fatalf("another account accessed changes: %d", rec.Code)
	}
	if rec := authed(handler, "GET", path, nil, cookie); rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"files":0,"additions":0,"deletions":0}` {
		t.Fatalf("empty task: %d %s", rec.Code, rec.Body)
	}

	base, first, last := strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 40)
	dir := filepath.Join(s.workspace(task.ID), ".mika")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	log, err := os.Create(filepath.Join(dir, "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	enc := json.NewEncoder(log)
	var seq int64
	emit := func(event protocol.Event) {
		seq++
		event.Seq = seq
		if err := enc.Encode(event); err != nil {
			t.Fatal(err)
		}
	}
	write := func(tool, repo, branch, output string, success bool) {
		args, err := json.Marshal(map[string]string{"owner": "alice", "repo": repo, "branch": branch})
		if err != nil {
			t.Fatal(err)
		}
		name := "mcp__github__" + tool + "_0123456789ab"
		emit(protocol.Event{Type: protocol.TypeToolCall, Name: name, Input: string(args)})
		emit(protocol.Event{Type: protocol.TypeToolResult, Name: name, Output: output, OK: &success})
	}
	emit(protocol.Event{Type: protocol.TypeUser})
	write("push_files", "project", "fix", `{"object":{"sha":"`+base+`"}}`, true)
	emit(protocol.Event{Type: protocol.TypeUser})
	write("push_files", "project", "fix", `{"object":{"sha":"`+first+`"}}`, true)
	write("push_files", "project", "other-branch", `{"object":{"sha":"`+base+`"}}`, true)
	write("delete_file", "project", "fix", `{"commit":{"sha":"`+last+`"}}`+"\n"+`{"commit":{"sha":"`+last+`"}}`, true)
	write("create_or_update_file", "project", "fix", `{"commit":{"sha":"`+base+`"}}`, false)
	write("push_files", "other-project", "fix", `{"object":{"sha":"`+base+`"}}`, true)
	for range historyPageTurns {
		emit(protocol.Event{Type: protocol.TypeUser})
		emit(protocol.Event{Type: protocol.TypeDone})
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}

	s.githubHTTP = &http.Client{Transport: githubTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "api.github.com" || r.Header.Get("Authorization") != "Bearer changes-token" {
			t.Fatal("incorrect GitHub identity")
		}
		switch r.URL.Path {
		case "/repos/alice/project/commits/" + first:
			return githubReply(200, `{"parents":[{"sha":"`+base+`"}]}`), nil
		case "/repos/alice/project/compare/" + base + "..." + last:
			return githubReply(200, `{"status":"ahead","total_commits":2,"files":[{"filename":"a.js","additions":12,"deletions":5},{"filename":"b.js","additions":3,"deletions":0}]}`), nil
		default:
			t.Fatalf("unexpected GitHub request to %s", r.URL)
			return nil, nil
		}
	})}
	if rec := authed(handler, "GET", path, nil, cookie); rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"files":2,"additions":15,"deletions":5}` {
		t.Fatalf("net changes: %d %s", rec.Code, rec.Body)
	}
}
