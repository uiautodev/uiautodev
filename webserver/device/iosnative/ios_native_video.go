package iosnative

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net"
	"strconv"
	"sync"
	"time"

	"github.com/danielpaulus/go-ios/ios"
	"github.com/google/uuid"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
)

const (
	nativeHEVCNALVPS = 32
	nativeHEVCNALSPS = 33
	nativeHEVCNALPPS = 34
	nativeHEVCNALAP  = 48
	nativeHEVCNALFU  = 49

	nativeDisplayserviceNALTrailerHex = "04f00ac0000003000004ec0ab003"
)

var nativeDisplayserviceNALTrailer = mustHexBytes(nativeDisplayserviceNALTrailerHex)

func mustHexBytes(s string) []byte {
	b := make([]byte, len(s)/2)
	for i := 0; i < len(b); i++ {
		v, _ := strconv.ParseUint(s[i*2:i*2+2], 16, 8)
		b[i] = byte(v)
	}
	return b
}

func rtpPayload(packet []byte) ([]byte, bool) {
	if len(packet) < 12 {
		return nil, false
	}
	pt := packet[1] & 0x7f
	if pt >= 64 && pt <= 95 {
		return nil, false
	}
	headerLen := 12 + int(packet[0]&0x0f)*4
	if headerLen > len(packet) {
		return nil, false
	}
	if packet[0]&0x10 != 0 {
		if headerLen+4 > len(packet) {
			return nil, false
		}
		extLen := int(binary.BigEndian.Uint16(packet[headerLen+2 : headerLen+4]))
		headerLen += 4 + extLen*4
	}
	if headerLen > len(packet) {
		return nil, false
	}
	return packet[headerLen:], true
}

func stripDisplayServiceTrailer(nal []byte) []byte {
	if len(nal) >= len(nativeDisplayserviceNALTrailer) &&
		string(nal[len(nal)-len(nativeDisplayserviceNALTrailer):]) == string(nativeDisplayserviceNALTrailer) {
		return nal[:len(nal)-len(nativeDisplayserviceNALTrailer)]
	}
	return nal
}

type nativeHEVCDepacketizer struct {
	fuBuf     []byte
	lastSeq   uint16
	hasSeq    bool
	corruptAU bool
	vps       []byte
	sps       []byte
	pps       []byte
}

func (d *nativeHEVCDepacketizer) push(packet []byte) (payload []byte, seq uint16, ts uint32, ssrc uint32, marker bool, gap bool) {
	payload, ok := rtpPayload(packet)
	if !ok {
		return nil, 0, 0, 0, false, false
	}
	seq = binary.BigEndian.Uint16(packet[2:4])
	ts = binary.BigEndian.Uint32(packet[4:8])
	ssrc = binary.BigEndian.Uint32(packet[8:12])
	marker = packet[1]&0x80 != 0
	if d.hasSeq && seq != d.lastSeq+1 {
		gap = true
	}
	if !d.hasSeq || seq != d.lastSeq-1 {
		d.lastSeq = seq
		d.hasSeq = true
	}
	return payload, seq, ts, ssrc, marker, gap
}

func (d *nativeHEVCDepacketizer) decodeNals(payload []byte, out *[][]byte) {
	if len(payload) < 2 {
		return
	}
	switch nalType := (payload[0] >> 1) & 0x3f; nalType {
	case nativeHEVCNALAP:
		for i := 2; i+2 <= len(payload); {
			size := int(binary.BigEndian.Uint16(payload[i : i+2]))
			i += 2
			if size <= 0 || i+size > len(payload) {
				break
			}
			*out = append(*out, stripDisplayServiceTrailer(payload[i:i+size]))
			i += size
		}
	case nativeHEVCNALFU:
		if len(payload) < 3 {
			return
		}
		fuHeader := payload[2]
		if fuHeader&0x80 != 0 {
			origByte0 := (payload[0] & 0x81) | ((fuHeader & 0x3f) << 1)
			d.fuBuf = append(d.fuBuf[:0], origByte0, payload[1])
			d.fuBuf = append(d.fuBuf, payload[3:]...)
		} else if len(d.fuBuf) > 0 {
			d.fuBuf = append(d.fuBuf, payload[3:]...)
		}
		if fuHeader&0x40 != 0 && len(d.fuBuf) > 0 {
			*out = append(*out, append([]byte(nil), stripDisplayServiceTrailer(d.fuBuf)...))
			d.fuBuf = d.fuBuf[:0]
		}
	default:
		*out = append(*out, stripDisplayServiceTrailer(payload))
	}
}

