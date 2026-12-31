//go:build android && cgo

package main

/*
#include <stdint.h>
*/
import "C"

import (
	"sync"
	"time"
	"unsafe"
)

// Exactly one projection per process. The monotonically increasing handle
// prevents a callback draining an old encoder from reaching a later viewer.
var mobile struct {
	sync.Mutex
	id      int64
	current *share
}

func mobileShare(id C.int64_t) *share {
	mobile.Lock()
	defer mobile.Unlock()
	if mobile.id != int64(id) {
		return nil
	}
	return mobile.current
}

//export remoteShareNew
func remoteShareNew(playback C.int) C.int64_t {
	mobile.Lock()
	defer mobile.Unlock()
	if mobile.current != nil {
		return 0
	}
	mobile.id++
	mobile.current = newShare(playback == 1)
	return C.int64_t(mobile.id)
}

//export remoteAudioRequest
func remoteAudioRequest(id C.int64_t) C.int {
	if s := mobileShare(id); s != nil {
		return C.int(s.audioRequest())
	}
	return 0
}

//export remoteSetPointer
func remoteSetPointer(id C.int64_t, enabled C.int) C.int {
	if s := mobileShare(id); s != nil && s.setPointer(enabled == 1) {
		return 1
	}
	return 0
}

//export remoteTakePointer
func remoteTakePointer(id C.int64_t) C.int64_t {
	if s := mobileShare(id); s != nil && s.status() > 0 {
		return C.int64_t(s.pointer.take(time.Now()))
	}
	return 0
}

//export remoteAudioError
func remoteAudioError(id C.int64_t, request C.int) {
	if s := mobileShare(id); s != nil && request > 0 {
		s.failAudio(uint32(request))
	}
}

//export remoteRevokeAudio
func remoteRevokeAudio(id C.int64_t) {
	if s := mobileShare(id); s != nil {
		s.revokeAudio()
	}
}

//export remoteShareAudio
func remoteShareAudio(id C.int64_t, request C.int, data unsafe.Pointer, n C.int, pts C.int64_t) C.int {
	s := mobileShare(id)
	if s == nil || request <= 0 || data == nil || n < 1 || n > maxOpusPacket || !s.sampleAudio(uint32(request), unsafe.Slice((*byte)(data), n), int64(pts)) {
		return 0
	}
	return 1
}

//export remoteShareClose
func remoteShareClose(id C.int64_t) {
	mobile.Lock()
	defer mobile.Unlock()
	if mobile.id == int64(id) && mobile.current != nil {
		mobile.current.close()
		mobile.current = nil
	}
}

//export remoteShareAnswer
func remoteShareAnswer(id C.int64_t, servers unsafe.Pointer, n C.int, offer unsafe.Pointer, k C.int, result unsafe.Pointer) C.int {
	s := mobileShare(id)
	if s == nil || n < 2 || n > 8192 || k <= 0 || k > 48<<10 {
		return 0
	}
	answer, err := s.answer(C.GoBytes(servers, n), string(C.GoBytes(offer, k)))
	if err != nil || s.ctx.Err() != nil || len(answer) > 48<<10 {
		return 0
	}
	return C.int(copy(unsafe.Slice((*byte)(result), len(answer)), answer))
}

//export remoteShareState
func remoteShareState(id C.int64_t) C.int {
	s := mobileShare(id)
	if s == nil {
		return -1
	}
	value := s.status()
	if value > 0 && s.refresh.Swap(false) {
		value |= 1 << 16
	}
	return C.int(value)
}

//export remoteShareFrame
func remoteShareFrame(id C.int64_t, data unsafe.Pointer, n C.int, pts C.int64_t) C.int {
	s := mobileShare(id)
	if s == nil || n < 1 || n > maxAccessUnit || !s.frame(unsafe.Slice((*byte)(data), n), int64(pts)) {
		return 0
	}
	return 1
}
