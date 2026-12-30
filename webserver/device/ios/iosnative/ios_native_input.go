package iosnative

import (
	"encoding/binary"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/danielpaulus/go-ios/ios"
	"github.com/danielpaulus/go-ios/ios/xpc"
)

const (
	nativeUniversalHIDFeature = "com.apple.coredevice.feature.remote.universalhidservice"
	nativeIndigoButtonFeature = "com.apple.coredevice.feature.remote.hid.button"
	nativeMainTouchscreenID   = uint64(0x101)
	nativeVirtualKeyboardID   = uint64(0x100002001)
	nativeTouchscreenReportID = byte(0x09)
	nativeTouchContact        = byte(0xC2)
	nativeTouchRelease        = byte(0x02)
	nativeKeyboardReportID    = byte(0x01)
	nativePasteboardGeneral   = "general"
)

var nativePasteboardTextUTIs = []string{
	"public.utf8-plain-text",
	"public.plain-text",
	"public.text",
	"NSStringPboardType",
}

type nativeHIDClient struct {
	device ios.DeviceEntry

	mu            sync.Mutex
	universal     *xpc.Connection
	indigo        *xpc.Connection
	sendMu        sync.Mutex
	keyboardMu    sync.Mutex
	keyboardID    uint64
	keyboardReady bool
	invalidate    func()
}

// nativeKeyboardReportDescriptor is a Generic Desktop keyboard descriptor. It
// only identifies the host-created surface as a keyboard so iOS hides the
// software keyboard; the actual 39-byte reports use a usage bitmap.
var nativeKeyboardReportDescriptor = []byte{
	0x05, 0x01, 0x09, 0x06, 0xA1, 0x01, 0x05, 0x07,
	0x19, 0xE0, 0x29, 0xE7, 0x15, 0x00, 0x25, 0x01,
	0x95, 0x08, 0x75, 0x01, 0x81, 0x02, 0x95, 0x01,
	0x75, 0x08, 0x81, 0x01, 0x05, 0x07, 0x19, 0x00,
	0x29, 0xFF, 0x15, 0x00, 0x26, 0xFF, 0x00, 0x95,
	0x06, 0x75, 0x08, 0x81, 0x00, 0x05, 0x08, 0x19,
	0x01, 0x29, 0x05, 0x15, 0x00, 0x25, 0x01, 0x95,
	0x05, 0x75, 0x01, 0x91, 0x02, 0x95, 0x01, 0x75,
	0x03, 0x91, 0x01, 0xC0,
}

func newNativeHIDClient(device ios.DeviceEntry, invalidate func()) (*nativeHIDClient, error) {
	if device.Rsd == nil || device.Rsd.GetPort(nativeUniversalHIDName) <= 0 {
		return nil, fmt.Errorf("device does not advertise %s", nativeUniversalHIDName)
	}
	return &nativeHIDClient{device: device, invalidate: invalidate}, nil
}

func (h *nativeHIDClient) universalConn() (*xpc.Connection, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.universal != nil {
		return h.universal, nil
	}
	conn, err := ios.ConnectToXpcServiceTunnelIface(h.device, nativeUniversalHIDName)
	if err != nil {
		return nil, err
	}
	h.universal = conn
	return conn, nil
}

func (h *nativeHIDClient) indigoConn() (*xpc.Connection, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.indigo != nil {
		return h.indigo, nil
	}
	if h.device.Rsd == nil || h.device.Rsd.GetPort(nativeIndigoHIDName) <= 0 {
		return nil, fmt.Errorf("device does not advertise %s", nativeIndigoHIDName)
	}
	conn, err := ios.ConnectToXpcServiceTunnelIface(h.device, nativeIndigoHIDName)
	if err != nil {
		return nil, err
	}
	h.indigo = conn
	return conn, nil
}

func (h *nativeHIDClient) Close() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	var errs []error
	if h.universal != nil {
		errs = append(errs, h.universal.Close())
		h.universal = nil
	}
	if h.indigo != nil {
		errs = append(errs, h.indigo.Close())
		h.indigo = nil
	}
	return errors.Join(errs...)
}

func (h *nativeHIDClient) dropUniversal() {
	h.mu.Lock()
	if h.universal != nil {
		_ = h.universal.Close()
		h.universal = nil
	}
	h.mu.Unlock()
	if h.invalidate != nil {
		h.invalidate()
	}
}

func (h *nativeHIDClient) dropIndigo() {
	h.mu.Lock()
	if h.indigo != nil {
		_ = h.indigo.Close()
		h.indigo = nil
	}
	h.mu.Unlock()
	if h.invalidate != nil {
		h.invalidate()
	}
}

