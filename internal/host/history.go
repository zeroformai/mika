package host

import (
	"net/http"
	"path/filepath"
	"strconv"

	"mika/internal/protocol"
)

const historyPageTurns = 20

func (s *Server) history(w http.ResponseWriter, r *http.Request) {
	task, ok := s.task(w, r)
	if !ok {
		return
	}
	before := int64(-1)
	if raw := r.URL.Query().Get("before"); raw != "" {
		var err error
		before, err = strconv.ParseInt(raw, 10, 64)
		if err != nil || before <= 0 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "无效的历史记录游标"})
			return
		}
	}
	page, err := protocol.ReadJSONLPage(filepath.Join(s.workspace(task.ID), ".mika", "events.jsonl"), before, historyPageTurns)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "无法读取历史记录，请重新打开对话后重试"})
		return
	}
	writeJSON(w, http.StatusOK, page)
}
