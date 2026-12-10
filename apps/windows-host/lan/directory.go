package main

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"fmt"
	"log"
	"math/big"
	"net/http"
	"time"

	"github.com/liboxxa/romate/internal/rendezvous"
	"golang.org/x/time/rate"
)

const temporaryPasswordLifetime = 10 * time.Minute

type temporaryPassword struct {
	value   string
	expires time.Time
	limit   *rate.Limiter
}

func (password *temporaryPassword) refresh(now time.Time) error {
	if password.value != "" && now.Before(password.expires) {
		return nil
	}
	number, err := rand.Int(rand.Reader, big.NewInt(1_000_000_000_000))
	if err != nil {
		return err
	}
	password.value = fmt.Sprintf("%012d", number.Int64())
	password.expires = now.Add(temporaryPasswordLifetime)
	return nil
}

func (password *temporaryPassword) consume(candidate []byte, now time.Time) bool {
	if password == nil || !now.Before(password.expires) || !password.limit.AllowN(now, 1) ||
		subtle.ConstantTimeCompare(candidate, []byte(password.value)) != 1 {
		return false
	}
	password.value = ""
	password.expires = time.Time{}
	return true
}

func runDirectory(ctx context.Context, client rendezvous.Client, token string, device *hostDevice,
	sources sessionSources, pattern, enableControl bool, commands <-chan string, report hostEvents) error {
	if report == nil {
		announce(pattern)
		fmt.Println("Waiting for requests from the online device list. Confirm every sharing session locally.")
	}
	var temporary *temporaryPassword
	if device.temporaryAccess {
		temporary = &temporaryPassword{limit: rate.NewLimiter(rate.Every(10*time.Second), 6)}
	}
	for ctx.Err() == nil {
		err := directoryRound(ctx, client, token, device, temporary, sources, pattern, enableControl, commands, report)
		if ctx.Err() != nil {
			return nil
		}
		if err == nil || errors.Is(err, context.DeadlineExceeded) {
			continue
		}
		var failed *rendezvous.StatusError
		if errors.As(err, &failed) && failed.Code == http.StatusUnauthorized {
			return err
		}
		log.Printf("Directory session ended: %v", err)
		report.send(hostEvent{Type: "retrying", Text: err.Error()})
		timer := time.NewTimer(time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
		case <-timer.C:
		}
	}
	return nil
}

func directoryRound(parent context.Context, client rendezvous.Client, token string, device *hostDevice,
	temporary *temporaryPassword, sources sessionSources, pattern, enableControl bool, commands <-chan string, report hostEvents) error {
	id, _, _ := rendezvous.SplitDeviceToken(token)
	lease, err := rendezvous.RandomToken(16)
	if err != nil {
		return err
	}
	key, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	public, err := rendezvous.DirectoryPublicKey(key)
	if err != nil {
		return err
	}
	passwordMode := device.password != nil || temporary != nil
	if passwordMode {
		public += "\n" + rendezvous.DirectoryPasswordMode
	}
	proof, err := rendezvous.SignDevice(device.key, rendezvous.DirectoryKeyKind, rendezvous.DirectoryMode, lease, id, public)
	if err != nil {
		return err
	}
	release, err := maintainPresence(parent, client, token, lease, proof)
	if err != nil {
		return err
	}
	defer release()
	event := hostEvent{Type: "online", Password: passwordMode, Fixed: device.password != nil}
	wait := 2 * time.Minute
	if temporary != nil {
		now := time.Now()
		if err := temporary.refresh(now); err != nil {
			return err
		}
		event.Temporary = temporary.value
		wait = min(wait, temporary.expires.Sub(now))
	}
	if report != nil {
		dashboardContext, finish := context.WithTimeout(parent, 3*time.Second)
		dashboard, err := client.Dashboard(dashboardContext, token)
		finish()
		if err == nil {
			event.Dashboard = &dashboard
		} else if device.registration != "" {
			return fmt.Errorf("read enrolled device ID: %w", err)
		}
	}
	report.send(event)
	idle, stop := context.WithTimeout(parent, wait)
	defer stop()
	var request rendezvous.DirectoryRequest
	for request.ID == "" {
		request, err = client.DirectoryRequest(idle, token, lease)
		if err != nil {
			return err
		}
	}
	stop()
	if !sources.maintenance.begin() {
		return nil
	}
	defer sources.maintenance.end()
	guest, envelope, err := rendezvous.VerifyDevice(request.Proof, rendezvous.DirectoryRequestKind,
		rendezvous.DirectoryMode, request.ID, device.id)
	pairing := err != nil && temporary != nil
	if pairing {
		guest, envelope, err = rendezvous.VerifyDevice(request.Proof, rendezvous.DirectoryPairKind,
			rendezvous.DirectoryMode, request.ID, device.id)
	}
	if err != nil {
		return client.DirectoryDecide(parent, token, lease, request.ID, false)
	}
	known, err := device.knows(guest)
	if err != nil {
		return err
	}
	if !known && !pairing {
		return client.DirectoryDecide(parent, token, lease, request.ID, false)
	}
	seed, password, err := rendezvous.OpenDirectoryEnvelope(key, envelope,
		rendezvous.DirectorySeedContext(lease, request.ID, device.id, guest),
		passwordMode && (!pairing || device.registration != ""))
	if err != nil {
		return client.DirectoryDecide(parent, token, lease, request.ID, false)
	}
	defer clear(seed[:])
	var preapproved *sessionApproval
	if len(password) != 0 {
		usedTemporary := temporary.consume(password, time.Now())
		ok, grant := usedTemporary, ""
		if !ok && device.password != nil {
			ok, grant = device.password.authenticate(password, guest, known)
		}
		clear(password)
		if !ok {
			return client.DirectoryDecide(parent, token, lease, request.ID, false)
		}
		if usedTemporary {
			report.send(hostEvent{Type: "temporary-used"})
		}
		preapproved = &sessionApproval{audio: sources.audio != nil, clipboard: sources.clipboard != nil,
			files: sources.files != nil, rememberedAccess: grant}
		if enableControl {
			preapproved.input = openDesktopInput
		}
	}
	sessionDevice := device
	if pairing {
		pair := *device
		pair.mode = "pair"
		sessionDevice = &pair
	}
	err = runWANRoom(parent, client, token, "", rendezvous.Invitation{ID: request.ID, Seed: seed}, guest,
		sessionDevice, sources, pattern, enableControl, commands, preapproved, func(ctx context.Context) error {
			return client.DirectoryDecide(ctx, token, lease, request.ID, true)
		}, report)
	return err
}