func nativeMonotonicTimestamp() uint64 {
	const mask = (uint64(1) << 48) - 1
	return uint64(time.Now().UnixNano()) & mask
}

func normalizeNativeCoordinate(value, max int) uint16 {
	if max <= 0 {
		return 0
	}
	if value < 0 {
		value = 0
	}
	if value > max {
		value = max
	}
	return uint16((uint64(value)*65535 + uint64(max)/2) / uint64(max))
}

func buildNativeTouchscreenReport(state byte, x, y uint16, timestamp uint64) []byte {
	report := make([]byte, 58)
	report[0] = nativeTouchscreenReportID
	report[1] = 0x01
	report[2] = 0x05
	report[3] = state
	binary.LittleEndian.PutUint16(report[4:6], x)
	binary.LittleEndian.PutUint16(report[6:8], y)
	report[40] = 0x02
	ts := timestamp & ((uint64(1) << 48) - 1)
	for i := 0; i < 6; i++ {
		report[44+i] = byte(ts >> (8 * i))
	}
	return report
}

func buildNativeKeyboardReport(usages []byte, timestamp uint64) []byte {
	report := make([]byte, 39)
	report[0] = nativeKeyboardReportID
	for _, usage := range usages {
		if usage >= 240 {
			continue
		}
		report[1+int(usage)/8] |= 1 << (usage % 8)
	}
	ts := timestamp & ((uint64(1) << 48) - 1)
	for i := 0; i < 6; i++ {
		report[31+i] = byte(ts >> (8 * i))
	}
	return report
}

func (h *nativeHIDClient) sendReport(serviceID uint64, report []byte) error {
	conn, err := h.universalConn()
	if err != nil {
		return err
	}
	return h.sendUniversalRequest(conn, map[string]interface{}{
		"featureIdentifier": nativeUniversalHIDFeature,
		"messageType":       "Request",
		"payload": map[string]interface{}{
			"send": map[string]interface{}{
				"_0": report,
				"_1": serviceID,
			},
		},
	})
}

func (h *nativeHIDClient) sendUniversalRequest(conn *xpc.Connection, req map[string]interface{}) error {
	// xpc.Connection.Send writes HTTP/2 frames without its own mutex.
	h.sendMu.Lock()
	err := conn.Send(req)
	h.sendMu.Unlock()
	if err != nil {
		h.dropUniversal()
	}
	return err
}

// ensureKeyboardService registers a host-side virtual keyboard surface on
// dtuhidd once per connection. Reports are then addressed to that surface
// instead of the device's built-in keyboard, which does not accept modifier
// chords from the host reliably.
func (h *nativeHIDClient) ensureKeyboardService() (uint64, error) {
	h.keyboardMu.Lock()
	defer h.keyboardMu.Unlock()
	if h.keyboardReady {
		return h.keyboardID, nil
	}
	conn, err := h.universalConn()
	if err != nil {
		return 0, err
	}
	product := "uiautodev virtual keyboard"
	intProp := func(v int64) map[string]interface{} { return map[string]interface{}{"int": v} }
	strProp := func(v string) map[string]interface{} { return map[string]interface{}{"string": v} }
	descriptor := map[string]interface{}{
		"DeviceUsagePairs": []interface{}{
			map[string]interface{}{
				"DeviceUsage":     int64(6),
				"DeviceUsagePage": int64(1),
			},
		},
		"PrimaryUsage":     uint64(6),
		"PrimaryUsagePage": uint64(1),
		"Product":          product,
		"ProductID":        int64(0x0250),
		"VendorID":         int64(0x05AC),
		"_ServiceID":       nativeVirtualKeyboardID,
		"_CoreDevice_codablePropertyStorage": map[string]interface{}{
			"Manufacturer":     strProp("uiautodev"),
			"Product":          strProp(product),
			"ProductID":        intProp(0x0250),
			"VendorID":         intProp(0x05AC),
			"PrimaryUsage":     intProp(6),
			"PrimaryUsagePage": intProp(1),
			"DeviceUsagePairs": map[string]interface{}{
				"array": []interface{}{
					map[string]interface{}{
						"dictionary": map[string]interface{}{
							"DeviceUsage":     intProp(6),
							"DeviceUsagePage": intProp(1),
						},
					},
				},
			},
			"Transport":                      strProp("USB"),
			"ReportDescriptor":               map[string]interface{}{"data": nativeKeyboardReportDescriptor},
			"UniversalControlVirtualService": map[string]interface{}{"bool": true},
			"_ServiceID":                     map[string]interface{}{"uint": nativeVirtualKeyboardID},
		},
	}
	req := map[string]interface{}{
		"featureIdentifier": nativeUniversalHIDFeature,
		"messageType":       "Request",
		"payload": map[string]interface{}{
			"createService": map[string]interface{}{"_0": descriptor},
		},
	}
	h.sendMu.Lock()
	err = conn.Send(req, xpc.HeartbeatRequestFlag)
	if err == nil {
		var resp map[string]interface{}
		resp, err = conn.ReceiveOnServerClientStream()
		if err == nil {
			serviceID := nativeVirtualKeyboardID
			if v, ok := axUint(resp["serviceID"]); ok && v != 0 {
				serviceID = v
			}
			h.keyboardID = serviceID
			h.keyboardReady = true
		}
	}
	h.sendMu.Unlock()
	if err != nil {
		h.dropUniversal()
		return 0, fmt.Errorf("create virtual keyboard: %w", err)
	}
	time.Sleep(300 * time.Millisecond)
	return h.keyboardID, nil
}

