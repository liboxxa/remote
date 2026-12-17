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

func TestRestartSurvivesSeveralMissedReplies(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
		defer cancel()
		var puts, gets int
		transport := signalTransport(func(r *http.Request) (*http.Response, error) {
			if r.Method == http.MethodPut {
				defer r.Body.Close()
				box, _ := io.ReadAll(r.Body)
				if string(box) != "same sealed offer" {
					t.Fatal("retry replaced an offer that may have already reached the host")
				}
				puts++
				if puts <= 4 {
					return nil, io.EOF
				}
				return signalResponse(204, ""), nil
			}
			gets++
			if gets <= 5 {
				return signalResponse(408, ""), nil
			}
			return signalResponse(200, "sealed answer"), nil
		})
		client := Client{Origin: "https://fixture.invalid", HTTP: &http.Client{Transport: transport}}
		if err := client.Publish(ctx, "room", RestartDirection(1, Offer), "guest", []byte("same sealed offer")); err != nil {
			t.Fatal(err)
		}
		got, err := client.Await(ctx, "room", RestartDirection(1, Answer), "guest")
		if err != nil || string(got) != "sealed answer" || puts != 5 || gets != 6 {
			t.Fatalf("restart attempts: PUT %d GET %d err=%v", puts, gets, err)
		}
	})
}

func TestRestartRetryCannotExtendApprovalOrOverrideDenial(t *testing.T) {
	for _, status := range []int{401, 409, 503} {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			calls := 0
			transport := signalTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				return signalResponse(status, ""), nil
			})
			client := Client{Origin: "https://fixture.invalid", HTTP: &http.Client{Transport: transport}}
			_, err := client.Await(ctx, "room", RestartDirection(1, Answer), "guest")
			if err == nil || (status < 500 && calls != 1) ||
				(status == 503 && (!errors.Is(err, context.DeadlineExceeded) || calls > 9)) {
				t.Fatalf("status=%d attempts=%d err=%v", status, calls, err)
			}
		})
	}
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
