package host

import (
	"crypto/subtle"
	"database/sql"
	"errors"
	"time"
)

const (
	emailCodeTTL      = 10 * time.Minute
	emailChallengeTTL = 30 * time.Minute
	emailCodeAttempts = 5
)

var errEmailCode = errors.New("验证码不正确、已失效或尝试次数过多，请重新发送")

type emailChallenge struct {
	TokenHash, Email, Purpose, UserID, SessionHash, PasswordHash, CodeHash string
	CodeExpiresAt, ExpiresAt, SentAt                                       int64
	Attempts                                                               int
	Delivered                                                              bool
	Login                                                                  bool // Derived from the requesting session, not stored.
}

type emailRateError struct{ retry time.Duration }

func (e *emailRateError) Error() string { return "邮件发送过于频繁，请稍后重试" }

func (s *Store) createEmailChallenge(c emailChallenge) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM email_challenges WHERE expires_at <= ?`, time.Now().Unix()); err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO email_challenges(token_hash, email, purpose, user_id, session_hash, password_hash, expires_at) VALUES(?, ?, ?, ?, ?, ?, ?)`,
		c.TokenHash, c.Email, c.Purpose, c.UserID, c.SessionHash, c.PasswordHash, c.ExpiresAt)
	if err != nil {
		return err
	}
	return tx.Commit()
}

func scanEmailChallenge(row scanner) (emailChallenge, error) {
	var c emailChallenge
	err := row.Scan(&c.TokenHash, &c.Email, &c.Purpose, &c.UserID, &c.SessionHash, &c.PasswordHash, &c.CodeHash, &c.CodeExpiresAt, &c.ExpiresAt, &c.Attempts, &c.Delivered, &c.SentAt)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return c, err
}

const emailChallengeSelect = `SELECT token_hash, email, purpose, user_id, session_hash, password_hash, code_hash, code_expires_at, expires_at, attempts, delivered, sent_at FROM email_challenges WHERE token_hash = ?`

func (s *Store) emailChallenge(token string) (emailChallenge, error) {
	c, err := scanEmailChallenge(s.db.QueryRow(emailChallengeSelect, sessionKey(token)))
	if err == nil && c.ExpiresAt <= time.Now().Unix() {
		err = ErrNotFound
	}
	return c, err
}

// Reserve all delivery limits and replace the code atomically before contacting
// SMTP. Failed deliveries still consume limits, preventing outage retry storms.
func (s *Store) prepareEmailCode(c emailChallenge, codeHash, ip string, at time.Time) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stamp := at.Unix()
	if _, err := tx.Exec(`DELETE FROM email_send_limits WHERE resets_at <= ?`, stamp); err != nil {
		return err
	}
	limits := []struct {
		key    string
		max    int
		period time.Duration
	}{
		{"cooldown:" + sessionKey(c.Email), 1, time.Minute},
		{"email:" + sessionKey(c.Email), 5, time.Hour},
		{"ip:" + sessionKey(ip), 20, time.Hour},
	}
	var retry time.Duration
	for _, limit := range limits {
		var count int
		var resets int64
		err := tx.QueryRow(`SELECT count, resets_at FROM email_send_limits WHERE key = ?`, limit.key).Scan(&count, &resets)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if count >= limit.max && time.Duration(resets-stamp)*time.Second > retry {
			retry = time.Duration(resets-stamp) * time.Second
		}
	}
	if retry > 0 {
		return &emailRateError{retry}
	}
	for _, limit := range limits {
		_, err := tx.Exec(`INSERT INTO email_send_limits(key, count, resets_at) VALUES(?, 1, ?) ON CONFLICT(key) DO UPDATE SET count = count+1`, limit.key, at.Add(limit.period).Unix())
		if err != nil {
			return err
		}
	}
	result, err := tx.Exec(`UPDATE email_challenges SET code_hash = ?, code_expires_at = ?, attempts = 0, delivered = 0, sent_at = ? WHERE token_hash = ? AND expires_at > ?`,
		codeHash, at.Add(emailCodeTTL).Unix(), stamp, c.TokenHash, stamp)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return ErrNotFound
	}
	return tx.Commit()
}

