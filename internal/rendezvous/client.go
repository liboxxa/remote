package rendezvous

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

type Client struct {
	Origin string
	HTTP   *http.Client
}

type StatusError struct {
	Method string
	Code   int
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("signaling %s returned HTTP %d", e.Method, e.Code)
}

const PresencePath = "/v1/host/presence/"

const HostDashboardPath = "/v1/host/dashboard"
const HostEnrollmentPath = "/v1/host/enroll"
const LinkPath = "/v1/link"

type DashboardDevice struct {
	Code   string `json:"code"`
	Name   string `json:"name"`
	Online bool   `json:"online"`
}

type HostDashboard struct {
	Code    string            `json:"code"`
	Devices []DashboardDevice `json:"devices"`
}

type DeviceLink struct {
	Code  string `json:"code"`
	ID    string `json:"id"`
	Lease string `json:"lease"`
	Proof string `json:"proof"`
	Token string `json:"token"`
}

func (c Client) LookupDevice(ctx context.Context, code string) (DeviceLink, error) {
	var link DeviceLink
	body, err := json.Marshal(map[string]string{"code": code})
	if err != nil {
		return link, err
	}
	raw, _, err := c.send(ctx, http.MethodPost, LinkPath, "", "application/json", body, http.StatusOK)
	if err != nil {
		return link, err
	}
	err = json.Unmarshal(raw, &link)
	if err == nil && (link.Code != code || !ValidToken(link.ID, 16) || !ValidToken(link.Lease, 16) ||
		!ValidToken(link.Token, 32) || len(link.Proof) > MaxDirectoryProof) {
		err = errors.New("invalid device link")
	}
	return link, err
}

func (c Client) RequestDeviceLink(ctx context.Context, link DeviceLink, id, proof string) (bool, error) {
	queue := LinkPath + "/connections"
	body, err := json.Marshal(map[string]string{"id": id, "lease": link.Lease, "proof": proof})
	if err != nil {
		return false, err
	}
	if _, _, err := c.send(ctx, http.MethodPost, queue, link.Token, "application/json", body, http.StatusCreated); err != nil {
		return false, err
	}
	path := queue + "/" + id
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		_, _, _ = c.send(cleanup, http.MethodDelete, path, link.Token, "", nil, http.StatusNoContent)
	}()
	for {
		raw, status, err := c.send(ctx, http.MethodGet, path, link.Token, "", nil, http.StatusOK, http.StatusNoContent)
		if err != nil {
			return false, err
		}
		if status == http.StatusOK {
			var decision DirectoryDecision
			err := json.Unmarshal(raw, &decision)
			return decision.Ready, err
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(350 * time.Millisecond):
		}
	}
}

func (c Client) EnrollHost(ctx context.Context, token string) error {
	_, _, err := c.send(ctx, http.MethodPut, HostEnrollmentPath, token, "", nil, http.StatusNoContent)
	return err
}

func (c Client) Dashboard(ctx context.Context, token string) (HostDashboard, error) {
	var result HostDashboard
	raw, _, err := c.send(ctx, http.MethodGet, HostDashboardPath, token, "", nil, http.StatusOK)
	if err != nil {
		return result, err
	}
	err = json.Unmarshal(raw, &result)
	return result, err
}

func SplitDeviceToken(token string) (id, secret string, valid bool) {
	id, secret, separated := strings.Cut(token, ".")
	return id, secret, separated && ValidToken(id, 16) && ValidToken(secret, 32)
}

func (c Client) Presence(ctx context.Context, token, lease, proof string, online bool) error {
	method := http.MethodPut
	var body []byte
	if !online {
		method = http.MethodDelete
	} else if proof != "" {
		var err error
		body, err = json.Marshal(DirectoryPublication{Proof: proof})
		if err != nil {
			return err
		}
	}
	_, _, err := c.send(ctx, method, PresencePath+lease, token, "application/json", body, http.StatusNoContent)
	return err
}

func (c Client) DirectoryRequest(ctx context.Context, token, lease string) (DirectoryRequest, error) {
	raw, code, err := c.send(ctx, http.MethodGet, HostConnectionPath+lease, token, "", nil,
		http.StatusOK, http.StatusNoContent)
	var request DirectoryRequest
	if err != nil || code == http.StatusNoContent {
		return request, err
	}
	if err := json.Unmarshal(raw, &request); err != nil {
		return request, err
	}
	if !ValidToken(request.ID, 16) || len(request.Proof) == 0 || len(request.Proof) > MaxDirectoryProof {
		return DirectoryRequest{}, errors.New("invalid directory request")
	}
	return request, nil
}

func (c Client) DirectoryDecide(ctx context.Context, token, lease, id string, ready bool) error {
	body, err := json.Marshal(DirectoryDecision{Ready: ready})
	if err != nil {
		return err
	}
	_, _, err = c.send(ctx, http.MethodPut, HostConnectionPath+lease+"/"+id, token, "application/json", body,
		http.StatusNoContent)
	return err
}

