package host

import (
	"crypto/rand"
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"mika/internal/protocol"

	_ "modernc.org/sqlite"
)

// ErrNotFound is returned when a task, user, or session does not exist.
var ErrNotFound = errors.New("not found")

// User is a local account recorded on this machine.
type User struct {
	ID                        string
	Email                     string
	Username                  string
	FirstName                 string
	LastName                  string
	CreatedAt                 string
	UpdatedAt                 string
	PasswordUpgradeRequired   bool // Status of the session used to load this user.
	EmailVerifiedAt           string
	LoginEmailVerification    bool
	SuperMika                 bool
	EmailVerificationRequired bool // Pending verification for the loaded session.
}

// Task is one container-backed agent session.
type Task struct {
	ID          string
	UserID      string
	Mode        string
	Repository  string
	Title       string
	TitleAuto   bool
	ContainerID string
	HostPort    int
	Token       string
	Status      string
	CreatedAt   string
	UpdatedAt   string
	SeenSeq     *int64 // nil identifies tasks created before account-wide read tracking.
	ParentID    string
	Resources   protocol.SubagentResources
}

const taskFields = `id, user_id, mode, repository, title, title_auto, container_id, host_port, token, status, created_at, updated_at, seen_seq, COALESCE(parent_id, ''), cpu, memory_mib`

// Message is a user message stored for the task record.
type Message struct {
	ID        int64  `json:"id"`
	Role      string `json:"role"`
	Content   string `json:"content"`
	CreatedAt string `json:"created_at"`
}

// Store is the local SQLite database.
type Store struct {
	db *sql.DB
}

// Open creates or opens the database and applies the schema.
func Open(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	dsn, err := sqliteDSN(path)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if _, err := db.Exec(schema); err != nil {
		_ = db.Close()
		return nil, err
	}
	store := &Store{db: db}
	if err := store.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return store, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) UpsertUser(user User) (User, error) {
	user.ID = strings.TrimSpace(user.ID)
	user.Email = strings.TrimSpace(user.Email)
	if user.ID == "" || user.Email == "" {
		return User{}, errors.New("user id and email are required")
	}
	stamp := now()
	_, err := s.db.Exec(`INSERT INTO users (id, email, first_name, last_name, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			email = excluded.email,
			email_verified_at = CASE WHEN lower(trim(users.email)) = lower(trim(excluded.email)) THEN users.email_verified_at ELSE '' END,
			first_name = excluded.first_name,
			last_name = excluded.last_name,
			updated_at = excluded.updated_at`,
		user.ID, user.Email, user.FirstName, user.LastName, stamp, stamp)
	if err != nil {
		return User{}, err
	}
	return s.userByID(user.ID)
}

// CreateUser only creates new accounts. Legacy identities must never acquire a
// password through public registration without proof of ownership.
func (s *Store) CreateUser(email, passwordHash string) (User, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	if email == "" || passwordHash == "" {
		return User{}, errors.New("email and password are required")
	}
	_, _, err := s.UserByEmail(email)
	if err == nil {
		return User{}, errEmailTaken
	}
	if !errors.Is(err, ErrNotFound) {
		return User{}, err
	}
	id, err := randomHex(16)
	if err != nil {
		return User{}, err
	}
	stamp := now()
	_, err = s.db.Exec(`INSERT INTO users (id, email, first_name, last_name, password_hash, created_at, updated_at)
		VALUES (?, ?, '', '', ?, ?, ?)`, id, email, passwordHash, stamp, stamp)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return User{}, errEmailTaken
		}
		return User{}, err
	}
	return s.userByID(id)
}

func (s *Store) UserByEmail(email string) (User, string, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	row := s.db.QueryRow(`SELECT id, email, username, first_name, last_name, password_hash, created_at, updated_at, email_verified_at, login_email_verification FROM users WHERE lower(trim(email)) = ?`, email)
	user, hash, err := scanUser(row)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, "", ErrNotFound
	}
	return user, hash, err
}

func (s *Store) userByID(id string) (User, error) {
	row := s.db.QueryRow(`SELECT id, email, username, first_name, last_name, password_hash, created_at, updated_at, email_verified_at, login_email_verification FROM users WHERE id = ?`, id)
	user, _, err := scanUser(row)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, ErrNotFound
	}
	return user, err
}

