package signaling

import (
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/liboxxa/romate/internal/rendezvous"
)

const capacity = 256

type Handler struct {
	enrollment [32]byte
	ice        ICE
	directory  *Directory
	now        func() time.Time
	active     chan struct{}
	restarts   chan struct{}
	mu         sync.Mutex
	rooms      map[string]*room
}

type room struct {
	expires       time.Time
	restart       *restartState
	deviceID      string
	host, guest   [32]byte
	offer, answer message
	finished      chan struct{}
}

type message struct {
	ready  chan struct{}
	sealed []byte
}

func New(enrollment string, ice ICE, directory *Directory) (*Handler, error) {
	if !(enrollment == "" && directory != nil) && !rendezvous.ValidToken(enrollment, 32) {
		return nil, errors.New("enrollment must be a 32-byte unpadded base64url token")
	}
	return &Handler{enrollment: sha256.Sum256([]byte(enrollment)), ice: ice, directory: directory, now: time.Now,
		rooms: make(map[string]*room), active: make(chan struct{}, 128), restarts: make(chan struct{}, capacity)}, nil
}

func (h *Handler) Sweep() {
	if h.directory != nil {
		h.directory.sweep()
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.purge(h.now())
}

func (h *Handler) purge(now time.Time) {
	for id, room := range h.rooms {
		if !now.Before(room.expires) {
			close(room.finished)
			delete(h.rooms, id)
		}
	}
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.TLS == nil || r.URL.RawQuery != "" || r.URL.ForceQuery || r.URL.RawPath != "" {
		http.NotFound(w, r)
		return
	}
	if r.URL.Path == "/healthz" && r.Method == http.MethodGet {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if h.directory != nil && (strings.HasPrefix(r.URL.Path, "/v1/accounts/") ||
		r.URL.Path == "/v1/devices" || strings.HasPrefix(r.URL.Path, "/v1/devices/") ||
		r.URL.Path == rendezvous.HostDashboardPath ||
		r.URL.Path == rendezvous.HostEnrollmentPath || r.URL.Path == rendezvous.LinkPath ||
		strings.HasPrefix(r.URL.Path, rendezvous.LinkPath+"/") ||
		strings.HasPrefix(r.URL.Path, rendezvous.PresencePath) ||
		strings.HasPrefix(r.URL.Path, rendezvous.HostConnectionPath)) {
		h.directory.serve(w, r, h.removeDeviceRooms)
		return
	}
	path, ok := strings.CutPrefix(r.URL.Path, rendezvous.Path)
	id, part, subresource := strings.Cut(path, "/")
	round, direction, restart := rendezvous.ParseRestartDirection(part)
	if !ok || !rendezvous.ValidToken(id, 16) || (subresource && part != rendezvous.Offer &&
		part != rendezvous.Answer && part != rendezvous.ICE && part != rendezvous.RestartLease && !restart) {
		http.NotFound(w, r)
		return
	}

	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	supplied := sha256.Sum256([]byte(token))
	if !subresource {
		if r.Method != http.MethodPut {
			w.Header().Set("Allow", http.MethodPut)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		deviceID, authorized := h.registrationHost(token, supplied)
		if !authorized {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
		} else {
			h.register(w, r, id, deviceID)
		}
		return
	}
	if !rendezvous.ValidToken(token, 32) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	h.mu.Lock()
	room := h.rooms[id]
	active := room != nil && room.available(h.now())
	h.mu.Unlock()
	if !active {
		http.NotFound(w, r)
		return
	}
	host, guest := matches(supplied, room.host), matches(supplied, room.guest)
	if !host && !guest {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if part == rendezvous.RestartLease {
		h.restartLease(w, r, id, room, host)
		return
	}
	if restart {
		h.restartMessage(w, r, room, round, direction, host)
		return
	}
	if part == rendezvous.ICE {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		name := id + "-guest"
		if host {
			name = id + "-host"
		}
		h.mu.Lock()
		expires := room.expires
		h.mu.Unlock()
		reply := h.ice.config(name, expires.Add(15*time.Minute))
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(reply)
		return
	}
	slot, publisher := &room.offer, guest
	if part == rendezvous.Answer {
		slot, publisher = &room.answer, host
	}
	switch {
	case r.Method == http.MethodPut && publisher:
		h.publish(w, r, room, slot)
	case r.Method == http.MethodGet && !publisher:
		h.await(w, r, room, slot)
	default:
		http.Error(w, "operation not allowed for this role", http.StatusForbidden)
	}
}

func (h *Handler) registrationHost(token string, digest [32]byte) (string, bool) {
	if rendezvous.ValidToken(token, 32) && matches(digest, h.enrollment) {
		return "", true
	}
	if h.directory == nil {
		return "", false
	}
	return h.directory.hostID(token)
}

func (h *Handler) removeDeviceRooms(deviceID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for id, room := range h.rooms {
		if room.deviceID == deviceID {
			close(room.finished)
			delete(h.rooms, id)
		}
	}
}

func (h *Handler) register(w http.ResponseWriter, r *http.Request, id, deviceID string) {
	if !contentType(r, "application/json") {
		http.Error(w, "expected application/json", http.StatusUnsupportedMediaType)
		return
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512))
	decoder.DisallowUnknownFields()
	var req rendezvous.Registration
	if err := decoder.Decode(&req); err != nil || decoder.Decode(new(any)) != io.EOF ||
		!rendezvous.ValidToken(req.Host, 32) || !rendezvous.ValidToken(req.Guest, 32) ||
		req.Host == req.Guest {
		http.Error(w, "invalid registration", http.StatusBadRequest)
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if deviceID != "" && !h.directory.hasDevice(deviceID) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	now := h.now()
	h.purge(now)
	if h.rooms[id] != nil {
		http.Error(w, "room already exists", http.StatusConflict)
		return
	}
	if len(h.rooms) >= capacity {
		http.Error(w, "signaling capacity reached", http.StatusServiceUnavailable)
		return
	}
	h.rooms[id] = &room{
		expires: now.Add(rendezvous.TTL), deviceID: deviceID,
		host: sha256.Sum256([]byte(req.Host)), guest: sha256.Sum256([]byte(req.Guest)),
		offer: message{ready: make(chan struct{})}, answer: message{ready: make(chan struct{})}, finished: make(chan struct{}),
	}
	w.WriteHeader(http.StatusCreated)
}

func (h *Handler) publish(w http.ResponseWriter, r *http.Request, room *room, slot *message) {
	data := readSealed(w, r)
	if data == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if !room.available(h.now()) {
		http.NotFound(w, r)
		return
	}
	if slot == &room.answer && room.offer.sealed == nil {
		http.Error(w, "offer required first", http.StatusConflict)
		return
	}
	publishMessage(w, slot, data)
}

func readSealed(w http.ResponseWriter, r *http.Request) []byte {
	if !contentType(r, rendezvous.Binary) {
		http.Error(w, "expected binary sealed SDP", http.StatusUnsupportedMediaType)
		return nil
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, rendezvous.MaxBox))
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		http.Error(w, "sealed SDP too large", http.StatusRequestEntityTooLarge)
		return nil
	}
	if err != nil || len(data) <= 28 {
		http.Error(w, "invalid sealed SDP", http.StatusBadRequest)
		return nil
	}
	return data
}

func publishMessage(w http.ResponseWriter, slot *message, data []byte) {
	if slot.sealed == nil {
		slot.sealed = data
		close(slot.ready)
	} else if !bytes.Equal(slot.sealed, data) {
		http.Error(w, "message already written", http.StatusConflict)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) await(w http.ResponseWriter, r *http.Request, room *room, slot *message) {
	select {
	case h.active <- struct{}{}:
		defer func() { <-h.active }()
	default:
		http.Error(w, "polling capacity reached", http.StatusServiceUnavailable)
		return
	}
	h.mu.Lock()
	remaining := room.expires.Sub(h.now())
	h.mu.Unlock()
	wait := time.NewTimer(min(rendezvous.PollWait, remaining))
	defer wait.Stop()
	select {
	case <-r.Context().Done():
	case <-room.finished:
		http.NotFound(w, r)
	case <-wait.C:
		if h.available(room) {
			w.WriteHeader(http.StatusNoContent)
		} else {
			http.NotFound(w, r)
		}
	case <-slot.ready:
		if !h.available(room) {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", rendezvous.Binary)
		_, _ = w.Write(slot.sealed)
	}
}

func (h *Handler) available(room *room) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return room.available(h.now())
}

func (r *room) available(now time.Time) bool {
	select {
	case <-r.finished:
		return false
	default:
		return now.Before(r.expires)
	}
}

func contentType(r *http.Request, expected string) bool {
	value, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return err == nil && value == expected
}

func matches(a, b [32]byte) bool {
	return subtle.ConstantTimeCompare(a[:], b[:]) == 1
}
