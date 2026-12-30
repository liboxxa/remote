package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"log"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/liboxxa/romate/internal/rendezvous"
)

type restartRequest struct {
	channel  *routeStream
	recovery *sessionRecovery
}

func serveRestarts(ctx context.Context, client rendezvous.Client, room, host string, peer *sessionPeer,
	request restartRequest) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	key := rendezvous.Invitation{ID: room}
	if _, err := rand.Read(key.Seed[:]); err != nil {
		return err
	}
	defer clear(key.Seed[:])
	activate, cancel := context.WithTimeout(ctx, 4*time.Second)
	err := client.SetRestartLease(activate, room, host, true)
	cancel()
	if err != nil {
		return err
	}
	defer func() {
		off, release := context.WithTimeout(context.Background(), 2*time.Second)
		defer release()
		_ = client.SetRestartLease(off, room, host, false)
	}()
	if err := request.channel.SendText("restart-key/" + base64.RawURLEncoding.EncodeToString(key.Seed[:])); err != nil {
		return err
	}
	renewAt := time.Now().Add(15 * time.Second)
	for round := uint32(1); round != 0 && ctx.Err() == nil; {
		if !time.Now().Before(renewAt) {
			renew, release := context.WithTimeout(ctx, 4*time.Second)
			err := client.SetRestartLease(renew, room, host, true)
			release()
			if err != nil {
				if err := waitOnRestartError(ctx, err); err != nil {
					return err
				}
				continue
			}
			renewAt = time.Now().Add(15 * time.Second)
		}
		direction := rendezvous.RestartDirection(round, rendezvous.Offer)
		box, err := client.PollRestart(ctx, room, direction, host)
		if err != nil {
			if err := waitOnRestartError(ctx, err); err != nil {
				return err
			}
			continue
		}
		if len(box) == 0 {
			continue
		}
		offer, err := key.Open(direction, box)
		if err != nil {
			return err
		}
		if err := answerRestart(ctx, client, key, host, peer, request.recovery, round, offer); err != nil {
			return err
		}
		round++
	}
	return ctx.Err()
}

func answerRestart(parent context.Context, client rendezvous.Client, key rendezvous.Invitation, host string,
	peer *sessionPeer, recovery *sessionRecovery, round uint32, offer string) error {
	if recovery.routes != nil {
		peer = recovery.routes.live.Load()
	}
	previous := peer.CurrentRemoteDescription()
	local := peer.CurrentLocalDescription()
	if previous == nil || local == nil {
		return errors.New("ICE restart requires an established session")
	}
	if err := checkRestartDescription(previous.SDP, offer); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(parent, 14*time.Second)
	defer cancel()
	var fresh rendezvous.Configuration
	for {
		config, err := client.Candidates(ctx, key.ID, host)
		if err == nil {
			fresh = config
			break
		}
		if err := waitOnRestartError(ctx, err); err != nil {
			return err
		}
	}
	config := peer.GetConfiguration()
	config.ICEServers = iceServers(fresh)
	path := handoffAttribute(offer, "standby")
	var answer string
	var err error
	if path != "" {
		if path != strconv.FormatUint(uint64(round), 10) || recovery.routes == nil || !recovery.routes.negotiated.Load() {
			return errors.New("unexpected standby offer")
		}
		answer, err = recovery.routes.prepare(ctx, peer, offer, config)
		if err != nil {
			log.Printf("Standby unavailable, keeping the approved path: %v", err)
			answer = unavailableRoute
		}
	} else {
		if err := peer.SetConfiguration(config); err != nil {
			return err
		}
		peer.turnProxy.refresh(config.ICEServers)
		recovery.beginRestart()
		answer, err = peer.answer(ctx, offer)
		if err != nil {
			return err
		}
		if err := checkRestartDescription(local.SDP, answer); err != nil {
			return err
		}
	}
	direction := rendezvous.RestartDirection(round, rendezvous.Answer)
	box, err := key.Seal(direction, answer)
	if err != nil {
		return err
	}
	for {
		err = client.Publish(ctx, key.ID, direction, host, box)
		if err == nil {
			if path == "" {
				recovery.finishRestart()
				log.Printf("ICE restart %d negotiated for the approved session.", round)
			}
			return nil
		}
		if err := waitOnRestartError(ctx, err); err != nil {
			return err
		}
	}
}

func waitOnRestartError(ctx context.Context, err error) error {
	if !rendezvous.TemporaryExchangeError(err) {
		return err
	}
	timer := time.NewTimer(500 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func checkRestartDescription(before, after string) error {
	a, aUser, aPassword := restartDescription(before)
	b, bUser, bPassword := restartDescription(after)
	if !slices.Equal(a, b) || len(a) == 0 {
		return errors.New("ICE restart cannot change DTLS identity, media or data channels")
	}
	for _, pair := range [][2][]string{{aUser, bUser}, {aPassword, bPassword}} {
		if len(pair[0]) == 0 || len(pair[1]) != len(pair[0]) {
			return errors.New("ICE restart must present new credentials")
		}
		for _, value := range pair[1] {
			if value == "" || slices.Contains(pair[0], value) {
				return errors.New("ICE restart reused credentials")
			}
		}
	}
	return nil
}

func restartDescription(sdp string) (shape, ufrag, password []string) {
	for line := range strings.SplitSeq(sdp, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "m="):
			fields := strings.Fields(line)
			if len(fields) >= 4 && fields[1] != "0" {
				fields[1] = "*"
			}
			shape = append(shape, strings.Join(fields, " "))
		case strings.HasPrefix(line, "a=ice-ufrag:"):
			ufrag = append(ufrag, strings.TrimPrefix(line, "a=ice-ufrag:"))
		case strings.HasPrefix(line, "a=ice-pwd:"):
			password = append(password, strings.TrimPrefix(line, "a=ice-pwd:"))
		case strings.HasPrefix(line, "a=fingerprint:"), strings.HasPrefix(line, "a=mid:"),
			strings.HasPrefix(line, "a=setup:"), strings.HasPrefix(line, "a=group:"),
			strings.HasPrefix(line, "a=sctp-port:"), line == "a=ice-lite",
			line == "a=sendonly", line == "a=recvonly", line == "a=sendrecv", line == "a=inactive":
			shape = append(shape, line)
		}
	}
	return shape, ufrag, password
}