func (h *nativeHIDClient) Tap(x, y, screenW, screenH int) error {
	nx := normalizeNativeCoordinate(x, screenW)
	ny := normalizeNativeCoordinate(y, screenH)
	if err := h.sendReport(nativeMainTouchscreenID, buildNativeTouchscreenReport(nativeTouchContact, nx, ny, nativeMonotonicTimestamp())); err != nil {
		return err
	}
	time.Sleep(30 * time.Millisecond)
	return h.sendReport(nativeMainTouchscreenID, buildNativeTouchscreenReport(nativeTouchRelease, nx, ny, nativeMonotonicTimestamp()))
}

func (h *nativeHIDClient) LongPress(x, y, durationMs, screenW, screenH int) error {
	if durationMs <= 0 {
		durationMs = 1000
	}
	nx := normalizeNativeCoordinate(x, screenW)
	ny := normalizeNativeCoordinate(y, screenH)
	if err := h.sendReport(nativeMainTouchscreenID, buildNativeTouchscreenReport(nativeTouchContact, nx, ny, nativeMonotonicTimestamp())); err != nil {
		return err
	}
	timer := time.NewTimer(time.Duration(durationMs) * time.Millisecond)
	defer timer.Stop()
	<-timer.C
	return h.sendReport(nativeMainTouchscreenID, buildNativeTouchscreenReport(nativeTouchRelease, nx, ny, nativeMonotonicTimestamp()))
}

func (h *nativeHIDClient) Swipe(x1, y1, x2, y2, durationMs, screenW, screenH int) error {
	if durationMs <= 0 {
		durationMs = 300
	}
	steps := durationMs / 16
	if steps < 2 {
		steps = 2
	}
	if steps > 60 {
		steps = 60
	}
	startX := normalizeNativeCoordinate(x1, screenW)
	startY := normalizeNativeCoordinate(y1, screenH)
	if err := h.sendReport(nativeMainTouchscreenID, buildNativeTouchscreenReport(nativeTouchContact, startX, startY, nativeMonotonicTimestamp())); err != nil {
		return err
	}
	stepDelay := time.Duration(durationMs) * time.Millisecond / time.Duration(steps)
	for i := 1; i <= steps; i++ {
		time.Sleep(stepDelay)
		ratio := float64(i) / float64(steps)
		x := normalizeNativeCoordinate(int(float64(x1)+(float64(x2)-float64(x1))*ratio), screenW)
		y := normalizeNativeCoordinate(int(float64(y1)+(float64(y2)-float64(y1))*ratio), screenH)
		if err := h.sendReport(nativeMainTouchscreenID, buildNativeTouchscreenReport(nativeTouchContact, x, y, nativeMonotonicTimestamp())); err != nil {
			return err
		}
	}
	if err := h.sendReport(nativeMainTouchscreenID, buildNativeTouchscreenReport(nativeTouchRelease, normalizeNativeCoordinate(x2, screenW), normalizeNativeCoordinate(y2, screenH), nativeMonotonicTimestamp())); err != nil {
		return err
	}
	return nil
}

func nativeIndigoButton(keyName KeyName) (page, code uint16, ok bool) {
	switch keyName {
	case KeyHome:
		return 12, 0x40, true
	case KeyVolumeUp:
		return 12, 0xE9, true
	case KeyVolumeDown:
		return 12, 0xEA, true
	case KeyPower:
		return 12, 0x30, true
	}
	return 0, 0, false
}

func (h *nativeHIDClient) pressIndigoButton(page, code uint16) error {
	conn, err := h.indigoConn()
	if err != nil {
		return err
	}
	send := func(state uint64) error {
		req := map[string]interface{}{
			"featureIdentifier": nativeIndigoButtonFeature,
			"messageType":       "IndigoButtonEvent",
			"payload": map[string]interface{}{
				"usagePage": uint64(page),
				"usageCode": uint64(code),
				"state":     state,
			},
		}
		h.sendMu.Lock()
		err := conn.Send(req)
		h.sendMu.Unlock()
		if err != nil {
			h.dropIndigo()
		}
		return err
	}
	if err := send(1); err != nil {
		return err
	}
	hold := 60 * time.Millisecond
	if page == 12 && code == 0x30 {
		// The power/lock side button requires a long press to toggle the screen.
		hold = 700 * time.Millisecond
	}
	time.Sleep(hold)
	return send(2)
}

