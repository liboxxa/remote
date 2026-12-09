package signaling

import (
	"net/http"
	"time"

	"github.com/liboxxa/romate/internal/rendezvous"
)

const (
	restartLifetime = 24 * time.Hour
	restartTTL      = 60 * time.Second
)

type restartState struct {
	limit  time.Time
	round  uint32
	next   chan struct{}
	offer  message
	answer message
}

func (h *Handler) restartLease(w http.ResponseWriter, r *http.Request, id string, room *room, host bool) {
	if !host {
		http.Error(w, "host required", http.StatusForbidden)
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.now()
	if !room.available(now) {
		http.NotFound(w, r)
		return
	}
	switch r.Method {
	case http.MethodPut:
		if room.answer.sealed == nil {
			http.Error(w, "initial answer required", http.StatusConflict)
			return
		}
		if room.restart == nil {
			room.restart = &restartState{limit: now.Add(restartLifetime), next: make(chan struct{})}
		}
		room.expires = minTime(now.Add(restartTTL), room.restart.limit)
	case http.MethodDelete:
		if room.restart == nil {
			http.NotFound(w, r)
			return
		}
		close(room.finished)
		delete(h.rooms, id)
	default:
		w.Header().Set("Allow", "PUT, DELETE")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func minTime(left, right time.Time) time.Time {
	if left.Before(right) {
		return left
	}
	return right
}

func (h *Handler) restartMessage(w http.ResponseWriter, r *http.Request, room *room, round uint32,
	direction string, host bool) {
	publisher := (direction == rendezvous.Answer) == host
	if r.Method == http.MethodGet && !publisher {
		h.awaitRestart(w, r, room, round, direction)
		return
	}
	if r.Method != http.MethodPut || !publisher {
		http.Error(w, "operation not allowed for this role", http.StatusForbidden)
		return
	}
	data := readSealed(w, r)
	if data == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if !room.available(h.now()) || room.restart == nil {
		http.NotFound(w, r)
		return
	}
	state := room.restart
	if direction == rendezvous.Offer && state.canAdvance(round) {
		close(state.next)
		state.next = make(chan struct{})
		state.round = round
		state.offer, state.answer = message{ready: make(chan struct{})}, message{ready: make(chan struct{})}
	}
	if round != state.round {
		http.Error(w, "invalid restart round", http.StatusConflict)
		return
	}
	if direction == rendezvous.Offer {
		publishMessage(w, &state.offer, data)
	} else {
		publishMessage(w, &state.answer, data)
	}
}

func (s *restartState) canAdvance(round uint32) bool {
	return round == s.round+1 && (s.round == 0 || s.answer.sealed != nil)
}

func (h *Handler) awaitRestart(w http.ResponseWriter, r *http.Request, room *room, round uint32, direction string) {
	select {
	case h.restarts <- struct{}{}:
		defer func() { <-h.restarts }()
	default:
		http.Error(w, "restart polling capacity reached", http.StatusServiceUnavailable)
		return
	}
	wait := time.NewTimer(rendezvous.PollWait)
	defer wait.Stop()
	for {
		h.mu.Lock()
		state := room.restart
		if !room.available(h.now()) || state == nil {
			h.mu.Unlock()
			http.NotFound(w, r)
			return
		}
		var ready <-chan struct{}
		if round == state.round {
			slot := state.offer
			if direction == rendezvous.Answer {
				slot = state.answer
			}
			if slot.sealed != nil {
				h.mu.Unlock()
				w.Header().Set("Content-Type", rendezvous.Binary)
				_, _ = w.Write(slot.sealed)
				return
			}
			ready = slot.ready
		} else if direction == rendezvous.Offer && state.canAdvance(round) {
			ready = state.next
		} else {
			h.mu.Unlock()
			http.Error(w, "invalid restart round", http.StatusConflict)
			return
		}
		h.mu.Unlock()
		select {
		case <-r.Context().Done():
			return
		case <-room.finished:
			http.NotFound(w, r)
			return
		case <-wait.C:
			if h.available(room) {
				w.WriteHeader(http.StatusNoContent)
			} else {
				http.NotFound(w, r)
			}
			return
		case <-ready:
		}
	}
}