func (s *Store) emailDelivered(tokenHash, codeHash string) error {
	_, err := s.db.Exec(`UPDATE email_challenges SET delivered = 1 WHERE token_hash = ? AND code_hash = ?`, tokenHash, codeHash)
	return err
}

// Verification and account creation happen in one transaction. No public path
// can mark an email verified without consuming the browser-bound challenge.
func (s *Store) consumeEmailCode(token, code, sessionHash string, at time.Time) (User, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return User{}, err
	}
	defer tx.Rollback()
	c, err := scanEmailChallenge(tx.QueryRow(emailChallengeSelect, sessionKey(token)))
	if errors.Is(err, ErrNotFound) {
		return User{}, errEmailCode
	}
	if err != nil {
		return User{}, err
	}
	if c.Purpose == "verify" && (sessionHash == "" || c.SessionHash != sessionHash) {
		return User{}, errEmailCode
	}
	if c.ExpiresAt <= at.Unix() || c.CodeExpiresAt <= at.Unix() || !c.Delivered || c.Attempts >= emailCodeAttempts {
		return User{}, errEmailCode
	}
	if subtle.ConstantTimeCompare([]byte(c.CodeHash), []byte(sessionKey(token+":"+code))) != 1 {
		if _, err := tx.Exec(`UPDATE email_challenges SET attempts = attempts+1 WHERE token_hash = ?`, c.TokenHash); err != nil {
			return User{}, err
		}
		if err := tx.Commit(); err != nil {
			return User{}, err
		}
		return User{}, errEmailCode
	}
	stamp := at.UTC().Format(time.RFC3339Nano)
	userID := c.UserID
	firstVerification := c.Purpose == "register"
	if c.Purpose == "register" {
		var exists int
		if err := tx.QueryRow(`SELECT count(*) FROM users WHERE lower(trim(email)) = ?`, c.Email).Scan(&exists); err != nil {
			return User{}, err
		}
		if exists != 0 {
			return User{}, errEmailTaken
		}
		userID, err = randomHex(16)
		if err != nil {
			return User{}, err
		}
		_, err = tx.Exec(`INSERT INTO users(id, email, password_hash, email_verified_at, created_at, updated_at) VALUES(?, ?, ?, ?, ?, ?)`, userID, c.Email, c.PasswordHash, stamp, stamp, stamp)
		if err != nil {
			return User{}, err
		}
	} else {
		var verifiedAt string
		if err := tx.QueryRow(`SELECT email_verified_at FROM users WHERE id = ?`, userID).Scan(&verifiedAt); err != nil {
			return User{}, err
		}
		firstVerification = verifiedAt == ""
		result, err := tx.Exec(`UPDATE users SET email_verified_at = CASE WHEN email_verified_at = '' THEN ? ELSE email_verified_at END, updated_at = ? WHERE id = ? AND lower(trim(email)) = ? AND EXISTS(SELECT 1 FROM sessions WHERE token_hash = ? AND user_id = users.id AND julianday(expires_at) > julianday(?))`, stamp, stamp, userID, c.Email, sessionHash, stamp)
		if err != nil {
			return User{}, err
		}
		count, err := result.RowsAffected()
		if err != nil {
			return User{}, err
		}
		if count != 1 {
			return User{}, errUnauthenticated
		}
		if _, err := tx.Exec(`UPDATE sessions SET email_verification_required = 0 WHERE token_hash = ? AND user_id = ?`, sessionHash, userID); err != nil {
			return User{}, err
		}
		// First-time ownership verification revokes older unverified sessions.
		// Subsequent login verification must preserve other signed-in devices.
		if firstVerification {
			if _, err := tx.Exec(`DELETE FROM sessions WHERE user_id = ? AND token_hash != ?`, userID, sessionHash); err != nil {
				return User{}, err
			}
		}
	}
	// Independent login challenges remain usable in their own browsers.
	if _, err := tx.Exec(`DELETE FROM email_challenges WHERE token_hash = ? OR (? AND email = ?)`, c.TokenHash, firstVerification, c.Email); err != nil {
		return User{}, err
	}
	if err := tx.Commit(); err != nil {
		return User{}, err
	}
	return User{ID: userID, Email: c.Email, EmailVerifiedAt: stamp}, nil
}
