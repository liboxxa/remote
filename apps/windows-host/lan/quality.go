package main

import (
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	qualityAuto    = "a"
	qualityLow     = 0
	qualityHigh    = 2
	quality120     = 3
	qualityCadence = 900 * time.Millisecond
)

var qualityFPS = [...]int{15, 24, 30, 120}

type videoQuality struct {
	mu           sync.Mutex
	available    bool
	highRefresh  bool
	mode         string
	target       int
	revision     uint64
	lastFeedback time.Time
	poor, good   int
	lastKeyframe time.Time
	keyframe     bool
}

func newVideoQuality() *videoQuality {
	return &videoQuality{mode: qualityAuto, target: qualityHigh}
}

func (q *videoQuality) command(command string, now time.Time) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if !q.available {
		return
	}
	if mode, ok := strings.CutPrefix(command, "set/"); ok {
		switch mode {
		case qualityAuto:
			q.target = min(q.target, qualityHigh)
		case "0", "1", "2":
			q.target = int(mode[0] - '0')
		case "3":
			if !q.highRefresh {
				return
			}
			q.target = quality120
		default:
			return
		}
		if mode != q.mode {
			q.mode, q.poor, q.good = mode, 0, 0
		}
		q.revision++
		return
	}
	if q.mode != qualityAuto || now.Sub(q.lastFeedback) < qualityCadence {
		return
	}
	fields, ok := strings.CutPrefix(command, "net/")
	if !ok {
		return
	}
	samples := strings.Split(fields, "/")
	if len(samples) != 4 {
		return
	}
	loss, errLoss := strconv.Atoi(samples[0])
	rtt, errRTT := strconv.Atoi(samples[1])
	buffer, errBuffer := strconv.Atoi(samples[2])
	nacks, errNACK := strconv.Atoi(samples[3])
	if errLoss != nil || errRTT != nil || errBuffer != nil || errNACK != nil || loss < 0 || loss > 1000 ||
		rtt < -1 || rtt > 5000 || buffer < -1 || buffer > 5000 || nacks < -1 || nacks > 999 {
		return
	}
	if now.Sub(q.lastFeedback) > 3*time.Second {
		q.poor, q.good = 0, 0
	}
	q.lastFeedback = now
	switch {
	case loss >= 35 || nacks >= 6 || buffer >= 180 || (rtt >= 350 && buffer >= 75):
		q.poor++
		q.good = 0
		if q.poor == 2 {
			if q.target > qualityLow {
				q.target--
			}
			q.poor = 0
		}
	case loss <= 8 && nacks <= 1 && rtt >= 0 && rtt < 200 && buffer >= 0 && buffer <= 100:
		q.good++
		q.poor = 0
		if q.good == 8 {
			if q.target < qualityHigh {
				q.target++
			}
			q.good = 0
		}
	default:
		q.poor, q.good = 0, 0
	}
}

func (q *videoQuality) frame(applied int, highRefresh bool) (string, int, uint64) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.available = true
	q.highRefresh = highRefresh
	if q.mode == "3" && !highRefresh {
		q.mode, q.target = qualityAuto, qualityHigh
		q.revision++
	}
	status := "quality/" + q.mode + "/" + strconv.Itoa(applied)
	if highRefresh {
		status += "/3"
	}
	return status, q.target, q.revision
}

func (q *videoQuality) requestKeyframe(now time.Time) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if now.Sub(q.lastKeyframe) >= time.Second {
		q.keyframe = true
	}
}

func (q *videoQuality) takeKeyframe(now time.Time) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if !q.keyframe {
		return false
	}
	q.keyframe = false
	q.lastKeyframe = now
	return true
}
