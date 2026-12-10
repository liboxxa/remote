package main

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"errors"
	"fmt"
	"log"
	"net/http"
	"time"

	"github.com/liboxxa/romate/internal/rendezvous"
)

func runDirectory(ctx context.Context, client rendezvous.Client, token string, device *hostDevice,
	sources sessionSources, pattern, enableControl bool, commands <-chan string, report hostEvents) error {
	if report == nil {
		announce(pattern)
		fmt.Println("Waiting for requests from the online device list. Confirm every sharing session locally.")
	}
	for ctx.Err() == nil {
		err := directoryRound(ctx, client, token, device, sources, pattern, enableControl, commands, report)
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
	sources sessionSources, pattern, enableControl bool, commands <-chan string, report hostEvents) error {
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
	passwordMode := device.password != nil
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
	report.send(hostEvent{Type: "online", Password: passwordMode})
	idle, stop := context.WithTimeout(parent, 2*time.Minute)
	defer stop()
	var request rendezvous.DirectoryRequest
	for request.ID == "" {
		request, err = client.DirectoryRequest(idle, token, lease)
		if err != nil {
			return err
		}
	}
	stop()
	guest, envelope, err := rendezvous.VerifyDevice(request.Proof, rendezvous.DirectoryRequestKind,
		rendezvous.DirectoryMode, request.ID, device.id)
	if err != nil {
		return client.DirectoryDecide(parent, token, lease, request.ID, false)
	}
	known, err := device.knows(guest)
	if err != nil {
		return err
	}
	if !known {
		return client.DirectoryDecide(parent, token, lease, request.ID, false)
	}
	seed, password, err := rendezvous.OpenDirectoryEnvelope(key, envelope,
		rendezvous.DirectorySeedContext(lease, request.ID, device.id, guest), passwordMode)
	if err != nil {
		return client.DirectoryDecide(parent, token, lease, request.ID, false)
	}
	defer clear(seed[:])
	var preapproved *sessionApproval
	if len(password) != 0 {
		ok := device.password.matches(password)
		clear(password)
		if !ok {
			return client.DirectoryDecide(parent, token, lease, request.ID, false)
		}
		preapproved = &sessionApproval{audio: sources.audio != nil, clipboard: sources.clipboard != nil, files: sources.files != nil}
		if enableControl {
			preapproved.input = openDesktopInput
		}
	}
	err = runWANRoom(parent, client, token, "", rendezvous.Invitation{ID: request.ID, Seed: seed}, guest,
		device, sources, pattern, enableControl, commands, preapproved, func(ctx context.Context) error {
			return client.DirectoryDecide(ctx, token, lease, request.ID, true)
		}, report)
	return err
}
