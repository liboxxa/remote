package signaling

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/liboxxa/romate/internal/rendezvous"
)

func (d *Directory) serve(w http.ResponseWriter, r *http.Request, removeRooms func(string)) {
	w.Header().Set("Cache-Control", "no-store")
	token, bearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !bearer {
		token = ""
	}
	switch r.URL.Path {
	case rendezvous.HostEnrollmentPath:
		if d.automatic {
			d.automaticEnroll(w, r, token)
		} else {
			http.NotFound(w, r)
		}
		return
	case rendezvous.LinkPath:
		if d.automatic {
			d.link(w, r)
		} else {
			http.NotFound(w, r)
		}
		return
	case rendezvous.HostDashboardPath:
		d.dashboard(w, r, token)
		return
	case "/v1/accounts/signup", "/v1/accounts/login":
		d.authenticate(w, r, token, r.URL.Path == "/v1/accounts/signup")
		return
	case "/v1/accounts/refresh/challenge", "/v1/accounts/refresh":
		d.refreshAccount(w, r, token, r.URL.Path == "/v1/accounts/refresh/challenge")
		return
	}
	if path, ok := strings.CutPrefix(r.URL.Path, rendezvous.LinkPath+"/"); ok {
		d.linkConnection(w, r, token, path)
		return
	}
	if lease, ok := strings.CutPrefix(r.URL.Path, rendezvous.PresencePath); ok {
		d.setPresence(w, r, token, lease)
		return
	}
	if path, ok := strings.CutPrefix(r.URL.Path, rendezvous.HostConnectionPath); ok {
		d.hostConnections(w, r, token, path)
		return
	}
	user := d.operator(token)
	if user == "" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	switch r.URL.Path {
	case "/v1/accounts/session":
		if !method(w, r, http.MethodDelete) {
			return
		}
		if err := d.endLogin(sha256.Sum256([]byte(token))); errors.Is(err, errMissing) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		} else if err != nil {
			http.Error(w, "sign-out unavailable", http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	case "/v1/devices":
		d.devices(w, r, user)
	default:
		path, ok := strings.CutPrefix(r.URL.Path, "/v1/devices/")
		id, tail, nested := strings.Cut(path, "/")
		if !ok || !rendezvous.ValidToken(id, 16) {
			http.NotFound(w, r)
			return
		}
		if nested {
			d.operatorConnections(w, r, sha256.Sum256([]byte(token)), user, id, tail)
			return
		}
		if !method(w, r, http.MethodDelete) {
			return
		}
		switch err := d.revokeDevice(user, id); {
		case errors.Is(err, errMissing):
			http.NotFound(w, r)
		case err != nil:
			http.Error(w, "device store unavailable", http.StatusServiceUnavailable)
		default:
			removeRooms(id)
			w.WriteHeader(http.StatusNoContent)
		}
	}
}

func (d *Directory) dashboard(w http.ResponseWriter, r *http.Request, token string) {
	if !method(w, r, http.MethodGet) {
		return
	}
	id, host, valid := d.authenticateHost(token)
	if !valid {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	var devices []deviceSummary
	if host.Owner != "" {
		var err error
		devices, err = d.listDevices(host.Owner)
		if err != nil {
			http.Error(w, "device store unavailable", http.StatusServiceUnavailable)
			return
		}
	}
	result := rendezvous.HostDashboard{Code: host.Code, Devices: make([]rendezvous.DashboardDevice, 0, len(devices))}
	for _, device := range devices {
		if device.ID != id {
			result.Devices = append(result.Devices, rendezvous.DashboardDevice{
				Code: device.Code, Name: device.Name, Online: device.Online,
			})
		}
	}
	replyJSON(w, http.StatusOK, result)
}

func (d *Directory) authenticate(w http.ResponseWriter, r *http.Request, token string, signup bool) {
	if !method(w, r, http.MethodPost) {
		return
	}
	if signup && (d.signup == [32]byte{} || !rendezvous.ValidToken(token, 32) ||
		!matches(d.signup, sha256.Sum256([]byte(token)))) {
		http.Error(w, "signup not authorized", http.StatusForbidden)
		return
	}
	var request struct {
		User     string `json:"user"`
		Password string `json:"password"`
	}
	if !decodeJSON(w, r, &request, 2048) {
		return
	}
	remember := r.Header.Get("X-Romate-Remember-Device")
	if !usernamePattern.MatchString(request.User) || len(request.Password) < 12 || len(request.Password) > 128 ||
		remember != "" && !rendezvous.ValidDeviceID(remember) {
		http.Error(w, "invalid account format", http.StatusBadRequest)
		return
	}
	if !d.allowAttempt(r.RemoteAddr, request.User) {
		http.Error(w, "too many attempts", http.StatusTooManyRequests)
		return
	}
	select {
	case d.workers <- struct{}{}:
		defer func() { <-d.workers }()
	default:
		http.Error(w, "authentication busy", http.StatusServiceUnavailable)
		return
	}
	if signup {
		record, err := newPassword(request.Password)
		if err == nil {
			err = d.addAccount(request.User, record)
		}
		if errors.Is(err, errExists) {
			http.Error(w, "account already exists", http.StatusConflict)
			return
		}
		if err != nil {
			http.Error(w, "signup unavailable", http.StatusServiceUnavailable)
			return
		}
	} else {
		record, err := d.password(request.User)
		actual := passwordHash(request.Password, record.Salt)
		if !matches(record.Hash, actual) || err != nil {
			http.Error(w, "invalid credentials", http.StatusUnauthorized)
			return
		}
	}
	tokens, err := d.startAccountLogin(request.User, remember)
	if err != nil {
		http.Error(w, "login unavailable", http.StatusServiceUnavailable)
		return
	}
	replyJSON(w, http.StatusOK, tokens)
}

func (d *Directory) devices(w http.ResponseWriter, r *http.Request, user string) {
	switch r.Method {
	case http.MethodGet:
		devices, err := d.listDevices(user)
		if err != nil {
			http.Error(w, "device store unavailable", http.StatusServiceUnavailable)
			return
		}
		replyJSON(w, http.StatusOK, devices)
	case http.MethodPost:
		var request struct {
			Name string `json:"name"`
		}
		if !decodeJSON(w, r, &request, 512) {
			return
		}
		request.Name = strings.TrimSpace(request.Name)
		if !utf8.ValidString(request.Name) || len(request.Name) == 0 || len(request.Name) > 80 ||
			strings.ContainsFunc(request.Name, unicode.IsControl) {
			http.Error(w, "invalid device name", http.StatusBadRequest)
			return
		}
		device, token, err := d.addDevice(user, request.Name)
		if err != nil {
			http.Error(w, "device registration unavailable", http.StatusServiceUnavailable)
			return
		}
		replyJSON(w, http.StatusCreated, struct {
			deviceSummary
			Token string `json:"token"`
		}{device, token})
	default:
		w.Header().Set("Allow", "GET, POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (d *Directory) setPresence(w http.ResponseWriter, r *http.Request, token, lease string) {
	if !rendezvous.ValidToken(lease, 16) {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodPut && r.Method != http.MethodDelete {
		w.Header().Set("Allow", "PUT, DELETE")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	id, ok := d.hostID(token)
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	var publication rendezvous.DirectoryPublication
	if r.Method == http.MethodPut && r.ContentLength != 0 {
		if !decodeJSON(w, r, &publication, 2048) {
			return
		}
		if len(publication.Proof) == 0 || len(publication.Proof) > rendezvous.MaxDirectoryProof {
			http.Error(w, "invalid directory publication", http.StatusBadRequest)
			return
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	old := d.online[id]
	if r.Method == http.MethodPut {
		if !d.hasDevice(id) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if old.lease != lease || !d.now().Before(old.expires) {
			d.removePresence(id, old)
			old = presence{lease: lease, proof: publication.Proof, wake: make(chan struct{})}
		}
		if old.proof != publication.Proof {
			http.Error(w, "immutable directory publication", http.StatusConflict)
			return
		}
		old.expires = d.now().Add(presenceTTL)
		d.online[id] = old
	} else if old.lease == lease {
		d.removePresence(id, old)
	}
	w.WriteHeader(http.StatusNoContent)
}

func method(w http.ResponseWriter, r *http.Request, expected string) bool {
	if r.Method == expected {
		return true
	}
	w.Header().Set("Allow", expected)
	http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	return false
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any, limit int64) bool {
	if !contentType(r, "application/json") {
		http.Error(w, "expected application/json", http.StatusUnsupportedMediaType)
		return false
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil || decoder.Decode(new(any)) != io.EOF {
		http.Error(w, "invalid JSON", http.StatusBadRequest)
		return false
	}
	return true
}

func replyJSON(w http.ResponseWriter, status int, response any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(response)
}
