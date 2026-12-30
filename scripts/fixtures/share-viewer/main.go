// Receives only the dedicated emulator fixture. Raw H.264 goes to the
// caller's decoder through stdout. The invitation is never a CLI argument.
package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/liboxxa/romate/internal/rendezvous"
	"github.com/pion/rtp/codecs"
	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media/samplebuilder"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "Test viewer failed:", err)
		os.Exit(1)
	}
}

func run() error {
	if len(os.Args) != 4 {
		return errors.New("expected origin, certificate and mode")
	}
	origin, err := url.Parse(os.Args[1])
	if err != nil || origin.Scheme != "https" || !net.ParseIP(origin.Hostname()).IsPrivate() || origin.User != nil || origin.Path != "" {
		return errors.New("expected a local test server")
	}
	file, err := os.ReadFile(os.Args[2])
	if err != nil {
		return err
	}
	cert, _ := pem.Decode(file)
	roots := x509.NewCertPool()
	if cert == nil || !roots.AppendCertsFromPEM(file) {
		return errors.New("test certificate")
	}
	fingerprint := sha256.Sum256(cert.Bytes)
	line, err := bufio.NewReader(io.LimitReader(os.Stdin, 512)).ReadString('\n')
	if err != nil {
		return errors.New("missing one-use invite")
	}
	fields := strings.Fields(line)
	if len(fields) != 5 || fields[0] != "romate-view" || fields[1] != origin.String() || fields[4] != hex.EncodeToString(fingerprint[:]) || !rendezvous.ValidToken(fields[2], 16) {
		return errors.New("unexpected invitation")
	}
	seed, err := base64.RawURLEncoding.DecodeString(fields[3])
	if err != nil || len(seed) != 32 {
		return errors.New("invalid test seed")
	}
	invite := rendezvous.Invitation{ID: fields[2]}
	copy(invite.Seed[:], seed)
	token, err := invite.GuestToken()
	if err != nil {
		return err
	}
	client := rendezvous.Client{Origin: origin.String(), HTTP: &http.Client{Timeout: 16 * time.Second,
		Transport:     &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: roots}},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	ctx, cancel := context.WithTimeout(context.Background(), 125*time.Second)
	defer cancel()
	var settings webrtc.SettingEngine
	settings.SetIPFilter(func(ip net.IP) bool { return ip.Equal(net.ParseIP(origin.Hostname())) })
	peer, err := webrtc.NewAPI(webrtc.WithSettingEngine(settings)).NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return err
	}
	defer peer.Close()
	for _, kind := range []webrtc.RTPCodecType{webrtc.RTPCodecTypeVideo, webrtc.RTPCodecTypeAudio} {
		if _, err = peer.AddTransceiverFromKind(kind, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly}); err != nil {
			return err
		}
	}
	var forbidden atomic.Bool
	for _, label := range []string{"romate-input/1", "romate-file/1", "romate-clipboard/1", "romate-health/1", "romate-motion/1"} {
		c, err := peer.CreateDataChannel(label, nil)
		if err != nil {
			return err
		}
		c.OnMessage(func(webrtc.DataChannelMessage) { forbidden.Store(true) })
	}
	control, err := peer.CreateDataChannel("romate-session/1", nil)
	if err != nil {
		return err
	}
	mode := os.Args[3]
	control.OnMessage(func(m webrtc.DataChannelMessage) {
		if m.IsString && strings.HasPrefix(string(m.Data), "probe/") {
			_ = control.SendText(string(m.Data))
		}
	})
	closed := make(chan struct{}, 1)
	control.OnClose(func() {
		select {
		case closed <- struct{}{}:
		default:
		}
	})
	var frames atomic.Int64
	peer.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		if track.Kind() != webrtc.RTPCodecTypeVideo || track.Codec().MimeType != webrtc.MimeTypeH264 {
			forbidden.Store(true)
			return
		}
		builder := samplebuilder.New(96, &codecs.H264Packet{}, 90000)
		for {
			packet, _, err := track.ReadRTP()
			if err != nil {
				return
			}
			builder.Push(packet)
			for sample := builder.Pop(); sample != nil; sample = builder.Pop() {
				if _, err = os.Stdout.Write(sample.Data); err != nil {
					return
				}
				if n := frames.Add(1); n == 5 {
					fmt.Fprintln(os.Stderr, "VIDEO")
				} else if n == 22 && mode == "viewer" {
					_ = control.SendText("stop")
				}
			}
		}
	})
	offer, err := peer.CreateOffer(nil)
	if err != nil {
		return err
	}
	gathered := webrtc.GatheringCompletePromise(peer)
	if err = peer.SetLocalDescription(offer); err != nil {
		return err
	}
	select {
	case <-gathered:
	case <-ctx.Done():
		return ctx.Err()
	}
	description := peer.LocalDescription().SDP
	compare := sha256.Sum256([]byte(description))
	box, err := invite.Seal("offer", description)
	if err != nil {
		return err
	}
	if err = client.Publish(ctx, invite.ID, "offer", token, box); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "CHECK %x\n", compare[:4])
	reply, err := client.Await(ctx, invite.ID, "answer", token)
	if err != nil {
		return err
	}
	sdp, err := invite.Open("answer", reply)
	if err != nil {
		return err
	}
	if mode == "reject" || mode == "cancel" {
		if sdp != "ROMATE2:DECLINED" {
			return errors.New("projection after rejection")
		}
		fmt.Fprintln(os.Stderr, "DECLINED")
		return nil
	}
	if err = peer.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: sdp}); err != nil {
		return errors.New("test answer rejected")
	}
	select {
	case <-closed:
	case <-ctx.Done():
		return errors.New("session timeout")
	}
	if forbidden.Load() || frames.Load() < 5 {
		return errors.New("unauthorized channel or missing video")
	}
	fmt.Fprintln(os.Stderr, "CLOSED", frames.Load())
	return nil
}
