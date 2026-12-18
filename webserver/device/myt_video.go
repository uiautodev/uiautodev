package device

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sync"
	"time"

	"cnb.cool/openmyt/myt-sdk-golang/rpa"
	"github.com/gorilla/websocket"
)

type mytVideoMessage struct {
	text bool
	data []byte
}

type mytVideoSubscriber struct {
	ch                 chan mytVideoMessage
	waitingForKeyframe bool
	done               chan struct{}
	closed             bool
}

// mytVideoHub owns one RPA video stream per cloud phone and fans its H.264
// frames out to every screen WebSocket watcher.
type mytVideoHub struct {
	deviceID string
	machine  mytMachine

	mu          sync.Mutex
	closed      bool
	client      rpa.RPA
	subs        map[*mytVideoSubscriber]struct{}
	sps         []byte
	pps         []byte
	avcc        []byte
	width       int
	height      int
	rotation    int
	metadata    []byte
	hasMetadata bool
	cachedIDR   []byte
	lastFrameAt time.Time
	done        chan struct{}
	startMu     sync.Mutex
	running     bool
}

// The MYT video watchdog skips the expensive CheckLive probe on clients that
// expose IsClosed; fail compilation if an SDK upgrade drops it.
var _ interface{ IsClosed() bool } = (*rpa.Client)(nil)

var (
	mytVideoHubsMu sync.Mutex
	mytVideoHubs   = make(map[string]*mytVideoHub)
	// mytVideoWatchInterval is how often a running stream is checked for a
	// disconnected RPA client.
	mytVideoWatchInterval = 2 * time.Second
	// mytVideoSilenceTimeout is how long the stream may go without a frame
	// before the hub reconnects. It must stay well above the old CheckLive
	// timeout to avoid false reconnects during normal streaming.
	mytVideoSilenceTimeout = 10 * time.Second
)

func newMYTVideoHub(device *MYTDevice) *mytVideoHub {
	return &mytVideoHub{
		deviceID: device.deviceID(),
		machine:  device.machine,
		subs:     make(map[*mytVideoSubscriber]struct{}),
		done:     make(chan struct{}),
	}
}

func subscribeMYTVideo(device *MYTDevice) (*mytVideoHub, *mytVideoSubscriber, error) {
	key := device.deviceID()
	sub := &mytVideoSubscriber{
		ch:                 make(chan mytVideoMessage, 128),
		waitingForKeyframe: true,
		done:               make(chan struct{}),
	}

	// Hold the registry lock while adding the subscriber so removeSubscriber
	// cannot detach and close the hub between lookup and join.
	mytVideoHubsMu.Lock()
	var hub *mytVideoHub
	for {
		hub = mytVideoHubs[key]
		if hub == nil {
			hub = newMYTVideoHub(device)
			mytVideoHubs[key] = hub
		}
		hub.mu.Lock()
		if hub.closed {
			hub.mu.Unlock()
			if mytVideoHubs[key] == hub {
				delete(mytVideoHubs, key)
			}
			continue
		}
		hub.subs[sub] = struct{}{}
		if hub.hasMetadata {
			if !trySendVideoMessage(sub, mytVideoMessage{text: true, data: hub.metadata}) {
				delete(hub.subs, sub)
				hub.mu.Unlock()
				mytVideoHubsMu.Unlock()
				return nil, nil, fmt.Errorf("myt subscriber queue is full")
			}
		}
		if len(hub.cachedIDR) > 0 {
			if trySendVideoMessage(sub, mytVideoMessage{data: hub.cachedIDR}) {
				sub.waitingForKeyframe = false
			}
		}
		hub.mu.Unlock()
		break
	}
	mytVideoHubsMu.Unlock()

	if err := hub.ensureStarted(); err != nil {
		hub.removeSubscriber(sub)
		return nil, nil, err
	}
	return hub, sub, nil
}

func (h *mytVideoHub) ensureStarted() error {
	h.startMu.Lock()
	defer h.startMu.Unlock()
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return fmt.Errorf("myt video hub is closed")
	}
	if h.running {
		h.mu.Unlock()
		return nil
	}
	h.mu.Unlock()

	if h.machine.RPAPort <= 0 {
		return errors.New("myt cloud phone has no RPA port mapping")
	}
	client, err := rpa.New(h.machine.HostIP, h.machine.RPAPort)
	if err != nil {
		return fmt.Errorf("connect myt RPA %s:%d: %w", h.machine.HostIP, h.machine.RPAPort, err)
	}
	width, height := h.machine.Width, h.machine.Height
	if width <= 0 || height <= 0 {
		width, height = 720, 1280
	}
	ctx := context.Background()
	err = client.StartVideoStream(ctx, width, height, 2_000_000, h.handleFrame, nil)
	if err != nil {
		_ = client.Close()
		return fmt.Errorf("start myt video stream: %w", err)
	}
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		_ = client.StopVideoStream(context.Background())
		_ = client.Close()
		return fmt.Errorf("myt video hub is closed")
	}
	h.client = client
	h.running = true
	h.mu.Unlock()
	go h.watchStream(client)
	return nil
}

