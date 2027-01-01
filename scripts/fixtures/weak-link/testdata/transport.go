// Compiled only via the test driver's Go overlay. No capture or SendInput.
package main

import (
	"bufio"
	"context"
	"fmt"
	"image"
	"math/rand/v2"
	"net"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/transport/v5"
	"github.com/pion/transport/v5/stdnet"
	"github.com/pion/webrtc/v4"
)

type limitedNetwork struct{ transport.Net }
type limitedDatagram struct {
	when   time.Time
	addr   net.Addr
	data   []byte
	jitter time.Duration
}
type receivedDatagram struct {
	when time.Time
	addr net.Addr
	data []byte
	err  error
}
type limitedSocket struct {
	transport.UDPConn
	mu                 sync.Mutex
	once               sync.Once
	next               time.Time
	pending            chan limitedDatagram
	incoming           chan receivedDatagram
	received           atomic.Uint64
	lost               atomic.Uint64
	backlog            atomic.Int64
	done               chan struct{}
	dropped, sent      uint64
	largeVideo         uint64
	lossSecond         int64
	tokens, budgetTime int64
	random             *rand.Rand
	deferred           atomic.Int32
}

func labInt(key string, low, high int) int {
	value, err := strconv.Atoi(os.Getenv("REMOTE_TEST_" + key))
	if err != nil || value < low || value > high {
		panic("invalid network test setting: " + key)
	}
	return value
}

var (
	normal     = labInt("NORMAL", 250, 100000)
	limited    = labInt("LIMIT", 250, 100000)
	delay      = time.Duration(labInt("DELAY", 0, 1500)) * time.Millisecond
	threshold  = time.Duration(labInt("QUEUE", 50, 5000)) * time.Millisecond
	firstFrame atomic.Int64
	edgeSize   atomic.Int64
	edgeBytes  atomic.Int64
	frameCode  atomic.Uint32
	tapCount   atomic.Uint32
	videoPT    atomic.Uint32
	omitDrain  atomic.Bool
	condition  = os.Getenv("REMOTE_TEST_CONDITION")
	playout    = os.Getenv("REMOTE_TEST_PLAYOUT") == "1"
)

func labProtection(clock, pt uint32, enabled bool) {
	if clock == 90000 {
		videoPT.Store(pt)
		fmt.Fprintln(os.Stderr, "lab-protection", enabled)
	}
}

func labParity(size int) {
	fmt.Fprintln(os.Stderr, "lab-parity", time.Now().UnixMilli(), size)
}

// For the parity A/B test only. Permanently omit the final packet of one
// protected group in each 5s interval, including all of its retransmissions.
// "parity" selects a non-marker and "tail" selects a short frame marker.
// WebView presentation of the exact timestamp distinguishes useful
// repairs from receipt of parity bytes.
var labLoss struct {
	sync.Mutex
	stamps [5]uint32
	seqs   [5]uint16
}

func labWithhold(stamp uint32, seq uint16, last bool) bool {
	labLoss.Lock()
	defer labLoss.Unlock()
	for i, t := range labLoss.stamps {
		if t != 0 && stamp == t && labLoss.seqs[i] == seq {
			fmt.Fprintln(os.Stderr, "lab-withheld-again", stamp)
			return true
		}
	}
	start := int64(17000)
	if playout {
		// The WebView2 fixture switches to full size first and drives
		// clicks from second 30 through second 60.
		start = 31000
	}
	elapsed := time.Now().UnixMilli() - firstFrame.Load() - start
	if !last || stamp == 0 || elapsed < 0 || elapsed >= 25000 {
		return false
	}
	i := elapsed / 5000
	if labLoss.stamps[i] != 0 {
		return false
	}
	labLoss.stamps[i], labLoss.seqs[i] = stamp, seq
	fmt.Fprintln(os.Stderr, "lab-withheld", stamp)
	return true
}

func labTransport(settings *webrtc.SettingEngine) {
	network, err := stdnet.NewNet()
	if err != nil {
		panic(err)
	}
	settings.SetNet(&limitedNetwork{network})
}

