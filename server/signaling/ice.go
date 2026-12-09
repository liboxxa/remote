package signaling

import (
	"crypto/hmac"
	"crypto/sha1" // Coturn REST 认证协议规定使用 HMAC-SHA1。
	"encoding/base64"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/liboxxa/romate/internal/rendezvous"
)

type ICE struct {
	stun, turn []string
	secret     string
}

func NewICE(stun, turn, secret string) (ICE, error) {
	var result ICE
	for _, field := range strings.Fields(stun) {
		if !strings.HasPrefix(field, "stun:") || len(field) <= 5 {
			return ICE{}, errors.New("STUN URLs must use stun:host[:port]")
		}
		result.stun = append(result.stun, field)
	}
	for _, field := range strings.Fields(turn) {
		if (!strings.HasPrefix(field, "turn:") && !strings.HasPrefix(field, "turns:")) ||
			len(strings.SplitN(field, ":", 2)[1]) == 0 {
			return ICE{}, errors.New("TURN URLs must use turn: or turns:")
		}
		result.turn = append(result.turn, field)
	}
	if len(result.stun)+len(result.turn) > 8 {
		return ICE{}, errors.New("at most eight ICE URLs are supported")
	}
	if (len(result.turn) > 0 && !rendezvous.ValidToken(secret, 32)) ||
		(len(result.turn) == 0 && secret != "") {
		return ICE{}, errors.New("TURN URLs and a 32-byte base64url Coturn REST secret must be configured together")
	}
	result.secret = secret
	return result, nil
}

func (i ICE) config(client string, expiration time.Time) rendezvous.Configuration {
	config := rendezvous.Configuration{Servers: []rendezvous.ICEServer{}}
	if len(i.stun) > 0 {
		config.Servers = append(config.Servers, rendezvous.ICEServer{URLs: i.stun})
	}
	if len(i.turn) > 0 {
		username := strconv.FormatInt(expiration.Unix(), 10) + ":" + client
		signer := hmac.New(sha1.New, []byte(i.secret))
		_, _ = signer.Write([]byte(username))
		password := base64.StdEncoding.EncodeToString(signer.Sum(nil))
		config.Servers = append(config.Servers, rendezvous.ICEServer{
			URLs: i.turn, Username: username, Credential: password,
		})
	}
	return config
}