func nalTypeOf(nal []byte) (byte, bool) {
	if len(nal) < 2 {
		return 0, false
	}
	return (nal[0] >> 1) & 0x3f, true
}

func buildNativeRTCPRR(localSSRC, remoteSSRC, highestSeq uint32) []byte {
	buf := make([]byte, 44)
	buf[0] = 0x81
	buf[1] = 0xC9
	binary.BigEndian.PutUint16(buf[2:4], 7)
	binary.BigEndian.PutUint32(buf[4:8], localSSRC)
	binary.BigEndian.PutUint32(buf[8:12], remoteSSRC)
	binary.BigEndian.PutUint32(buf[16:20], highestSeq)
	buf[32] = 0x81
	buf[33] = 0xCA
	binary.BigEndian.PutUint16(buf[34:36], 2)
	binary.BigEndian.PutUint32(buf[36:40], localSSRC)
	buf[40] = 0x01
	return buf
}

// buildNativeRCTLReporter builds AVConference's RTCP APP RCTL report that
// paces the device's encoder; without it the rate controller throttles frame
// rate under motion.
func buildNativeRCTLReporter(localSSRC uint32, clockMS, frames, highestSeq uint16) []byte {
	buf := make([]byte, 32)
	buf[0] = 0x80
	buf[1] = 0xCC
	binary.BigEndian.PutUint16(buf[2:4], 7)
	binary.BigEndian.PutUint32(buf[4:8], localSSRC)
	copy(buf[8:12], "RCTL")
	copy(buf[12:16], []byte{0x85, 0x00, 0x00, 0x04})
	binary.BigEndian.PutUint16(buf[16:18], frames)
	binary.BigEndian.PutUint16(buf[24:26], clockMS)
	binary.BigEndian.PutUint16(buf[28:30], highestSeq)
	return buf
}

// buildNativeRTCPKeyframeRequest builds a compound RR + SDES(CNAME) + PLI +
// FIR packet. AVConference expects a well-formed compound RTCP packet and an
// incrementing FIR sequence number.
func buildNativeRTCPKeyframeRequest(localSSRC, remoteSSRC uint32, firSeq uint8) []byte {
	// Receiver Report with zero report blocks: 8 bytes.
	rr := make([]byte, 8)
	rr[0] = 0x80
	rr[1] = 201
	binary.BigEndian.PutUint16(rr[2:4], 1)
	binary.BigEndian.PutUint32(rr[4:8], localSSRC)

	// SDES with a single CNAME chunk.
	cname := "uiautodev"
	sdes := make([]byte, 0, 4+4+2+len(cname)+4)
	sdes = append(sdes, 0x81, 202, 0, 0)
	sdes = binary.BigEndian.AppendUint32(sdes, localSSRC)
	sdes = append(sdes, 1, byte(len(cname)))
	sdes = append(sdes, cname...)
	sdes = append(sdes, 0)
	for len(sdes)%4 != 0 {
		sdes = append(sdes, 0)
	}
	binary.BigEndian.PutUint16(sdes[2:4], uint16(len(sdes)/4-1))

	// Picture Loss Indication.
	pli := make([]byte, 12)
	pli[0] = 0x81
	pli[1] = 206
	binary.BigEndian.PutUint16(pli[2:4], 2)
	binary.BigEndian.PutUint32(pli[4:8], localSSRC)
	binary.BigEndian.PutUint32(pli[8:12], remoteSSRC)

	// Full Intra Request. The media source SSRC must be zero; the target SSRC
	// and sequence number sit in the FCI entry.
	fir := make([]byte, 20)
	fir[0] = 0x84
	fir[1] = 206
	binary.BigEndian.PutUint16(fir[2:4], 4)
	binary.BigEndian.PutUint32(fir[4:8], localSSRC)
	binary.BigEndian.PutUint32(fir[12:16], remoteSSRC)
	fir[16] = firSeq

	out := make([]byte, 0, len(rr)+len(sdes)+len(pli)+len(fir))
	out = append(out, rr...)
	out = append(out, sdes...)
	out = append(out, pli...)
	out = append(out, fir...)
	return out
}

