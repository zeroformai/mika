package host

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
)

// MarkTaskSeen only advances the owner's read marker. Reading must not reorder
// the sidebar or let an older device undo progress made on another device.
func (s *Store) MarkTaskSeen(id, userID string, seq int64) (int64, error) {
	if seq < 0 {
		return 0, errors.New("invalid seen sequence")
	}
	var seen int64
	err := s.db.QueryRow(`UPDATE tasks SET seen_seq = MAX(COALESCE(seen_seq, 0), ?)
		WHERE id = ? AND user_id = ? RETURNING seen_seq`, seq, id, userID).Scan(&seen)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	return seen, err
}

func (s *Server) markTaskSeen(w http.ResponseWriter, r *http.Request) {
	task, ok := s.task(w, r)
	if !ok {
		return
	}
	var body struct {
		Seq *int64 `json:"seen_seq"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&body); err != nil || body.Seq == nil || *body.Seq < 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "无效的已读进度"})
		return
	}
	// A stale or forged client marker must never hide future events.
	lastSeq, _ := s.taskActivity(task.ID)
	seen, err := s.store.MarkTaskSeen(task.ID, task.UserID, min(*body.Seq, lastSeq))
	if errors.Is(err, ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "任务不存在"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "无法保存已读进度"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]int64{"seen_seq": seen})
}
