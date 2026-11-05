package host

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

type githubConnection struct {
	Login     string `json:"login"`
	ID        int64  `json:"id"`
	Method    string `json:"method"`
	UpdatedAt string `json:"updated_at"`
	Token     []byte `json:"-"`
}

func (s *Server) githubConnection(userID string) (githubConnection, error) {
	var c githubConnection
	err := s.store.db.QueryRow(`SELECT login, github_id, method, updated_at, token FROM github_connections WHERE user_id = ?`, userID).
		Scan(&c.Login, &c.ID, &c.Method, &c.UpdatedAt, &c.Token)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return c, err
}

func (s *Server) hasGitHub(userID string) (bool, error) {
	var found bool
	err := s.store.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM github_connections WHERE user_id = ?)`, userID).Scan(&found)
	return found, err
}

// The encryption key is outside SQLite and task workspaces. Associated data
// binds ciphertext to its account, so moving a row cannot exchange identities.
func (s *Server) githubCipher() (cipher.AEAD, error) {
	s.githubKeyMu.Lock()
	defer s.githubKeyMu.Unlock()
	if s.githubKey == nil {
		if s.cfg.DataDir == "" {
			return nil, errors.New("GitHub data directory missing")
		}
		if err := os.MkdirAll(s.cfg.DataDir, 0o700); err != nil {
			return nil, err
		}
		path := filepath.Join(s.cfg.DataDir, "github.key")
		key, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			key = make([]byte, 32)
			if _, err = rand.Read(key); err != nil {
				return nil, err
			}
			file, createErr := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
			if createErr != nil {
				return nil, createErr
			}
			_, writeErr := file.Write(key)
			syncErr := file.Sync()
			closeErr := file.Close()
			if err = errors.Join(writeErr, syncErr, closeErr); err != nil {
				return nil, err
			}
		} else if err != nil {
			return nil, err
		}
		if len(key) != 32 {
			return nil, errors.New("invalid GitHub encryption key")
		}
		s.githubKey = key
	}
	block, err := aes.NewCipher(s.githubKey)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func (s *Server) sealGitHub(aad string, plain []byte) ([]byte, error) {
	aead, err := s.githubCipher()
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, err
	}
	return aead.Seal(nonce, nonce, plain, []byte(aad)), nil
}

func (s *Server) openGitHub(aad string, ciphertext []byte) ([]byte, error) {
	aead, err := s.githubCipher()
	if err != nil {
		return nil, err
	}
	if len(ciphertext) < aead.NonceSize() {
		return nil, errors.New("invalid GitHub ciphertext")
	}
	return aead.Open(nil, ciphertext[:aead.NonceSize()], ciphertext[aead.NonceSize():], []byte(aad))
}

func (s *Server) saveGitHub(userID, sessionHash, stateHash, token, method string, identity githubConnection) error {
	encrypted, err := s.sealGitHub("token:"+userID, []byte(token))
	if err != nil {
		return err
	}
	tx, err := s.store.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var active bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM sessions WHERE token_hash = ? AND user_id = ? AND julianday(expires_at) > julianday('now'))`, sessionHash, userID).Scan(&active); err != nil {
		return err
	}
	if !active {
		return errUnauthenticated
	}
	if stateHash != "" {
		result, err := tx.Exec(`DELETE FROM github_oauth_states WHERE state_hash = ? AND user_id = ? AND session_hash = ? AND expires_at > ?`, stateHash, userID, sessionHash, time.Now().Unix())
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
	}
	if _, err := tx.Exec(`INSERT INTO github_connections (user_id, login, github_id, token, method, updated_at) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(user_id) DO UPDATE SET login=excluded.login, github_id=excluded.github_id, token=excluded.token, method=excluded.method, updated_at=excluded.updated_at`,
		userID, identity.Login, identity.ID, encrypted, method, now()); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM github_oauth_states WHERE user_id = ?`, userID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Server) removeGitHub(userID string) error {
	tx, err := s.store.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM github_connections WHERE user_id = ?`, userID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM github_oauth_states WHERE user_id = ?`, userID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Server) githubVerifier(state, userID, sessionHash string) (string, error) {
	var verifier string
	err := s.store.db.QueryRow(`SELECT verifier FROM github_oauth_states WHERE state_hash = ? AND user_id = ? AND session_hash = ? AND expires_at > ?`,
		sessionKey(state), userID, sessionHash, time.Now().Unix()).Scan(&verifier)
	if err != nil {
		return "", fmt.Errorf("invalid GitHub authorization state")
	}
	return verifier, nil
}