func buildNativeRCTLCompanion(localSSRC, ts uint32) []byte {
	buf := make([]byte, 16)
	buf[0] = 0x80
	buf[1] = 0xCC
	binary.BigEndian.PutUint16(buf[2:4], 3)
	binary.BigEndian.PutUint32(buf[4:8], localSSRC)
	binary.BigEndian.PutUint32(buf[8:12], 5)
	binary.BigEndian.PutUint32(buf[12:16], ts)
	return buf
}

// nativeVideoSubscriberBuffer holds about a second and a half of frames at
// 60 fps so normal scheduling jitter never drops a reference frame.
const nativeVideoSubscriberBuffer = 90

type nativeVideoSubscriber struct {
	ch            chan []byte
	needsKeyframe bool
}

// IsHEVCKeyFrame reports whether an Annex-B access unit contains an IRAP
// (key) picture NAL unit.
func IsHEVCKeyFrame(frame []byte) bool {
	for i := 4; i < len(frame); i++ {
		if frame[i-4] == 0 && frame[i-3] == 0 && frame[i-2] == 0 && frame[i-1] == 1 {
			nalType := (frame[i] >> 1) & 0x3f
			if nalType >= 16 && nalType <= 23 {
				return true
			}
		}
	}
	return false
}

type NativeVideoStream struct {
	tunnel    *mediaTunnel
	udp       *gonet.UDPConn
	display   *nativeDisplayService
	sessionID uuid.UUID
	cancel    context.CancelFunc
	closeOnce sync.Once
	// keyframeReq asks the RTCP loop for a fresh device keyframe.
	keyframeReq chan struct{}
	firSeq      uint8
	// codecString is derived from the SPS for the WebCodecs config message.
	codecString string

	subsMu     sync.Mutex
	subs       map[*nativeVideoSubscriber]struct{}
	subsClosed bool
	errMu      sync.Mutex
	streamErr  error
	entry      *nativeVideoStreamEntry

	mu            sync.Mutex
	writeMu       sync.Mutex
	localSSRC     uint32
	remoteAddr    *net.UDPAddr
	remoteSSRC    uint32
	highestSeq    uint32
	lastTS        uint32
	packetsIn     uint16
	lastFramePkts uint16
	packetsSeen   uint32
	firstSeqExt   uint32
	hasFirstSeq   bool
	framesSeen    uint32
}

func (s *NativeVideoStream) onRTPPacket(addr net.Addr, ssrc uint32, seq uint16, ts uint32, marker bool) (sendAck bool, remote *net.UDPAddr) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if udpAddr, ok := addr.(*net.UDPAddr); ok {
		s.remoteAddr = udpAddr
	}
	if ssrc != 0 {
		s.remoteSSRC = ssrc
	}
	if seq != 0 {
		s.highestSeq = extendNativeSequence(s.highestSeq, seq)
		if !s.hasFirstSeq {
			s.firstSeqExt = s.highestSeq
			s.hasFirstSeq = true
		}
	}
	s.packetsSeen++
	s.packetsIn++
	s.lastTS = ts
	if !marker {
		return false, s.remoteAddr
	}
	s.lastFramePkts = s.packetsIn
	s.packetsIn = 0
	s.framesSeen++
	return true, s.remoteAddr
}

func (s *NativeVideoStream) getRemoteState() (*net.UDPAddr, uint32, uint16, uint16, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.remoteAddr == nil || s.remoteSSRC == 0 || s.packetsSeen == 0 {
		return nil, 0, 0, 0, false
	}
	relSeq := uint16(0)
	if s.hasFirstSeq {
		relSeq = uint16(s.highestSeq - s.firstSeqExt)
	}
	return s.remoteAddr, s.remoteSSRC, relSeq, uint16(s.framesSeen), true
}

func (s *NativeVideoStream) writeUDP(packet []byte, addr *net.UDPAddr) {
	s.writeMu.Lock()
	_, _ = s.udp.WriteTo(packet, addr)
	s.writeMu.Unlock()
}

func (s *NativeVideoStream) hasSeenPackets() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.packetsSeen > 0
}