// watchStream detects a silently dropped RPA connection or a stalled stream
// and tears down the hub so subscribers close and reconnect with a fresh
// stream.
func (h *mytVideoHub) watchStream(client rpa.RPA) {
	ticker := time.NewTicker(mytVideoWatchInterval)
	defer ticker.Stop()
	startedAt := time.Now()
	for {
		select {
		case <-h.done:
			return
		case <-ticker.C:
			now := time.Now()
			if !mytVideoClientAlive(client) || h.videoStreamStalled(startedAt, now) {
				h.streamFailed(client)
				return
			}
		}
	}
}

// videoStreamStalled reports whether no frames have been received for longer
// than mytVideoSilenceTimeout. Without this, a half-open RPA connection or a
// stalled encoder would leave the hub frozen forever because IsClosed stays
// false.
func (h *mytVideoHub) videoStreamStalled(startedAt, now time.Time) bool {
	h.mu.Lock()
	last := h.lastFrameAt
	h.mu.Unlock()
	if last.IsZero() {
		last = startedAt
	}
	return now.Sub(last) > mytVideoSilenceTimeout
}

// mytVideoClientAlive uses the local connection state when available. RPA
// CheckLive times out while a video stream is active on MYT cloud phones, so it
// is only a fallback for clients without IsClosed.
func mytVideoClientAlive(client rpa.RPA) bool {
	if checker, ok := client.(interface{ IsClosed() bool }); ok {
		return !checker.IsClosed()
	}
	return client.CheckLive(context.Background()) == nil
}

func (h *mytVideoHub) closeLocked() rpa.RPA {
	if h.closed {
		return nil
	}
	h.closed = true
	client := h.client
	h.client = nil
	h.running = false
	h.subs = make(map[*mytVideoSubscriber]struct{})
	close(h.done)
	return client
}

func closeMYTVideoClient(client rpa.RPA) {
	if client == nil {
		return
	}
	stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = client.StopVideoStream(stopCtx)
	_ = client.Close()
}

// streamFailed resets the hub after the RPA connection or video stream dies.
func (h *mytVideoHub) streamFailed(client rpa.RPA) {
	mytVideoHubsMu.Lock()
	h.mu.Lock()
	if h.closed || h.client != client {
		h.mu.Unlock()
		mytVideoHubsMu.Unlock()
		return
	}
	if mytVideoHubs[h.deviceID] == h {
		delete(mytVideoHubs, h.deviceID)
	}
	dead := h.closeLocked()
	h.mu.Unlock()
	mytVideoHubsMu.Unlock()
	closeMYTVideoClient(dead)
}

func trySendVideoMessage(sub *mytVideoSubscriber, msg mytVideoMessage) bool {
	select {
	case sub.ch <- msg:
		return true
	default:
		return false
	}
}

func (h *mytVideoHub) removeSubLocked(sub *mytVideoSubscriber) {
	if sub.closed {
		return
	}
	sub.closed = true
	if sub.done != nil {
		close(sub.done)
	}
	delete(h.subs, sub)
}

func (h *mytVideoHub) drainSubLocked(sub *mytVideoSubscriber) {
	for {
		select {
		case <-sub.ch:
		default:
			return
		}
	}
}

