package rendezvous

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"
)

type signalTransport func(*http.Request) (*http.Response, error)

func (s signalTransport) RoundTrip(r *http.Request) (*http.Response, error) { return s(r) }

func signalResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}
}

func TestSignalRetryPreservesRestartPacket(t *testing.T) {
	invite, err := NewInvitation()
	if err != nil {
		t.Fatal(err)
	}
	direction := RestartDirection(1, Offer)
	box, err := invite.Seal(direction, "v=0\r\n")
	if err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		calls := 0
		transport := signalTransport(func(r *http.Request) (*http.Response, error) {
			defer r.Body.Close()
			packet, err := io.ReadAll(r.Body)
			if err != nil || r.URL.Path != Path+invite.ID+"/"+direction || r.Method != http.MethodPut ||
				r.Header.Get("Authorization") != "Bearer guest" || !bytes.Equal(packet, box) {
				t.Fatal("retry changed the approved exchange")
			}
			calls++
			if calls == 1 {
				return nil, io.EOF // The server stored the offer, but the reply was lost.
			}
			return signalResponse(http.StatusNoContent, ""), nil
		})
		client := Client{Origin: "https://fixture.invalid", HTTP: &http.Client{Transport: transport}}
		if err := client.Publish(t.Context(), invite.ID, direction, "guest", box); err != nil || calls != 2 {
			t.Fatalf("publish attempts=%d err=%v", calls, err)
		}
	})
}

func TestSignalRetryDiscardsPartialResponse(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		calls := 0
		transport := signalTransport(func(r *http.Request) (*http.Response, error) {
			calls++
			switch calls {
			case 1:
				return signalResponse(http.StatusServiceUnavailable, ""), nil
			case 2:
				partial := signalResponse(http.StatusOK, "")
				partial.Body = io.NopCloser(io.MultiReader(strings.NewReader("partial"), iotest.ErrReader(io.ErrUnexpectedEOF)))
				return partial, nil
			default:
				return signalResponse(http.StatusOK, "complete"), nil
			}
		})
		client := Client{Origin: "https://fixture.invalid", HTTP: &http.Client{Transport: transport}}
		got, err := client.Await(t.Context(), "room", Answer, "guest")
		if err != nil || string(got) != "complete" || calls != 3 {
			t.Fatalf("await attempts=%d response=%q err=%v", calls, got, err)
		}
	})
}

func TestSignalRetryBounds(t *testing.T) {
	for _, tc := range []struct {
		name              string
		status, wantCalls int
		timeout           time.Duration
	}{
		{"temporary failure", 503, 3, 0},
		{"unauthorized", 401, 1, 0},
		{"conflict", 409, 1, 0},
		{"redirect", 307, 1, 0},
		{"oversize", 200, 1, 0},
		{"deadline during backoff", 502, 1, 50 * time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				calls := 0
				transport := signalTransport(func(r *http.Request) (*http.Response, error) {
					calls++
					return signalResponse(tc.status, strings.Repeat("x", MaxBox+1)), nil
				})
				client := Client{Origin: "https://fixture.invalid", HTTP: &http.Client{Transport: transport, Timeout: tc.timeout}}
				_, err := client.Await(t.Context(), "room", Answer, "guest")
				if err == nil || calls != tc.wantCalls || (tc.timeout > 0 && !errors.Is(err, context.DeadlineExceeded)) {
					t.Fatalf("await attempts=%d err=%v", calls, err)
				}
			})
		})
	}
}

func TestSignalRetryStopsOnCancellationAndSkipsRegistration(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		calls := 0
		transport := signalTransport(func(r *http.Request) (*http.Response, error) {
			calls++
			if r.Body != nil {
				r.Body.Close()
			}
			return signalResponse(http.StatusBadGateway, ""), nil
		})
		client := Client{Origin: "https://fixture.invalid", HTTP: &http.Client{Transport: transport}}
		if err := client.Register(t.Context(), "room", "owner", Registration{}); err == nil || calls != 1 {
			t.Fatalf("registration attempts=%d err=%v", calls, err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		time.AfterFunc(10*time.Millisecond, cancel)
		if _, err := client.Candidates(ctx, "room", "guest"); !errors.Is(err, context.Canceled) || calls != 2 {
			t.Fatalf("total attempts=%d err=%v", calls, err)
		}
	})
}