func extendNativeSequence(highest uint32, seq uint16) uint32 {
	cycles := (highest >> 16) & 0xffff
	low := uint16(highest & 0xffff)
	if highest != 0 && seq < low && low-seq > 0x8000 {
		cycles = (cycles + 1) & 0xffff
	}
	extended := (cycles << 16) | uint32(seq)
	if highest == 0 || ((extended-highest)&0xffffffff) < 0x80000000 {
		return extended
	}
	return highest
}

// annexB renders collected NALs as Annex-B, prepending remembered parameter
// sets to keyframes that arrive without them.
func (d *nativeHEVCDepacketizer) annexB(nals [][]byte) []byte {
	isKey := false
	for _, nal := range nals {
		if t, ok := nalTypeOf(nal); ok && t >= 16 && t <= 23 {
			isKey = true
			break
		}
	}
	var out []byte
	if isKey {
		for _, nal := range [][]byte{d.vps, d.sps, d.pps} {
			out = append(out, 0x00, 0x00, 0x00, 0x01)
			out = append(out, nal...)
		}
	}
	for _, nal := range nals {
		out = append(out, 0x00, 0x00, 0x00, 0x01)
		out = append(out, nal...)
	}
	return out
}

// observe remembers VPS/SPS/PPS and returns the codec string when an SPS is
// first seen, so the WebCodecs config message can be emitted.
func (d *nativeHEVCDepacketizer) observe(nals [][]byte) (codec string) {
	for _, nal := range nals {
		t, ok := nalTypeOf(nal)
		if !ok {
			continue
		}
		switch t {
		case nativeHEVCNALVPS:
			d.vps = append(d.vps[:0], nal...)
		case nativeHEVCNALSPS:
			d.sps = append(d.sps[:0], nal...)
			if codec == "" {
				codec, _ = hevcCodecString(nal)
			}
		case nativeHEVCNALPPS:
			d.pps = append(d.pps[:0], nal...)
		}
	}
	return codec
}

// nativeVideoStreamEntry tracks the viewers sharing one device stream. The
// display service only delivers RTP to one active session per device, so every
// screen websocket showing the same device shares a single stream.
type nativeVideoStreamEntry struct {
	mu     sync.Mutex
	refs   int
	stream *NativeVideoStream
}

var nativeVideoStreams = struct {
	sync.Mutex
	entries map[string]*nativeVideoStreamEntry
}{entries: map[string]*nativeVideoStreamEntry{}}

// StartNativeVideoStream acquires the shared HEVC video stream for a device,
// starting it on first use with the requested bitrate. Later viewers share
// that stream; the bitrate is fixed when the device session starts. Callers
// must call Close to release their reference; the device stream stops when the
// last viewer releases it.
func StartNativeVideoStream(ctx context.Context, udid string, maxBitrate uint64) (*NativeVideoStream, error) {
	nativeVideoStreams.Lock()
	entry := nativeVideoStreams.entries[udid]
	if entry == nil {
		entry = &nativeVideoStreamEntry{}
		nativeVideoStreams.entries[udid] = entry
	}
	nativeVideoStreams.Unlock()

	entry.mu.Lock()
	defer entry.mu.Unlock()
	if entry.stream != nil {
		entry.refs++
		return entry.stream, nil
	}
	stream, err := startNativeVideoStream(ctx, udid, maxBitrate)
	if err != nil {
		return nil, err
	}
	stream.entry = entry
	entry.stream = stream
	entry.refs = 1
	return stream, nil
}

