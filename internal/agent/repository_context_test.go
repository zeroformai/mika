package agent

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"mika/internal/protocol"
)

func TestRepositoryContextStaysOutOfUserMessages(t *testing.T) {
	requests := make(chan []oaiMessage, 3)
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []oaiMessage `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		requests <- body.Messages
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"done"}}]}`))
	}))
	defer llm.Close()
	a, err := New(Config{Workspace: t.TempDir(), LLMBase: llm.URL, LLMToken: "secret", ContextTokens: 32000})
	if err != nil {
		t.Fatal(err)
	}
	for _, repository := range []string{"alice/first", "alice/second", ""} {
		body, _ := json.Marshal(map[string]string{"content": "修复登录", "repository": repository})
		if rec := queueRequest(t, a, "POST", "/message", string(body)); rec.Code != http.StatusAccepted {
			t.Fatal(rec.Body.String())
		}
		waitQueueIdle(t, a)
		messages := <-requests
		system := *messages[0].Content
		if messages[0].Role != "system" || !strings.HasPrefix(system, systemPromptForSession()) {
			t.Fatalf("system context does not match selected repository %q", repository)
		}
		if repository == "" {
			if system != systemPromptForSession() {
				t.Fatal("clearing the repository left stale system context")
			}
		} else if !strings.Contains(system, "https://github.com/"+repository) || strings.Count(system, "https://github.com/alice/") != 1 {
			t.Fatal("repository system context is missing or contains a stale selection")
		}
		for _, message := range messages {
			if message.Role == "user" && *message.Content != "修复登录" && *message.Content != continuePrompt {
				t.Fatalf("user text changed: %q", *message.Content)
			}
		}
		// Automatic continuations must retain the current repository context.
		if err := a.appendInstruction(continuePrompt); err != nil {
			t.Fatal(err)
		}
		if *a.convo[0].Content != system {
			t.Fatal("continuation lost repository context")
		}
	}
	var users int
	for _, event := range a.log.After(0) {
		if event.Type == protocol.TypeUser {
			users++
			if event.Text != "修复登录" {
				t.Fatalf("system instructions leaked into user event: %q", event.Text)
			}
		}
		if event.Type == protocol.TypeQueue && strings.Contains(event.Text, "当前编程项目") {
			t.Fatalf("system instructions leaked into queue event: %s", event.Text)
		}
	}
	if users != 3 {
		t.Fatalf("users=%d", users)
	}
}
