package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/pion/webrtc/v4"
)

func main() {
	address := flag.String("listen", "", "explicit LAN IPv4 address and port, e.g. 192.168.1.30:8443")
	encoder := flag.String("encoder", "", "local path to romate-nvenc-probe.exe")
	pattern := flag.Bool("test-pattern", false, "use generated video instead of desktop capture")
	flag.Parse()
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	if err := run(ctx, *address, *encoder, *pattern, os.Stdin); err != nil {
		log.Print(err)
		os.Exit(1)
	}
}

func run(parent context.Context, address, encoder string, pattern bool, console io.Reader) error {
	endpoint, err := net.ResolveTCPAddr("tcp4", address)
	if err != nil || endpoint == nil || endpoint.IP.To4() == nil || endpoint.Port == 0 ||
		(!endpoint.IP.IsPrivate() && !endpoint.IP.IsLoopback()) {
		return errors.New("use -listen with an explicit private IPv4 address and nonzero port")
	}
	host, _, _ := net.SplitHostPort(address)
	if net.ParseIP(host) == nil || encoder == "" {
		return errors.New("-listen must use a numeric IPv4 address and -encoder must name the local executable")
	}
	executable, err := filepath.Abs(encoder)
	if err != nil {
		return err
	}
	info, err := os.Stat(executable)
	if err != nil || !info.Mode().IsRegular() {
		return errors.New("encoder executable does not exist")
	}
	option := "--stream"
	if pattern {
		option = "--stream-test-pattern"
	}
	source := processSource(executable, option, os.Stderr)
	ctx, stop := context.WithCancel(parent)
	defer stop()

	listener, err := net.ListenTCP("tcp4", endpoint)
	if err != nil {
		return err
	}
	defer listener.Close()
	certificate, pin, err := makeCertificate(endpoint.IP)
	if err != nil {
		return err
	}
	commands := readConsole(ctx, stop, console)
	session := make(chan (<-chan struct{}), 1)
	pairing, err := newPairServer(
		func(request context.Context, ip, confirmation string) bool {
			fmt.Printf("Incoming view-only request from %s. Compare code %s with Android.\n", ip, confirmation)
			fmt.Printf("Type 'allow %s' to share this desktop, or type 'deny'.\n", confirmation)
			prompt, cancel := context.WithTimeout(request, 60*time.Second)
			defer cancel()
			select {
			case <-prompt.Done():
				stop()
				return false
			case <-ctx.Done():
				return false
			case command := <-commands:
				allowed := command == "allow "+confirmation
				if !allowed {
					stop()
				}
				return allowed
			}
		},
		func(request context.Context, description string) (string, error) {
			answer, closed, err := prepareSession(request, ctx, stop, endpoint.IP, source, description)
			if err != nil {
				log.Printf("Session negotiation failed: %v", err)
				stop()
			} else {
				session <- closed
			}
			return answer, err
		},
	)
	if err != nil {
		return err
	}
	if pattern {
		fmt.Println("ROMATE · GENERATED TEST VIDEO. Type 'stop' or press Ctrl+C to end.")
	} else {
		fmt.Println("ROMATE · DESKTOP SHARING. Type 'stop' or press Ctrl+C to end.")
	}
	fmt.Println("Copy this one-use invitation directly to the controller. Expires in two minutes.")
	fmt.Println(pairing.invitation(listener.Addr().String(), pin))

	server := &http.Server{
		Handler:           pairing,
		ReadHeaderTimeout: 4 * time.Second,
		ReadTimeout:       8 * time.Second,
		WriteTimeout:      75 * time.Second,
		IdleTimeout:       5 * time.Second,
		MaxHeaderBytes:    8 * 1024,
		TLSConfig: &tls.Config{
			MinVersion:   tls.VersionTLS13,
			Certificates: []tls.Certificate{certificate},
		},
	}
	done := make(chan struct{})
	go func() {
		timer := time.NewTimer(time.Until(pairing.expires))
		defer timer.Stop()
		select {
		case <-timer.C:
			if !pairing.claimed.Load() {
				stop()
			}
			<-ctx.Done()
		case <-ctx.Done():
		}
		grace, release := context.WithTimeout(context.Background(), 5*time.Second)
		defer release()
		if err := server.Shutdown(grace); err != nil {
			_ = server.Close()
		}
		close(done)
	}()
	if err := server.ServeTLS(listener, "", ""); !errors.Is(err, http.ErrServerClosed) {
		stop()
		<-done
		return err
	}
	<-done
	<-ctx.Done()
	select {
	case closed := <-session:
		<-closed
	default:
	}
	return nil
}

func readConsole(ctx context.Context, stop context.CancelFunc, input io.Reader) <-chan string {
	commands := make(chan string, 1)
	go func() {
		scanner := bufio.NewScanner(input)
		for scanner.Scan() {
			command := strings.TrimSpace(scanner.Text())
			if command == "stop" {
				stop()
				return
			}
			select {
			case <-ctx.Done():
				return
			case commands <- command:
			default:
			}
		}
		stop()
	}()
	return commands
}

func prepareSession(request, lifetime context.Context, stop context.CancelFunc, ip net.IP,
	source videoSource, offerSDP string) (string, <-chan struct{}, error) {
	peer, err := newLANPeer(ip)
	if err != nil {
		return "", nil, err
	}
	negotiated := false
	defer func() {
		if !negotiated {
			_ = peer.Close()
		}
	}()
	track, err := webrtc.NewTrackLocalStaticSample(h264Codec, "screen", "romate")
	if err != nil {
		return "", nil, err
	}
	sender, err := peer.AddTrack(track)
	if err != nil {
		return "", nil, err
	}
	go func() {
		for {
			if _, _, err := sender.ReadRTCP(); err != nil {
				return
			}
		}
	}()
	peer.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		if state == webrtc.PeerConnectionStateDisconnected || state == webrtc.PeerConnectionStateFailed {
			stop()
		}
	})
	ready := make(chan struct{})
	var channelOpened sync.Once
	peer.OnDataChannel(func(channel *webrtc.DataChannel) {
		if channel.Label() != "romate-session/1" || !channel.Ordered() {
			_ = channel.Close()
			return
		}
		channel.OnOpen(func() { channelOpened.Do(func() { close(ready) }) })
		channel.OnClose(stop)
		channel.OnMessage(func(message webrtc.DataChannelMessage) {
			if message.IsString && string(message.Data) == "stop" {
				stop()
			}
		})
	})
	answer, err := answerPeer(request, peer, offerSDP)
	if err != nil {
		return "", nil, err
	}
	if request.Err() != nil {
		return "", nil, request.Err()
	}
	negotiated = true
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		defer stop()
		defer peer.Close()
		timeout, cancel := context.WithTimeout(lifetime, 15*time.Second)
		defer cancel()
		select {
		case <-timeout.Done():
			return
		case <-ready:
		}
		if lifetime.Err() != nil {
			return
		}
		log.Print("Connected. Screen sharing is active. Type 'stop' to end.")
		if err := source(lifetime, track.WriteSample); err != nil && lifetime.Err() == nil {
			log.Printf("Video stopped: %v", err)
		}
	}()
	return answer, closed, nil
}