func startNativeVideoStream(ctx context.Context, udid string, maxBitrate uint64) (*NativeVideoStream, error) {
	baseDevice, err := ios.GetDevice(udid)
	if err != nil {
		return nil, fmt.Errorf("get usbmuxd device: %w", err)
	}
	tun, err := openMediaTunnel(baseDevice)
	if err != nil {
		return nil, err
	}
	udpConn, port, err := tun.bindUDP()
	if err != nil {
		_ = tun.Close()
		return nil, err
	}
	display, err := newNativeDisplayService(tun.deviceEntry())
	if err != nil {
		_ = udpConn.Close()
		_ = tun.Close()
		return nil, err
	}
	// The stream is shared by every viewer of this device, so its lifetime is
	// independent of whichever websocket started it.
	streamCtx, cancel := context.WithCancel(context.Background())
	s := &NativeVideoStream{
		tunnel:      tun,
		udp:         udpConn,
		display:     display,
		cancel:      cancel,
		keyframeReq: make(chan struct{}, 1),
		localSSRC:   uint32(time.Now().UnixNano()),
		subs:        map[*nativeVideoSubscriber]struct{}{},
	}
	go s.hevcFeedLoop(streamCtx)
	go s.rtcpLoop(streamCtx)
	startCtx, startCancel := context.WithTimeout(ctx, 10*time.Second)
	sessionID, err := display.StartVideoStream(startCtx, nativeVideoStreamParams{
		ReceiverIP:   tun.hostAddress(),
		ReceiverPort: port,
		SenderIP:     tun.serverAddress,
		MaxBitrate:   maxBitrate,
		HostSSRC:     s.localSSRC,
	})
	startCancel()
	if sessionID != uuid.Nil {
		s.sessionID = sessionID
	}
	if err != nil {
		s.shutdown()
		return nil, err
	}
	return s, nil
}

func (s *NativeVideoStream) reportErr(err error) {
	if err == nil {
		return
	}
	s.errMu.Lock()
	if s.streamErr == nil {
		s.streamErr = err
	}
	s.errMu.Unlock()
	s.closeSubscribers()
}

func (s *NativeVideoStream) closeSubscribers() {
	s.subsMu.Lock()
	defer s.subsMu.Unlock()
	if s.subsClosed {
		return
	}
	s.subsClosed = true
	for sub := range s.subs {
		delete(s.subs, sub)
		close(sub.ch)
	}
}

// Err returns the fatal stream error once the frame channel has closed.
func (s *NativeVideoStream) Err() error {
	s.errMu.Lock()
	defer s.errMu.Unlock()
	return s.streamErr
}

// Subscribe returns a channel of encoded frames and a function that removes
// the subscription. Buffers are small: slow viewers drop stale frames instead
// of stalling the shared encoder.
func (s *NativeVideoStream) Subscribe() (<-chan []byte, func()) {
	sub := &nativeVideoSubscriber{
		ch:            make(chan []byte, nativeVideoSubscriberBuffer),
		needsKeyframe: true,
	}
	s.subsMu.Lock()
	if s.subsClosed {
		s.subsMu.Unlock()
		close(sub.ch)
		return sub.ch, func() {}
	}
	s.subs[sub] = struct{}{}
	s.subsMu.Unlock()
	// A viewer joining after packets have started missed the stream's initial
	// keyframe, so ask the encoder for a fresh one.
	if s.hasSeenPackets() {
		s.RequestKeyframe()
	}
	var once sync.Once
	unsubscribe := func() {
		once.Do(func() {
			s.subsMu.Lock()
			if _, ok := s.subs[sub]; ok {
				delete(s.subs, sub)
				close(sub.ch)
			}
			s.subsMu.Unlock()
		})
	}
	return sub.ch, unsubscribe
}

// rtpLoop reads RTP datagrams, reassembles access units and hands each
// complete Annex-B frame to onFrame. Both output paths share it.
func (s *NativeVideoStream) rtpLoop(ctx context.Context, onFrame func(annex []byte)) {
	var dep nativeHEVCDepacketizer
	var nals [][]byte
	buf := make([]byte, 65535)
	for {
		if ctx.Err() != nil {
			return
		}
		_ = s.udp.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
		n, addr, err := s.udp.ReadFrom(buf)
		if err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				continue
			}
			if ctx.Err() == nil {
				s.reportErr(err)
			}
			return
		}
		payload, seq, ts, ssrc, marker, gap := dep.push(buf[:n])
		if payload == nil {
			continue
		}
		if ack, remote := s.onRTPPacket(addr, ssrc, seq, ts, marker); ack && remote != nil {
			s.writeUDP(buildNativeRCTLCompanion(s.localSSRC, ts), remote)
		}
		if gap {
			dep.corruptAU = true
			dep.fuBuf = dep.fuBuf[:0]
		}
		nals = nals[:0]
		dep.decodeNals(payload, &nals)
		if codec := dep.observe(nals); codec != "" {
			s.noteCodecString(codec)
		}
		if !marker {
			continue
		}
		if dep.corruptAU {
			dep.corruptAU = false
			continue
		}
		if annex := dep.annexB(nals); len(annex) > 0 {
			onFrame(annex)
		}
	}
}

