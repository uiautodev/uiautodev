package device

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/uiautodev/uiautodev/webserver/utils"

	"github.com/gorilla/websocket"
	"github.com/labstack/echo/v4"
	"github.com/pkg/errors"
)

var upgrader = websocket.Upgrader{
	CheckOrigin: func(r *http.Request) bool {
		return true // 允许跨域
	},
}

// Streams scrcpy video and control traffic over a WebSocket.
//
// Request: WebSocket upgrade; the client may send control messages as binary frames
// Response: WebSocket carrying H.264 video and control frames
func WSScrcpyHandler(c echo.Context) error {
	deviceId := c.Param("device_id")
	if !strings.HasPrefix(deviceId, "a-") {
		return errors.New("only android devices supported for scrcpy")
	}
	serial := deviceId[2:]

	// c.Request().URL.Query() returns url.Values with auto-decoded values
	var extraArgs []string
	for key, values := range c.Request().URL.Query() {
		for _, val := range values {
			extraArgs = append(extraArgs, key+"="+val)
		}
	}
	ws, err := upgrader.Upgrade(c.Response(), c.Request(), nil)
	if err != nil {
		return err
	}
	defer ws.Close()
	if unregister := registerStreamConn(c.Request().Context(), ws); unregister != nil {
		defer unregister()
	}

	// The scrcpy websocket is bidirectional; a read-only session may watch but
	// must not inject input events.
	readOnly := isReadOnlyStream(c.Request().Context())
	err = handleAndroidScrcpyWebSocket(c.Request().Context(), ws, serial, extraArgs, readOnly)
	if err != nil {
		slog.Info("scrcpy ws closed", "err", err)
	}
	return nil
}

// Streams the device screen as MJPEG.
//
// Request: GET with optional stream query parameters
// Response: multipart/x-mixed-replace response of JPEG frames
func MJPEGHandler(c echo.Context) error {
	deviceId := c.Param("device_id")
	idInfo, err := ParseDeviceID(deviceId)
	if err != nil {
		return errors.Wrap(err, "invalid device id")
	}

	switch idInfo.Type {
	case IOS:
		return mjpegiOSHandler(c, idInfo)
	case HarmonyOS:
		return fmt.Errorf("use /screen/frames for harmony screen stream")
	default:
		return fmt.Errorf("mjpeg streaming not supported for %s devices", idInfo.Type)
	}
}

// ScreenStreamCodec selects the frame encoding requested by a screen stream
// client. Clients that cannot decode video ask for jpeg frames; an empty value
// keeps the historical JPEG stream for older clients.
type ScreenStreamCodec string

const (
	ScreenStreamCodecH264 ScreenStreamCodec = "h264"
	ScreenStreamCodecHEVC ScreenStreamCodec = "hevc"
	ScreenStreamCodecJPEG ScreenStreamCodec = "jpeg"
)

type screenStreamCodecKey struct{}

func withScreenStreamCodec(ctx context.Context, codec ScreenStreamCodec) context.Context {
	return context.WithValue(ctx, screenStreamCodecKey{}, codec)
}

func screenStreamCodecFromContext(ctx context.Context) ScreenStreamCodec {
	codec, _ := ctx.Value(screenStreamCodecKey{}).(ScreenStreamCodec)
	return codec
}

type screenStreamBitrateKey struct{}

func withScreenStreamBitrate(ctx context.Context, bitrate uint64) context.Context {
	return context.WithValue(ctx, screenStreamBitrateKey{}, bitrate)
}

func screenStreamBitrateFromContext(ctx context.Context) uint64 {
	bitrate, _ := ctx.Value(screenStreamBitrateKey{}).(uint64)
	return bitrate
}

// screenFramesStreamer is implemented by devices that can push raw screen
// frames over a websocket.
type screenFramesStreamer interface {
	StartWebsocketStream(ctx context.Context, conn *websocket.Conn) error
}

// wsControlHandler is implemented by devices that accept input control messages
// over the screen websocket in addition to streaming frames.
type wsControlHandler interface {
	HandleControlMessage(ctx context.Context, data []byte) error
}

// wsControlReleaser is implemented by control handlers that keep per-session
// input state (such as a pressed touch) and need cleanup when the websocket
// session ends.
type wsControlReleaser interface {
	ReleaseControl(ctx context.Context) error
}

// Streams encoded screen frames over a WebSocket.
//
// Request: WebSocket upgrade
// Response: WebSocket carrying frame metadata and encoded frames
func WSScreenFramesHandler(c echo.Context) error {
	deviceId := c.Param("device_id")
	if !strings.HasPrefix(deviceId, "h-") && !strings.HasPrefix(deviceId, "d-") && !strings.HasPrefix(deviceId, "i-") && !strings.HasPrefix(deviceId, "m-") {
		return errors.New("only harmony, demo, ios and myt devices support screen frames")
	}

	ws, err := upgrader.Upgrade(c.Response(), c.Request(), nil)
	if err != nil {
		return err
	}
	defer ws.Close()
	if unregister := registerStreamConn(c.Request().Context(), ws); unregister != nil {
		defer unregister()
	}

	dev, err := NewDevice(deviceId)
	if err != nil {
		return errors.Wrap(err, "failed to create device")
	}

	streamer, ok := dev.Device.(screenFramesStreamer)
	if !ok {
		return errors.New("device does not support screen frames")
	}

	// A read-only session may read frames but must not send control messages.
	var onMessage func(context.Context, []byte)
	if !isReadOnlyStream(c.Request().Context()) {
		onMessage = controlMessageHandler(dev.Device)
		defer releaseControlSession(dev.Device)()
	}
	baseCtx := c.Request().Context()
	if codec := ScreenStreamCodec(c.QueryParam("codec")); codec != "" {
		baseCtx = withScreenStreamCodec(baseCtx, codec)
	}
	if raw := c.QueryParam("bitrate"); raw != "" {
		if bitrate, err := strconv.ParseUint(raw, 10, 64); err == nil && bitrate > 0 {
			baseCtx = withScreenStreamBitrate(baseCtx, bitrate)
		}
	}
	ctx, cancel := startWebsocketReader(baseCtx, ws, onMessage)
	defer cancel()

	err = streamer.StartWebsocketStream(ctx, ws)
	if err != nil {
		slog.Info("ws screen frames closed", "device", deviceId, "err", err)
	}
	return nil
}

