package host

import (
	"errors"
	"net/http"
)

const (
	taskModeWork = "work"
	taskModeCode = "code"
	taskModeNami = "nami"
)

func normalizeTaskMode(mode string) (string, error) {
	if mode == "" {
		return taskModeWork, nil
	}
	if mode != taskModeWork && mode != taskModeCode && mode != taskModeNami {
		return "", errors.New("不支持的聊天模式")
	}
	return mode, nil
}

func allowNamiMode(w http.ResponseWriter, mode string, superMika bool) bool {
	if mode != taskModeNami || superMika {
		return true
	}
	writeJSON(w, http.StatusForbidden, map[string]string{"code": "supermika_required", "error": "Nami 只对 SuperMika 用户开放。"})
	return false
}

func (s *Server) readSuperMikaMember(w http.ResponseWriter, userID string) (bool, bool) {
	member, err := s.store.superMikaMember(userID)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "无法读取用户组，请稍后重试"})
		return false, false
	}
	return member, true
}

func (s *Server) allowCodeMode(w http.ResponseWriter, userID, mode string) bool {
	if mode != taskModeCode {
		return true
	}
	connected, err := s.hasGitHub(userID)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "GitHub 连接状态暂时不可用，请稍后重试"})
		return false
	}
	if !connected {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "连接至 GitHub 以使用编程", "code": "github_connection_required"})
		return false
	}
	return true
}
