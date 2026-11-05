package host

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"mika/internal/protocol"
)

func TestTaskHistoryPaginationAndOwnership(t *testing.T) {
	s, handler := activityServer(t)
	user, cookie := activityUser(t, s)
	task := activityTask(t, s, user.ID, "长对话")
	var events []protocol.Event
	for turn := 0; turn < 45; turn++ {
		for _, typ := range []string{protocol.TypeUser, protocol.TypeAssistant, protocol.TypeDone} {
			events = append(events, protocol.Event{Seq: int64(len(events) + 1), Type: typ, Text: fmt.Sprint(turn)})
		}
	}
	writeActivityLog(t, s, task.ID, events)
	read := func(path string) protocol.EventPage {
		t.Helper()
		rec := authed(handler, http.MethodGet, path, nil, cookie)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d: %s", path, rec.Code, rec.Body.String())
		}
		var page protocol.EventPage
		if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
			t.Fatal(err)
		}
		return page
	}
	base := "/api/tasks/" + task.ID
	first := read(base)
	if len(first.Events) != 60 || first.Events[0].Seq != 76 || first.Before == "" {
		t.Fatalf("detail did not return latest 20 turns: %#v", first)
	}
	second := read(base + "/history?before=" + first.Before)
	third := read(base + "/history?before=" + second.Before)
	if len(second.Events) != 60 || second.Events[0].Seq != 16 || len(third.Events) != 15 || third.Events[0].Seq != 1 || third.Before != "" {
		t.Fatal("older pages lost or repeated turns")
	}
	for _, cursor := range []string{"bad", "-1", "0"} {
		if rec := authed(handler, http.MethodGet, base+"/history?before="+cursor, nil, cookie); rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid cursor %q = %d", cursor, rec.Code)
		}
	}
	other, err := s.store.CreateUser("other-history@example.com", "hash")
	if err != nil {
		t.Fatal(err)
	}
	foreign := activityTask(t, s, other.ID, "private")
	if rec := authed(handler, http.MethodGet, "/api/tasks/"+foreign.ID+"/history", nil, cookie); rec.Code != http.StatusNotFound {
		t.Fatalf("foreign history = %d", rec.Code)
	}
}

type historyReplayRecorder struct {
	*httptest.ResponseRecorder
	cancel context.CancelFunc
}

func (w historyReplayRecorder) Flush() {
	w.ResponseRecorder.Flush()
	w.cancel()
}

func TestHistoryReplayOnlySendsNewEventsAcrossPages(t *testing.T) {
	s, _ := activityServer(t)
	user, _ := activityUser(t, s)
	task := activityTask(t, s, user.ID, "断线重连")
	var events []protocol.Event
	for turn := 0; turn < 45; turn++ {
		for _, typ := range []string{protocol.TypeUser, protocol.TypeAssistant, protocol.TypeDone} {
			events = append(events, protocol.Event{Seq: int64(len(events) + 1), Type: typ})
		}
	}
	writeActivityLog(t, s, task.ID, events)
	for _, after := range []int{0, 1, 70, 120, 135, 999} {
		t.Run(strconv.Itoa(after), func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			rec := historyReplayRecorder{httptest.NewRecorder(), cancel}
			req := httptest.NewRequest(http.MethodGet, "/", nil).WithContext(ctx)
			s.replayEvents(rec, req, task.ID, strconv.Itoa(after))
			var seqs []int
			for _, line := range strings.Split(rec.Body.String(), "\n") {
				if strings.HasPrefix(line, "id: ") {
					seq, err := strconv.Atoi(strings.TrimPrefix(line, "id: "))
					if err != nil {
						t.Fatal(err)
					}
					seqs = append(seqs, seq)
				}
			}
			if len(seqs) != max(0, len(events)-after) {
				t.Fatalf("replayed %d events after %d", len(seqs), after)
			}
			for index, seq := range seqs {
				if seq != after+index+1 {
					t.Fatalf("replay out of order or duplicated: %v", seqs)
				}
			}
		})
	}
}
