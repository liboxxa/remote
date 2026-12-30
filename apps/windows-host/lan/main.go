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

	"github.com/liboxxa/romate/internal/rendezvous"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "--attended-input" {
		if runAttendedInput(os.Args[2:]) != nil {
			os.Exit(1)
		}
		return
	}
	desktop := flag.Bool("desktop-ui", false, "read graphical host settings and commands from standard input")
	controller := flag.Bool("controller-ui", false, "read Windows controller commands from standard input")
	checkNetwork := flag.Bool("network-check", false, "test the configured signaling HTTPS path without a session")
	address := flag.String("listen", "", "explicit LAN IPv4 address and port, e.g. 192.168.1.30:8443")
	encoder := flag.String("encoder", "", "local path to romate-nvenc-probe.exe")
	audio := flag.String("audio-capture", "", "local path to romate-audio-capture.exe for optional system audio approval")
	pattern := flag.Bool("test-pattern", false, "use generated video instead of desktop capture")
	control := flag.Bool("enable-control", false, "offer separate approval for keyboard and mouse")
	signaling := flag.String("signal", "", "HTTPS signaling origin for an attended cross-network session")
	signalCA := flag.String("signal-ca", "", "trust one private signaling certificate and pin it in the invitation")
	deviceDir := flag.String("device-dir", "", "local NTFS directory for Windows identity and controller bindings")
	directory := flag.Bool("directory", false, "listen for connection requests from the online device list")
	pairDevice := flag.Bool("pair-device", false, "permit binding a controller after local confirmation")
	listDevices := flag.Bool("list-devices", false, "list trusted controller IDs without starting a session")
	forgetDevice := flag.String("forget-device", "", "revoke a controller ID without starting a session")
	flag.Parse()
	if *checkNetwork {
		if !desktopNetworkCheck(os.Stdin, os.Stdout) {
			os.Exit(1)
		}
		return
	}
	if *controller {
		runController(os.Stdin, os.Stdout)
		return
	}
	if *desktop {
		if err := runDesktop(context.Background(), os.Stdin, os.Stdout); err != nil {
			os.Exit(1)
		}
		return
	}
	if *listDevices || *forgetDevice != "" {
		if err := manageDevices(*deviceDir, *forgetDevice, *listDevices); err != nil {
			log.Print(err)
			os.Exit(1)
		}
		return
	}
	var device *hostDevice
	if *pairDevice && *deviceDir == "" || *deviceDir != "" && *signaling == "" {
		log.Fatal("device binding requires -device-dir and -signal")
	}
	if *deviceDir != "" {
		var err error
		device, err = loadHostDevice(*deviceDir, *pairDevice)
		if err != nil {
			log.Fatal(err)
		}
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	if err := run(ctx, *address, *signaling, *signalCA, "", *encoder, *audio, *pattern, *control, *directory, device, os.Stdin, nil, false, false); err != nil {
		log.Print(err)
		os.Exit(1)
	}
}