func (n *limitedNetwork) ListenUDP(network string, local *net.UDPAddr) (transport.UDPConn, error) {
	c, err := n.Net.ListenUDP(network, local)
	if err != nil {
		return nil, err
	}
	sock := &limitedSocket{UDPConn: c, pending: make(chan limitedDatagram, 4096), done: make(chan struct{}),
		random: rand.New(rand.NewPCG(7, 391))}
	if condition == "duplex" || condition == "return" || condition == "roam" || condition == "blackout" || condition == "ackgap" {
		sock.incoming = make(chan receivedDatagram, 512)
		go sock.readLoop()
	}
	go sock.writeLoop()
	go sock.sample()
	return sock, nil
}

// Keep return-path serialization independent of outbound video. Waiting
// inside the raw socket read itself would charge a full RTT per datagram.
func labElapsed(now time.Time) int64 {
	start := firstFrame.Load()
	if start == 0 {
		return -1
	}
	ms := now.UnixMilli() - start
	if condition == "roam" {
		return ms % 90000
	}
	return ms
}

func (s *limitedSocket) readLoop() {
	rng := rand.New(rand.NewPCG(31, 211))
	buf := make([]byte, 65536)
	var next time.Time
	lastGap := int64(-1)
	for {
		n, addr, err := s.UDPConn.ReadFrom(buf)
		if err != nil {
			select {
			case s.incoming <- receivedDatagram{err: err}:
			case <-s.done:
			}
			return
		}
		now := time.Now()
		elapsed := labElapsed(now)
		kbps, latency, loss := 1200, 43, 0
		if condition == "ackgap" {
			kbps, latency = 256, 72
			// A single lost datagram during otherwise sparse interaction.
			// Match only the public DTLS record type on the fixture socket.
			// There is no knowledge of which user message, if any, it holds.
			if elapsed >= 14000 && elapsed < 62000 && n > 0 && buf[0] == 23 {
				slot := (elapsed - 14000) / 4000
				if slot > lastGap {
					lastGap = slot
					loss = 1000
					fmt.Fprintln(os.Stderr, "lab-gap", elapsed)
				}
			}
		}
		if elapsed >= 16000 && elapsed < 42000 {
			switch condition {
			case "return":
				kbps, latency, loss = 112, 75+rng.IntN(32), 30
			case "duplex", "roam":
				kbps, latency, loss = 384, 65+rng.IntN(26), 12
			case "blackout":
				if elapsed >= 21000 && elapsed < 25500 {
					loss = 1000
				}
			}
		}
		if next.Before(now) {
			next = now
		}
		finish := next.Add(time.Duration((n+28)*8) * time.Millisecond / time.Duration(kbps))
		if finish.Sub(now) > 240*time.Millisecond || len(s.incoming) == cap(s.incoming) {
			s.lost.Add(1)
			continue
		}
		next = finish
		s.backlog.Store(next.UnixMilli())
		if loss > 0 && rng.IntN(1000) < loss {
			s.lost.Add(1)
			continue
		}
		item := receivedDatagram{when: next.Add(time.Duration(latency) * time.Millisecond),
			addr: addr, data: append([]byte(nil), buf[:n]...)}
		select {
		case <-s.done:
			return
		case s.incoming <- item:
		}
	}
}

func (s *limitedSocket) ReadFrom(dst []byte) (int, net.Addr, error) {
	if s.incoming == nil {
		return s.UDPConn.ReadFrom(dst)
	}
	select {
	case <-s.done:
		return 0, nil, net.ErrClosed
	case packet := <-s.incoming:
		if packet.err != nil {
			return 0, nil, packet.err
		}
		if wait := time.Until(packet.when); wait > 0 {
			select {
			case <-s.done:
				return 0, nil, net.ErrClosed
			case <-time.After(wait):
			}
		}
		s.received.Add(1)
		return copy(dst, packet.data), packet.addr, nil
	}
}

func (s *limitedSocket) sample() {
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-s.done:
			return
		case <-tick.C:
			s.mu.Lock()
			wait, sent, dropped := max(0, time.Until(s.next).Milliseconds()), s.sent, s.dropped
			s.mu.Unlock()
			if sent > 0 {
				if s.incoming != nil && s.received.Load() > 0 {
					now := time.Now().UnixMilli()
					fmt.Fprintln(os.Stderr, "lab-return", now, max(0, s.backlog.Load()-now), s.received.Load(), s.lost.Load())
				}
				if os.Getenv("REMOTE_TEST_FILE_SCENE") == "1" && firstFrame.Load() > 0 {
					labRoute("queue", wait, sent, dropped)
				}
				fmt.Fprintln(os.Stderr, "lab-queue", time.Now().UnixMilli(), wait, sent, dropped)
			}
		}
	}
}

