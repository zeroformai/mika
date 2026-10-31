package host

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"mika/internal/protocol"
)

func TestCleanTitle(t *testing.T) {
	long := strings.Repeat("啊", 40)
	cases := []struct {
		in   string
		want string
	}{
		{in: "  \"修复登录\"  ", want: "修复登录"},
		{in: "标题：写一个贪吃蛇\n后面的解释不要", want: "写一个贪吃蛇"},
		{in: "Title: Sort files.", want: "Sort files"},
		{in: "「排序文件」", want: "排序文件"},
		{in: "**贪吃蛇**", want: "贪吃蛇"},
		{in: long, want: strings.Repeat("啊", 32)},
		{in: "", want: ""},
		{in: defaultTitle, want: ""},
		{in: "……", want: ""},
	}
	for _, tc := range cases {
		if got := cleanTitle(tc.in); got != tc.want {
			t.Errorf("cleanTitle(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestTitleTranscript(t *testing.T) {
	events := []protocol.Event{
		{Type: protocol.TypeUser, Text: "  帮我写一个计算器"},
		{Type: protocol.TypeToolCall, Name: "write_file", Input: "secret command"},
		{Type: protocol.TypeToolResult, Output: "ok"},
		{Type: protocol.TypeDelta, Text: "流式碎片"},
		{Type: protocol.TypeAssistant, Text: "计算器已经写好了。"},
	}
	got := titleTranscript(events)
	if !strings.Contains(got, "用户：帮我写一个计算器") || !strings.Contains(got, "助手：计算器已经写好了。") {
		t.Fatalf("transcript = %q", got)
	}
	if strings.Contains(got, "secret") || strings.Contains(got, "流式碎片") {
		t.Fatalf("transcript kept tool or delta text: %q", got)
	}

	var many []protocol.Event
	many = append(many, protocol.Event{Type: protocol.TypeUser, Text: "第一句"})
	for i := 0; i < 8; i++ {
		many = append(many, protocol.Event{Type: protocol.TypeAssistant, Text: "回复"})
		many = append(many, protocol.Event{Type: protocol.TypeUser, Text: "后续"})
	}
	got = titleTranscript(many)
	if !strings.Contains(got, "用户：第一句") {
		t.Fatalf("dropped the first request: %q", got)
	}
	if strings.Count(got, "用户：")+strings.Count(got, "助手：") != titleKeepMessages {
		t.Fatalf("line count = %q", got)
	}
}

func TestTurnSettled(t *testing.T) {
	open := []protocol.Event{{Type: protocol.TypeUser, Text: "写一个文件"}}
	if turnSettled(open) {
		t.Fatal("a user message alone is not a finished turn")
	}
	done := append(open, protocol.Event{Type: protocol.TypeAssistant, Text: "好了"}, protocol.Event{Type: protocol.TypeDone})
	if !turnSettled(done) {
		t.Fatal("done after a user message should settle")
	}
	restarted := append(done, protocol.Event{Type: protocol.TypeUser, Text: "再改一下"})
	if turnSettled(restarted) {
		t.Fatal("a new user message waits for the next done")
	}
}

func TestCompleteTitle(t *testing.T) {
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/chat/completions" {
			t.Errorf("path = %s", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer secret" {
			t.Errorf("authorization = %q", r.Header.Get("Authorization"))
		}
		if r.Header.Get(opencodeSessionHeader) != "task-1234" {
			t.Errorf("session header = %q", r.Header.Get(opencodeSessionHeader))
		}
		var body struct {
			Model    string `json:"model"`
			Stream   bool   `json:"stream"`
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if body.Model != "test-model" || body.Stream {
			t.Fatalf("body = %+v", body)
		}
		if len(body.Messages) != 2 || body.Messages[1].Content != "用户：写计算器" {
			t.Fatalf("messages = %+v", body.Messages)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]string{"content": "标题：命令行计算器\n"}},
			},
		})
	}))
	defer server.Close()

	got, err := completeTitle(context.Background(), server.Client(), server.URL, "secret", "test-model", "task-1234", "用户：写计算器")
	if err != nil {
		t.Fatal(err)
	}
	if got != "命令行计算器" {
		t.Fatalf("title = %q", got)
	}
	if calls != 1 {
		t.Fatalf("calls = %d", calls)
	}
}

func TestCompleteTitleError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "MissingSessionID", http.StatusBadRequest)
	}))
	defer server.Close()
	_, err := completeTitle(context.Background(), server.Client(), server.URL, "secret", "test-model", "task-1234", "用户：写计算器")
	if err == nil {
		t.Fatal("expected an error")
	}
	if !strings.Contains(err.Error(), "400") || !strings.Contains(err.Error(), "MissingSessionID") {
		t.Fatalf("error = %v, want status and upstream detail", err)
	}
}

