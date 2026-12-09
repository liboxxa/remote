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
	"time"
)

func main() {
	address := flag.String("listen", "", "explicit LAN IPv4 address and port, e.g. 192.168.1.30:8443")
	encoder := flag.String("encoder", "", "local path to romate-nvenc-probe.exe")
	pattern := flag.Bool("test-pattern", false, "use generated video instead of desktop capture")
	control := flag.Bool("enable-control", false, "offer separate approval for keyboard and mouse")
	flag.Parse()
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	if err := run(ctx, *address, *encoder, *pattern, *control, os.Stdin); err != nil {
		log.Print(err)
		os.Exit(1)
	}
}

func run(parent context.Context, address, encoder string, pattern, enableControl bool, console io.Reader) error {
	if pattern && enableControl {
		return errors.New("keyboard and mouse require live desktop capture")
	}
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
	var approvedInput inputFactory
	pairing, err := newPairServer(
		func(request context.Context, ip, confirmation string) bool {
			fmt.Printf("Incoming session request from %s. Compare code %s with Android.\n", ip, confirmation)
			fmt.Printf("Type 'allow %s' to share view only, or type 'deny'.\n", confirmation)
			if enableControl {
				fmt.Printf("Type 'control %s' to grant keyboard and mouse for this session.\n", confirmation)
			}
			prompt, cancel := context.WithTimeout(request, 60*time.Second)
			defer cancel()
			select {
			case <-prompt.Done():
				stop()
				return false
			case <-ctx.Done():
				return false
			case command := <-commands:
				if enableControl && command == "control "+confirmation {
					approvedInput = openDesktopInput
					return true
				}
				allowed := command == "allow "+confirmation
				if !allowed {
					stop()
				}
				return allowed
			}
		},
		func(request context.Context, description string) (string, error) {
			answer, closed, err := prepareSession(request, ctx, stop, endpoint.IP, source, description, approvedInput)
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
	serveErr := server.ServeTLS(listener, "", "")
	if !errors.Is(serveErr, http.ErrServerClosed) {
		stop()
	}
	<-done
	<-ctx.Done()
	select {
	case closed := <-session:
		<-closed
	default:
	}
	if !errors.Is(serveErr, http.ErrServerClosed) {
		return serveErr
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
