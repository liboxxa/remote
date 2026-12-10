package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"

	"github.com/liboxxa/romate/internal/rendezvous"
)

const maxDesktopSettings = 16 * 1024

type hostEvent struct {
	Type      string                    `json:"type"`
	Text      string                    `json:"text,omitempty"`
	Code      string                    `json:"code,omitempty"`
	Control   bool                      `json:"control,omitempty"`
	Audio     bool                      `json:"audio,omitempty"`
	Clipboard bool                      `json:"clipboard,omitempty"`
	Files     bool                      `json:"files,omitempty"`
	Size      int64                     `json:"size,omitempty"`
	Offset    int64                     `json:"offset,omitempty"`
	Password  bool                      `json:"password,omitempty"`
	Dashboard *rendezvous.HostDashboard `json:"dashboard,omitempty"`
	Temporary string                    `json:"temporary,omitempty"`
	Fixed     bool                      `json:"fixed,omitempty"`
}

type hostEvents func(hostEvent)

func (report hostEvents) send(event hostEvent) {
	if report != nil {
		report(event)
	}
}

type desktopOptions struct {
	Address           string `json:"address"`
	Signal            string `json:"signal"`
	Certificate       string `json:"certificate"`
	DeviceDir         string `json:"deviceDir"`
	Directory         bool   `json:"directory"`
	PairDevice        bool   `json:"pairDevice"`
	Control           bool   `json:"control"`
	Audio             bool   `json:"audio"`
	Clipboard         bool   `json:"clipboard"`
	Files             bool   `json:"files"`
	PasswordAccess    bool   `json:"passwordAccess"`
	TemporaryAccess   bool   `json:"temporaryAccess"`
	Automatic         bool   `json:"automatic"`
	NewDevicePassword string `json:"newDevicePassword"`
}

func runDesktop(ctx context.Context, input io.Reader, output io.Writer) error {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	var writeMu sync.Mutex
	encoder := json.NewEncoder(output)
	report := hostEvents(func(event hostEvent) {
		writeMu.Lock()
		defer writeMu.Unlock()
		if err := encoder.Encode(event); err != nil {
			stop()
		}
	})
	reader := bufio.NewReaderSize(input, maxDesktopSettings)
	err := startDesktopSession(ctx, reader, report)
	if err != nil && !errors.Is(err, context.Canceled) {
		report.send(hostEvent{Type: "error", Text: err.Error()})
	}
	report.send(hostEvent{Type: "closed"})
	return err
}

func startDesktopSession(ctx context.Context, input *bufio.Reader, report hostEvents) error {
	options, err := readDesktopOptions(input)
	if err != nil {
		return err
	}
	if options.PairDevice && options.DeviceDir == "" || options.DeviceDir != "" && options.Signal == "" {
		return errors.New("device binding requires an identity directory and signaling server")
	}
	if options.PasswordAccess && (!options.Directory || options.DeviceDir == "" || options.PairDevice) ||
		!options.PasswordAccess && options.NewDevicePassword != "" ||
		(options.TemporaryAccess || options.Automatic) && (!options.Directory || options.DeviceDir == "" || options.PairDevice) {
		return errors.New("device password connections require the bound device directory mode")
	}
	var device *hostDevice
	if options.DeviceDir != "" {
		device, err = loadHostDevice(options.DeviceDir, options.PairDevice)
		if err != nil {
			return err
		}
		device.temporaryAccess = options.TemporaryAccess
	}
	if options.Automatic && os.Getenv("ROMATE_DEVICE_TOKEN") == "" {
		origin, err := rendezvous.Origin(options.Signal)
		if err != nil {
			return err
		}
		device.registration, err = installationCredential(options.DeviceDir, origin)
		if err != nil {
			return err
		}
	}
	if options.PasswordAccess {
		token := os.Getenv("ROMATE_DEVICE_TOKEN")
		if _, _, ok := rendezvous.SplitDeviceToken(token); !ok && device.registration == "" {
			return errors.New("device password connections require a registered host credential")
		}
		if _, err := rendezvous.Origin(options.Signal); err != nil {
			return err
		}
		password := []byte(options.NewDevicePassword)
		options.NewDevicePassword = ""
		device.password, err = configureDevicePassword(options.DeviceDir, password)
		clear(password)
		if err != nil {
			return err
		}
	}
	path, err := os.Executable()
	if err != nil {
		return err
	}
	folder := filepath.Dir(path)
	audio := ""
	if options.Audio {
		audio = filepath.Join(folder, "romate-audio-capture.exe")
	}
	return run(ctx, options.Address, options.Signal, options.Certificate, filepath.Join(folder, "romate-nvenc-probe.exe"),
		audio, false, options.Control, options.Directory, device, input, report, options.Clipboard, options.Files)
}

func readDesktopOptions(input *bufio.Reader) (desktopOptions, error) {
	line, err := input.ReadSlice('\n')
	if err != nil {
		return desktopOptions{}, fmt.Errorf("read desktop session settings: %w", err)
	}
	defer clear(line)
	// .NET Framework can write a UTF-8 preamble when opening redirected stdin.
	line = bytes.TrimPrefix(line, []byte("\xef\xbb\xbf"))
	var options desktopOptions
	decoder := json.NewDecoder(bytes.NewReader(line))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&options); err != nil {
		return desktopOptions{}, fmt.Errorf("invalid desktop session settings: %w", err)
	}
	if err := decoder.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
		return desktopOptions{}, errors.New("unexpected data after desktop session settings")
	}
	return options, nil
}
