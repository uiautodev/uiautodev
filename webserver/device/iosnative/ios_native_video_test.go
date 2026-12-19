package iosnative

import (
	"encoding/binary"
	"errors"
	"testing"
)

func TestNativeRTCPKeyframeRequest(t *testing.T) {
	const local, remote = 0x11223344, 0x55667788
	packet := buildNativeRTCPKeyframeRequest(local, remote, 7)
	if len(packet)%4 != 0 {
		t.Fatalf("packet length %d is not 32-bit aligned", len(packet))
	}
	type rtcpPacket struct {
		pt   byte
		body []byte
	}
	var sub []rtcpPacket
	for off := 0; off < len(packet); {
		if off+4 > len(packet) {
			t.Fatalf("truncated RTCP sub-packet at %d", off)
		}
		length := (int(binary.BigEndian.Uint16(packet[off+2:off+4])) + 1) * 4
		if off+length > len(packet) {
			t.Fatalf("sub-packet at %d overruns %d bytes", off, len(packet))
		}
		sub = append(sub, rtcpPacket{pt: packet[off+1], body: packet[off : off+length]})
		off += length
	}
	if len(sub) != 4 {
		t.Fatalf("got %d RTCP sub-packets, want 4", len(sub))
	}
	if sub[0].pt != 201 || sub[1].pt != 202 || sub[2].pt != 206 || sub[3].pt != 206 {
		t.Fatalf("sub-packet types = %d %d %d %d", sub[0].pt, sub[1].pt, sub[2].pt, sub[3].pt)
	}
	if sub[2].body[0]&0x1f != 1 || sub[3].body[0]&0x1f != 4 {
		t.Fatalf("feedback formats = %d %d", sub[2].body[0]&0x1f, sub[3].body[0]&0x1f)
	}
	if binary.BigEndian.Uint32(sub[2].body[8:12]) != remote {
		t.Fatalf("PLI media SSRC = %#x", binary.BigEndian.Uint32(sub[2].body[8:12]))
	}
	if binary.BigEndian.Uint32(sub[3].body[12:16]) != remote || sub[3].body[16] != 7 {
		t.Fatalf("FIR = %x", sub[3].body)
	}
	if binary.BigEndian.Uint32(sub[3].body[8:12]) != 0 {
		t.Fatalf("FIR media source SSRC must be zero, got %x", sub[3].body[8:12])
	}
}

func TestNativeVideoStreamSubscribers(t *testing.T) {
	stream := &NativeVideoStream{
		subs:        map[*nativeVideoSubscriber]struct{}{},
		keyframeReq: make(chan struct{}, 1),
	}
	first, unsubFirst := stream.Subscribe()
	second, unsubSecond := stream.Subscribe()
	defer unsubSecond()

	keyFrame := func(v byte) []byte {
		return []byte{0, 0, 0, 1, 19 << 1, v}
	}
	stream.pushFrame(keyFrame(1))
	stream.pushFrame(keyFrame(2))
	var lastFirst, lastSecond []byte
	for len(first) > 0 {
		lastFirst = <-first
	}
	for len(second) > 0 {
		lastSecond = <-second
	}
	if string(lastFirst) != string(keyFrame(2)) || string(lastSecond) != string(keyFrame(2)) {
		t.Fatalf("broadcast frames = %v, %v, want %v", lastFirst, lastSecond, keyFrame(2))
	}

	unsubFirst()
	if _, ok := <-first; ok {
		t.Fatal("unsubscribed channel should be closed")
	}
	stream.pushFrame(keyFrame(3))
	if frame := <-second; string(frame) != string(keyFrame(3)) {
		t.Fatalf("remaining subscriber frame = %v, want %v", frame, keyFrame(3))
	}

	wantErr := errors.New("stream failed")
	stream.reportErr(wantErr)
	if _, ok := <-second; ok {
		t.Fatal("subscriber channel should close after a stream error")
	}
	if err := stream.Err(); !errors.Is(err, wantErr) {
		t.Fatalf("Err() = %v, want %v", err, wantErr)
	}
}

func TestNativeVideoStreamHEVCRecoversWithKeyframeAfterOverflow(t *testing.T) {
	stream := &NativeVideoStream{
		subs:        map[*nativeVideoSubscriber]struct{}{},
		keyframeReq: make(chan struct{}, 1),
	}
	frames, unsubscribe := stream.Subscribe()
	defer unsubscribe()

	keyFrame := []byte{0, 0, 0, 1, 19 << 1, 0x01}
	deltaFrame := []byte{0, 0, 0, 1, 1 << 1, 0x01}
	stream.pushFrame(keyFrame)
	if frame := <-frames; !IsHEVCKeyFrame(frame) {
		t.Fatalf("first frame = %x, want keyframe", frame)
	}
	for i := 0; i < nativeVideoSubscriberBuffer+1; i++ {
		stream.pushFrame(deltaFrame)
	}
	if got := len(frames); got != 0 {
		t.Fatalf("subscriber kept %d stale frames after overflow", got)
	}
	select {
	case <-stream.keyframeReq:
	default:
		t.Fatal("overflowing HEVC subscriber did not request a keyframe")
	}
	// Delta frames are discarded while waiting for a new keyframe.
	stream.pushFrame(deltaFrame)
	if got := len(frames); got != 0 {
		t.Fatalf("delta frame delivered while waiting for keyframe: %d queued", got)
	}
	stream.pushFrame(keyFrame)
	if frame := <-frames; !IsHEVCKeyFrame(frame) {
		t.Fatalf("recovery frame = %x, want keyframe", frame)
	}
}

func TestNativeVideoStreamLateSubscriberRequestsKeyframe(t *testing.T) {
	stream := &NativeVideoStream{
		subs:        map[*nativeVideoSubscriber]struct{}{},
		keyframeReq: make(chan struct{}, 1),
	}
	stream.mu.Lock()
	stream.packetsSeen = 1
	stream.mu.Unlock()
	_, unsubscribe := stream.Subscribe()
	defer unsubscribe()
	select {
	case <-stream.keyframeReq:
	default:
		t.Fatal("late subscriber did not request a keyframe")
	}
}
