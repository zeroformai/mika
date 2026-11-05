package agent

import (
	"crypto/rand"
	"encoding/json"
	"net/http"

	"mika/internal/protocol"
)

func (a *Agent) emitQueueLocked() {
	queue := append([]protocol.QueuedMessage{}, a.queue...)
	data, _ := json.Marshal(queue)
	a.emit(protocol.Event{Type: protocol.TypeQueue, Text: string(data)})
}

func (a *Agent) enqueue(content, model string, repositories ...string) {
	a.turnMu.Lock()
	defer a.turnMu.Unlock()
	message := protocol.QueuedMessage{ID: rand.Text(), Content: content, Model: model}
	if len(repositories) > 0 {
		message.Repository = repositories[0]
	}
	a.queue = append(a.queue, message)
	a.emitQueueLocked()
	a.startNextLocked()
}

// Only this scheduler starts HTTP turns; busy and cancellation change under turnMu.
func (a *Agent) startNextLocked() {
	if a.busy.Load() || len(a.queue) == 0 {
		return
	}
	a.startQueuedTurnLocked()
}

func (a *Agent) startQueuedTurnLocked() {
	if len(a.queue) == 0 {
		a.busy.Store(false)
		return
	}
	index := 0
	for i, message := range a.queue {
		if message.Steering {
			index = i
			break
		}
	}
	message := a.queue[index]
	a.queue = append(a.queue[:index], a.queue[index+1:]...)
	a.emitQueueLocked()
	ctx, cancel := a.turnContext()
	a.busy.Store(true)
	a.turnCancel = cancel
	go func() {
		a.turnModel = message.Model
		a.runTurn(ctx, message.Content, message.Repository)
		cancel()
		a.turnMu.Lock()
		defer a.turnMu.Unlock()
		a.turnCancel = nil
		a.startQueuedTurnLocked()
	}()
}

func (a *Agent) handleSteer(w http.ResponseWriter, r *http.Request) {
	a.updateQueued(w, r, true)
}

func (a *Agent) handleDeleteQueued(w http.ResponseWriter, r *http.Request) {
	a.updateQueued(w, r, false)
}

func (a *Agent) updateQueued(w http.ResponseWriter, r *http.Request, steer bool) {
	a.turnMu.Lock()
	defer a.turnMu.Unlock()
	for i := range a.queue {
		if a.queue[i].ID != r.PathValue("message") {
			continue
		}
		if steer {
			a.queue[i].Steering = true
		} else {
			a.queue = append(a.queue[:i], a.queue[i+1:]...)
		}
		a.emitQueueLocked()
		a.startNextLocked()
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		return
	}
	writeJSON(w, http.StatusNotFound, map[string]string{"error": "消息已发送或已移除"})
}

func (a *Agent) hasSteering() bool {
	a.turnMu.Lock()
	defer a.turnMu.Unlock()
	for _, message := range a.queue {
		if message.Steering {
			return true
		}
	}
	return false
}

// All outstanding tool calls must have results before adding a user message.
func (a *Agent) applySteering() (bool, error) {
	a.turnMu.Lock()
	defer a.turnMu.Unlock()
	var applied bool
	for i := 0; i < len(a.queue); {
		message := a.queue[i]
		if !message.Steering {
			i++
			continue
		}
		if err := a.appendInstruction(message.Content, message.Repository); err != nil {
			return applied, err
		}
		if message.Model != "" {
			a.turnModel = message.Model
		}
		a.queue = append(a.queue[:i], a.queue[i+1:]...)
		a.emitQueueLocked()
		a.emit(protocol.Event{Type: protocol.TypeUser, Text: message.Content})
		a.toolRecovery = toolRecoveryState{}
		applied = true
	}
	return applied, nil
}
