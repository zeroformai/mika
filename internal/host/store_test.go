package host

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStoreRoundTrip(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "mika.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	seedUser(t, store, "user_test")

	task, err := store.Insert("user_test", "")
	if err != nil {
		t.Fatal(err)
	}
	if task.Title != defaultTitle || task.Status != "creating" || !validID(task.ID) {
		t.Fatalf("task = %#v", task)
	}
	if err := store.AddMessage(task.ID, "user", "写一个文件"); err != nil {
		t.Fatal(err)
	}
	if err := store.SetTitleIfDefault(task.ID, "写一个文件"); err != nil {
		t.Fatal(err)
	}
	if err := store.SetContainer(task.ID, "abc", "running", 1234); err != nil {
		t.Fatal(err)
	}
	got, err := store.Get(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "写一个文件" || got.HostPort != 1234 || got.Status != "running" {
		t.Fatalf("got = %#v", got)
	}
	byToken, err := store.TaskByToken(got.Token)
	if err != nil || byToken.ID != got.ID {
		t.Fatalf("token lookup %#v %v", byToken, err)
	}
	messages, err := store.Messages(got.ID)
	if err != nil || len(messages) != 1 || messages[0].Content != "写一个文件" {
		t.Fatalf("messages = %#v %v", messages, err)
	}
	if got.UserID != "user_test" {
		t.Fatalf("user = %q", got.UserID)
	}
}

func TestTaskListUsesOrderedIndexAfterMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mika.sqlite")
	createLegacyTask(t, path, "abc12345")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	// Simulate the index installed by an older version, then apply migration again.
	if _, err := store.db.Exec(`DROP INDEX idx_tasks_user_updated;
		CREATE INDEX idx_tasks_user ON tasks(user_id)`); err != nil {
		t.Fatal(err)
	}
	if err := store.migrate(); err != nil {
		t.Fatal(err)
	}
	rows, err := store.db.Query(`EXPLAIN QUERY PLAN SELECT id, user_id, title, title_auto,
		container_id, host_port, token, status, created_at, updated_at
		FROM tasks WHERE user_id = ? ORDER BY updated_at DESC`, "user_test")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	indexed := false
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(detail, "TEMP B-TREE") || strings.Contains(detail, "SCAN tasks") {
			t.Fatalf("task listing still scans or sorts: %s", detail)
		}
		indexed = indexed || strings.Contains(detail, "USING INDEX")
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if !indexed {
		t.Fatal("task listing did not use an index")
	}
}

func TestTasksAreScopedToUser(t *testing.T) {
	store := openTestStore(t)
	seedUser(t, store, "user_a")
	seedUser(t, store, "user_b")
	mine, err := store.Insert("user_a", "我的")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Insert("user_b", "别人的"); err != nil {
		t.Fatal(err)
	}
	listed, err := store.ListByUser("user_a")
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 1 || listed[0].ID != mine.ID {
		t.Fatalf("listed = %#v", listed)
	}
	if _, err := store.Insert("", "没有主人"); err == nil {
		t.Fatal("insert without a user should fail")
	}
}

func TestRetireUnownedTasksKeepsWorkspace(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mika.sqlite")
	createLegacyTask(t, path, "abc12345")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	seedUser(t, store, "user_a")
	owned, err := store.Insert("user_a", "我的")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	workspace := filepath.Join(root, "tasks", "abc12345", "workspace")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace, "keep.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	var stopped []string
	if err := retireUnowned(context.Background(), store, func(_ context.Context, task Task) error {
		stopped = append(stopped, task.ID)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(stopped) != 1 || stopped[0] != "abc12345" {
		t.Fatalf("stopped = %#v", stopped)
	}
	if _, err := store.Get("abc12345"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unowned get = %v", err)
	}
	if _, err := os.Stat(filepath.Join(workspace, "keep.txt")); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Get(owned.ID); err != nil {
		t.Fatal(err)
	}
}

func TestRetireUnownedKeepsRowWhenStopFails(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mika.sqlite")
	createLegacyTask(t, path, "abc12345")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	err = retireUnowned(context.Background(), store, func(context.Context, Task) error {
		return errors.New("docker down")
	})
	if err == nil {
		t.Fatal("expected stop error")
	}
	task, err := store.Get("abc12345")
	if err != nil {
		t.Fatal(err)
	}
	if task.UserID != "" || task.Title != "旧任务" {
		t.Fatalf("task = %#v", task)
	}
}

func seedUser(t *testing.T, store *Store, id string) {
	t.Helper()
	if _, err := store.UpsertUser(User{ID: id, Email: id + "@example.com", FirstName: "测"}); err != nil {
		t.Fatal(err)
	}
}

func createLegacyTask(t *testing.T, path, id string) {
	t.Helper()
	dsn, err := sqliteDSN(path)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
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
		VALUES (?, '旧任务', 'cid', 0, 'tok', 'running', 't', 't')`, id); err != nil {
		t.Fatal(err)
	}
}
