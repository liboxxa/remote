package main

import (
	"fmt"
	"os"
	"sync"
	"time"
)

// Only the isolated Windows playout test writes this trace. Keep a single
// append handle for the synthetic host's lifetime, not one open per frame.
var frameLog = sync.OnceValue(func() *os.File {
	f, err := os.OpenFile(os.Getenv("REMOTE_TEST_FRAME_TRACE"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		panic(err)
	}
	return f
})

func labSentFrame(track *videoTrack, frame videoFrameInfo, stamp uint32, size int, began time.Time, tick uint64) {
	now := time.Now()
	m := track.meter()
	rate := m.pacingRate(now)
	m.mu.Lock()
	outstanding, window, age := m.sentBytes-m.seenBytes, m.flightWindow(now), now.Sub(m.seenAt).Milliseconds()
	m.mu.Unlock()
	q := track.quality
	q.mu.Lock()
	ceiling := q.budget.limitKbps()
	q.mu.Unlock()
	fmt.Fprintln(frameLog(), stamp, began.UnixMicro(), tick, frame.captureTick, now.Sub(began).Microseconds(),
		frame.gap.Microseconds(), frame.width, size, rate, ceiling, outstanding, window, age, frameCode.Load())
}