func (s *Store) CreateSession(userID, tokenHash string, expires time.Time) error {
	return s.replaceSession(userID, tokenHash, "", expires)
}

func (s *Store) UpdateUsername(userID, username string) error {
	if message := usernameProblem(username); message != "" {
		if usernameHasChinese(username) {
			// Old clients may re-submit their unchanged Chinese username. Read
			// the current persisted value and return without writing anything.
			var unchanged bool
			if err := s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM users WHERE id = ? AND username = ?)`, userID, username).Scan(&unchanged); err != nil {
				return err
			}
			if unchanged {
				return nil
			}
		}
		return errors.New(message)
	}
	username = strings.Trim(username, " ")
	result, err := s.db.Exec(`UPDATE users SET username = ?, updated_at = ? WHERE id = ?`, username, now(), userID)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err == nil && count == 0 {
		return ErrNotFound
	}
	return err
}

// ChangePassword commits the credential and session changes together. The
// previous hash prevents concurrent requests from overwriting a newer password.
func (s *Store) ChangePassword(userID, oldHash, newHash, currentTokenHash string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.Exec(`UPDATE users SET password_hash = ?, updated_at = ?
		WHERE id = ? AND password_hash = ? AND EXISTS (
			SELECT 1 FROM sessions WHERE token_hash = ? AND user_id = users.id
			AND julianday(expires_at) > julianday('now')
		)`, newHash, now(), userID, oldHash, currentTokenHash)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count == 0 {
		return ErrNotFound
	}
	if _, err := tx.Exec(`DELETE FROM sessions WHERE user_id = ? AND token_hash != ?`, userID, currentTokenHash); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE sessions SET password_upgrade_required = 0 WHERE token_hash = ? AND user_id = ?`, currentTokenHash, userID); err != nil {
		return err
	}
	return tx.Commit()
}

// replaceSession rotates this browser's session atomically, including when the
// browser switches accounts. A failed insert must leave the old session intact.
func (s *Store) replaceSession(userID, tokenHash, previousHash string, expires time.Time) error {
	return s.replaceSessionWithPasswordStatus(userID, tokenHash, previousHash, expires, false)
}

func (s *Store) replaceSessionWithPasswordStatus(userID, tokenHash, previousHash string, expires time.Time, upgradeRequired bool) error {
	return s.replaceSessionWithVerification(userID, tokenHash, previousHash, expires, upgradeRequired, false)
}

func (s *Store) replaceSessionWithVerification(userID, tokenHash, previousHash string, expires time.Time, upgradeRequired, verificationRequired bool) error {
	return s.replaceSessionForIssuer(userID, tokenHash, previousHash, expires, "", upgradeRequired, verificationRequired)
}