func TestAutoTitle(t *testing.T) {
	store := openTestStore(t)
	seedUser(t, store, "user_test")
	auto, err := store.Insert("user_test", "")
	if err != nil {
		t.Fatal(err)
	}
	if !auto.TitleAuto || auto.Title != defaultTitle {
		t.Fatalf("auto = %#v", auto)
	}
	named, err := store.Insert("user_test", "自定义")
	if err != nil {
		t.Fatal(err)
	}
	if named.TitleAuto || named.Title != "自定义" {
		t.Fatalf("named = %#v", named)
	}
	if err := store.SetTitleIfDefault(auto.ID, "写一个文件"); err != nil {
		t.Fatal(err)
	}
	placeholder, err := store.Get(auto.ID)
	if err != nil {
		t.Fatal(err)
	}
	if placeholder.Title != "写一个文件" || !placeholder.TitleAuto {
		t.Fatalf("placeholder = %#v", placeholder)
	}
	updated, err := store.SetAutoTitle(auto.ID, "命令行计算器")
	if err != nil || !updated {
		t.Fatalf("updated = %v %v", updated, err)
	}
	got, err := store.Get(auto.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "命令行计算器" || got.TitleAuto {
		t.Fatalf("got = %#v", got)
	}
	updated, err = store.SetAutoTitle(auto.ID, "别的标题")
	if err != nil || updated {
		t.Fatalf("second update = %v %v", updated, err)
	}
	updated, err = store.SetAutoTitle(named.ID, "别的标题")
	if err != nil || updated {
		t.Fatalf("named update = %v %v", updated, err)
	}
	named, err = store.Get(named.ID)
	if err != nil || named.Title != "自定义" {
		t.Fatalf("named after = %#v %v", named, err)
	}
}

func TestTitleAutoMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mika.sqlite")
	dsn, err := sqliteDSN(path)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE tasks (
		id TEXT PRIMARY KEY,
		title TEXT NOT NULL,
		container_id TEXT NOT NULL DEFAULT '',
		host_port INTEGER NOT NULL DEFAULT 0,
		token TEXT NOT NULL,
		status TEXT NOT NULL,
		created_at TEXT NOT NULL,
		updated_at TEXT NOT NULL
	)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO tasks (id, title, container_id, host_port, token, status, created_at, updated_at)
		VALUES ('abc12345', '旧标题', '', 0, 'tok', 'stopped', 't', 't')`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	task, err := store.Get("abc12345")
	if err != nil {
		t.Fatal(err)
	}
	if task.Title != "旧标题" || !task.TitleAuto {
		t.Fatalf("migrated = %#v", task)
	}
}

func TestEnsureConversationTitle(t *testing.T) {
	var calls int
	var wantSession string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if got := r.Header.Get(opencodeSessionHeader); got != wantSession {
			t.Errorf("session header = %q, want %q", got, wantSession)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]string{"content": "命令行计算器"}},
			},
		})
	}))
	defer server.Close()

	dir := t.TempDir()
	store := openTestStore(t)
	seedUser(t, store, "user_test")
	task, err := store.Insert("user_test", "")
	if err != nil {
		t.Fatal(err)
	}
	wantSession = task.ID
	host := &Server{
		cfg: Config{
			DataDir:       dir,
			OpenAIBaseURL: server.URL,
			OpenAIAPIKey:  "secret",
			OpenAIModel:   "test-model",
		},
		store:  store,
		models: server.Client(),
	}
	if err := os.MkdirAll(filepath.Join(host.workspace(task.ID), ".mika"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeEvents(t, host, task.ID, []protocol.Event{
		{Seq: 1, Type: protocol.TypeUser, Text: "写一个计算器"},
	})
	title, err := host.ensureConversationTitle(context.Background(), task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if title != defaultTitle || calls != 0 {
		t.Fatalf("title = %q calls = %d, want to wait for the turn to finish", title, calls)
	}

	writeEvents(t, host, task.ID, []protocol.Event{
		{Seq: 1, Type: protocol.TypeUser, Text: "写一个计算器"},
		{Seq: 2, Type: protocol.TypeAssistant, Text: "写好了"},
		{Seq: 3, Type: protocol.TypeDone},
	})
	title, err = host.ensureConversationTitle(context.Background(), task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if title != "命令行计算器" || calls != 1 {
		t.Fatalf("title = %q calls = %d", title, calls)
	}
	title, err = host.ensureConversationTitle(context.Background(), task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if title != "命令行计算器" || calls != 1 {
		t.Fatalf("second title = %q calls = %d", title, calls)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/tasks/"+task.ID+"/title", nil)
	req.SetPathValue("id", task.ID)
	req = req.WithContext(withUser(req.Context(), SessionUser{ID: "user_test", Email: "user_test@example.com"}))
	rec := httptest.NewRecorder()
	host.summarizeTitle(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Task taskView `json:"task"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Task.Title != "命令行计算器" || payload.Task.TitleAuto {
		t.Fatalf("payload = %+v", payload.Task)
	}
	if calls != 1 {
		t.Fatalf("handler called the model again: %d", calls)
	}
}

