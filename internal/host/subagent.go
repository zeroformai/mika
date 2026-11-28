package host

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"mika/internal/protocol"
)

func (t Task) leaderID() string {
	if t.ParentID != "" {
		return t.ParentID
	}
	return t.ID
}

type subagentView struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Status string `json:"status"`
	Answer string `json:"answer,omitempty"`
	Error  string `json:"error,omitempty"`
	protocol.SubagentResources
}

func (s *Server) listSubagents(w http.ResponseWriter, r *http.Request) {
	task, ok := s.task(w, r)
	if !ok {
		return
	}
	children, err := s.store.listSubagents(task.ID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "无法读取子 Agent"})
		return
	}
	views := make([]subagentView, 0, len(children))
	for _, child := range children {
		views = append(views, s.subagentView(child, false))
	}
	writeJSON(w, http.StatusOK, map[string]any{"subagents": views})
}

func (s *Server) delegationLeader(w http.ResponseWriter, r *http.Request) (Task, bool) {
	task, ok := s.modelTask(w, r)
	if !ok {
		return Task{}, false
	}
	if task.ParentID != "" || task.Status != "running" {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "只有正在运行的主 Agent 可以委派任务"})
		return Task{}, false
	}
	return task, true
}

func (s *Server) spawnSubagent(w http.ResponseWriter, r *http.Request) {
	leader, ok := s.delegationLeader(w, r)
	if !ok {
		return
	}
	var assignment protocol.SubagentAssignment
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&assignment); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "子 Agent 请求格式不正确"})
		return
	}
	assignment.Title = strings.TrimSpace(assignment.Title)
	assignment.Prompt = strings.TrimSpace(assignment.Prompt)
	if assignment.Title == "" || utf8.RuneCountInString(assignment.Title) > 32 || assignment.Prompt == "" || !assignment.Valid() {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请提供标题、任务说明、0.01 至 2 vCPU 和 6 至 2048 MiB RAM"})
		return
	}
	unlock := s.taskLifecycle.lock(leader.ID)
	defer unlock()
	leader, ok = s.delegationLeader(w, r)
	if !ok || r.Context().Err() != nil {
		return
	}
	member, ok := s.readSuperMikaMember(w, leader.UserID)
	if !ok {
		return
	}
	model := s.taskChatModel(leader.ID, member)
	if selected := r.Header.Get("X-Mika-Turn-Model"); allowedChatModel(selected) {
		model = selected
	}
	if !s.allowAvailableChatModel(w, model, member) || !s.allowTokenQuota(w, leader.UserID, model) {
		return
	}
	if s.cfg.CaptchaEnabled {
		unlockAdmission := s.messageLimits.lock(leader.UserID)
		defer unlockAdmission()
		if !s.allowMessage(w, r, Task{UserID: leader.UserID}) {
			return
		}
	}
	child, err := s.store.insertTask(leader.UserID, assignment.Title, leader.Mode, leader.Repository, leader.ID, assignment.SubagentResources)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "无法保存子 Agent"})
		return
	}
	s.taskModels.Store(child.ID, model)
	if err = s.store.AddMessage(child.ID, "user", assignment.Prompt); err == nil {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
		defer cancel()
		err = s.startContainerWithAssignment(ctx, child.ID, assignment.Prompt, model)
	}
	if err != nil {
		_ = s.store.SetStatus(child.ID, "error")
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"id": child.ID, "error": fmt.Sprintf("启动子 Agent 失败：%v", err)})
		return
	}
	child.Status = "running"
	writeJSON(w, http.StatusAccepted, s.subagentView(child, false))
}

func (s *Server) subagentResult(w http.ResponseWriter, r *http.Request) {
	leader, ok := s.delegationLeader(w, r)
	if !ok {
		return
	}
	var wait int
	if raw := r.URL.Query().Get("wait"); raw != "" {
		var err error
		if wait, err = strconv.Atoi(raw); err != nil || wait < 0 || wait > protocol.MaxSubagentWaitSec {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "等待时长超出允许范围"})
			return
		}
	}
	deadline := time.Now().Add(time.Duration(wait) * time.Second)
	for {
		child, err := s.store.Get(r.PathValue("child"))
		if errors.Is(err, ErrNotFound) || (err == nil && (child.ParentID != leader.ID || child.UserID != leader.UserID)) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "子 Agent 不存在"})
			return
		}
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "无法读取子 Agent"})
			return
		}
		view := s.subagentView(child, true)
		if child.Status == "running" && view.Status == "working" {
			healthCtx, cancel := context.WithTimeout(r.Context(), time.Second)
			busy, healthErr := s.agentBusy(healthCtx, child)
			cancel()
			if healthErr == nil && !busy {
				// Completion may have been recorded during the health request.
				view = s.subagentView(child, true)
				if view.Status == "working" {
					view.Status = "idle"
				}
			}
		}
		remaining := time.Until(deadline)
		if (view.Status != "creating" && view.Status != "working") || remaining <= 0 {
			writeJSON(w, http.StatusOK, view)
			return
		}
		if !sleep(r.Context(), min(500*time.Millisecond, remaining)) {
			return
		}
	}
}

func (s *Server) subagentView(task Task, includeAnswer bool) subagentView {
	view := subagentView{ID: task.ID, Title: task.Title, Status: task.Status, SubagentResources: task.Resources}
	if task.Status != "running" {
		return view
	}
	path := filepath.Join(s.workspace(task.ID), ".mika", "events.jsonl")
	last, _ := protocol.LastEvent(path)
	view.Status = "working"
	if last.Type == protocol.TypeError {
		view.Status = "failed"
	} else if last.Type == protocol.TypeDone {
		view.Status = "completed"
	} else {
		return view
	}
	page, err := protocol.ReadJSONLPage(path, -1, 1)
	if err != nil {
		view.Status = "error"
		return view
	}
	for _, event := range page.Events {
		switch event.Type {
		case protocol.TypeError:
			view.Status = "failed"
			if includeAnswer {
				view.Error = event.Text
			}
		case protocol.TypeAssistant:
			if includeAnswer {
				view.Answer = event.Text
			}
		}
	}
	if len(view.Answer) > 4096 {
		prefix := view.Answer[:4096]
		view.Answer = strings.ToValidUTF8(prefix, "") + " …"
	}
	return view
}

func (s *Server) removeTaskContainers(ctx context.Context, task Task) error {
	if task.ParentID != "" {
		return s.rt.removeSubagent(ctx, task.ID)
	}
	children, err := s.store.listSubagents(task.ID)
	if err != nil {
		return err
	}
	for _, child := range children {
		if err := s.rt.removeSubagent(ctx, child.ID); err != nil {
			return err
		}
		if err := s.store.SetContainer(child.ID, "", "stopped", 0); err != nil {
			return err
		}
		s.taskModels.Delete(child.ID)
	}
	s.rt.Stop(ctx, task.ContainerID, task.ID)
	return nil
}