// controlMessageHandler returns a websocket message callback for devices that
// accept control commands, or nil for devices that only stream frames.
func controlMessageHandler(dev Device) func(ctx context.Context, data []byte) {
	handler, ok := dev.(wsControlHandler)
	if !ok {
		return nil
	}
	return func(ctx context.Context, data []byte) {
		if err := handler.HandleControlMessage(ctx, data); err != nil {
			slog.Warn("failed to handle websocket control message", "err", err)
		}
	}
}

// releaseControlSession returns a cleanup callback for handlers that keep
// session-scoped control state. It uses a fresh context because the session
// context is canceled once the reader stops.
func releaseControlSession(dev Device) func() {
	releaser, ok := dev.(wsControlReleaser)
	if !ok {
		return func() {}
	}
	return func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := releaser.ReleaseControl(ctx); err != nil {
			slog.Warn("failed to release websocket control state", "err", err)
		}
	}
}

// startWebsocketReader reads messages from conn until the peer disconnects,
// invoking onMessage for each one when it is non-nil, and cancels the returned
// context when reading fails. Reading from the socket is what lets the server
// notice a peer disconnect: the request context is not canceled when the peer
// closes the connection after the websocket upgrade.
func startWebsocketReader(parent context.Context, conn *websocket.Conn, onMessage func(ctx context.Context, data []byte)) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(parent)
	go func() {
		defer cancel()
		for {
			_, data, err := conn.ReadMessage()
			if err != nil {
				return
			}
			if onMessage != nil {
				onMessage(ctx, data)
			}
		}
	}()
	return ctx, cancel
}

// cancelOnWebsocketClose derives a context from parent that gets canceled once
// conn is closed by the peer. The request context is not canceled when the peer
// closes the connection after the websocket upgrade, so a stream that only
// writes on change (e.g. the demo) would otherwise keep polling after the
// client is gone. Reading from the socket is what lets the server notice the
// disconnect.
func cancelOnWebsocketClose(parent context.Context, conn *websocket.Conn) (context.Context, context.CancelFunc) {
	return startWebsocketReader(parent, conn, nil)
}

func mjpegiOSHandler(c echo.Context, idInfo *DeviceIDInfo) error {
	if isSimulatorUDID(idInfo.Serial) {
		return simulatorMJPEGHandler(c, idInfo.Serial)
	}
	port, err := utils.GetFreePort()
	if err != nil {
		return errors.Wrap(err, "failed to get free port")
	}
	iosBin, err := IOSPath()
	if err != nil {
		return errors.Wrap(err, "failed to get ios binary")
	}
	cmd := NewCommand(iosBin, "screenshot", "--udid", idInfo.Serial, "--stream", "--port", strconv.Itoa(port))
	if err := cmd.Start(); err != nil {
		return errors.Wrap(err, "failed to start MJPEG stream command")
	}
	defer func() {
		slog.Debug("kill ios mjpeg server", "port", port)
		cmd.Process.Kill()
	}()
	slog.Info("starting MJPEG stream", "device", "i-"+idInfo.Serial, "port", port)

	// Wait until the server is up
	if err := utils.WaitForPort("127.0.0.1", port, 5*time.Second); err != nil {
		return errors.Wrap(err, "failed to wait for MJPEG server to start")
	}

	// Proxy the MJPEG stream to the client
	mjpegURL := "http://127.0.0.1:" + strconv.Itoa(port)
	proxyResp, err := http.Get(mjpegURL)
	if err != nil {
		return errors.Wrap(err, "failed to connect to MJPEG stream")
	}
	defer proxyResp.Body.Close()

	// Set headers for MJPEG streaming
	c.Response().Header().Set("Content-Type", "multipart/x-mixed-replace; boundary=--BoundaryString")
	c.Response().Header().Set("Cache-Control", "no-cache")
	c.Response().Header().Set("Connection", "keep-alive")
	c.Response().WriteHeader(http.StatusOK)

	// Copy the stream to the client
	_, err = io.Copy(c.Response(), proxyResp.Body)
	return err
}

// simulatorMJPEGHandler proxies the devicekit MJPEG stream of a booted
// simulator, which serves the JSON-RPC API and the stream on one port.
func simulatorMJPEGHandler(c echo.Context, udid string) error {
	device := NewIOSDevice(udid)
	if err := device.EnsureWDA(); err != nil {
		return errors.Wrap(err, "ensure simulator runner")
	}
	resp, err := device.devicekit.openStream(c.Request().Context(), "/mjpeg")
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	c.Response().Header().Set("Content-Type", "multipart/x-mixed-replace; boundary=--BoundaryString")
	c.Response().Header().Set("Cache-Control", "no-cache")
	c.Response().Header().Set("Connection", "keep-alive")
	c.Response().WriteHeader(http.StatusOK)

	_, err = io.Copy(c.Response(), resp.Body)
	return err
}