func nativeMetaModifiers(metaState MetaState) []byte {
	if metaState == MetaNone {
		return nil
	}
	var mods []byte
	if metaState&(MetaCtrl|MetaCtrlLeft|MetaCtrlRight) != 0 {
		mods = append(mods, 0xE0)
	}
	if metaState&(MetaShift|MetaShiftLeft|MetaShiftRight) != 0 {
		mods = append(mods, 0xE1)
	}
	if metaState&(MetaAlt|MetaAltLeft|MetaAltRight) != 0 {
		mods = append(mods, 0xE2)
	}
	if metaState&(MetaMeta|MetaMetaLeft|MetaMetaRight) != 0 {
		mods = append(mods, 0xE3)
	}
	return mods
}

func nativeKeyUsage(keyName KeyName) (byte, []byte, error) {
	switch keyName {
	case KeyEnter:
		return 0x28, nil, nil
	case KeyEscape:
		return 0x29, nil, nil
	case KeyBackspace:
		return 0x2A, nil, nil
	case KeyTab:
		return 0x2B, nil, nil
	case KeySpace:
		return 0x2C, nil, nil
	case KeyMinus:
		return 0x2D, nil, nil
	case KeyEquals:
		return 0x2E, nil, nil
	case KeyLeftBracket:
		return 0x2F, nil, nil
	case KeyRightBracket:
		return 0x30, nil, nil
	case KeyBackslash:
		return 0x31, nil, nil
	case KeySemicolon:
		return 0x33, nil, nil
	case KeyQuote:
		return 0x34, nil, nil
	case KeyBackquote:
		return 0x35, nil, nil
	case KeyComma:
		return 0x36, nil, nil
	case KeyPeriod:
		return 0x37, nil, nil
	case KeySlash:
		return 0x38, nil, nil
	case KeyCapsLock:
		return 0x39, nil, nil
	case KeyDelete:
		return 0x4C, nil, nil
	case KeyInsert:
		return 0x49, nil, nil
	case KeyPageUp:
		return 0x4B, nil, nil
	case KeyPageDown:
		return 0x4E, nil, nil
	case KeyDpadRight:
		return 0x4F, nil, nil
	case KeyDpadLeft:
		return 0x50, nil, nil
	case KeyDpadDown:
		return 0x51, nil, nil
	case KeyDpadUp:
		return 0x52, nil, nil
	case KeyDpadCenter:
		return 0x28, nil, nil
	case KeyPlus:
		return 0x2E, []byte{0xE1}, nil
	case KeyAt:
		return 0x1F, []byte{0xE1}, nil
	case KeyBack, KeyMenu:
		return 0x29, nil, nil
	}
	s := string(keyName)
	if len(s) == 1 {
		c := s[0]
		if c >= 'a' && c <= 'z' {
			return byte(0x04 + (c - 'a')), nil, nil
		}
		if c >= 'A' && c <= 'Z' {
			return byte(0x04 + (c - 'A')), []byte{0xE1}, nil
		}
		if c >= '1' && c <= '9' {
			return byte(0x1E + (c - '1')), nil, nil
		}
		if c == '0' {
			return 0x27, nil, nil
		}
	}
	return 0, nil, fmt.Errorf("unsupported key for iOS native HID: %s", keyName)
}

func (h *nativeHIDClient) tapKeyReport(usages []byte) error {
	keyboardID, err := h.ensureKeyboardService()
	if err != nil {
		return err
	}
	// Report modifiers as their own transition before the main key, matching
	// how a hardware keyboard raises a modifier and then presses a chord.
	mods := make([]byte, 0, len(usages))
	keys := make([]byte, 0, 1)
	for _, u := range usages {
		if u >= 0xE0 && u <= 0xE7 {
			mods = append(mods, u)
		} else {
			keys = append(keys, u)
		}
	}
	if len(mods) > 0 && len(keys) > 0 {
		if err := h.sendReport(keyboardID, buildNativeKeyboardReport(mods, nativeMonotonicTimestamp())); err != nil {
			return err
		}
		time.Sleep(15 * time.Millisecond)
	}
	if err := h.sendReport(keyboardID, buildNativeKeyboardReport(usages, nativeMonotonicTimestamp())); err != nil {
		return err
	}
	time.Sleep(50 * time.Millisecond)
	return h.sendReport(keyboardID, buildNativeKeyboardReport(nil, nativeMonotonicTimestamp()))
}