// hevcFeedLoop pushes raw Annex-B access units to the browser's WebCodecs
// HEVC decoder.
func (s *NativeVideoStream) hevcFeedLoop(ctx context.Context) {
	s.rtpLoop(ctx, s.pushFrame)
}

func (s *NativeVideoStream) pushFrame(frame []byte) {
	keyframe := IsHEVCKeyFrame(frame)
	requestKeyframe := false
	s.subsMu.Lock()
	for sub := range s.subs {
		if sub.needsKeyframe {
			if !keyframe {
				continue
			}
			sub.needsKeyframe = false
		}
		select {
		case sub.ch <- frame:
		default:
			// A dropped delta frame breaks the HEVC reference chain. Drop
			// everything queued for this viewer and wait for a fresh keyframe
			// instead of feeding it corrupt references.
			for len(sub.ch) > 0 {
				<-sub.ch
			}
			sub.needsKeyframe = true
			requestKeyframe = true
		}
	}
	s.subsMu.Unlock()
	if requestKeyframe {
		s.RequestKeyframe()
	}
}

func (s *NativeVideoStream) rtcpLoop(ctx context.Context) {
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	start := time.Now()
	tick := 0
	pendingKeyframe := false
	sendKeyframeRequest := func() bool {
		remote, remoteSSRC, _, _, ok := s.getRemoteState()
		if !ok {
			return false
		}
		s.firSeq++
		s.writeUDP(buildNativeRTCPKeyframeRequest(s.localSSRC, remoteSSRC, s.firSeq), remote)
		return true
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.keyframeReq:
			if !sendKeyframeRequest() {
				pendingKeyframe = true
			}
		case <-ticker.C:
			tick++
			if pendingKeyframe && sendKeyframeRequest() {
				pendingKeyframe = false
			}
			remote, remoteSSRC, relSeq, framesSeen, ok := s.getRemoteState()
			if !ok {
				continue
			}
			clockMS := uint16(time.Since(start) / time.Millisecond)
			s.writeUDP(buildNativeRCTLReporter(s.localSSRC, clockMS, framesSeen, relSeq), remote)
			if tick%20 == 0 {
				s.writeUDP(buildNativeRTCPRR(s.localSSRC, remoteSSRC, uint32(relSeq)), remote)
			}
		}
	}
}

// Close releases one viewer's reference acquired from
// StartNativeVideoStream. The device stream stops when the last reference is
// released.
func (s *NativeVideoStream) Close() error {
	entry := s.entry
	if entry == nil {
		s.shutdown()
		return nil
	}
	entry.mu.Lock()
	defer entry.mu.Unlock()
	if entry.refs > 0 {
		entry.refs--
	}
	if entry.refs == 0 && entry.stream == s {
		s.shutdown()
		entry.stream = nil
	}
	return nil
}

func (s *NativeVideoStream) shutdown() {
	s.closeOnce.Do(func() {
		s.closeSubscribers()
		s.cancel()
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 2*time.Second)
		if s.display != nil {
			if s.sessionID != uuid.Nil {
				_ = s.display.StopMediaStream(stopCtx, s.sessionID)
			}
			_ = s.display.Close()
		}
		stopCancel()
		if s.udp != nil {
			_ = s.udp.Close()
		}
		if s.tunnel != nil {
			_ = s.tunnel.Close()
		}
	})
}

// RequestKeyframe asks the device encoder to emit a fresh keyframe, for
// example when a late viewer joins the shared stream.
func (s *NativeVideoStream) RequestKeyframe() {
	select {
	case s.keyframeReq <- struct{}{}:
	default:
	}
}

func (s *NativeVideoStream) noteCodecString(codec string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.codecString == "" {
		s.codecString = codec
	}
}

// hevcConfigMessage builds the websocket text message for the WebCodecs HEVC
// path, or nil until the SPS has been seen.
func (s *NativeVideoStream) HEVCConfigMessage() ([]byte, bool) {
	s.mu.Lock()
	codec := s.codecString
	s.mu.Unlock()
	if codec == "" {
		return nil, false
	}
	msg := hevcTextConfigMessage{
		Type:        "video",
		Codec:       codec,
		Description: "",
	}
	b, err := json.Marshal(msg)
	if err != nil {
		return nil, false
	}
	return b, true
}
