package signaling

import (
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"net"
	"net/netip"
	"regexp"
	"sync"
	"time"

	"github.com/liboxxa/romate/internal/rendezvous"
	bolt "go.etcd.io/bbolt"
	"golang.org/x/crypto/argon2"
	"golang.org/x/time/rate"
)

const (
	loginTTL    = 8 * time.Hour
	presenceTTL = 45 * time.Second
)

var usernamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{2,31}$`)

type Directory struct {
	db       *bolt.DB
	now      func() time.Time
	signup   [32]byte
	workers  chan struct{}
	mu       sync.Mutex
	logins   map[[32]byte]login
	limits   map[string]attempts
	online   map[string]presence
	requests map[string]directoryRequest
}

type login struct {
	user    string
	expires time.Time
}

type attempts struct {
	limit *rate.Limiter
	last  time.Time
}

type presence struct {
	lease   string
	expires time.Time
	proof   string
	request string
	used    bool
	wake    chan struct{}
}

func OpenDirectory(path, signup string) (*Directory, error) {
	if signup != "" && !rendezvous.ValidToken(signup, 32) {
		return nil, errors.New("signup must be a 32-byte unpadded base64url token")
	}
	db, err := openDirectoryDB(path)
	if err != nil {
		return nil, err
	}
	d := &Directory{db: db, now: time.Now, workers: make(chan struct{}, 4), logins: make(map[[32]byte]login),
		limits: make(map[string]attempts), online: make(map[string]presence), requests: make(map[string]directoryRequest)}
	if signup != "" {
		d.signup = sha256.Sum256([]byte(signup))
	}
	return d, nil
}

func (d *Directory) Close() error {
	return d.db.Close()
}

func (d *Directory) sweep() {
	now := d.now()
	d.mu.Lock()
	defer d.mu.Unlock()
	for key, value := range d.logins {
		if !now.Before(value.expires) {
			delete(d.logins, key)
		}
	}
	for key, value := range d.limits {
		if now.Sub(value.last) >= 10*time.Minute {
			delete(d.limits, key)
		}
	}
	for id, value := range d.online {
		if !now.Before(value.expires) {
			d.removePresence(id, value)
		}
	}
	for id, value := range d.requests {
		if !now.Before(value.expires) || !now.Before(d.logins[value.session].expires) {
			d.discardRequest(id, value)
		}
	}
}

func passwordHash(password string, salt [16]byte) [32]byte {
	secret := []byte(password)
	defer clear(secret)
	raw := argon2.IDKey(secret, salt[:], 2, 19*1024, 1, 32)
	defer clear(raw)
	return [32]byte(raw)
}

func newPassword(password string) (passwordRecord, error) {
	var record passwordRecord
	if _, err := rand.Read(record.Salt[:]); err != nil {
		return record, err
	}
	record.Hash = passwordHash(password, record.Salt)
	return record, nil
}

func addressGroup(remote string) string {
	ip, _, _ := net.SplitHostPort(remote)
	parsed, err := netip.ParseAddr(ip)
	if err != nil {
		return "unknown"
	}
	parsed = parsed.Unmap().WithZone("")
	if parsed.Is6() {
		return netip.PrefixFrom(parsed, 64).Masked().String()
	}
	return parsed.String()
}

func (d *Directory) allowAttempt(remote, user string) bool {
	now := d.now()
	d.mu.Lock()
	defer d.mu.Unlock()
	allow := func(key string, interval time.Duration, burst int) bool {
		value, ok := d.limits[key]
		if !ok {
			if len(d.limits) >= 8192 {
				return false
			}
			value.limit = rate.NewLimiter(rate.Every(interval), burst)
		}
		value.last = now
		d.limits[key] = value
		return value.limit.AllowN(now, 1)
	}
	return allow("ip:"+addressGroup(remote), 4*time.Second, 16) && allow("user:"+user, 15*time.Second, 8)
}

func (d *Directory) startLogin(user string) (string, error) {
	token, err := rendezvous.RandomToken(32)
	if err != nil {
		return "", err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.logins) >= 2048 {
		return "", errLimit
	}
	d.logins[sha256.Sum256([]byte(token))] = login{user, d.now().Add(loginTTL)}
	return token, nil
}

func (d *Directory) operator(token string) string {
	if !rendezvous.ValidToken(token, 32) {
		return ""
	}
	key := sha256.Sum256([]byte(token))
	d.mu.Lock()
	defer d.mu.Unlock()
	state := d.logins[key]
	if d.now().Before(state.expires) {
		return state.user
	}
	delete(d.logins, key)
	return ""
}