func (s *limitedSocket) writeLoop() {
	for {
		select {
		case <-s.done:
			return
		case item := <-s.pending:
			if after := time.Until(item.when); after > 0 {
				timer := time.NewTimer(after)
				select {
				case <-s.done:
					timer.Stop()
					return
				case <-timer.C:
				}
			}
			if item.jitter > 0 && s.deferred.Load() < 64 {
				s.deferred.Add(1)
				time.AfterFunc(item.jitter, func() {
					defer s.deferred.Add(-1)
					select {
					case <-s.done:
					default:
						_, _ = s.UDPConn.WriteTo(item.data, item.addr)
					}
				})
			} else {
				_, _ = s.UDPConn.WriteTo(item.data, item.addr)
			}
		}
	}
}

func (s *limitedSocket) Close() error {
	s.once.Do(func() { close(s.done) })
	return s.UDPConn.Close()
}

func (s *limitedSocket) WriteTo(data []byte, a net.Addr) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	select {
	case <-s.done:
		return 0, net.ErrClosed
	default:
	}
	now := time.Now()
	kbps := normal
	var jitter time.Duration
	if elapsed := labElapsed(now); elapsed >= 0 {
		constrained := elapsed >= 16000 && elapsed < 42000
		if playout {
			// The Windows trial first sets 720p, then verifies a full-size
			// picture before reducing sustained throughput.
			constrained = elapsed >= 28500 && elapsed < 64500
		}
		if constrained {
			kbps = limited
			// A short train can arrive at 8 Mbps while sustained media is
			// limited to a fraction of that. No OS-level shaping is used.
			if condition == "bucket" || condition == "cleanbucket" {
				kbps = normal
				stamp := now.UnixMicro()
				s.tokens = min(int64(12500), s.tokens+(stamp-s.budgetTime)*int64(limited)/8000)
				s.budgetTime = stamp
				cost := int64(len(data) + 28)
				if len(data) > 300 && s.tokens < cost {
					if second := elapsed / 1000; second != s.lossSecond {
						s.lossSecond = second
						fmt.Fprintln(os.Stderr, "lab-bucket", second)
						if playout {
							labRoute("policed", second)
						}
					}
					s.dropped++
					return len(data), nil
				}
				s.tokens -= cost
				if condition == "bucket" && s.random.IntN(1000) < 8 {
					s.dropped++
					return len(data), nil
				}
			}
			// Drop datagrams on the synthetic host's outgoing socket only.
			// The rate applies before retransmission, including to replies.
			if condition == "loss1" || condition == "loss8" {
				loss := 40
				if elapsed%12000 < 1000 {
					loss = 179
				}
				if s.random.IntN(1000) < loss {
					// Record the first actual random drop per second, separately
					// from tail drops caused solely by the queue limit.
					if second := elapsed / 1000; second != s.lossSecond {
						s.lossSecond = second
						fmt.Fprintln(os.Stderr, "lab-loss", second, loss)
						if playout {
							labRoute("random", second, loss)
						}
					}
					s.dropped++
					return len(data), nil
				}
			}
			if condition == "edge" || condition == "wideedge" {
				kbps = normal
				if size := edgeSize.Load(); size != 0 {
					// Start the drop partway through an actual large picture.
					// Exercise the case where its first train still looks fast.
					prefix := edgeBytes.Add(int64(len(data)))
					if prefix >= size/3 {
						kbps = limited
						if prefix-int64(len(data)) < size/3 {
							fmt.Fprintln(os.Stderr, "lab-collapse", now.UnixMilli(), size, prefix)
						}
					}
				}
			}
			// Only this fixture's near-MTU video packets. Skip STUN, DTLS,
			// audio, control, and the optional parity stream.
			if condition == "sparse" && len(data) >= 1000 && data[0]>>6 == 2 && uint32(data[1]&127) == videoPT.Load() {
				s.largeVideo++
				if s.largeVideo%61 == 0 {
					s.dropped++
					return len(data), nil
				}
			}
			if condition == "random" && s.random.IntN(1000) < 20 ||
				condition == "burst" && elapsed%3200 < 75 ||
				(condition == "duplex" || condition == "roam") && s.random.IntN(1000) < 8 ||
				(condition == "outage" || condition == "blackout") && elapsed >= 21000 && elapsed < 25500 {
				s.dropped++
				return len(data), nil
			}
			if condition == "jitter" && s.random.IntN(100) < 8 {
				jitter = time.Duration(10+s.random.IntN(65)) * time.Millisecond
			}
		}
		if condition == "roam" && elapsed >= 58000 && elapsed < 68000 && elapsed%3200 < 70 {
			s.dropped++
			return len(data), nil
		}
	}
	if s.next.Before(now) {
		s.next = now
	}
	// Include IPv4/UDP headers. Drop at the tail instead of blocking the sender.
	next := s.next.Add(time.Duration((len(data)+28)*8) * time.Millisecond / time.Duration(kbps))
	if next.Sub(now) > threshold || len(s.pending) == cap(s.pending) {
		s.dropped++
	} else {
		s.next = next
		s.sent++
		s.pending <- limitedDatagram{next.Add(delay), a, append([]byte(nil), data...), jitter}
	}
	return len(data), nil
}

