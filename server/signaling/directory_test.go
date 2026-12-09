package signaling

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/liboxxa/romate/internal/rendezvous"
)

func TestAccountDirectoryIsolationAndPersistence(t *testing.T) {
	token := func(size int) string {
		value, err := rendezvous.RandomToken(size)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	path := filepath.Join(t.TempDir(), "directory.db")
	signup := token(32)
	var clock atomic.Int64
	clock.Store(time.Now().Unix())
	var directory *Directory
	var server *httptest.Server
	open := func(registration string) {
		t.Helper()
		var err error
		directory, err = OpenDirectory(path, registration)
		if err != nil {
			t.Fatal(err)
		}
		directory.now = func() time.Time { return time.Unix(clock.Load(), 0) }
		handler, err := New("", ICE{}, directory)
		if err != nil {
			t.Fatal(err)
		}
		server = httptest.NewTLSServer(handler)
	}
	closeDirectory := func() {
		if server != nil {
			server.Close()
			server = nil
		}
		if directory != nil {
			if err := directory.Close(); err != nil {
				t.Error(err)
			}
			directory = nil
		}
	}
	defer closeDirectory()
	open(signup)

	request := func(method, route, bearer, body string, status int, response any) {
		t.Helper()
		req, err := http.NewRequest(method, server.URL+route, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		result, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer result.Body.Close()
		if result.StatusCode != status {
			t.Fatalf("%s %s returned %d, expected %d", method, route, result.StatusCode, status)
		}
		if response != nil {
			if err := json.NewDecoder(result.Body).Decode(response); err != nil {
				t.Fatal(err)
			}
		}
	}
	credentials := func(user string) string {
		return `{"user":"` + user + `","password":"test-directory-password"}`
	}
	authenticate := func(method, user, signupToken string) string {
		t.Helper()
		var reply struct{ Token string }
		request("POST", "/v1/accounts/"+method, signupToken, credentials(user), 200, &reply)
		if !rendezvous.ValidToken(reply.Token, 32) {
			t.Fatal("invalid login session")
		}
		return reply.Token
	}
	request("POST", "/v1/accounts/signup", "", credentials("owner"), 403, nil)
	owner := authenticate("signup", "owner", signup)
	other := authenticate("signup", "other", signup)
	request("POST", "/v1/accounts/login", "", `{"user":"owner","password":"incorrect-password"}`, 401, nil)

	var registered struct {
		deviceSummary
		Token string
	}
	request("POST", "/v1/devices", owner, `{"name":"办公 Windows"}`, 201, &registered)
	if registered.ID == "" || registered.Token == "" || registered.Online {
		t.Fatal("expected an offline device and a scoped enrollment credential")
	}
	list := func(session string, online bool) {
		t.Helper()
		var result []deviceSummary
		request("GET", "/v1/devices", session, "", 200, &result)
		if len(result) != 1 || result[0].ID != registered.ID || result[0].Name != "办公 Windows" ||
			result[0].Online != online {
			t.Fatal("incorrect owner's device list")
		}
	}
	list(owner, false)
	var unrelated []deviceSummary
	request("GET", "/v1/devices", other, "", 200, &unrelated)
	if len(unrelated) != 0 {
		t.Fatal("a different account could see the host")
	}
	request("DELETE", "/v1/devices/"+registered.ID, other, "", 404, nil)
	request("GET", "/v1/devices", registered.Token, "", 401, nil)

	lease, newer := token(16), token(16)
	request("PUT", rendezvous.PresencePath+lease, registered.Token, "", 204, nil)
	request("PUT", rendezvous.PresencePath+newer, registered.Token, "", 204, nil)
	request("DELETE", rendezvous.PresencePath+lease, registered.Token, "", 204, nil)
	list(owner, true)
	clock.Add(int64(presenceTTL / time.Second))
	list(owner, false)

	client := rendezvous.Client{Origin: server.URL, HTTP: server.Client()}
	room := rendezvous.Registration{Host: token(32), Guest: token(32)}
	if err := client.Register(context.Background(), token(16), owner, room); err == nil {
		t.Fatal("operator token granted host registration")
	}
	if err := client.Register(context.Background(), token(16), registered.Token, room); err != nil {
		t.Fatal(err)
	}
	request("DELETE", "/v1/accounts/session", owner, "", 204, nil)
	request("GET", "/v1/devices", owner, "", 401, nil)
	clock.Add(int64(loginTTL / time.Second))
	request("GET", "/v1/devices", other, "", 401, nil)

	closeDirectory()
	open("")
	request("POST", "/v1/accounts/signup", signup, credentials("third"), 403, nil)
	owner = authenticate("login", "owner", "")
	list(owner, false)
	request("PUT", rendezvous.PresencePath+newer, registered.Token, "", 204, nil)
	list(owner, true)
	openRoom := token(16)
	client = rendezvous.Client{Origin: server.URL, HTTP: server.Client()}
	if err := client.Register(context.Background(), openRoom, registered.Token, room); err != nil {
		t.Fatal(err)
	}
	request("GET", rendezvous.Path+openRoom+"/ice", room.Guest, "", 200, nil)
	request("DELETE", "/v1/devices/"+registered.ID, owner, "", 204, nil)
	request("GET", rendezvous.Path+openRoom+"/ice", room.Guest, "", 404, nil)
	request("PUT", rendezvous.PresencePath+newer, registered.Token, "", 401, nil)
	raw, err := json.Marshal(room)
	if err != nil {
		t.Fatal(err)
	}
	request("PUT", rendezvous.Path+token(16), registered.Token, string(raw), 401, nil)
}

func TestOperatorLoginRateLimits(t *testing.T) {
	directory, err := OpenDirectory(filepath.Join(t.TempDir(), "rate.db"), "")
	if err != nil {
		t.Fatal(err)
	}
	defer directory.Close()
	for i := 0; i < 8; i++ {
		if !directory.allowAttempt("192.0.2.1:123", "owner") {
			t.Fatal("login burst was rejected prematurely")
		}
	}
	if directory.allowAttempt("198.51.100.1:456", "owner") {
		t.Fatal("login against the same user escaped the rate limit by changing IP")
	}
}