func (c Client) Register(ctx context.Context, id, enrollment string, credentials Registration) error {
	encoded, err := json.Marshal(credentials)
	if err != nil {
		return err
	}
	_, _, err = c.request(ctx, http.MethodPut, id, "", enrollment, "application/json", encoded, http.StatusCreated)
	return err
}

func (c Client) Candidates(ctx context.Context, id, token string) (Configuration, error) {
	data, _, err := c.exchange(ctx, http.MethodGet, id, ICE, token, "", nil, http.StatusOK)
	if err != nil {
		return Configuration{}, err
	}
	var config Configuration
	err = json.Unmarshal(data, &config)
	return config, err
}

func (c Client) Publish(ctx context.Context, id, direction, token string, box []byte) error {
	_, _, err := c.exchange(ctx, http.MethodPut, id, direction, token, Binary, box, http.StatusNoContent)
	return err
}

func (c Client) SetRestartLease(ctx context.Context, id, token string, active bool) error {
	if !active {
		_, _, err := c.request(ctx, http.MethodDelete, id, RestartLease, token, "", nil, http.StatusNoContent)
		return err
	}
	_, _, err := c.exchange(ctx, http.MethodPut, id, RestartLease, token, "", nil, http.StatusNoContent)
	return err
}

func (c Client) PollRestart(ctx context.Context, id, direction, token string) ([]byte, error) {
	body, _, err := c.request(ctx, http.MethodGet, id, direction, token, "", nil, http.StatusOK, http.StatusNoContent)
	return body, err
}

func (c Client) Await(ctx context.Context, id, direction, token string) ([]byte, error) {
	for {
		body, status, err := c.exchange(ctx, http.MethodGet, id, direction, token, "", nil,
			http.StatusOK, http.StatusNoContent)
		if err != nil {
			return nil, err
		}
		if status == http.StatusOK {
			return body, nil
		}
		timer := time.NewTimer(250 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

// Only retry repeatable exchanges. A published SDP must reuse its exact sealed
// bytes, otherwise the same room and round reject it as a conflicting message.
func (c Client) exchange(ctx context.Context, method, id, suffix, token, content string, body []byte,
	accepted ...int) ([]byte, int, error) {
	// During an ICE restart the previous path has already failed. Keep the
	// original round and ciphertext while the replacement network comes up.
	// Bound retries by both the caller's deadline and a finite attempt count.
	attempts := 3
	if _, _, restart := ParseRestartDirection(suffix); restart || suffix == RestartLease {
		attempts = 26
	}
	if c.HTTP.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, c.HTTP.Timeout)
		defer cancel()
	}
	for attempt := 1; ; attempt++ {
		data, status, err := c.request(ctx, method, id, suffix, token, content, body, accepted...)
		if err == nil || attempt >= attempts || !TemporaryExchangeError(err) {
			return data, status, err
		}
		select {
		case <-ctx.Done():
			return nil, 0, ctx.Err()
		case <-time.After(time.Duration(min(attempt, 2)) * 250 * time.Millisecond):
		}
	}
}

// TemporaryExchangeError identifies retryable transport failures for a
// repeatable exchange. The caller must still enforce its own context deadline.
func TemporaryExchangeError(err error) bool {
	if errors.Is(err, context.Canceled) {
		return false
	}
	var status *StatusError
	if errors.As(err, &status) {
		switch status.Code {
		case http.StatusRequestTimeout, http.StatusInternalServerError, http.StatusBadGateway,
			http.StatusServiceUnavailable, http.StatusGatewayTimeout:
			return true
		}
		return false
	}
	var op *net.OpError
	var network net.Error
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.As(err, &op) || (errors.As(err, &network) && network.Timeout())
}

func (c Client) request(ctx context.Context, method, id, suffix, token, content string, body []byte,
	accepted ...int) ([]byte, int, error) {
	target := Path + id
	if suffix != "" {
		target += "/" + suffix
	}
	return c.send(ctx, method, target, token, content, body, accepted...)
}

func (c Client) send(ctx context.Context, method, path, token, content string, body []byte,
	accepted ...int) ([]byte, int, error) {
	request, err := http.NewRequestWithContext(ctx, method, c.Origin+path, bytes.NewReader(body))
	if err != nil {
		return nil, 0, err
	}
	request.Header.Set("Authorization", "Bearer "+token)
	if content != "" {
		request.Header.Set("Content-Type", content)
	}
	// 复制客户端配置，确保用例或部署方的默认行为不会转发凭据。
	client := *c.HTTP
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := client.Do(request)
	if err != nil {
		return nil, 0, err
	}
	defer response.Body.Close()
	for _, expected := range accepted {
		if response.StatusCode == expected {
			data, err := io.ReadAll(io.LimitReader(response.Body, MaxBox+1))
			if len(data) > MaxBox {
				return nil, response.StatusCode, errors.New("signaling response exceeds maximum size")
			}
			return data, response.StatusCode, err
		}
	}
	return nil, response.StatusCode, &StatusError{Method: method, Code: response.StatusCode}
}
