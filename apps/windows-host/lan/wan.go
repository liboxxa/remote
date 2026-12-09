package main

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/liboxxa/romate/internal/rendezvous"
	"github.com/pion/webrtc/v4"
)

const declinedAnswer = "ROMATE2:DECLINED"

func runWAN(parent context.Context, endpoint, ca string, source videoSource, pattern, enableControl bool,
	device *hostDevice, commands <-chan string) error {
	origin, err := rendezvous.Origin(endpoint)
	if err != nil {
		return err
	}
	enrollment := os.Getenv("ROMATE_ENROLLMENT_TOKEN")
	if !rendezvous.ValidToken(enrollment, 32) {
		return errors.New("ROMATE_ENROLLMENT_TOKEN must contain the signaling service enrollment token")
	}
	httpClient, pin, err := signalingClient(ca)
	if err != nil {
		return err
	}
	defer httpClient.CloseIdleConnections()
	client := rendezvous.Client{Origin: origin, HTTP: httpClient}

	lifetime, stop := context.WithCancel(parent)
	defer stop()
	invitation, err := rendezvous.NewInvitation()
	if err != nil {
		return err
	}
	host, err := rendezvous.RandomToken(32)
	if err != nil {
		return err
	}
	guest, err := invitation.GuestToken()
	if err != nil {
		return err
	}
	exchange, cancel := context.WithTimeout(lifetime, rendezvous.TTL)
	defer cancel()
	if err := client.Register(exchange, invitation.ID, enrollment,
		rendezvous.Registration{Host: host, Guest: guest}); err != nil {
		return err
	}
	config, err := client.Candidates(exchange, invitation.ID, host)
	if err != nil {
		return err
	}

	announce(pattern)
	fmt.Println("Copy this one-use signaling invitation directly to the controller. Expires in three minutes.")
	code := invitation.Code(origin, pin)
	if device != nil {
		code = "romate3" + strings.TrimPrefix(code, "romate2") + " " + device.id + " " + device.mode
	}
	fmt.Println(code)

	box, err := client.Await(exchange, invitation.ID, rendezvous.Offer, host)
	if err != nil {
		return err
	}
	description, err := invitation.Open(rendezvous.Offer, box)
	if err != nil {
		return err
	}
	var controllerID string
	peerLabel := "encrypted signaling"
	digest := sha256.Sum256([]byte(description))
	if device != nil {
		controllerID, description, err = rendezvous.VerifyDevice(description, rendezvous.Offer,
			device.mode, invitation.ID, device.id)
		if err != nil {
			return err
		}
		known, err := device.knows(controllerID)
		if err != nil {
			return err
		}
		if !known && device.mode != "pair" {
			return publishDecline(exchange, client, invitation, host)
		}
		peerLabel = "bound controller " + controllerID
		if !known {
			peerLabel = "new controller (will be bound on approval) " + controllerID
		}
		digest = rendezvous.DeviceTranscript(rendezvous.Offer, device.mode, invitation.ID,
			controllerID, device.id, description)
	}
	factory, approved := approveSession(exchange, peerLabel, hex.EncodeToString(digest[:4]), enableControl, commands)
	if !approved {
		if exchange.Err() != nil {
			return exchange.Err()
		}
		return publishDecline(exchange, client, invitation, host)
	}

	peer, err := newWANPeer(config)
	if err != nil {
		return err
	}
	answer, closed, err := prepareSessionWithPeer(exchange, lifetime, stop, peer, source, description, factory)
	if err != nil {
		return err
	}
	defer func() {
		stop()
		<-closed
	}()
	if device != nil {
		answer, err = rendezvous.SignDevice(device.key, "answer/"+rendezvous.SHA256Hex([]byte(description)),
			device.mode, invitation.ID, controllerID, answer)
		if err != nil {
			return err
		}
		if device.mode == "pair" {
			if err := device.bind(controllerID); err != nil {
				return err
			}
		} else {
			known, err := device.knows(controllerID)
			if err != nil {
				return err
			}
			if !known {
				return publishDecline(exchange, client, invitation, host)
			}
		}
	}
	reply, err := invitation.Seal(rendezvous.Answer, answer)
	if err != nil {
		return err
	}
	if err := client.Publish(exchange, invitation.ID, rendezvous.Answer, host, reply); err != nil {
		return err
	}
	cancel()
	<-closed
	return nil
}

func publishDecline(ctx context.Context, client rendezvous.Client, invitation rendezvous.Invitation, host string) error {
	reply, err := invitation.Seal(rendezvous.Answer, declinedAnswer)
	if err != nil {
		return err
	}
	return client.Publish(ctx, invitation.ID, rendezvous.Answer, host, reply)
}

func signalingClient(ca string) (*http.Client, string, error) {
	options := &tls.Config{MinVersion: tls.VersionTLS13}
	pin := "-"
	if ca != "" {
		raw, err := os.ReadFile(ca)
		if err != nil {
			return nil, "", err
		}
		block, rest := pem.Decode(raw)
		if block == nil || block.Type != "CERTIFICATE" || strings.TrimSpace(string(rest)) != "" {
			return nil, "", errors.New("-signal-ca must contain one PEM certificate")
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, "", err
		}
		options.RootCAs = x509.NewCertPool()
		options.RootCAs.AddCert(cert)
		digest := sha256.Sum256(cert.Raw)
		pin = hex.EncodeToString(digest[:])
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.TLSClientConfig = options
	return &http.Client{Timeout: 16 * time.Second, Transport: transport}, pin, nil
}

func newWANPeer(config rendezvous.Configuration) (*webrtc.PeerConnection, error) {
	var iceServers []webrtc.ICEServer
	for _, item := range config.Servers {
		iceServers = append(iceServers, webrtc.ICEServer{
			URLs: item.URLs, Username: item.Username, Credential: item.Credential,
		})
	}
	return newConfiguredWANPeer(iceServers)
}