func (h *nativeHIDClient) PressKey(keyName KeyName, metaState MetaState) error {
	if page, code, ok := nativeIndigoButton(keyName); ok {
		if metaState != MetaNone {
			return fmt.Errorf("hardware button %s does not support modifiers on iOS", keyName)
		}
		return h.pressIndigoButton(page, code)
	}
	if keyName == KeyHome || keyName == KeyVolumeUp || keyName == KeyVolumeDown || keyName == KeyRecents || keyName == KeyPower {
		return fmt.Errorf("unsupported hardware button for iOS native HID: %s", keyName)
	}
	usage, extraMods, err := nativeKeyUsage(keyName)
	if err != nil {
		return err
	}
	usages := make([]byte, 0, len(extraMods)+4)
	usages = append(usages, nativeMetaModifiers(metaState)...)
	usages = append(usages, extraMods...)
	usages = append(usages, usage)
	return h.tapKeyReport(usages)
}

func (h *nativeHIDClient) PasteShortcut() error {
	return h.tapKeyReport([]byte{0xE3, 0x19}) // Command-V
}

func (h *nativeHIDClient) ClearText() error {
	if err := h.tapKeyReport([]byte{0xE3, 0x04}); err != nil { // Command-A
		return err
	}
	return h.tapKeyReport([]byte{0x4C}) // Forward delete
}

// nativeASCIIKeyUsage maps printable ASCII (US keyboard layout) to a HID
// keyboard usage and optional Shift modifier. Non-ASCII text is rejected.
func nativeASCIIKeyUsage(r rune) (byte, []byte, bool) {
	switch {
	case r >= 'a' && r <= 'z':
		return byte(0x04 + (r - 'a')), nil, true
	case r >= 'A' && r <= 'Z':
		return byte(0x04 + (r - 'A')), []byte{0xE1}, true
	case r >= '1' && r <= '9':
		return byte(0x1E + (r - '1')), nil, true
	case r == '0':
		return 0x27, nil, true
	}
	if r == '\n' || r == '\r' {
		return 0x28, nil, true
	}
	if r == '\t' {
		return 0x2B, nil, true
	}
	unshifted := map[rune]byte{
		' ': 0x2C, '-': 0x2D, '=': 0x2E, '[': 0x2F, ']': 0x30,
		'\\': 0x31, ';': 0x33, '\'': 0x34, '`': 0x35, ',': 0x36,
		'.': 0x37, '/': 0x38,
	}
	if usage, ok := unshifted[r]; ok {
		return usage, nil, true
	}
	shifted := map[rune]byte{
		')': 0x27, '!': 0x1E, '@': 0x1F, '#': 0x20, '$': 0x21,
		'%': 0x22, '^': 0x23, '&': 0x24, '*': 0x25, '(': 0x26,
		'_': 0x2D, '+': 0x2E, '{': 0x2F, '}': 0x30, '|': 0x31,
		':': 0x33, '"': 0x34, '~': 0x35, '<': 0x36, '>': 0x37, '?': 0x38,
	}
	if usage, ok := shifted[r]; ok {
		return usage, []byte{0xE1}, true
	}
	return 0, nil, false
}

func nativeIsASCII(text string) bool {
	if text == "" {
		return false
	}
	for _, r := range text {
		if _, _, ok := nativeASCIIKeyUsage(r); !ok {
			return false
		}
	}
	return true
}

func (h *nativeHIDClient) TypeASCII(text string) error {
	for _, r := range text {
		usage, mods, ok := nativeASCIIKeyUsage(r)
		if !ok {
			return fmt.Errorf("cannot type non-ASCII rune %q with HID", r)
		}
		usages := append(append([]byte(nil), mods...), usage)
		if err := h.tapKeyReport(usages); err != nil {
			return err
		}
	}
	return nil
}

type nativeClipboardSnapshot struct {
	text   string
	raw    map[string]interface{}
	hasRaw bool
	items  []interface{}
}

type nativeClipboard interface {
	Pull() (nativeClipboardSnapshot, error)
	SetText(text string) error
	Restore(snapshot nativeClipboardSnapshot) error
}

type nativePasteboardClient struct {
	device ios.DeviceEntry

	mu         sync.Mutex
	conn       *xpc.Connection
	reqMu      sync.Mutex
	nonce      string
	writeSeq   atomic.Int64
	invalidate func()
}