func (h *mytVideoHub) handleFrame(frame rpa.VideoFrame) {
	nalus := mytSplitAnnexB(frame.Data)
	var sps, pps []byte
	hasVCL := false
	isIDR := false
	for _, nalu := range nalus {
		switch mytNALUType(nalu) {
		case 7:
			if sps == nil {
				sps = nalu
			}
		case 8:
			if pps == nil {
				pps = nalu
			}
		case 1, 2, 3, 4:
			hasVCL = true
		case 5:
			hasVCL = true
			isIDR = true
		}
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	h.lastFrameAt = time.Now()

	configChanged := false
	if len(sps) > 0 && !bytes.Equal(sps, h.sps) {
		h.sps = append([]byte(nil), sps...)
		configChanged = true
	}
	if len(pps) > 0 && !bytes.Equal(pps, h.pps) {
		h.pps = append([]byte(nil), pps...)
		configChanged = true
	}
	if len(h.sps) > 0 && len(h.pps) > 0 {
		avcc := mytBuildAVCC(h.sps, h.pps)
		rotation := mytNormalizeRotation(frame.Rotation)
		encodedWidth, encodedHeight, parseErr := mytParseSPS(h.sps)
		var logicalWidth, logicalHeight int
		if parseErr == nil && encodedWidth > 0 && encodedHeight > 0 {
			logicalWidth, logicalHeight = mytLogicalSize(encodedWidth, encodedHeight, rotation)
		} else {
			logicalWidth, logicalHeight = h.machine.Width, h.machine.Height
			if logicalWidth <= 0 || logicalHeight <= 0 {
				logicalWidth, logicalHeight = 720, 1280
			}
			if mytRotationPortrait(rotation) != (logicalWidth < logicalHeight) {
				logicalWidth, logicalHeight = logicalHeight, logicalWidth
			}
		}
		avccChanged := len(h.avcc) == 0 || !bytes.Equal(avcc, h.avcc)
		rotationChanged := h.hasMetadata && rotation != h.rotation
		dimsChanged := h.hasMetadata && (logicalWidth != h.width || logicalHeight != h.height)
		if !h.hasMetadata || avccChanged || configChanged || rotationChanged || dimsChanged {
			h.avcc = avcc
			h.width = logicalWidth
			h.height = logicalHeight
			h.rotation = rotation
			h.metadata = mytMetadataJSON(avcc, logicalWidth, logicalHeight, rotation)
			h.hasMetadata = true
			if avccChanged || configChanged || rotationChanged || dimsChanged {
				h.cachedIDR = nil
				for sub := range h.subs {
					// A new configuration/rotation invalidates queued frames.
					h.drainSubLocked(sub)
					sub.waitingForKeyframe = true
				}
				metaMsg := mytVideoMessage{text: true, data: h.metadata}
				for sub := range h.subs {
					if !trySendVideoMessage(sub, metaMsg) {
						h.removeSubLocked(sub)
					}
				}
			}
		}
	}

	if !hasVCL {
		return
	}
	frameCopy := append([]byte(nil), frame.Data...)
	if isIDR {
		h.cachedIDR = append([]byte(nil), frame.Data...)
	}
	msg := mytVideoMessage{data: frameCopy}
	for sub := range h.subs {
		if sub.waitingForKeyframe {
			if !isIDR {
				continue
			}
			if trySendVideoMessage(sub, msg) {
				sub.waitingForKeyframe = false
			}
		} else if !trySendVideoMessage(sub, msg) {
			// A slow subscriber missed frames; gate it until an IDR is
			// actually enqueued again.
			sub.waitingForKeyframe = true
		}
	}
}

func (h *mytVideoHub) removeSubscriber(sub *mytVideoSubscriber) {
	h.mu.Lock()
	if !sub.closed {
		sub.closed = true
		if sub.done != nil {
			close(sub.done)
		}
	}
	delete(h.subs, sub)
	h.mu.Unlock()

	// Re-check emptiness under the registry lock so a concurrent subscribe
	// either joins this hub before it is closed or creates a fresh one.
	mytVideoHubsMu.Lock()
	h.mu.Lock()
	if h.closed || len(h.subs) > 0 {
		h.mu.Unlock()
		mytVideoHubsMu.Unlock()
		return
	}
	if mytVideoHubs[h.deviceID] == h {
		delete(mytVideoHubs, h.deviceID)
	}
	client := h.closeLocked()
	h.mu.Unlock()
	mytVideoHubsMu.Unlock()
	closeMYTVideoClient(client)
}

// StartWebsocketStream sends video metadata (text JSON with base64 avcC) and
// Annex-B H.264 frames (binary) to one screen WebSocket. Late subscribers get
// the current metadata and cached IDR first.
func (d *MYTDevice) StartWebsocketStream(ctx context.Context, conn *websocket.Conn) error {
	hub, sub, err := subscribeMYTVideo(d)
	if err != nil {
		_ = conn.WriteMessage(websocket.TextMessage, []byte(fmt.Sprintf(`{"type":"error","message":%q}`, err.Error())))
		return err
	}
	defer hub.removeSubscriber(sub)

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-hub.done:
			return nil
		case <-sub.done:
			return nil
		case msg := <-sub.ch:
			_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			messageType := websocket.BinaryMessage
			if msg.text {
				messageType = websocket.TextMessage
			}
			if err := conn.WriteMessage(messageType, msg.data); err != nil {
				return err
			}
		}
	}
}

// --- Control WebSocket messages ---

type mytControlMessage struct {
	Type      string  `json:"type"`
	Action    string  `json:"action,omitempty"`
	PointerID int     `json:"pointerId,omitempty"`
	X         float64 `json:"x,omitempty"`
	Y         float64 `json:"y,omitempty"`
	KeyCode   int     `json:"keyCode,omitempty"`
	Text      string  `json:"text,omitempty"`
	DeltaX    float64 `json:"deltaX,omitempty"`
	DeltaY    float64 `json:"deltaY,omitempty"`
}

const (
	mytControlTouch  = "touch"
	mytControlKey    = "key"
	mytControlText   = "text"
	mytControlScroll = "scroll"
)

