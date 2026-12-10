package signaling

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/liboxxa/romate/internal/rendezvous"
	bolt "go.etcd.io/bbolt"
)

var numericDeviceCode = regexp.MustCompile(`^[1-9][0-9]{8}$`)

func (d *Directory) automaticEnroll(w http.ResponseWriter, r *http.Request, token string) {
	if !method(w, r, http.MethodPut) {
		return
	}
	id, secret, valid := rendezvous.SplitDeviceToken(token)
	if !valid {
		http.Error(w, "invalid installation credential", http.StatusUnauthorized)
		return
	}
	if _, record, ok := d.authenticateHost(token); ok && record.Owner == "" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	now := d.now()
	d.mu.Lock()
	allowed := d.allowLimited(now, "auto-ip:"+addressGroup(r.RemoteAddr), time.Minute, 8) &&
		d.allowLimited(now, "auto-server", time.Second, 32)
	d.mu.Unlock()
	if !allowed {
		http.Error(w, "automatic registration rate exceeded", http.StatusTooManyRequests)
		return
	}
	hash := sha256.Sum256([]byte(secret))
	err := d.db.Update(func(tx *bolt.Tx) error {
		if raw := tx.Bucket(devicesBucket).Get([]byte(id)); raw != nil {
			var record deviceRecord
			if err := json.Unmarshal(raw, &record); err != nil {
				return err
			}
			if record.Owner == "" && matches(record.Hash, hash) {
				return nil
			}
			return errExists
		}
		auto := tx.Bucket(automaticBucket)
		if auto.Stats().KeyN >= 4096 {
			return errLimit
		}
		if _, err := saveNewDeviceCode(tx, id, deviceRecord{Name: "Windows", Hash: hash}); err != nil {
			return err
		}
		return auto.Put([]byte(id), []byte{1})
	})
	switch {
	case errors.Is(err, errExists):
		http.Error(w, "device already registered", http.StatusConflict)
	case err != nil:
		http.Error(w, "automatic registration unavailable", http.StatusServiceUnavailable)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func (d *Directory) automaticID(code string) (string, error) {
	var id string
	err := d.db.View(func(tx *bolt.Tx) error {
		value := tx.Bucket(codesBucket).Get([]byte(code))
		if value == nil || tx.Bucket(automaticBucket).Get(value) == nil {
			return errMissing
		}
		id = string(value)
		return nil
	})
	return id, err
}

func (d *Directory) link(w http.ResponseWriter, r *http.Request) {
	if !method(w, r, http.MethodPost) {
		return
	}
	var request struct {
		Code string `json:"code"`
	}
	if !decodeJSON(w, r, &request, 128) {
		return
	}
	if !numericDeviceCode.MatchString(request.Code) {
		http.Error(w, "invalid device ID", http.StatusBadRequest)
		return
	}
	now := d.now()
	d.mu.Lock()
	allowed := d.allowLimited(now, "link-ip:"+addressGroup(r.RemoteAddr), time.Second, 24)
	d.mu.Unlock()
	if !allowed {
		http.Error(w, "lookup rate exceeded", http.StatusTooManyRequests)
		return
	}
	id, err := d.automaticID(request.Code)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	token, err := rendezvous.RandomToken(32)
	if err != nil {
		http.Error(w, "link unavailable", http.StatusServiceUnavailable)
		return
	}
	state, status := d.startDeviceLink(id, token)
	if status == http.StatusNotFound {
		http.NotFound(w, r)
		return
	}
	if status == http.StatusConflict {
		http.Error(w, "device busy", http.StatusConflict)
		return
	}
	if status != http.StatusOK {
		http.Error(w, "device lookup rate exceeded", status)
		return
	}
	replyJSON(w, http.StatusOK, struct {
		deviceSummary
		Token string `json:"token"`
	}{deviceSummary{ID: id, Code: request.Code, Name: "Windows", Online: true, Lease: state.lease, Proof: state.proof}, token})
}

func (d *Directory) startDeviceLink(id, token string) (presence, int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.now()
	state := d.online[id]
	if !now.Before(state.expires) || state.proof == "" {
		return presence{}, http.StatusNotFound
	}
	if state.used || state.request != "" {
		return presence{}, http.StatusConflict
	}
	if len(d.logins) >= 1024 || !d.allowLimited(now, "link-device:"+id, 4*time.Second, 12) {
		return presence{}, http.StatusTooManyRequests
	}
	d.logins[sha256.Sum256([]byte(token))] = login{device: id, expires: now.Add(2 * time.Minute)}
	return state, http.StatusOK
}

func (d *Directory) linkConnection(w http.ResponseWriter, r *http.Request, token, path string) {
	if !d.automatic || !rendezvous.ValidToken(token, 32) {
		http.NotFound(w, r)
		return
	}
	resource, requestID, nested := strings.Cut(path, "/")
	if resource != "connections" {
		http.NotFound(w, r)
		return
	}
	session := sha256.Sum256([]byte(token))
	d.mu.Lock()
	state := d.logins[session]
	valid := state.device != "" && d.now().Before(state.expires)
	d.mu.Unlock()
	if !valid {
		http.NotFound(w, r)
		return
	}
	d.deviceConnection(w, r, session, state.device, requestID, nested)
}
