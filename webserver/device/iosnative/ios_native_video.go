package iosnative

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os/exec"
	"strconv"
	"strings"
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

type NativeVideoStream struct {
	tunnel    *mediaTunnel
	udp       *gonet.UDPConn
	display   *nativeDisplayService
	sessionID uuid.UUID
	cmd       *exec.Cmd
	cancel    context.CancelFunc
	closeOnce sync.Once
	// frames carries completed output units: Annex-B HEVC for WebCodecs or
	// JPEG bytes after the ffmpeg transcode.
	frames chan []byte
	errCh  chan error
	// codecString is derived from the SPS for the WebCodecs config message.
	codecString string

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
		if t, ok := nalTypeOf(nal); ok && (t == 19 || t == 20 || t == 21) {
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

func StartNativeVideoStream(ctx context.Context, udid string, codec ScreenStreamCodec, maxBitrate uint64) (*NativeVideoStream, error) {
	if codec != ScreenStreamCodecHEVC {
		codec = ScreenStreamCodecJPEG
	}
	if codec == ScreenStreamCodecJPEG {
		if _, err := exec.LookPath("ffmpeg"); err != nil {
			return nil, fmt.Errorf("ffmpeg not found: %w", err)
		}
	}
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
	streamCtx, cancel := context.WithCancel(ctx)
	var cmd *exec.Cmd
	var stdin io.WriteCloser
	var stdout io.ReadCloser
	cleanup := func() {
		cancel()
		if stdin != nil {
			_ = stdin.Close()
		}
		if stdout != nil {
			_ = stdout.Close()
		}
		_ = display.Close()
		_ = udpConn.Close()
		_ = tun.Close()
	}
	if codec == ScreenStreamCodecJPEG {
		filter := "scale=w='if(gt(iw,ih),844,390)':h=-2:flags=fast_bilinear"
		if pixelW, pixelH, err := nativeDisplayPixelSize(udid); err == nil && pixelW > 0 && pixelH > 0 {
			filter = fmt.Sprintf(
				"crop=w='if(gt(iw,ih),%d,%d)':h='if(gt(iw,ih),%d,%d)':x=0:y=0,scale=w='if(gt(iw,ih),844,390)':h=-2:flags=fast_bilinear",
				pixelH, pixelW, pixelW, pixelH,
			)
		}
		cmd = exec.CommandContext(streamCtx, "ffmpeg",
			"-loglevel", "error",
			"-probesize", "32",
			"-analyzeduration", "0",
			"-threads", "1",
			"-f", "hevc", "-i", "pipe:0",
			"-an",
			"-vf", filter,
			"-f", "mpjpeg",
			"-c:v", "mjpeg",
			"-q:v", "5",
			"-flush_packets", "1",
			"pipe:1",
		)
		var err error
		if stdin, err = cmd.StdinPipe(); err != nil {
			cleanup()
			return nil, err
		}
		if stdout, err = cmd.StdoutPipe(); err != nil {
			cleanup()
			return nil, err
		}
		if err := cmd.Start(); err != nil {
			cleanup()
			return nil, err
		}
	}
	s := &NativeVideoStream{
		tunnel:    tun,
		udp:       udpConn,
		display:   display,
		cmd:       cmd,
		cancel:    cancel,
		frames:    make(chan []byte, 4),
		errCh:     make(chan error, 2),
		localSSRC: uint32(time.Now().UnixNano()),
	}
	if codec == ScreenStreamCodecJPEG {
		go s.feedLoop(streamCtx, stdin)
		go s.readLoop(streamCtx, stdout)
	} else {
		go s.hevcFeedLoop(streamCtx)
	}
	go s.rtcpLoop(streamCtx)
	startCtx, startCancel := context.WithTimeout(streamCtx, 10*time.Second)
	sessionID, err := display.StartVideoStream(startCtx, tun.hostAddress(), port, tun.serverAddress, nativeDisplayIDMain, maxBitrate)
	startCancel()
	if sessionID != uuid.Nil {
		s.sessionID = sessionID
	}
	if err != nil {
		_ = s.Close()
		return nil, err
	}
	return s, nil
}

func (s *NativeVideoStream) reportErr(err error) {
	select {
	case s.errCh <- err:
	default:
	}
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
// HEVC decoder — no ffmpeg involved.
func (s *NativeVideoStream) hevcFeedLoop(ctx context.Context) {
	s.rtpLoop(ctx, s.pushFrame)
}

func (s *NativeVideoStream) pushFrame(frame []byte) {
	select {
	case s.frames <- frame:
	default:
		// Drop a stale frame if the websocket is slower than the encoder.
		select {
		case <-s.frames:
		default:
		}
		select {
		case s.frames <- frame:
		default:
		}
	}
}

func (s *NativeVideoStream) feedLoop(ctx context.Context, stdin io.WriteCloser) {
	defer stdin.Close()
	s.rtpLoop(ctx, func(annex []byte) {
		if _, err := stdin.Write(annex); err != nil {
			s.reportErr(err)
		}
	})
}

func (s *NativeVideoStream) readLoop(ctx context.Context, stdout io.Reader) {
	reader := bufio.NewReaderSize(stdout, 64*1024)
	for {
		if ctx.Err() != nil {
			return
		}
		line, err := reader.ReadString('\n')
		if err != nil {
			if ctx.Err() == nil {
				s.reportErr(err)
			}
			return
		}
		line = strings.TrimRight(line, "\r\n")
		if !strings.HasPrefix(line, "--") {
			continue
		}
		contentLength := 0
		for {
			header, err := reader.ReadString('\n')
			if err != nil {
				return
			}
			header = strings.TrimRight(header, "\r\n")
			if header == "" {
				break
			}
			if strings.HasPrefix(strings.ToLower(header), "content-length:") {
				v := strings.TrimSpace(strings.TrimPrefix(strings.ToLower(header), "content-length:"))
				contentLength, _ = strconv.Atoi(v)
			}
		}
		if contentLength <= 0 {
			continue
		}
		frameBytes := make([]byte, contentLength)
		if _, err := io.ReadFull(reader, frameBytes); err != nil {
			return
		}
		s.pushFrame(frameBytes)
	}
}

func (s *NativeVideoStream) rtcpLoop(ctx context.Context) {
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	start := time.Now()
	tick := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			tick++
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

func (s *NativeVideoStream) Close() error {
	s.closeOnce.Do(func() {
		s.cancel()
		if s.cmd != nil && s.cmd.Process != nil {
			_ = s.cmd.Process.Kill()
			_ = s.cmd.Wait()
		}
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
	return nil
}

func (s *NativeVideoStream) Frames() <-chan []byte { return s.frames }
func (s *NativeVideoStream) Errors() <-chan error  { return s.errCh }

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