func newNativePasteboardClient(device ios.DeviceEntry, invalidate func()) (*nativePasteboardClient, error) {
	if device.Rsd == nil || device.Rsd.GetPort(nativePasteboardService) <= 0 {
		return nil, fmt.Errorf("device does not advertise %s", nativePasteboardService)
	}
	return &nativePasteboardClient{
		device:     device,
		nonce:      "uiautodev-" + newNativeUUID(),
		invalidate: invalidate,
	}, nil
}

// sourceMetadata marks our pasteboard writes as local-only so they are not
// synced to the owner's other Apple devices through Universal Clipboard.
func (p *nativePasteboardClient) sourceMetadata() map[string]interface{} {
	return map[string]interface{}{
		"nonce":          p.nonce,
		"pasteboardName": "uiautodev",
		"changeCount":    p.writeSeq.Add(1),
	}
}

func (p *nativePasteboardClient) connection() (*xpc.Connection, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.conn != nil {
		return p.conn, nil
	}
	conn, err := ios.ConnectToXpcServiceTunnelIface(p.device, nativePasteboardService)
	if err != nil {
		return nil, err
	}
	p.conn = conn
	return conn, nil
}

func (p *nativePasteboardClient) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.conn == nil {
		return nil
	}
	err := p.conn.Close()
	p.conn = nil
	return err
}

func (p *nativePasteboardClient) dropConn() {
	p.mu.Lock()
	if p.conn != nil {
		_ = p.conn.Close()
		p.conn = nil
	}
	p.mu.Unlock()
	if p.invalidate != nil {
		p.invalidate()
	}
}

func (p *nativePasteboardClient) request(msg map[string]interface{}) (map[string]interface{}, error) {
	// Keep Send and its reply paired; concurrent requests on one connection
	// would race HTTP/2 frames and swap replies.
	p.reqMu.Lock()
	defer p.reqMu.Unlock()
	conn, err := p.connection()
	if err != nil {
		return nil, err
	}
	if err := conn.Send(msg, xpc.HeartbeatRequestFlag); err != nil {
		p.dropConn()
		return nil, err
	}
	resp, err := conn.ReceiveOnServerClientStream()
	if err != nil {
		p.dropConn()
		return nil, err
	}
	if e, ok := resp["error"]; ok {
		return nil, fmt.Errorf("pasteboard error: %v", e)
	}
	return resp, nil
}

func nativePasteboardSnapshotFrom(resp map[string]interface{}) map[string]interface{} {
	if pb, ok := resp["pasteboard"].(map[string]interface{}); ok {
		return pb
	}
	return resp
}

func (p *nativePasteboardClient) Pull() (nativeClipboardSnapshot, error) {
	resp, err := p.request(map[string]interface{}{
		"command":        "PULL",
		"pasteboardName": nativePasteboardGeneral,
		"dataPolicy":     map[string]interface{}{"allResolved": map[string]interface{}{}},
	})
	if err != nil {
		return nativeClipboardSnapshot{}, err
	}
	snapshot := nativePasteboardSnapshotFrom(resp)
	items, _ := snapshot["items"].([]interface{})
	text := pasteboardItemsText(items)
	return nativeClipboardSnapshot{
		text:   text,
		raw:    snapshot,
		hasRaw: snapshot != nil,
		items:  items,
	}, nil
}

func pasteboardItemsText(items []interface{}) string {
	for _, rawItem := range items {
		item, ok := rawItem.(map[string]interface{})
		if !ok {
			continue
		}
		dataMap, ok := item["data"].(map[string]interface{})
		if !ok {
			continue
		}
		for _, uti := range nativePasteboardTextUTIs {
			val, ok := dataMap[uti].(map[string]interface{})
			if !ok {
				continue
			}
			if b, ok := val["data"].([]byte); ok {
				return string(b)
			}
		}
	}
	return ""
}

func pasteboardTextItem(text string) map[string]interface{} {
	types := make([]interface{}, len(nativePasteboardTextUTIs))
	data := make(map[string]interface{}, len(nativePasteboardTextUTIs))
	for i, uti := range nativePasteboardTextUTIs {
		types[i] = uti
		data[uti] = map[string]interface{}{"data": []byte(text)}
	}
	return map[string]interface{}{
		"types": types,
		"data":  data,
	}
}

func (p *nativePasteboardClient) SetText(text string) error {
	_, err := p.request(map[string]interface{}{
		"command":        "SET",
		"pasteboardName": nativePasteboardGeneral,
		"items":          []interface{}{pasteboardTextItem(text)},
		"sourceMetadata": p.sourceMetadata(),
	})
	return err
}

