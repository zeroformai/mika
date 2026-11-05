package host

import (
	"encoding/json"
	"io"
	"mime"
	"net/http"
)

func (s *Server) updateAccountSecurity(w http.ResponseWriter, r *http.Request) {
	user, ok := currentUser(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "需要登录"})
		return
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		writeJSON(w, http.StatusUnsupportedMediaType, map[string]string{"error": "请求格式不正确"})
		return
	}
	var body struct {
		LoginEmailVerification *bool `json:"login_email_verification"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&body); err != nil || body.LoginEmailVerification == nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请提供有效的邮箱验证设置"})
		return
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求格式不正确"})
		return
	}
	result, err := s.store.db.Exec(`UPDATE users SET login_email_verification = ?, updated_at = ? WHERE id = ?`, *body.LoginEmailVerification, now(), user.ID)
	if err == nil {
		var count int64
		count, err = result.RowsAffected()
		if err == nil && count != 1 {
			err = ErrNotFound
		}
	}
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "邮箱验证设置保存失败，请重试"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"login_email_verification": *body.LoginEmailVerification})
}