func run(parent context.Context, address, signaling, ca, proxy, encoder, audioCapture string, pattern, enableControl, directory bool,
	device *hostDevice, console io.Reader, report hostEvents, enableClipboard, enableFiles bool) error {
	if pattern && enableControl {
		return errors.New("keyboard and mouse require live desktop capture")
	}
	if encoder == "" {
		return errors.New("-encoder must name the local executable")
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
	sources := sessionSources{encoder: processEncoder(executable, os.Stderr, option)}
	if !pattern {
		sources.displays = func(ctx context.Context) []captureDisplay { return enumerateDisplays(ctx, executable) }
		sources.prepareEncoder = func(request, lifetime context.Context, quality *videoQuality, modes videoModes, name string) {
			quality.prepareVideo(request, lifetime, executable, option, modes, name)
		}
		sources.preview = previewScreen
		sources.displayEncoder = func(name string) videoEncoder { return processEncoder(executable, os.Stderr, option, name) }
	}
	if enableClipboard {
		sources.clipboard = &desktopClipboard{report: report}
	}
	if enableFiles {
		sources.files = &desktopFiles{report: report}
	}
	if audioCapture != "" {
		if pattern {
			return errors.New("system audio requires live desktop capture")
		}
		path, err := filepath.Abs(audioCapture)
		if err != nil {
			return err
		}
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			return errors.New("audio capture executable does not exist")
		}
		sources.audio = processSource(path, os.Stderr, readAudio)
		sources.routedAudio = routedAudioSource(path, os.Stderr)
	}
	ctx, stop := context.WithCancel(parent)
	defer stop()

	if signaling != "" {
		if address != "" {
			return errors.New("-listen and -signal are mutually exclusive")
		}
		if directory && report != nil {
			sources.maintenance = new(updateMaintenance)
		}
		sources.proxy = proxy
		return runWAN(ctx, signaling, ca, sources, pattern, enableControl, directory, device, readConsole(ctx, stop, console, sources, report), report)
	}
	if directory {
		return errors.New("-directory requires -signal")
	}
	if ca != "" {
		return errors.New("-signal-ca requires -signal")
	}
	return runLAN(ctx, stop, address, sources, pattern, enableControl, readConsole(ctx, stop, console, sources, report), report)
}

