package host

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"mika/internal/protocol"
)

type savedModelContext struct {
	BaseURL   string                `json:"base_url"`
	Info      protocol.ModelContext `json:"info"`
	FetchedAt time.Time             `json:"fetched_at"`
}

func (s *Server) modelContextCachePath(models ...string) string {
	cfg := s.cfg.forModel(models...)
	if s.cfg.DataDir == "" {
		return ""
	}
	key := canonicalModelEndpoint(cfg.OpenAIBaseURL) + "\x00" + cfg.OpenAIModel
	sum := sha256.Sum256([]byte(key))
	return filepath.Join(s.cfg.DataDir, "model-context", hex.EncodeToString(sum[:])+".json")
}

func (s *Server) readModelContextCache(models ...string) (protocol.ModelContext, time.Time) {
	cfg := s.cfg.forModel(models...)
	path := s.modelContextCachePath(cfg.OpenAIModel)
	if path == "" {
		return protocol.ModelContext{}, time.Time{}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return protocol.ModelContext{}, time.Time{}
	}
	var saved savedModelContext
	if json.Unmarshal(data, &saved) != nil || canonicalModelEndpoint(saved.BaseURL) != canonicalModelEndpoint(cfg.OpenAIBaseURL) || saved.Info.Model != cfg.OpenAIModel || saved.Info.ContextTokens <= 0 || saved.Info.Source == "" || saved.FetchedAt.IsZero() || saved.FetchedAt.After(time.Now().Add(time.Minute)) {
		return protocol.ModelContext{}, time.Time{}
	}
	return saved.Info, saved.FetchedAt
}

func (s *Server) writeModelContextCache(info protocol.ModelContext, models ...string) error {
	cfg := s.cfg.forModel(models...)
	path := s.modelContextCachePath(cfg.OpenAIModel)
	if path == "" {
		return nil
	}
	if info.Model != cfg.OpenAIModel || info.ContextTokens <= 0 || info.Source == "" {
		return fmt.Errorf("refusing invalid model context metadata")
	}
	data, err := json.MarshalIndent(savedModelContext{
		BaseURL:   canonicalModelEndpoint(cfg.OpenAIBaseURL),
		Info:      info,
		FetchedAt: time.Now().UTC(),
	}, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), "context-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err := file.Write(append(data, '\n')); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}
