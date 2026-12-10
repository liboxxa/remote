package signaling

import (
	"net/http"
	"strings"
	"time"

	"github.com/liboxxa/romate/internal/rendezvous"
)

const directoryRequestTTL = 90 * time.Second

type directoryRequest struct {
	device  string
	session [32]byte
	proof   string
	expires time.Time
	result  *rendezvous.DirectoryDecision
}

// removePresence and discardRequest require d.mu.
func (d *Directory) removePresence(id string, state presence) {
	delete(d.online, id)
	if state.request == "" {
		if state.wake != nil {
			close(state.wake)
		}
	} else if item, ok := d.requests[state.request]; ok && item.result == nil {
		delete(d.requests, state.request)
	}
}

func (d *Directory) discardRequest(id string, item directoryRequest) {
	delete(d.requests, id)
	state := d.online[item.device]
	if state.request == id && !state.used {
		state.request = ""
		state.wake = make(chan struct{})
		d.online[item.device] = state
	}
}

func (d *Directory) operatorConnections(w http.ResponseWriter, r *http.Request, session [32]byte,
	user, device, path string) {
	path, requestID, nested := strings.Cut(path, "/")
	if path != "connections" || !d.ownsDevice(user, device) {
		http.NotFound(w, r)
		return
	}
	d.deviceConnection(w, r, session, device, requestID, nested)
}

func (d *Directory) deviceConnection(w http.ResponseWriter, r *http.Request, session [32]byte,
	device, requestID string, nested bool) {
	if !nested {
		d.requestConnection(w, r, session, device)
		return
	}
	if !rendezvous.ValidToken(requestID, 16) {
		http.NotFound(w, r)
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	item, ok := d.requests[requestID]
	if !ok || item.device != device || item.session != session || !d.now().Before(item.expires) {
		http.NotFound(w, r)
		return
	}
	switch r.Method {
	case http.MethodGet:
		if item.result == nil {
			w.WriteHeader(http.StatusNoContent)
		} else {
			replyJSON(w, http.StatusOK, item.result)
		}
	case http.MethodDelete:
		d.discardRequest(requestID, item)
		w.WriteHeader(http.StatusNoContent)
	default:
		w.Header().Set("Allow", "GET, DELETE")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (d *Directory) requestConnection(w http.ResponseWriter, r *http.Request, session [32]byte, device string) {
	if !method(w, r, http.MethodPost) {
		return
	}
	var request struct {
		rendezvous.DirectoryRequest
		Lease string `json:"lease"`
	}
	if !decodeJSON(w, r, &request, 2048) {
		return
	}
	if !rendezvous.ValidToken(request.ID, 16) || !rendezvous.ValidToken(request.Lease, 16) ||
		len(request.Proof) == 0 || len(request.Proof) > rendezvous.MaxDirectoryProof {
		http.Error(w, "invalid directory connection request", http.StatusBadRequest)
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.now()
	state := d.online[device]
	if state.proof == "" || !now.Before(state.expires) || state.used || state.lease != request.Lease ||
		!now.Before(d.logins[session].expires) {
		http.Error(w, "host not accepting directory connections", http.StatusConflict)
		return
	}
	if state.request != "" || len(d.requests) >= 256 {
		http.Error(w, "directory connection busy", http.StatusConflict)
		return
	}
	if _, exists := d.requests[request.ID]; exists {
		http.Error(w, "connection ID already in use", http.StatusConflict)
		return
	}
	d.requests[request.ID] = directoryRequest{device: device, session: session, proof: request.Proof,
		expires: now.Add(directoryRequestTTL)}
	state.request = request.ID
	d.online[device] = state
	close(state.wake)
	w.WriteHeader(http.StatusCreated)
}

func (d *Directory) hostConnections(w http.ResponseWriter, r *http.Request, token, path string) {
	lease, requestID, nested := strings.Cut(path, "/")
	if !rendezvous.ValidToken(lease, 16) || (nested && !rendezvous.ValidToken(requestID, 16)) {
		http.NotFound(w, r)
		return
	}
	device, valid := d.hostID(token)
	if !valid {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if !nested {
		if method(w, r, http.MethodGet) {
			d.awaitDirectoryRequest(w, r, lease, device)
		}
		return
	}
	if !method(w, r, http.MethodPut) {
		return
	}
	var result rendezvous.DirectoryDecision
	if !decodeJSON(w, r, &result, 64) {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	state := d.online[device]
	item, ok := d.requests[requestID]
	now := d.now()
	if !ok || state.lease != lease || state.request != requestID ||
		!now.Before(state.expires) || !now.Before(item.expires) || !now.Before(d.logins[item.session].expires) {
		http.NotFound(w, r)
		return
	}
	if item.result != nil && *item.result != result {
		http.Error(w, "directory decision is final", http.StatusConflict)
		return
	}
	item.result = &result
	state.used = true
	d.requests[requestID], d.online[device] = item, state
	w.WriteHeader(http.StatusNoContent)
}

func (d *Directory) awaitDirectoryRequest(w http.ResponseWriter, r *http.Request, lease, device string) {
	wait := time.NewTimer(8 * time.Second)
	defer wait.Stop()
	for {
		d.mu.Lock()
		state := d.online[device]
		now := d.now()
		if state.lease != lease || state.proof == "" || state.used || !now.Before(state.expires) {
			d.mu.Unlock()
			http.NotFound(w, r)
			return
		}
		if item, ok := d.requests[state.request]; ok {
			if now.Before(item.expires) && now.Before(d.logins[item.session].expires) {
				d.mu.Unlock()
				replyJSON(w, http.StatusOK, rendezvous.DirectoryRequest{ID: state.request, Proof: item.proof})
				return
			}
			d.discardRequest(state.request, item)
			state = d.online[device]
		}
		d.mu.Unlock()
		select {
		case <-r.Context().Done():
			return
		case <-state.wake:
		case <-wait.C:
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}
}