func (p *nativePasteboardClient) Restore(snapshot nativeClipboardSnapshot) error {
	items := snapshot.items
	if snapshot.hasRaw && items == nil {
		if rawItems, ok := snapshot.raw["items"].([]interface{}); ok {
			items = rawItems
		}
	}
	if len(items) == 0 {
		// Restoring an empty clipboard is expressed as an empty item list.
		_, err := p.request(map[string]interface{}{
			"command":        "SET",
			"pasteboardName": nativePasteboardGeneral,
			"items":          []interface{}{},
			"sourceMetadata": p.sourceMetadata(),
		})
		return err
	}
	_, err := p.request(map[string]interface{}{
		"command":        "SET",
		"pasteboardName": nativePasteboardGeneral,
		"items":          items,
		"sourceMetadata": p.sourceMetadata(),
	})
	return err
}

func inputTextWithClipboard(
	text string,
	clip nativeClipboard,
	paste func() error,
	allowPaste func() error,
	readBack func() (string, error),
) (err error) {
	if text == "" {
		return nil
	}
	saved, err := clip.Pull()
	if err != nil {
		return fmt.Errorf("save clipboard: %w", err)
	}
	defer func() {
		if restoreErr := clip.Restore(saved); restoreErr != nil {
			if err == nil {
				err = fmt.Errorf("restore clipboard: %w", restoreErr)
			} else {
				err = fmt.Errorf("%w (restore clipboard also failed: %v)", err, restoreErr)
			}
		}
	}()
	if err := clip.SetText(text); err != nil {
		return fmt.Errorf("set clipboard text: %w", err)
	}
	if err := paste(); err != nil {
		return fmt.Errorf("paste shortcut: %w", err)
	}
	if readBack != nil {
		got, err := readBack()
		if err == nil && strings.Contains(got, text) {
			// Paste landed directly; no system prompt to dismiss.
			return nil
		}
		if errors.Is(err, errNativeVerificationSkipped) {
			if allowPaste != nil {
				if allowErr := allowPaste(); allowErr != nil {
					return fmt.Errorf("allow paste: %w", allowErr)
				}
			}
			return nil
		}
	}
	if allowPaste != nil {
		if err := allowPaste(); err != nil {
			return fmt.Errorf("allow paste: %w", err)
		}
	}
	if readBack != nil {
		got, err := readBack()
		if err != nil {
			if errors.Is(err, errNativeVerificationSkipped) {
				return nil
			}
			return fmt.Errorf("read back text: %w", err)
		}
		if !strings.Contains(got, text) {
			return fmt.Errorf("text input verification failed: focused field contains %q, want %q", got, text)
		}
	}
	return nil
}

func (n *iosNativeClient) pasteboard() (*nativePasteboardClient, error) {
	n.lifecycleMu.Lock()
	defer n.lifecycleMu.Unlock()
	n.pbMu.Lock()
	defer n.pbMu.Unlock()
	if n.pb != nil {
		return n.pb, nil
	}
	device, err := n.deviceEntry()
	if err != nil {
		return nil, err
	}
	pb, err := newNativePasteboardClient(device, n.invalidateDevice)
	if err != nil {
		n.invalidateDeviceLocked()
		return nil, err
	}
	n.pb = pb
	return pb, nil
}

func (n *iosNativeClient) InputText(text string) error {
	if text == "" {
		return nil
	}
	hid, err := n.hidClient()
	if err != nil {
		return err
	}
	pb, err := n.pasteboard()
	if err != nil {
		return err
	}
	pasteErr := inputTextWithClipboard(text, pb,
		func() error {
			if err := hid.PasteShortcut(); err != nil {
				return err
			}
			time.Sleep(80 * time.Millisecond)
			return nil
		},
		n.allowPasteIfPrompted,
		n.focusedText,
	)
	if pasteErr == nil {
		return nil
	}
	// Clipboard paste can be blocked or unverifiable (for example a prompt
	// whose locale we cannot identify). Pure ASCII can still be typed through
	// HID as a fallback.
	if nativeIsASCII(text) {
		if fallbackErr := hid.TypeASCII(text); fallbackErr == nil {
			return nil
		} else {
			return fmt.Errorf("%w (ASCII HID fallback failed: %v)", pasteErr, fallbackErr)
		}
	}
	return pasteErr
}

func (n *iosNativeClient) ClearText() error {
	hid, err := n.hidClient()
	if err != nil {
		return err
	}
	return hid.ClearText()
}

func findNativeNode(root *Node, match func(*Node) bool) *Node {
	if root == nil {
		return nil
	}
	if match(root) {
		return root
	}
	for i := range root.Children {
		if found := findNativeNode(&root.Children[i], match); found != nil {
			return found
		}
	}
	return nil
}

func nativeAllowPasteLabels() map[string]bool {
	return map[string]bool{
		"allow paste":          true,
		"允许粘贴":                 true,
		"ペーストを許可":              true,
		"permitir pegar":       true,
		"autoriser le collage": true,
		"einfügen erlauben":    true,
		"consenti incolla":     true,
	}
}