func TestEnsureConversationTitleSingleFlight(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		time.Sleep(150 * time.Millisecond)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]string{"content": "命令行计算器"}},
			},
		})
	}))
	defer server.Close()

	dir := t.TempDir()
	store := openTestStore(t)
	seedUser(t, store, "user_test")
	task, err := store.Insert("user_test", "")
	if err != nil {
		t.Fatal(err)
	}
	host := &Server{
		cfg: Config{
			DataDir:       dir,
			OpenAIBaseURL: server.URL,
			OpenAIAPIKey:  "secret",
			OpenAIModel:   "test-model",
		},
		store:  store,
		models: server.Client(),
	}
	if err := os.MkdirAll(filepath.Join(host.workspace(task.ID), ".mika"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeEvents(t, host, task.ID, []protocol.Event{
		{Seq: 1, Type: protocol.TypeUser, Text: "写一个计算器"},
		{Seq: 2, Type: protocol.TypeAssistant, Text: "写好了"},
		{Seq: 3, Type: protocol.TypeDone},
	})

	var wg sync.WaitGroup
	titles := make([]string, 2)
	errs := make([]error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			titles[i], errs[i] = host.ensureConversationTitle(context.Background(), task.ID)
		}(i)
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatalf("calls = %d", calls.Load())
	}
	for i := 0; i < 2; i++ {
		if errs[i] != nil || titles[i] != "命令行计算器" {
			t.Fatalf("result %d = %q %v", i, titles[i], errs[i])
		}
	}
}

func TestWaitForTurnEnd(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	if err := os.WriteFile(path, []byte("{\"seq\":1,\"type\":\"user\",\"text\":\"hi\",\"at\":\"t\"}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	if err := waitForTurnEnd(ctx, path, 1); err == nil {
		t.Fatal("expected timeout before the turn ends")
	}

	done := make(chan struct{})
	go func() {
		time.Sleep(100 * time.Millisecond)
		_ = os.WriteFile(path, []byte("{\"seq\":2,\"type\":\"done\",\"at\":\"t\"}\n"), 0o644)
		close(done)
	}()
	ctx, cancel = context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := waitForTurnEnd(ctx, path, 1); err != nil {
		t.Fatal(err)
	}
	<-done
}

func TestTurnEndCursorIgnoresOldTurnsAndRetriesPartialEnd(t *testing.T) {
	for _, kind := range []string{protocol.TypeDone, protocol.TypeError} {
		t.Run(kind, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "events.jsonl")
			if err := os.WriteFile(path, []byte("{\"seq\":1,\"type\":\"done\"}\n{\"seq\":2,\"type\":\"user\"}\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			var cursor protocol.JSONLCursor
			poll := func(want bool) {
				t.Helper()
				ended, err := turnEndedAfter(path, 1, &cursor)
				if err != nil || ended != want {
					t.Fatalf("ended = %v, err = %v, want %v", ended, err, want)
				}
			}
			appendData := func(data string) {
				t.Helper()
				file, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o600)
				if err != nil {
					t.Fatal(err)
				}
				_, err = file.WriteString(data)
				closeErr := file.Close()
				if err != nil || closeErr != nil {
					t.Fatalf("append = %v, close = %v", err, closeErr)
				}
			}
			poll(false)
			poll(false)
			appendData(`{"seq":3,"type":"` + kind)
			poll(false)
			appendData("\"}\n{\"seq\":4,\"type\":\"user\"}\n")
			poll(true) // A subsequent user event must not hide the completed turn.
		})
	}
}

func openTestStore(t *testing.T) *Store {
	t.Helper()
	store, err := Open(filepath.Join(t.TempDir(), "mika.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func writeEvents(t *testing.T, host *Server, id string, events []protocol.Event) {
	t.Helper()
	var buf strings.Builder
	for _, event := range events {
		encoded, err := json.Marshal(event)
		if err != nil {
			t.Fatal(err)
		}
		buf.Write(encoded)
		buf.WriteByte('\n')
	}
	path := filepath.Join(host.workspace(id), ".mika", "events.jsonl")
	if err := os.WriteFile(path, []byte(buf.String()), 0o644); err != nil {
		t.Fatal(err)
	}
}
