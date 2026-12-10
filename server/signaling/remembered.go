package signaling

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"time"

	"github.com/liboxxa/romate/internal/rendezvous"
	bolt "go.etcd.io/bbolt"
)

const (
	rememberedTTL = 30 * 24 * time.Hour
	challengeTTL  = time.Minute
)

var (
	rememberedBucket = []byte("remembered-v1")
	rememberedIndex  = []byte("remembered-index-v1")
)

type rememberedLogin struct {
	User       string
	Controller string
	Expires    time.Time
}

type loginChallenge struct {
	nonce   string
	expires time.Time
}

type accountTokens struct {
	Token      string `json:"token"`
	Remembered string `json:"remembered,omitempty"`
}

func (d *Directory) startAccountLogin(user, controller string) (accountTokens, error) {
	token, err := rendezvous.RandomToken(32)
	if err != nil {
		return accountTokens{}, err
	}
	tokens := accountTokens{Token: token}
	var key [32]byte
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.logins) >= 2048 {
		return accountTokens{}, errLimit
	}
	now := d.now()
	if controller != "" {
		remembered, err := rendezvous.RandomToken(32)
		if err != nil {
			return accountTokens{}, err
		}
		key = sha256.Sum256([]byte(remembered))
		previous, err := d.saveRemembered(key, rememberedLogin{User: user, Controller: controller, Expires: now.Add(rememberedTTL)})
		if err != nil {
			return accountTokens{}, err
		}
		d.dropRenewedSessions(previous)
		delete(d.challenges, previous)
		tokens.Remembered = remembered
	}
	d.logins[sha256.Sum256([]byte(token))] = login{user: user, expires: now.Add(loginTTL), remembered: key}
	return tokens, nil
}

func (d *Directory) saveRemembered(key [32]byte, record rememberedLogin) ([32]byte, error) {
	var previous [32]byte
	encoded, err := json.Marshal(record)
	if err != nil {
		return previous, err
	}
	err = d.db.Update(func(tx *bolt.Tx) error {
		records, index := tx.Bucket(rememberedBucket), tx.Bucket(rememberedIndex)
		entry := rememberedIndexKey(record)
		copy(previous[:], index.Get(entry))
		if previous == [32]byte{} && records.Stats().KeyN >= 8192 {
			cursor := records.Cursor()
			now := d.now()
			for hash, raw := cursor.First(); hash != nil; hash, raw = cursor.Next() {
				stale := rememberedLogin{}
				if json.Unmarshal(raw, &stale) != nil || now.Before(stale.Expires) {
					continue
				}
				if err := dropRememberedIndex(index, hash, stale); err != nil {
					return err
				}
				if err := cursor.Delete(); err != nil {
					return err
				}
				break
			}
			if records.Stats().KeyN >= 8192 {
				return errLimit
			}
		}
		if previous != [32]byte{} && previous != key {
			if err := records.Delete(previous[:]); err != nil {
				return err
			}
		}
		if err := records.Put(key[:], encoded); err != nil {
			return err
		}
		return index.Put(entry, key[:])
	})
	return previous, err
}

func rememberedIndexKey(record rememberedLogin) []byte {
	return []byte(record.User + ":" + record.Controller)
}

func dropRememberedIndex(index *bolt.Bucket, key []byte, record rememberedLogin) error {
	entry := rememberedIndexKey(record)
	if bytes.Equal(index.Get(entry), key) {
		return index.Delete(entry)
	}
	return nil
}

func (d *Directory) readRemembered(key [32]byte) (rememberedLogin, error) {
	var record rememberedLogin
	err := d.db.View(func(tx *bolt.Tx) error {
		raw := tx.Bucket(rememberedBucket).Get(key[:])
		if raw == nil {
			return errMissing
		}
		return json.Unmarshal(raw, &record)
	})
	return record, err
}

// The pending challenge and rotation of account sessions share the directory lock.
func (d *Directory) refreshAccount(w http.ResponseWriter, r *http.Request, token string, challengeOnly bool) {
	if !method(w, r, http.MethodPost) {
		return
	}
	if !rendezvous.ValidToken(token, 32) {
		http.Error(w, "invalid remembered credentials", http.StatusUnauthorized)
		return
	}
	var request struct {
		Proof string `json:"proof"`
	}
	if !challengeOnly && !decodeJSON(w, r, &request, 512) {
		return
	}
	key := sha256.Sum256([]byte(token))
	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.now()
	record, err := d.readRemembered(key)
	if err != nil || !now.Before(record.Expires) {
		http.Error(w, "invalid remembered credentials", http.StatusUnauthorized)
		return
	}
	challenge := d.challenges[key]
	if challengeOnly {
		if !now.Before(challenge.expires) {
			if len(d.challenges) >= 2048 {
				http.Error(w, "refresh busy", http.StatusServiceUnavailable)
				return
			}
			nonce, err := rendezvous.RandomToken(16)
			if err != nil {
				http.Error(w, "refresh unavailable", http.StatusServiceUnavailable)
				return
			}
			challenge = loginChallenge{nonce: nonce, expires: now.Add(challengeTTL)}
			if d.challenges == nil {
				d.challenges = make(map[[32]byte]loginChallenge)
			}
			d.challenges[key] = challenge
		}
		replyJSON(w, http.StatusOK, map[string]string{"challenge": challenge.nonce})
		return
	}
	if !now.Before(challenge.expires) {
		http.Error(w, "invalid refresh challenge", http.StatusUnauthorized)
		return
	}
	signer, intent, err := rendezvous.VerifyDevice(request.Proof, "account-refresh", "remembered",
		challenge.nonce, hex.EncodeToString(key[:]))
	if err != nil || signer != record.Controller || intent != "login" {
		http.Error(w, "invalid refresh proof", http.StatusUnauthorized)
		return
	}
	access, err := rendezvous.RandomToken(32)
	if err != nil {
		http.Error(w, "refresh unavailable", http.StatusServiceUnavailable)
		return
	}
	if len(d.logins) >= 2048 {
		http.Error(w, "refresh busy", http.StatusServiceUnavailable)
		return
	}
	record.Expires = now.Add(rememberedTTL)
	if _, err := d.saveRemembered(key, record); err != nil {
		http.Error(w, "refresh unavailable", http.StatusServiceUnavailable)
		return
	}
	d.dropRenewedSessions(key)
	delete(d.challenges, key)
	d.logins[sha256.Sum256([]byte(access))] = login{user: record.User, expires: now.Add(loginTTL), remembered: key}
	replyJSON(w, http.StatusOK, accountTokens{Token: access})
}

func (d *Directory) dropRenewedSessions(key [32]byte) {
	if key == [32]byte{} {
		return
	}
	for access, state := range d.logins {
		if state.remembered == key {
			delete(d.logins, access)
		}
	}
}

func (d *Directory) endLogin(access [32]byte) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	state, ok := d.logins[access]
	if !ok || !d.now().Before(state.expires) {
		return errMissing
	}
	key := state.remembered
	if key != [32]byte{} {
		if err := d.db.Update(func(tx *bolt.Tx) error {
			records := tx.Bucket(rememberedBucket)
			var record rememberedLogin
			if raw := records.Get(key[:]); raw != nil {
				if err := json.Unmarshal(raw, &record); err != nil {
					return err
				}
				if err := dropRememberedIndex(tx.Bucket(rememberedIndex), key[:], record); err != nil {
					return err
				}
			}
			return records.Delete(key[:])
		}); err != nil {
			return err
		}
		delete(d.challenges, key)
		d.dropRenewedSessions(key)
	}
	delete(d.logins, access)
	return nil
}