func (s *Store) replaceSessionForIssuer(userID, tokenHash, previousHash string, expires time.Time, issuer string, upgradeRequired, verificationRequired bool) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM sessions WHERE token_hash = ? OR julianday(expires_at) <= julianday('now')`, previousHash); err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO sessions (token_hash, user_id, expires_at, created_at, password_upgrade_required, email_verification_required, oidc_issuer) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		tokenHash, userID, expires.UTC().Format(time.RFC3339Nano), now(), upgradeRequired, verificationRequired, issuer)
	if err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) DeleteSession(tokenHash string) error {
	_, err := s.db.Exec(`DELETE FROM sessions WHERE token_hash = ?`, tokenHash)
	return err
}

func (s *Store) UserBySession(tokenHash string) (User, error) {
	return s.userBySessionIssuer(tokenHash, "")
}

const superMikaQuery = `SELECT EXISTS(SELECT 1 FROM users WHERE id = ? AND supermika = 1)`

func (s *Store) superMikaMember(userID string) (bool, error) {
	var member bool
	err := s.db.QueryRow(superMikaQuery, userID).Scan(&member)
	return member, err
}

func (s *Store) userBySessionIssuer(tokenHash, issuer string) (User, error) {
	row := s.db.QueryRow(`SELECT u.id, u.email, u.username, u.first_name, u.last_name, u.created_at, u.updated_at, s.expires_at, s.password_upgrade_required, u.email_verified_at, u.login_email_verification, s.email_verification_required, u.supermika
		FROM sessions s JOIN users u ON u.id = s.user_id WHERE s.token_hash = ? AND s.oidc_issuer = ?
		AND (s.oidc_issuer <> '' OR u.password_hash <> '')`, tokenHash, issuer)
	var user User
	var expires string
	err := row.Scan(&user.ID, &user.Email, &user.Username, &user.FirstName, &user.LastName, &user.CreatedAt, &user.UpdatedAt, &expires, &user.PasswordUpgradeRequired, &user.EmailVerifiedAt, &user.LoginEmailVerification, &user.EmailVerificationRequired, &user.SuperMika)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, ErrNotFound
	}
	if err != nil {
		return User{}, err
	}
	exp, err := time.Parse(time.RFC3339Nano, expires)
	if err != nil || !exp.After(time.Now().UTC()) {
		_, _ = s.db.Exec(`DELETE FROM sessions WHERE token_hash = ?`, tokenHash)
		return User{}, ErrNotFound
	}
	return user, nil
}

func (s *Store) Insert(userID, title string) (Task, error) {
	return s.InsertWithMode(userID, title, taskModeWork)
}

func (s *Store) InsertWithMode(userID, title, mode string, repositories ...string) (Task, error) {
	mode, err := normalizeTaskMode(mode)
	if err != nil {
		return Task{}, err
	}
	repository := ""
	if len(repositories) > 0 {
		repository = strings.TrimSpace(repositories[0])
	}
	if repository != "" && (mode != taskModeCode || !repositoryName.MatchString(repository)) {
		return Task{}, errors.New("invalid task repository")
	}
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return Task{}, errors.New("task user is required")
	}
	return s.insertTask(userID, title, mode, repository, "", protocol.SubagentResources{})
}

func (s *Store) insertTask(userID, title, mode, repository, parentID string, resources protocol.SubagentResources) (Task, error) {
	auto := 1
	if strings.TrimSpace(title) == "" {
		title = defaultTitle
	} else {
		auto = 0
	}
	id, err := randomHex(8)
	if err != nil {
		return Task{}, err
	}
	token, err := randomHex(16)
	if err != nil {
		return Task{}, err
	}
	stamp := now()
	_, err = s.db.Exec(`INSERT INTO tasks (id, user_id, mode, repository, title, title_auto, token, status, created_at, updated_at, seen_seq, parent_id, cpu, memory_mib)
		VALUES (?, ?, ?, ?, ?, ?, ?, 'creating', ?, ?, 0, NULLIF(?, ''), ?, ?)`, id, userID, mode, repository, title, auto, token, stamp, stamp, parentID, resources.CPU, resources.MemoryMiB)
	if err != nil {
		return Task{}, err
	}
	return s.Get(id)
}

func (s *Store) List() ([]Task, error) {
	return s.list(`SELECT ` + taskFields + `
		FROM tasks ORDER BY updated_at DESC`)
}

func (s *Store) ListByUser(userID string) ([]Task, error) {
	return s.list(`SELECT `+taskFields+`
		FROM tasks WHERE user_id = ? ORDER BY updated_at DESC`, userID)
}

func (s *Store) ListByUserMode(userID, mode string) ([]Task, error) {
	mode, err := normalizeTaskMode(mode)
	if err != nil {
		return nil, err
	}
	return s.list(`SELECT `+taskFields+`
		FROM tasks WHERE user_id = ? AND mode = ? AND parent_id IS NULL ORDER BY updated_at DESC`, userID, mode)
}

func (s *Store) listSubagents(parentID string) ([]Task, error) {
	return s.list(`SELECT `+taskFields+` FROM tasks WHERE parent_id = ? ORDER BY created_at, id`, parentID)
}

func (s *Store) list(query string, args ...any) ([]Task, error) {
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var tasks []Task
	for rows.Next() {
		task, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		tasks = append(tasks, task)
	}
	return tasks, rows.Err()
}

func (s *Store) Unowned() ([]Task, error) {
	return s.list(`SELECT ` + taskFields + `
		FROM tasks WHERE user_id = '' OR user_id IS NULL ORDER BY created_at`)
}

func (s *Store) Get(id string) (Task, error) {
	row := s.db.QueryRow(`SELECT `+taskFields+`
		FROM tasks WHERE id = ?`, id)
	task, err := scanTask(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Task{}, ErrNotFound
	}
	return task, err
}

func (s *Store) TaskByToken(token string) (Task, error) {
	row := s.db.QueryRow(`SELECT `+taskFields+`
		FROM tasks WHERE token = ?`, token)
	task, err := scanTask(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Task{}, ErrNotFound
	}
	return task, err
}

func (s *Store) Delete(id string) error {
	if _, err := s.db.Exec(`DELETE FROM messages WHERE task_id = ?`, id); err != nil {
		return err
	}
	_, err := s.db.Exec(`DELETE FROM tasks WHERE id = ?`, id)
	return err
}

func (s *Store) AddMessage(taskID, role, content string) error {
	stamp := now()
	if _, err := s.db.Exec(`INSERT INTO messages (task_id, role, content, created_at) VALUES (?, ?, ?, ?)`,
		taskID, role, content, stamp); err != nil {
		return err
	}
	_, err := s.db.Exec(`UPDATE tasks SET updated_at = ? WHERE id = ?`, stamp, taskID)
	return err
}

func (s *Store) Messages(taskID string) ([]Message, error) {
	rows, err := s.db.Query(`SELECT id, role, content, created_at FROM messages WHERE task_id = ? ORDER BY id`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	messages := []Message{}
	for rows.Next() {
		var message Message
		if err := rows.Scan(&message.ID, &message.Role, &message.Content, &message.CreatedAt); err != nil {
			return nil, err
		}
		messages = append(messages, message)
	}
	return messages, rows.Err()
}

func (s *Store) SetTitleIfDefault(id, content string) error {
	_, err := s.db.Exec(`UPDATE tasks SET title = ?, updated_at = ? WHERE id = ? AND title = ?`,
		titleFrom(content), now(), id, defaultTitle)
	return err
}

// Rename sets a manual title and keeps later automatic titles from replacing it.
func (s *Store) Rename(id, title string) error {
	title = clipRunes(strings.TrimSpace(title), titleMaxRunes)
	if title == "" {
		return errors.New("标题不能为空")
	}
	res, err := s.db.Exec(`UPDATE tasks SET title = ?, title_auto = 0, updated_at = ? WHERE id = ?`, title, now(), id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetAutoTitle replaces a generated title. A title supplied at creation stays as it is.
func (s *Store) SetAutoTitle(id, title string) (bool, error) {
	title = strings.TrimSpace(title)
	if title == "" {
		return false, nil
	}
	res, err := s.db.Exec(`UPDATE tasks SET title = ?, title_auto = 0, updated_at = ? WHERE id = ? AND title_auto = 1`,
		title, now(), id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

func (s *Store) SetStatus(id, status string) error {
	_, err := s.db.Exec(`UPDATE tasks SET status = ?, updated_at = ? WHERE id = ?`, status, now(), id)
	return err
}

func (s *Store) SetToken(id, token string) error {
	_, err := s.db.Exec(`UPDATE tasks SET token = ?, updated_at = ? WHERE id = ?`, token, now(), id)
	return err
}

func (s *Store) SetContainer(id, containerID, status string, port int) error {
	_, err := s.db.Exec(`UPDATE tasks SET container_id = ?, host_port = ?, status = ?, updated_at = ? WHERE id = ?`,
		containerID, port, status, now(), id)
	return err
}

type scanner interface {
	Scan(dest ...any) error
}

func scanTask(row scanner) (Task, error) {
	var task Task
	var titleAuto int
	err := row.Scan(&task.ID, &task.UserID, &task.Mode, &task.Repository, &task.Title, &titleAuto, &task.ContainerID, &task.HostPort, &task.Token, &task.Status, &task.CreatedAt, &task.UpdatedAt, &task.SeenSeq, &task.ParentID, &task.Resources.CPU, &task.Resources.MemoryMiB)
	task.TitleAuto = titleAuto != 0
	return task, err
}

func scanUser(row scanner) (User, string, error) {
	var user User
	var passwordHash string
	err := row.Scan(&user.ID, &user.Email, &user.Username, &user.FirstName, &user.LastName, &passwordHash, &user.CreatedAt, &user.UpdatedAt, &user.EmailVerifiedAt, &user.LoginEmailVerification)
	return user, passwordHash, err
}

func (s *Store) migrate() error {
	for _, migration := range []struct{ table, column string }{
		{"account_token_usage", "ultra_used"},
		{"account_short_token_usage", "ultra_used"},
		{"token_reservations", "ultra"},
		{"account_token_usage", "code_discount_quarters"},
		{"account_short_token_usage", "code_discount_quarters"},
		{"token_reservations", "code"},
		{"token_reservations", "astra_rate_eighths"},
		{"account_token_usage", "code_discount_eighths"},
		{"account_short_token_usage", "code_discount_eighths"},
		{"users", "supermika"},
	} {
		table, column := migration.table, migration.column
		cols, err := s.tableColumns(table)
		if err != nil {
			return err
		}
		if !cols[column] {
			if _, err := s.db.Exec(`ALTER TABLE ` + table + ` ADD COLUMN ` + column + ` INTEGER NOT NULL DEFAULT 0`); err != nil {
				return err
			}
		}
	}
	// Older RESET applications clear raw counters without knowing about the
	// discount column. Keep their reset atomic and prevent a stale discount from
	// being applied to new usage after all raw counters have been cleared.
	for _, table := range []string{"account_token_usage", "account_short_token_usage"} {
		if _, err := s.db.Exec(`CREATE TRIGGER IF NOT EXISTS ` + table + `_clear_code_discount
			AFTER UPDATE OF total_used, pro_used, ultra_used ON ` + table + `
			WHEN NEW.total_used = 0 AND NEW.pro_used = 0 AND NEW.ultra_used = 0 AND NEW.code_discount_quarters != 0
			BEGIN UPDATE ` + table + ` SET code_discount_quarters = 0 WHERE user_id = NEW.user_id; END`); err != nil {
			return err
		}
	}
	for _, table := range []string{"account_token_usage", "account_short_token_usage"} {
		if _, err := s.db.Exec(`CREATE TRIGGER IF NOT EXISTS ` + table + `_clear_code_discount_eighths
            AFTER UPDATE OF total_used, pro_used, ultra_used ON ` + table + `
            WHEN NEW.total_used = 0 AND NEW.pro_used = 0 AND NEW.ultra_used = 0 AND NEW.code_discount_eighths != 0
            BEGIN UPDATE ` + table + ` SET code_discount_eighths = 0 WHERE user_id = NEW.user_id; END`); err != nil {
			return err
		}
	}
	taskCols, err := s.tableColumns("tasks")
	if err != nil {
		return err
	}
	// Preserve the distinction between legacy tasks without a server read marker
	// and new tasks whose events really have not been read yet.
	if !taskCols["seen_seq"] {
		if _, err := s.db.Exec(`ALTER TABLE tasks ADD COLUMN seen_seq INTEGER`); err != nil {
			return err
		}
	}
	if !taskCols["title_auto"] {
		if _, err := s.db.Exec(`ALTER TABLE tasks ADD COLUMN title_auto INTEGER NOT NULL DEFAULT 1`); err != nil {
			return err
		}
	}
	if !taskCols["user_id"] {
		if _, err := s.db.Exec(`ALTER TABLE tasks ADD COLUMN user_id TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}
	if !taskCols["mode"] {
		if _, err := s.db.Exec(`ALTER TABLE tasks ADD COLUMN mode TEXT NOT NULL DEFAULT 'work'`); err != nil {
			return err
		}
	}
	if !taskCols["repository"] {
		if _, err := s.db.Exec(`ALTER TABLE tasks ADD COLUMN repository TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}
	for _, column := range []struct{ name, definition string }{
		{"parent_id", "TEXT REFERENCES tasks(id) ON DELETE CASCADE"},
		{"cpu", "REAL NOT NULL DEFAULT 0"},
		{"memory_mib", "INTEGER NOT NULL DEFAULT 0"},
	} {
		if !taskCols[column.name] {
			if _, err := s.db.Exec(`ALTER TABLE tasks ADD COLUMN ` + column.name + ` ` + column.definition); err != nil {
				return err
			}
		}
	}
	// Match the account and mode filters and ordering used by the sidebar poll.
	if _, err := s.db.Exec(`CREATE INDEX IF NOT EXISTS idx_tasks_user_updated ON tasks(user_id, updated_at DESC);
		CREATE INDEX IF NOT EXISTS idx_tasks_user_mode_updated ON tasks(user_id, mode, updated_at DESC);
		CREATE INDEX IF NOT EXISTS idx_tasks_parent ON tasks(parent_id, created_at) WHERE parent_id IS NOT NULL;
		DROP INDEX IF EXISTS idx_tasks_user`); err != nil {
		return err
	}
	userCols, err := s.tableColumns("users")
	if err != nil {
		return err
	}
	if !userCols["password_hash"] {
		if _, err := s.db.Exec(`ALTER TABLE users ADD COLUMN password_hash TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}
	if !userCols["username"] {
		if _, err := s.db.Exec(`ALTER TABLE users ADD COLUMN username TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}
	// Existing accounts stay unverified until they prove email ownership.
	if !userCols["email_verified_at"] {
		if _, err := s.db.Exec(`ALTER TABLE users ADD COLUMN email_verified_at TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}
	if !userCols["login_email_verification"] {
		if _, err := s.db.Exec(`ALTER TABLE users ADD COLUMN login_email_verification INTEGER NOT NULL DEFAULT 1`); err != nil {
			return err
		}
	}
	if _, err := s.db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_users_email ON users(email)`); err != nil {
		return err
	}
	if _, err := s.db.Exec(`CREATE INDEX IF NOT EXISTS idx_users_normalized_email ON users(lower(trim(email)))`); err != nil {
		return err
	}
	_, err = s.db.Exec(`CREATE TABLE IF NOT EXISTS sessions (
		token_hash TEXT PRIMARY KEY,
		user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		expires_at TEXT NOT NULL,
		created_at TEXT NOT NULL
	)`)
	if err != nil {
		return err
	}
	sessionCols, err := s.tableColumns("sessions")
	if err != nil {
		return err
	}
	if !sessionCols["password_upgrade_required"] {
		if _, err := s.db.Exec(`ALTER TABLE sessions ADD COLUMN password_upgrade_required INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}
	}
	if !sessionCols["email_verification_required"] {
		if _, err := s.db.Exec(`ALTER TABLE sessions ADD COLUMN email_verification_required INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}
	}
	if !sessionCols["oidc_issuer"] {
		if _, err := s.db.Exec(`ALTER TABLE sessions ADD COLUMN oidc_issuer TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) tableColumns(table string) (map[string]bool, error) {
	rows, err := s.db.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols := map[string]bool{}
	for rows.Next() {
		var cid, notnull, pk int
		var name, ctype string
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			return nil, err
		}
		cols[name] = true
	}
	return cols, rows.Err()
}