func (s *limitedSocket) WriteToUDP(data []byte, a *net.UDPAddr) (int, error) {
	return s.WriteTo(data, a)
}

func labFrame(size int, meta any) {
	now := time.Now().UnixMilli()
	firstFrame.CompareAndSwap(0, now)
	if (condition == "edge" || condition == "wideedge") && now-firstFrame.Load() >= 16000 && size >= 128*1024 {
		edgeSize.CompareAndSwap(0, int64(size))
	}
	info, _ := meta.(videoFrameInfo)
	fmt.Fprintln(os.Stderr, "lab-frame", now, info.width, info.height, size)
}

func labReceiver(q *videoQuality, loss, rtt, buffer, nacks, dropped, load int) {
	fmt.Fprintln(os.Stderr, "lab-receiver", time.Now().UnixMilli(), loss, rtt, buffer, nacks, dropped, load,
		q.encoder.limited(), q.target, q.fpsTarget.tier, q.spatial.tier)
}

func labQuality(q *videoQuality, cmd []byte) {
	now := time.Now()
	q.mu.Lock()
	defer q.mu.Unlock()
	fmt.Fprintf(os.Stderr, "lab-quality %d %d %d %d %x\n", now.UnixMilli(), q.delivery.estimate(now),
		q.delivery.pacingRate(now), q.budget.limitKbps(), cmd)
}

func labTrain(m *deliveryMeter, now time.Time, n, reported int) {
	elapsed := now.UnixMilli() - firstFrame.Load()
	if elapsed < 15800 || elapsed > 20500 {
		return
	}
	pace, updated, sent := m.pacingSample(now)
	m.mu.Lock()
	flight := m.sentBytes - m.seenBytes
	m.mu.Unlock()
	fmt.Fprintln(os.Stderr, "lab-train", elapsed, n, reported, m.estimate(now), pace,
		now.Sub(updated).Milliseconds(), now.Sub(sent).Milliseconds(), flight)
}

var (
	labLastWidth uint32 // video writer only
	lostScale    atomic.Uint64
)

func labScale(width, stamp uint32) {
	if width > 0 && width < labLastWidth && time.Now().UnixMilli()-firstFrame.Load() >= 16000 {
		lostScale.CompareAndSwap(0, uint64(stamp)+1)
	}
	labLastWidth = width
}

func labOmitScale(clock, stamp uint32) bool {
	if clock != 90000 || lostScale.Load() != uint64(stamp)+1 {
		return false
	}
	fmt.Fprintln(os.Stderr, "lab-scale-lost", stamp)
	return true
}

func labStart(label string) {
	fmt.Fprintln(os.Stderr, "lab-start", label, time.Now().UnixMilli())
}

func labRefresh(now time.Time) {
	fmt.Fprintln(os.Stderr, "lab-refresh", now.UnixMilli())
}

func labStamp(stamp uint32, meta any) {
	if os.Getenv("REMOTE_TEST_MARKER") != "" {
		info, _ := meta.(videoFrameInfo)
		fmt.Fprintln(os.Stderr, "lab-stamp", stamp, frameCode.Load(), time.Now().UnixMilli(), info.width)
	}
}

func labRoute(label string, args ...any) {
	if path := os.Getenv("REMOTE_TEST_ROUTE_LOG"); path != "" {
		if f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600); err == nil {
			fmt.Fprintln(f, time.Now().UnixMilli(), label, args)
			f.Close()
		}
	}
}

type appliedMove struct {
	sequence uint32
	micros   int64
}

