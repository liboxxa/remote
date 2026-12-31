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
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/pion/webrtc/v4"

	"remote/internal/configenv"
	"remote/internal/rendezvous"
)

const declinedAnswer = "ROMATE2:DECLINED"

func runWAN(parent context.Context, endpoint, ca string, sources sessionSources, pattern, enableControl, directory bool,
	device *hostDevice, commands <-chan string, report hostEvents) error {
	origin, err := rendezvous.Origin(endpoint)
	if err != nil {
		return err
	}
	enrollment := configenv.Get("REMOTE_ENROLLMENT_TOKEN")
	deviceToken := configenv.Get("REMOTE_DEVICE_TOKEN")
	if device != nil && device.registration != "" {
		deviceToken = device.registration
	}
	if deviceToken != "" {
		if _, _, ok := rendezvous.SplitDeviceToken(deviceToken); !ok || device == nil {
			return errors.New("REMOTE_DEVICE_TOKEN must be a registered host credential, with -device-dir configured")
		}
		enrollment = deviceToken
	} else if !rendezvous.ValidToken(enrollment, 32) {
		return errors.New("REMOTE_ENROLLMENT_TOKEN must contain the signaling service enrollment token")
	}
	if directory && (deviceToken == "" || device.mode != rendezvous.DirectoryMode) {
		return errors.New("-directory requires a registered host credential and an existing device identity in bound mode")
	}
	httpClient, pin, err := signalingClient(ca, sources.proxy)
	if err != nil {
		return err
	}
	defer httpClient.CloseIdleConnections()
	client := rendezvous.Client{Origin: origin, HTTP: httpClient}
	if directory {
		if device.registration != "" {
			if err := enrollInstallation(parent, client, deviceToken, report); err != nil {
				return err
			}
		}
		return runDirectory(parent, client, deviceToken, device, sources, pattern, enableControl, commands, report)
	}
	if deviceToken != "" {
		lease, err := rendezvous.RandomToken(16)
		if err != nil {
			return err
		}
		release, err := maintainPresence(parent, client, deviceToken, lease, "")
		if err != nil {
			return err
		}
		defer release()
	}
	invitation, err := rendezvous.NewInvitation()
	if err != nil {
		return err
	}
	return runWANRoom(parent, client, enrollment, pin, invitation, "", device, sources, pattern, enableControl, commands, nil, nil, report)
}

func enrollInstallation(ctx context.Context, client rendezvous.Client, token string, report hostEvents) error {
	for ctx.Err() == nil {
		probe, finish := context.WithTimeout(ctx, 6*time.Second)
		err := client.EnrollHost(probe, token)
		finish()
		if err == nil {
			return nil
		}
		var refused *rendezvous.StatusError
		if errors.As(err, &refused) && refused.Code >= 400 && refused.Code < 500 &&
			refused.Code != http.StatusTooManyRequests {
			return fmt.Errorf("设备自动登记失败: %w", err)
		}
		report.send(hostEvent{Type: "retrying", Text: "暂时无法登记本机，正在重试。"})
		delay := time.NewTimer(5 * time.Second)
		select {
		case <-ctx.Done():
			delay.Stop()
		case <-delay.C:
		}
	}
	return ctx.Err()
}