func (d *MYTDevice) withControlRPA(ctx context.Context, fn func(client rpa.RPA) error) error {
	d.controlMu.Lock()
	defer d.controlMu.Unlock()
	if d.controlRPA == nil {
		client, err := d.dialRPA(ctx)
		if err != nil {
			return err
		}
		d.controlRPA = client
	}
	if err := fn(d.controlRPA); err != nil {
		_ = d.controlRPA.Close()
		d.controlRPA = nil
		return err
	}
	return nil
}

// HandleControlMessage applies one JSON control message on the WebSocket's
// persistent RPA client. Touch down/move/up stay on the same TCP connection;
// an error resets the client so the next message reconnects.
func (d *MYTDevice) HandleControlMessage(ctx context.Context, data []byte) error {
	var msg mytControlMessage
	if err := json.Unmarshal(data, &msg); err != nil {
		return fmt.Errorf("invalid myt control message: %w", err)
	}
	switch msg.Type {
	case mytControlTouch:
		pointerID := msg.PointerID
		if pointerID <= 0 {
			pointerID = 1
		}
		x, y := int(msg.X), int(msg.Y)
		var actionErr error
		actionErr = d.withControlRPA(ctx, func(client rpa.RPA) error {
			switch msg.Action {
			case "down":
				return client.TouchDown(ctx, pointerID, x, y)
			case "move":
				return client.TouchMove(ctx, pointerID, x, y)
			case "up", "cancel":
				return client.TouchUp(ctx, pointerID, x, y)
			default:
				return fmt.Errorf("invalid touch action %q", msg.Action)
			}
		})
		return actionErr
	case mytControlKey:
		if msg.KeyCode <= 0 {
			return fmt.Errorf("invalid key code %d", msg.KeyCode)
		}
		return d.withControlRPA(ctx, func(client rpa.RPA) error {
			return client.KeyPress(ctx, msg.KeyCode)
		})
	case mytControlText:
		if msg.Text == "" {
			return nil
		}
		return d.withControlRPA(ctx, func(client rpa.RPA) error {
			return client.SendText(ctx, msg.Text)
		})
	case mytControlScroll:
		startX, startY, endX, endY, ok := mytScrollGesture(msg.X, msg.Y, msg.DeltaX, msg.DeltaY)
		if !ok {
			return nil
		}
		return d.withControlRPA(ctx, func(client rpa.RPA) error {
			return mytScrollSwipe(ctx, client, startX, startY, endX, endY)
		})
	default:
		return fmt.Errorf("unknown myt control message type %q", msg.Type)
	}
}

// ReleaseControl closes the per-WebSocket RPA client.
func (d *MYTDevice) ReleaseControl(ctx context.Context) error {
	d.controlMu.Lock()
	defer d.controlMu.Unlock()
	if d.controlRPA == nil {
		return nil
	}
	err := d.controlRPA.Close()
	d.controlRPA = nil
	return err
}

// mytScrollGesture turns a coalesced wheel displacement into a swipe that
// starts at the mouse pointer and is always at least 72px long, above Android's
// touch slop.
func mytScrollGesture(x, y, deltaX, deltaY float64) (int, int, int, int, bool) {
	// The frontend sends finger movement deltas (wheel down -> finger up).
	dist := math.Hypot(deltaX, deltaY)
	if dist == 0 {
		return 0, 0, 0, 0, false
	}
	ux := deltaX / dist
	uy := deltaY / dist
	startX := int(math.Round(x))
	startY := int(math.Round(y))
	targetDist := dist
	if targetDist < 72 {
		targetDist = 72
	}
	endX := startX + int(math.Round(ux*targetDist))
	endY := startY + int(math.Round(uy*targetDist))
	for step := targetDist; math.Hypot(float64(endX-startX), float64(endY-startY)) < 72; step++ {
		endX = startX + int(math.Round(ux*step))
		endY = startY + int(math.Round(uy*step))
		if step > targetDist+4 {
			break
		}
	}
	return startX, startY, endX, endY, true
}

func mytScrollSwipe(ctx context.Context, client rpa.RPA, x1, y1, x2, y2 int) error {
	const pointerID = 1
	if err := client.TouchDown(ctx, pointerID, x1, y1); err != nil {
		return err
	}
	const steps = 6
	dx := float64(x2-x1) / steps
	dy := float64(y2-y1) / steps
	for i := 1; i <= steps; i++ {
		x := int(math.Round(float64(x1) + dx*float64(i)))
		y := int(math.Round(float64(y1) + dy*float64(i)))
		if err := client.TouchMove(ctx, pointerID, x, y); err != nil {
			_ = client.TouchUp(context.Background(), pointerID, x, y)
			return err
		}
		time.Sleep(12 * time.Millisecond)
	}
	return client.TouchUp(ctx, pointerID, x2, y2)
}