func runLAN(ctx context.Context, stop context.CancelFunc, address string, sources sessionSources, pattern,
	enableControl bool, commands <-chan string, report hostEvents) error {
	endpoint, err := net.ResolveTCPAddr("tcp4", address)
	if err != nil || endpoint == nil || endpoint.IP.To4() == nil || endpoint.Port == 0 ||
		(!endpoint.IP.IsPrivate() && !endpoint.IP.IsLoopback()) {
		return errors.New("use -listen with an explicit private IPv4 address and nonzero port")
	}
	host, _, _ := net.SplitHostPort(address)
	if net.ParseIP(host) == nil {
		return errors.New("-listen must use a numeric IPv4 address")
	}

	listener, err := net.ListenTCP("tcp4", endpoint)
	if err != nil {
		return err
	}
	defer listener.Close()
	certificate, pin, err := makeCertificate(endpoint.IP)
	if err != nil {
		return err
	}
	session := make(chan (<-chan struct{}), 1)
	var approval sessionApproval
	pairing, err := newPairServer(
		func(request context.Context, ip, confirmation string) bool {
			approved, allowed := approveSession(request, ip, confirmation, enableControl, sources, commands, report)
			if !allowed {
				stop()
			}
			approval = approved
			return allowed
		},
		func(request context.Context, description string) (string, error) {
			allowed := approval.sources(sources)
			answer, closed, err := prepareSession(request, ctx, stop, endpoint.IP, allowed, description, approval.input, report)
			if err != nil {
				log.Printf("Session negotiation failed: %v", err)
				report.send(hostEvent{Type: "error", Text: err.Error()})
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
	invitation := pairing.invitation(listener.Addr().String(), pin)
	if report == nil {
		announce(pattern)
		fmt.Println("Copy this one-use invitation directly to the controller. Expires in two minutes.")
		fmt.Println(invitation)
	}
	report.send(hostEvent{Type: "invitation", Text: invitation})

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
				report.send(hostEvent{Type: "expired"})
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

func readConsole(ctx context.Context, stop context.CancelFunc, input io.Reader, sources sessionSources, report hostEvents) <-chan string {
	commands := make(chan string, 1)
	go func() {
		scanner := bufio.NewScanner(input)
		for scanner.Scan() {
			command := strings.TrimSpace(scanner.Text())
			if command == "stop" {
				stop()
				return
			}
			if code, ok := strings.CutPrefix(command, "pause-for-update "); ok {
				if sources.maintenance == nil || !rendezvous.ValidToken(code, 16) {
					continue
				}
				if sources.maintenance.pause() {
					report.send(hostEvent{Type: "update-idle", Code: code})
					stop()
					return
				}
				report.send(hostEvent{Type: "update-busy", Code: code})
				continue
			}
			if payload, ok := strings.CutPrefix(command, "clipboard-send "); ok && sources.clipboard != nil {
				sources.clipboard.sendLocal(ctx, payload)
				continue
			}
			if payload, ok := strings.CutPrefix(command, "clipboard-sync "); ok && sources.clipboard != nil {
				sources.clipboard.advertiseSync(ctx, payload)
				continue
			}
			if payload, ok := strings.CutPrefix(command, "file "); ok && sources.files != nil {
				sources.files.command(payload)
				continue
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

func announce(pattern bool) {
	if pattern {
		fmt.Println("ROMATE · GENERATED TEST VIDEO. Type 'stop' or press Ctrl+C to end.")
	} else {
		fmt.Println("ROMATE · DESKTOP SHARING. Type 'stop' or press Ctrl+C to end.")
	}
}

type sessionApproval struct {
	input            inputFactory
	adminCode        string
	audio            bool
	clipboard        bool
	files            bool
	rememberedAccess string
}

func (approval sessionApproval) sources(sources sessionSources) sessionSources {
	sources.rememberedAccess = approval.rememberedAccess
	sources.adminCode = approval.adminCode
	if !approval.audio {
		sources.audio = nil
		sources.routedAudio = nil
	}
	if !approval.clipboard {
		sources.clipboard = nil
	}
	if !approval.files {
		sources.files = nil
	}
	return sources
}

func approveSession(ctx context.Context, peer, confirmation string, enableControl bool, sources sessionSources,
	commands <-chan string, report hostEvents) (approval sessionApproval, allowed bool) {
	enableAudio, enableClipboard, enableFiles := sources.audio != nil, sources.clipboard != nil, sources.files != nil
	if report == nil {
		fmt.Printf("Incoming session request from %s. Compare code %s with Android.\n", peer, confirmation)
		fmt.Printf("Type 'allow %s' to share view only, or type 'deny'.\n", confirmation)
		if enableControl {
			fmt.Printf("Type 'control %s' to grant keyboard and mouse for this session.\n", confirmation)
		}
		if enableAudio {
			fmt.Printf("Type 'allow-audio %s' to share the desktop and Windows system audio.\n", confirmation)
			if enableControl {
				fmt.Printf("Type 'control-audio %s' to share system audio and grant keyboard and mouse.\n", confirmation)
			}
		}
	}
	report.send(hostEvent{Type: "request", Text: peer, Code: confirmation, Control: enableControl, Audio: enableAudio, Clipboard: enableClipboard, Files: enableFiles})
	defer func() {
		if allowed {
			report.send(hostEvent{Type: "connecting", Admin: approval.adminCode != ""})
		} else {
			report.send(hostEvent{Type: "declined"})
		}
	}()
	prompt, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	select {
	case <-prompt.Done():
		return sessionApproval{}, false
	case command := <-commands:
		if prompt.Err() != nil {
			return sessionApproval{}, false
		}
		scope, code, ok := strings.Cut(command, " ")
		if !ok || code != confirmation {
			return sessionApproval{}, false
		}
		withoutFiles := strings.TrimSuffix(scope, "-files")
		files := withoutFiles != scope
		base := strings.TrimSuffix(withoutFiles, "-clipboard")
		clipboard := base != withoutFiles
		scope = strings.TrimSuffix(base, "-audio")
		audio := scope != base
		if files && !enableFiles || clipboard && !enableClipboard || audio && !enableAudio {
			return sessionApproval{}, false
		}
		approval := sessionApproval{audio: audio, clipboard: clipboard, files: files}
		switch {
		case scope == "allow":
			return approval, true
		case enableControl && (scope == "control" || scope == "control-admin"):
			if scope == "control-admin" {
				// Only a fresh approval in the local UI can select this scope.
				if report == nil || !validAssistanceCode(confirmation) {
					return sessionApproval{}, false
				}
				approval.adminCode = confirmation
			}
			approval.input = openDesktopInput
			return approval, true
		default:
			return sessionApproval{}, false
		}
	}
}
