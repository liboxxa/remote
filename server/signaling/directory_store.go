package signaling

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"time"

	"github.com/liboxxa/romate/internal/rendezvous"
	bolt "go.etcd.io/bbolt"
)

var (
	accountsBucket  = []byte("accounts-v1")
	devicesBucket   = []byte("devices-v1")
	ownersBucket    = []byte("device-owners-v1")
	codesBucket     = []byte("device-codes-v1")
	automaticBucket = []byte("automatic-devices-v1")
	errExists       = errors.New("record already exists")
	errLimit        = errors.New("capacity reached")
	errMissing      = errors.New("device not found")
)

type passwordRecord struct {
	Salt [16]byte
	Hash [32]byte
}

type deviceRecord struct {
	Owner string
	Name  string
	Code  string
	Hash  [32]byte
}

type deviceSummary struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Code   string `json:"code"`
	Online bool   `json:"online"`
	Lease  string `json:"lease,omitempty"`
	Proof  string `json:"proof,omitempty"`
}

func openDirectoryDB(path string) (*bolt.DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	db, err := bolt.Open(path, 0600, &bolt.Options{Timeout: 2 * time.Second})
	if err != nil {
		return nil, err
	}
	if err := db.Update(func(tx *bolt.Tx) error {
		for _, name := range [][]byte{accountsBucket, devicesBucket, ownersBucket, codesBucket, automaticBucket, rememberedBucket, rememberedIndex} {
			if _, err := tx.CreateBucketIfNotExists(name); err != nil {
				return err
			}
		}
		devices := tx.Bucket(devicesBucket)
		var legacy []string
		if err := devices.ForEach(func(id, data []byte) error {
			var record deviceRecord
			if err := json.Unmarshal(data, &record); err != nil {
				return err
			}
			if record.Code == "" {
				legacy = append(legacy, string(id))
			}
			return nil
		}); err != nil {
			return err
		}
		for _, id := range legacy {
			var record deviceRecord
			if err := json.Unmarshal(devices.Get([]byte(id)), &record); err != nil {
				return err
			}
			if _, err := saveNewDeviceCode(tx, id, record); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

func saveNewDeviceCode(tx *bolt.Tx, id string, record deviceRecord) (string, error) {
	codes := tx.Bucket(codesBucket)
	for range 16 {
		number, err := rand.Int(rand.Reader, big.NewInt(900_000_000))
		if err != nil {
			return "", err
		}
		code := strconv.FormatInt(100_000_000+number.Int64(), 10)
		if codes.Get([]byte(code)) != nil {
			continue
		}
		record.Code = code
		data, err := json.Marshal(record)
		if err != nil {
			return "", err
		}
		if err := tx.Bucket(devicesBucket).Put([]byte(id), data); err != nil {
			return "", err
		}
		return code, codes.Put([]byte(code), []byte(id))
	}
	return "", errLimit
}

func (d *Directory) addAccount(user string, record passwordRecord) error {
	data, err := json.Marshal(record)
	if err != nil {
		return err
	}
	return d.db.Update(func(tx *bolt.Tx) error {
		accounts := tx.Bucket(accountsBucket)
		if accounts.Get([]byte(user)) != nil {
			return errExists
		}
		if accounts.Stats().KeyN >= 2000 {
			return errLimit
		}
		return accounts.Put([]byte(user), data)
	})
}

func (d *Directory) password(user string) (passwordRecord, error) {
	var record passwordRecord
	err := d.db.View(func(tx *bolt.Tx) error {
		data := tx.Bucket(accountsBucket).Get([]byte(user))
		if data == nil {
			return errMissing
		}
		return json.Unmarshal(data, &record)
	})
	return record, err
}

func (d *Directory) addDevice(user, name string) (deviceSummary, string, error) {
	id, err := rendezvous.RandomToken(16)
	if err != nil {
		return deviceSummary{}, "", err
	}
	secret, err := rendezvous.RandomToken(32)
	if err != nil {
		return deviceSummary{}, "", err
	}
	record := deviceRecord{Owner: user, Name: name, Hash: sha256.Sum256([]byte(secret))}
	var code string
	err = d.db.Update(func(tx *bolt.Tx) error {
		owners, err := tx.Bucket(ownersBucket).CreateBucketIfNotExists([]byte(user))
		if err != nil {
			return err
		}
		if owners.Stats().KeyN >= 32 {
			return errLimit
		}
		devices := tx.Bucket(devicesBucket)
		if devices.Get([]byte(id)) != nil {
			return errExists
		}
		code, err = saveNewDeviceCode(tx, id, record)
		if err != nil {
			return err
		}
		return owners.Put([]byte(id), []byte{1})
	})
	return deviceSummary{ID: id, Name: name, Code: code}, id + "." + secret, err
}

func (d *Directory) revokeDevice(user, id string) error {
	err := d.db.Update(func(tx *bolt.Tx) error {
		owners := tx.Bucket(ownersBucket).Bucket([]byte(user))
		if owners == nil || owners.Get([]byte(id)) == nil {
			return errMissing
		}
		if err := tx.Bucket(devicesBucket).Delete([]byte(id)); err != nil {
			return err
		}
		return owners.Delete([]byte(id))
	})
	if err == nil {
		d.mu.Lock()
		d.removePresence(id, d.online[id])
		for requestID, item := range d.requests {
			if item.device == id {
				delete(d.requests, requestID)
			}
		}
		d.mu.Unlock()
	}
	return err
}

func (d *Directory) listDevices(user string) ([]deviceSummary, error) {
	devices := make([]deviceSummary, 0)
	err := d.db.View(func(tx *bolt.Tx) error {
		owners := tx.Bucket(ownersBucket).Bucket([]byte(user))
		if owners == nil {
			return nil
		}
		return owners.ForEach(func(id, _ []byte) error {
			var record deviceRecord
			if err := json.Unmarshal(tx.Bucket(devicesBucket).Get(id), &record); err != nil {
				return err
			}
			devices = append(devices, deviceSummary{ID: string(id), Name: record.Name, Code: record.Code})
			return nil
		})
	})
	if err != nil {
		return nil, err
	}
	now := d.now()
	d.mu.Lock()
	for i := range devices {
		state := d.online[devices[i].ID]
		devices[i].Online = now.Before(state.expires)
		if devices[i].Online && !state.used && state.request == "" && state.proof != "" {
			devices[i].Lease, devices[i].Proof = state.lease, state.proof
		}
	}
	d.mu.Unlock()
	sort.SliceStable(devices, func(i, j int) bool { return devices[i].Name < devices[j].Name })
	return devices, nil
}

func (d *Directory) hostID(token string) (string, bool) {
	id, _, ok := d.authenticateHost(token)
	return id, ok
}

func (d *Directory) authenticateHost(token string) (string, deviceRecord, bool) {
	id, secret, valid := rendezvous.SplitDeviceToken(token)
	if !valid {
		return "", deviceRecord{}, false
	}
	var record deviceRecord
	err := d.db.View(func(tx *bolt.Tx) error {
		raw := tx.Bucket(devicesBucket).Get([]byte(id))
		if len(raw) == 0 {
			return errMissing
		}
		return json.Unmarshal(raw, &record)
	})
	return id, record, err == nil && matches(record.Hash, sha256.Sum256([]byte(secret)))
}

func (d *Directory) hasDevice(id string) bool {
	err := d.db.View(func(tx *bolt.Tx) error {
		if tx.Bucket(devicesBucket).Get([]byte(id)) == nil {
			return errMissing
		}
		return nil
	})
	return err == nil
}

func (d *Directory) ownsDevice(user, id string) bool {
	return d.db.View(func(tx *bolt.Tx) error {
		owner := tx.Bucket(ownersBucket).Bucket([]byte(user))
		if owner == nil || owner.Get([]byte(id)) == nil {
			return errMissing
		}
		return nil
	}) == nil
}