type inertInput struct {
	moves []appliedMove
}

var labPosition atomic.Uint32

var labCursorSlot atomic.Int64

// Suppress only the first new epoch per window, never a later refresh.
func labDropCursor() bool {
	elapsed := labElapsed(time.Now())
	if elapsed < 14000 || elapsed >= 62000 {
		return false
	}
	slot := 1 + (elapsed-14000)/4000
	if labCursorSlot.Swap(slot) == slot {
		return false
	}
	fmt.Fprintln(os.Stderr, "lab-cursor-lost", elapsed)
	return true
}

func labCursor() (int32, int32, uintptr, bool) {
	p := labPosition.Load()
	return int32(((p>>16)*2559 + 32767) / 65535), int32(((p&65535)*1599 + 32767) / 65535), 0, true
}

func labPreview(display captureDisplay, edge int) *image.RGBA {
	grid := image.NewRGBA(image.Rect(0, 0, edge, edge*5/8))
	for i := 0; i < len(grid.Pix); i += 4 {
		grid.Pix[i] = byte(i / 4 % edge * 255 / edge)
		grid.Pix[i+1] = byte(i / 4 / edge * 255 / edge)
		grid.Pix[i+2] = display.name[len(display.name)-1]
		grid.Pix[i+3] = 255
	}
	return grid
}

func labDisplays() []captureDisplay {
	return readDisplays("DISPLAY1 0 0 2560 1600 1\nDISPLAY2 2560 0 2560 1600 0")
}

func labInput(context.Context, context.CancelFunc) (inputDevice, error) {
	labPosition.Store(0x80008000)
	if os.Getenv("REMOTE_TEST_FILE_SCENE") == "1" {
		firstFrame.Store(time.Now().UnixMilli())
		labRoute("file-scene", condition)
	}
	return &inertInput{}, nil
}
func (inertInput) key(code byte, down bool) (bool, error) {
	labRoute("key", code, down)
	if code == 66 && !down && os.Getenv("REMOTE_TEST_DROP_DRAIN") == "1" {
		omitDrain.Store(true)
	}
	fmt.Fprintln(os.Stderr, "lab-key", time.Now().UnixMilli(), code, down)
	return true, nil
}
func (inertInput) button(button byte, down bool, at *inputPoint) (bool, error) {
	if at != nil {
		labPosition.Store(uint32(at.x)<<16 | uint32(at.y))
	}
	if playout {
		labRoute("tap", button, down)
	}
	if button == 0 && os.Getenv("REMOTE_TEST_MARKER") != "" {
		if playout && !down {
			// One synthetic marker per completed press. At 720 ms between
			// presses the same code cannot recur in the 8 s matching window.
			fmt.Fprintln(os.Stderr, "lab-marker", 1+5*(tapCount.Add(1)-1)%14)
		} else if !playout && down && at != nil {
			fmt.Fprintln(os.Stderr, "lab-marker", at.x>>12)
		}
	}
	fmt.Fprintln(os.Stderr, "lab-button", time.Now().UnixMilli(), button, down)
	return true, nil
}
func (inertInput) shortcut(code byte) (int, error) {
	fmt.Fprintln(os.Stderr, "lab-shortcut", time.Now().UnixMilli(), code)
	return 4, nil
}
func (inertInput) move(x, y uint16) error {
	labPosition.Store(uint32(x)<<16 | uint32(y))
	return nil
}
func (inertInput) wheel(int8) error  { return nil }
func (inertInput) text(string) error { return nil }

// Called only in the paced mouse overlay, under remoteInput's lock.
// Opening the log for every move would put disk I/O on the input path.
// Keep only timing and sequence numbers for the four 4-second runs.
func (d *inertInput) noteMove(sequence uint32) {
	if len(d.moves) < 2048 {
		d.moves = append(d.moves, appliedMove{sequence, time.Now().UnixMicro()})
	}
}

func (d *inertInput) close() {
	if len(d.moves) == 0 {
		return
	}
	f, err := os.OpenFile(os.Getenv("REMOTE_TEST_ROUTE_LOG"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return // The viewer test will fail if any final position is missing.
	}
	defer f.Close()
	out := bufio.NewWriter(f)
	for _, move := range d.moves {
		fmt.Fprintf(out, "%d motion [%d %d]\n", move.micros/1000, move.sequence, move.micros)
	}
	out.Flush()
	d.moves = nil
}
