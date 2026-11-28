package host

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"mika/internal/protocol"
)

func TestSubagentOwnershipAndLimits(t *testing.T) {
	s, routes := activityServer(t)
	owner, cookie := activityUser(t, s)
	leader := activityTask(t, s, owner.ID, "Leader")
	other := activityTask(t, s, owner.ID, "Other leader")
	child, err := s.store.insertTask(owner.ID, "Research", taskModeWork, "", leader.ID, protocol.SubagentResources{CPU: 1.5, MemoryMiB: 1024})
	if err != nil {
		t.Fatal(err)
	}
	for _, task := range []Task{leader, other, child} {
		if err := s.store.SetStatus(task.ID, "running"); err != nil {
			t.Fatal(err)
		}
	}
	writeActivityLog(t, s, child.ID, []protocol.Event{
		{Seq: 1, Type: protocol.TypeUser, Text: "look up the answer"},
		{Seq: 2, Type: protocol.TypeAssistant, Text: "42"},
		{Seq: 3, Type: protocol.TypeDone},
	})
	for _, limits := range []string{`"cpu":2.01,"memory_mib":2048`, `"cpu":2,"memory_mib":2049`, `"cpu":0,"memory_mib":512`} {
		req := httptest.NewRequest("POST", "/llm/v1/subagents", strings.NewReader(`{"title":"test","prompt":"test",`+limits+`}`))
		req.Header.Set("Authorization", "Bearer "+leader.Token)
		out := httptest.NewRecorder()
		s.spawnSubagent(out, req)
		if out.Code != 400 {
			t.Fatalf("invalid resources returned %d: %s", out.Code, out.Body.String())
		}
	}
	for _, test := range []struct {
		task Task
		code int
	}{{leader, 200}, {other, 404}, {child, 403}} {
		req := httptest.NewRequest("GET", "/llm/v1/subagents/"+child.ID, nil)
		req.SetPathValue("child", child.ID)
		req.Header.Set("Authorization", "Bearer "+test.task.Token)
		out := httptest.NewRecorder()
		s.subagentResult(out, req)
		if out.Code != test.code {
			t.Fatalf("result returned %d, want %d: %s", out.Code, test.code, out.Body.String())
		}
		if test.code == 200 {
			var view subagentView
			if err := json.Unmarshal(out.Body.Bytes(), &view); err != nil || view.Status != "completed" || view.Answer != "42" || view.SubagentResources != child.Resources {
				t.Fatalf("unexpected result: %s (%v)", out.Body.String(), err)
			}
		}
	}
	for _, test := range []struct {
		path string
		want bool
	}{{"/api/tasks", false}, {"/api/tasks/" + leader.ID + "/subagents", true}} {
		req := httptest.NewRequest("GET", "http://127.0.0.1:8765"+test.path, nil)
		req.AddCookie(cookie)
		out := httptest.NewRecorder()
		routes.ServeHTTP(out, req)
		if out.Code != 200 || strings.Contains(out.Body.String(), child.ID) != test.want {
			t.Fatalf("unexpected response for %s: %d %s", test.path, out.Code, out.Body.String())
		}
	}
	if err := s.store.Delete(leader.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.store.Get(child.ID); err != ErrNotFound {
		t.Fatalf("child lookup after leader deletion: %v", err)
	}
}