func titleFrom(content string) string {
	line := content
	if index := strings.IndexAny(content, "\r\n"); index >= 0 {
		line = content[:index]
	}
	line = strings.TrimSpace(line)
	if line == "" {
		return defaultTitle
	}
	runes := []rune(line)
	if len(runes) > 48 {
		return string(runes[:48]) + "…"
	}
	return line
}

func now() string { return time.Now().UTC().Format(time.RFC3339Nano) }

func randomHex(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	const digits = "0123456789abcdef"
	out := make([]byte, n*2)
	for i, b := range buf {
		out[i*2] = digits[b>>4]
		out[i*2+1] = digits[b&0x0f]
	}
	return string(out), nil
}

func sqliteDSN(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	slash := filepath.ToSlash(abs)
	u := url.URL{Scheme: "file", Path: "/" + slash}
	return u.String() + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)", nil
}

const schema = `
CREATE TABLE IF NOT EXISTS token_activity (
	id TEXT PRIMARY KEY,
	user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	model TEXT NOT NULL,
	mode TEXT NOT NULL,
	tokens INTEGER NOT NULL CHECK(tokens > 0),
	estimated INTEGER NOT NULL DEFAULT 0,
	occurred_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_token_activity_user_time ON token_activity(user_id, occurred_at);
CREATE TABLE IF NOT EXISTS account_token_usage (
	user_id TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
	total_used INTEGER NOT NULL DEFAULT 0,
	pro_used INTEGER NOT NULL DEFAULT 0,
	ultra_used INTEGER NOT NULL DEFAULT 0,
	code_discount_quarters INTEGER NOT NULL DEFAULT 0,
	code_discount_eighths INTEGER NOT NULL DEFAULT 0,
	resets_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS token_reservations (
	id TEXT PRIMARY KEY,
	user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	tokens INTEGER NOT NULL,
	pro INTEGER NOT NULL,
	ultra INTEGER NOT NULL DEFAULT 0,
	code INTEGER NOT NULL DEFAULT 0,
	astra_rate_eighths INTEGER NOT NULL DEFAULT 0,
	resets_at INTEGER NOT NULL,
	expires_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_token_reservations_user ON token_reservations(user_id, resets_at);
CREATE INDEX IF NOT EXISTS idx_token_reservations_expiry ON token_reservations(expires_at);
CREATE TABLE IF NOT EXISTS account_short_token_usage (
	user_id TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
	total_used INTEGER NOT NULL DEFAULT 0,
	pro_used INTEGER NOT NULL DEFAULT 0,
	ultra_used INTEGER NOT NULL DEFAULT 0,
	code_discount_quarters INTEGER NOT NULL DEFAULT 0,
	code_discount_eighths INTEGER NOT NULL DEFAULT 0,
	resets_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS short_token_reservations (
	reservation_id TEXT PRIMARY KEY REFERENCES token_reservations(id) ON DELETE CASCADE,
	resets_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS users (
	id TEXT PRIMARY KEY,
	email TEXT NOT NULL UNIQUE,
	username TEXT NOT NULL DEFAULT '',
	first_name TEXT NOT NULL DEFAULT '',
	last_name TEXT NOT NULL DEFAULT '',
	password_hash TEXT NOT NULL DEFAULT '',
	email_verified_at TEXT NOT NULL DEFAULT '',
	login_email_verification INTEGER NOT NULL DEFAULT 1,
	supermika INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS sessions (
	token_hash TEXT PRIMARY KEY,
	user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	expires_at TEXT NOT NULL,
	password_upgrade_required INTEGER NOT NULL DEFAULT 0,
	email_verification_required INTEGER NOT NULL DEFAULT 0,
	oidc_issuer TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS oidc_identities (
	issuer TEXT NOT NULL,
	subject TEXT NOT NULL,
	user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	PRIMARY KEY (issuer, subject),
	UNIQUE (user_id)
);
CREATE TABLE IF NOT EXISTS casdoor_oauth_states (
	state_hash TEXT PRIMARY KEY,
	browser_hash TEXT NOT NULL,
	verifier TEXT NOT NULL,
	expires_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS github_connections (
	user_id TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
	login TEXT NOT NULL,
	github_id INTEGER NOT NULL,
	token BLOB NOT NULL,
	method TEXT NOT NULL,
	updated_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS github_oauth_states (
	state_hash TEXT PRIMARY KEY,
	user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	session_hash TEXT NOT NULL REFERENCES sessions(token_hash) ON DELETE CASCADE,
	verifier TEXT NOT NULL,
	expires_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS tasks (
	id TEXT PRIMARY KEY,
	user_id TEXT NOT NULL REFERENCES users(id),
	mode TEXT NOT NULL DEFAULT 'work',
	title TEXT NOT NULL,
	title_auto INTEGER NOT NULL DEFAULT 1,
	container_id TEXT NOT NULL DEFAULT '',
	host_port INTEGER NOT NULL DEFAULT 0,
	token TEXT NOT NULL,
	status TEXT NOT NULL,
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL,
	seen_seq INTEGER DEFAULT 0
);
CREATE TABLE IF NOT EXISTS messages (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	task_id TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
	role TEXT NOT NULL,
	content TEXT NOT NULL,
	created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_messages_task ON messages(task_id);
CREATE INDEX IF NOT EXISTS idx_tasks_token ON tasks(token);
CREATE TABLE IF NOT EXISTS email_challenges (
	token_hash TEXT PRIMARY KEY,
	email TEXT NOT NULL,
	purpose TEXT NOT NULL CHECK(purpose IN ('register', 'verify')),
	user_id TEXT NOT NULL DEFAULT '',
	session_hash TEXT NOT NULL DEFAULT '',
	password_hash TEXT NOT NULL DEFAULT '',
	code_hash TEXT NOT NULL DEFAULT '',
	code_expires_at INTEGER NOT NULL DEFAULT 0,
	expires_at INTEGER NOT NULL,
	attempts INTEGER NOT NULL DEFAULT 0,
	delivered INTEGER NOT NULL DEFAULT 0,
	sent_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_email_challenges_expiry ON email_challenges(expires_at);
CREATE TABLE IF NOT EXISTS email_send_limits (
	key TEXT PRIMARY KEY,
	count INTEGER NOT NULL,
	resets_at INTEGER NOT NULL
);
`