func runWANRoom(parent context.Context, client rendezvous.Client, enrollment, pin string,
	invitation rendezvous.Invitation, expectedController string, device *hostDevice, sources sessionSources,
	pattern, enableControl bool, commands <-chan string, preapproved *sessionApproval,
	ready func(context.Context) error, report hostEvents) error {
	lifetime, stop := context.WithCancel(parent)
	defer stop()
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
	if ready != nil {
		if err := ready(exchange); err != nil {
			return err
		}
	} else {
		code := invitation.Code(client.Origin, pin)
		if device != nil {
			code = "remote3" + strings.TrimPrefix(code, "remote2") + " " + device.id + " " + device.mode
		}
		if report == nil {
			announce(pattern)
			fmt.Println("Copy this one-use signaling invitation directly to the controller. Expires in three minutes.")
			fmt.Println(code)
		}
		report.send(hostEvent{Type: "invitation", Text: code})
	}

	wait := exchange
	if expectedController != "" {
		var endWait context.CancelFunc
		wait, endWait = context.WithTimeout(exchange, 60*time.Second)
		defer endWait()
	}
	box, err := client.Await(wait, invitation.ID, rendezvous.Offer, host)
	if err != nil {
		if report != nil && expectedController == "" && errors.Is(err, context.DeadlineExceeded) && exchange.Err() != nil {
			report.send(hostEvent{Type: "expired"})
			return nil
		}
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
		if expectedController != "" && controllerID != expectedController {
			return publishDecline(exchange, client, invitation, host)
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
	var approval sessionApproval
	if preapproved == nil {
		var approved bool
		approval, approved = approveSession(exchange, peerLabel, hex.EncodeToString(digest[:4]), enableControl, sources, commands, report)
		if !approved {
			if exchange.Err() != nil {
				return exchange.Err()
			}
			return publishDecline(exchange, client, invitation, host)
		}
	} else {
		if device == nil || expectedController == "" || controllerID != expectedController || preapproved.adminCode != "" {
			return publishDecline(exchange, client, invitation, host)
		}
		approval = *preapproved
		report.send(hostEvent{Type: "connecting", Password: true})
	}
	sources = approval.sources(sources)

	peer, err := newWANPeer(config, sources.proxy)
	if err != nil {
		return err
	}
	restart := make(chan restartRequest, 1)
	answer, closed, err := prepareSessionWithPeer(exchange, lifetime, stop, peer, sources, description, approval.input, restart, report)
	if err != nil {
		if errors.Is(err, errAssistance) {
			report.send(hostEvent{Type: "error", Text: errAssistance.Error()})
			return publishDecline(exchange, client, invitation, host)
		}
		return err
	}
	defer func() {
		stop()
		<-closed
	}()
	if device != nil {
		if approval.rememberedAccess != "" && offersSavedAccess(description) {
			// Keep the grant inside the signed, encrypted answer. A data channel may never open.
			answer += "a=x-romate-saved-access:" + approval.rememberedAccess + "\r\n"
		}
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
	select {
	case <-closed:
	case request := <-restart:
		if err := serveRestarts(lifetime, client, invitation.ID, host, peer, request); err != nil && lifetime.Err() == nil {
			log.Printf("ICE restart signaling ended: %v", err)
		}
		<-closed
	}
	return nil
}

func offersSavedAccess(description string) bool {
	for line := range strings.SplitSeq(description, "\n") {
		if strings.TrimSuffix(line, "\r") == "a=x-romate-saved-access:1" {
			return true
		}
	}
	return false
}

func maintainPresence(parent context.Context, client rendezvous.Client, token, lease, proof string) (func(), error) {
	if err := client.Presence(parent, token, lease, proof, true); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(15 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				probe, stop := context.WithTimeout(ctx, 5*time.Second)
				err := client.Presence(probe, token, lease, proof, true)
				stop()
				if err != nil && ctx.Err() == nil {
					log.Printf("Device presence update failed: %v", err)
				}
			}
		}
	}()
	return func() {
		cancel()
		<-done
		offline, stop := context.WithTimeout(context.Background(), 2*time.Second)
		defer stop()
		_ = client.Presence(offline, token, lease, "", false)
	}, nil
}

func publishDecline(ctx context.Context, client rendezvous.Client, invitation rendezvous.Invitation, host string) error {
	reply, err := invitation.Seal(rendezvous.Answer, declinedAnswer)
	if err != nil {
		return err
	}
	return client.Publish(ctx, invitation.ID, rendezvous.Answer, host, reply)
}

func signalingClient(ca, proxy string) (*http.Client, string, error) {
	server, err := parseNetworkProxy(proxy)
	if err != nil {
		return nil, "", err
	}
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
	if server != nil {
		transport.Proxy = http.ProxyURL(server)
	}
	transport.TLSClientConfig = options
	return &http.Client{
		Timeout: 16 * time.Second, Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, pin, nil
}

func newWANPeer(config rendezvous.Configuration, proxy string) (*sessionPeer, error) {
	server, err := parseNetworkProxy(proxy)
	if err != nil {
		return nil, err
	}
	servers := iceServers(config)
	peer := &sessionPeer{turnProxy: newTurnProxy(server, servers)}
	conn, err := newMediaPeer(peer.wanSettings(), webrtc.Configuration{ICEServers: servers}, &peer.delivery)
	if err != nil {
		return nil, err
	}
	peer.PeerConnection = conn
	return peer, nil
}

func iceServers(config rendezvous.Configuration) []webrtc.ICEServer {
	var iceServers []webrtc.ICEServer
	for _, item := range config.Servers {
		iceServers = append(iceServers, webrtc.ICEServer{
			URLs: item.URLs, Username: item.Username, Credential: item.Credential,
		})
	}
	return iceServers
}