var nativePasteDenyKeywords = []string{
	"don't allow", "don’t allow", "don't paste", "don’t paste",
	"不允许", "拒绝", "不允许粘贴", "許可しない", "キャンセル",
	"cancel", "取消", "annuler", "abbrechen", "cancelar", "отмена",
	"annulla", "annuleren", "avbryt", "permitir denegar", "no permitir",
	"denegar", "ne pas autoriser", "nicht erlauben", "non consentire",
}

var nativePasteAllowKeywords = []string{
	"paste", "粘贴", "ペースト", "붙여넣기", "pegar", "colar",
	"coller", "einfügen", "вставить", "incolla", "plakken",
	"lim inn", "klistra in", "indsæt",
}

func isPasteDenyLabel(label string) bool {
	for _, keyword := range nativePasteDenyKeywords {
		if strings.Contains(label, keyword) {
			return true
		}
	}
	return false
}

func isPasteAllowLabel(label string) bool {
	if isPasteDenyLabel(label) {
		return false
	}
	if nativeAllowPasteLabels()[label] {
		return true
	}
	for _, keyword := range nativePasteAllowKeywords {
		if strings.Contains(label, keyword) {
			return true
		}
	}
	return false
}

func nativeNodePID(node *Node) (int64, bool) {
	pid, err := strconv.ParseInt(node.Props["pid"], 10, 64)
	return pid, err == nil && pid > 0
}

// findPasteAllowButton picks the allow action from the system paste alert.
// It avoids app-owned buttons by requiring either paste-specific text or a
// SpringBoard alert (a different process from the foreground app).
func findPasteAllowButton(root *Node, foregroundPID int64) *Node {
	var labelHit *Node
	var systemAlertButtons []*Node
	var walk func(node *Node, systemAlert bool)
	walk = func(node *Node, systemAlert bool) {
		if node == nil {
			return
		}
		pid, hasPID := nativeNodePID(node)
		systemProcess := hasPID && (foregroundPID <= 0 || pid != foregroundPID)
		if strings.EqualFold(node.TagName, "Alert") && systemProcess {
			systemAlert = true
		}
		if node.TagName == "Button" && node.Rect.Width > 0 && node.Rect.Height > 0 {
			label := strings.ToLower(strings.TrimSpace(node.Props["label"]))
			if isPasteAllowLabel(label) && (systemProcess || string(node.Props["identifier"]) != "") && labelHit == nil {
				labelHit = node
			}
			if systemAlert && systemProcess && !isPasteDenyLabel(label) {
				systemAlertButtons = append(systemAlertButtons, node)
			}
		}
		for i := range node.Children {
			walk(&node.Children[i], systemAlert)
		}
	}
	walk(root, false)
	if labelHit != nil {
		return labelHit
	}
	if len(systemAlertButtons) > 0 {
		return systemAlertButtons[len(systemAlertButtons)-1]
	}
	return nil
}

const (
	nativePastePromptTimeout = 1500 * time.Millisecond
	nativePastePromptPoll    = 120 * time.Millisecond
)

func (n *iosNativeClient) allowPasteIfPrompted() error {
	deadline := time.Now().Add(nativePastePromptTimeout)
	for {
		root, appPID, err := n.axSnapshot()
		if err != nil {
			return err
		}
		button := findPasteAllowButton(root, appPID)
		if button != nil {
			x := button.Rect.X + button.Rect.Width/2
			y := button.Rect.Y + button.Rect.Height/2
			return n.Tap(x, y)
		}
		if time.Now().After(deadline) {
			return nil
		}
		time.Sleep(nativePastePromptPoll)
	}
}

// errNativeVerificationSkipped tells inputTextWithClipboard that the focused
// field cannot be checked in plaintext (secure text entries mask their value).
var errNativeVerificationSkipped = errors.New("native field text verification skipped")

// isNativeTextInputTag matches the role labels produced by normalizeAXRole.
func isNativeTextInputTag(tag string) bool {
	switch tag {
	case "TextField", "SecureTextField", "SearchField", "TextView":
		return true
	}
	return false
}

func (n *iosNativeClient) focusedText() (string, error) {
	root, _, err := n.axSnapshot()
	if err != nil {
		return "", err
	}
	focused := findNativeNode(root, func(node *Node) bool {
		return node.Props["isFocused"] == "1" && isNativeTextInputTag(node.TagName)
	})
	if focused == nil {
		return "", errors.New("no focused text field in accessibility tree")
	}
	if focused.TagName == "SecureTextField" {
		return "", errNativeVerificationSkipped
	}
	if v := focused.Props["value"]; v != "" {
		return v, nil
	}
	return focused.Props["label"], nil
}
