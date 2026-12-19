package android

import (
	"context"
	"embed"
	"fmt"
	"io"
	"log/slog"
	"math/rand"
	"net"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/codeskyblue/go-adbkit/adb"
	"github.com/gorilla/websocket"
	"github.com/pkg/errors"
)

//go:embed static
var staticFiles embed.FS

type ScrcpyService struct {
	device    *adb.Device
	serial    string
	cancel    context.CancelFunc // used to stop the scrcpy server
	quitChan  chan error         // pipeVideo, pipeControl all send error to this chan
	version   string
	scid      int32    // https://github.com/Genymobile/scrcpy/blob/b08093d1c09d3fff1238abfa57e3efddeadcf41c/doc/develop.md?plain=1#L314
	extraArgs []string // additional arguments to pass to scrcpy server
}

func NewScrcpyService(ctx context.Context, serial string, extraArgs []string) (*ScrcpyService, error) {
	client := getAdbClient()
	device := client.Device(adb.DeviceWithSerial(serial))

	// Verify device is available. A transport that was left offline by a USB
	// re-enumeration or a host wake-up is common, so ask the adb server to
	// reconnect the device once and give it a moment before giving up. Both
	// host queries get a short timeout so a wedged adb server cannot pin the
	// stream handler for the client's 30 second default, and ctx makes the wait
	// stop when the client goes away instead of reconnecting a device nobody is
	// watching anymore.
	hostCommand := func(ctx context.Context, command string) (string, error) {
		queryCtx, cancel := context.WithTimeout(ctx, deviceStateTimeout)
		defer cancel()
		payload, err := client.SendHostCommandContext(queryCtx, "host-serial:"+serial+":"+command)
		return string(payload), err
	}
	err := waitUntilDeviceReady(ctx, serial, func(ctx context.Context) (string, error) {
		return hostCommand(ctx, "get-state")
	}, func(ctx context.Context) error {
		_, err := hostCommand(ctx, "reconnect")
		return err
	}, waitForRetry)
	if err != nil {
		return nil, err
	}

	scid := rand.New(rand.NewSource(time.Now().UnixNano())).Int31()
	return &ScrcpyService{
		device:    device,
		serial:    serial,
		quitChan:  make(chan error, 1),
		version:   "3.3.3",
		scid:      scid,
		extraArgs: extraArgs,
	}, nil
}

const (
	// deviceReadyTimeout is the total budget for the device state check. A
	// transport that adb reconnect destroyed for a USB device needs 1-3 seconds
	// to enumerate again, so the check polls until this deadline instead of a
	// short fixed number of attempts; a too small window gives up in the middle
	// of the recovery and the client keeps showing a reconnect loop.
	deviceReadyTimeout = 5 * time.Second
	// deviceReadyDelay is the pause between state checks, giving the adb server
	// time to reconnect a device it was asked to kick.
	deviceReadyDelay = 300 * time.Millisecond
	// deviceStateTimeout bounds one adb host query.
	deviceStateTimeout = 3 * time.Second
)

// waitUntilDeviceReady blocks until the device reports a usable adb state or
// ctx expires. The first failed check asks the adb server to recreate the
// device transport when the reported state says the transport itself is broken;
// the returned error keeps the underlying adb error instead of hiding it, which
// is what made "device is not ok" impossible to diagnose.
func waitUntilDeviceReady(
	ctx context.Context,
	serial string,
	state func(context.Context) (string, error),
	reconnect func(context.Context) error,
	wait func(context.Context, time.Duration) error,
) error {
	ctx, cancel := context.WithTimeout(ctx, deviceReadyTimeout)
	defer cancel()

	var lastErr error
	reconnected := false
	for {
		current, err := state(ctx)
		current = strings.TrimSpace(current)
		if err == nil && deviceStateUsable(current) {
			return nil
		}
		if err != nil {
			lastErr = err
		} else {
			lastErr = fmt.Errorf("device is %s", current)
		}
		if ctx.Err() != nil {
			// The client closed the tab or switched devices: stop instead of
			// finishing a recovery whose reconnect would still hit the device.
			if errors.Is(ctx.Err(), context.Canceled) {
				return ctx.Err()
			}
			break
		}
		if !reconnected && reconnect != nil && deviceStateNeedsReconnect(current, err) {
			reconnected = true
			if reconnectErr := reconnect(ctx); reconnectErr != nil {
				slog.Warn("requesting adb reconnect failed", "serial", serial, "err", reconnectErr)
				lastErr = fmt.Errorf("%w (adb reconnect failed: %v)", lastErr, reconnectErr)
			}
		}
		if waitErr := wait(ctx, deviceReadyDelay); waitErr != nil {
			if errors.Is(waitErr, context.Canceled) {
				return waitErr
			}
			break
		}
	}
	return fmt.Errorf("device %s is not ready: %w", serial, lastErr)
}

// waitForRetry pauses between device state checks and stops as soon as the
// request context is done.
func waitForRetry(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// deviceStateNeedsReconnect reports whether asking the adb server to recreate
// the device transport can plausibly fix what the state check reported. The
// reconnect destroys and rebuilds the whole transport, which takes down every
// other adb session on that device (a running uiautomator/instrumentation job,
// another tab's scrcpy stream), so a slow adb server, a request the client
// canceled, or a device that is gone must not trigger it.
func deviceStateNeedsReconnect(state string, err error) bool {
	if err != nil {
		if isTimeoutError(err) {
			return false
		}
		message := strings.ToLower(err.Error())
		for _, fatal := range []string{"not found", "no permissions", "insufficient permissions", "more than one device", "still connecting"} {
			if strings.Contains(message, fatal) {
				return false
			}
		}
		return true
	}
	switch state {
	case "offline", "unauthorized":
		return true
	}
	return false
}

// isTimeoutError reports whether err came from a deadline. The adb client
// surfaces a timeout either as context.DeadlineExceeded or as the socket
// deadline error; both satisfy net.Error with Timeout() == true.
func isTimeoutError(err error) bool {
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

// deviceStateUsable reports whether an adb connection state allows starting the
// scrcpy server.
func deviceStateUsable(state string) bool {
	return state == "device" || state == "online"
}

func (s *ScrcpyService) Wait() error {
	return <-s.quitChan
}

// Start starts the scrcpy server, pipes video to rwc and, when control is true,
// relays input events from rwc. With control=false the control socket is still
// opened (the server waits for it before streaming) but every input message from
// the client is dropped.
func (s *ScrcpyService) Start(rwc io.ReadWriter, control bool) (err error) {
	defer func() {
		if err != nil {
			slog.Error("scrcpy service start failed:", "serial", s.serial, "err", err)
			s.Stop()
		}
	}()
	if err = s.pushJar(); err != nil {
		return err
	}
	if err = s.startJarServer(); err != nil {
		return err
	}

	if err := s.pipeVideo(rwc); err != nil {
		return err
	}
	reader := io.Reader(rwc)
	if !control {
		reader = &discardingReader{r: rwc}
	}
	if err := s.pipeControl(reader); err != nil {
		return err
	}
	return nil
}

// discardingReader reads the websocket so a disconnect is still detected but
// throws the data away, which keeps a read-only session from injecting input.
type discardingReader struct {
	r   io.Reader
	buf []byte
}

func (d *discardingReader) Read(p []byte) (int, error) {
	if len(d.buf) < len(p) {
		d.buf = make([]byte, len(p))
	}
	n, err := d.r.Read(d.buf[:len(p)])
	return n, err
}

func (s *ScrcpyService) Stop() error {
	slog.Debug("stopping scrcpy service", "serial", s.serial)
	// Cancel the context to stop the scrcpy server
	if s.cancel != nil {
		s.cancel()
	}
	return nil
}

func (s *ScrcpyService) getJarFileName() string {
	return fmt.Sprintf("scrcpy-server-v%s.jar", s.version)
}

func (s *ScrcpyService) pushJar() error {
	// Open scrcpy server jar file
	jarFile, err := staticFiles.Open(fmt.Sprintf("static/%s", s.getJarFileName()))
	if err != nil {
		return errors.Wrap(err, "failed to open scrcpy server jar")
	}
	defer jarFile.Close()

	syncService, err := s.device.NewSyncService()
	if err != nil {
		return err
	}
	defer syncService.Close()

	opts := adb.SyncPushOptions{
		Mode:  0644,
		Mtime: time.Now().Unix(),
	}
	err = syncService.Push(jarFile, fmt.Sprintf("/data/local/tmp/%s", s.getJarFileName()), opts)
	if err != nil {
		return err
	}
	return nil
}

func (s *ScrcpyService) startJarServer() error {
	// Start scrcpy server on device
	shellArgs := []string{
		fmt.Sprintf("CLASSPATH=/data/local/tmp/%s", s.getJarFileName()),
		"app_process",
		"/",
		"com.genymobile.scrcpy.Server",
		s.version,
		fmt.Sprintf("scid=%x", s.scid),
		"log_level=verbose",
		"tunnel_forward=true",
		"audio=false",
	}
	// There are other args. for example:
	// max_size=1000
	// max_fps=30 video_bit_rate=2000000
	// send_frame_meta=true
	// control=true
	// show_touches=true
	// stay_awake=true
	// clipboard_autosync=true
	// display_id=0
	argKeys := make(map[string]bool)
	for _, arg := range shellArgs {
		if key, _, ok := strings.Cut(arg, "="); ok {
			argKeys[key] = true
		}
	}
	// should not have duplicate keys
	for _, arg := range s.extraArgs {
		if key, _, ok := strings.Cut(arg, "="); ok {
			if argKeys[key] {
				slog.Warn("duplicate argument key in extraArgs, skipping", "key", key)
				continue
			}
			shellArgs = append(shellArgs, arg)
		}
	}

	// Build shell command string
	shellCmd := strings.Join(shellArgs, " ")
	slog.Info("Starting scrcpy server", "serial", s.serial, "cmd", shellCmd)

	// Create context for controlling the server
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel

	go func() {
		// Use RunCommandContext to start and monitor the server
		output, err := s.device.RunCommandContext(ctx, shellCmd)
		if err != nil && ctx.Err() != context.Canceled {
			slog.Debug("scrcpy server error:", "serial", s.serial, "error", err)
		}
		slog.Debug("scrcpy stopped, output:", "serial", s.serial, "output", strings.TrimSpace(output))
		s.quitChan <- err
	}()

	// Wait a bit for server to start
	select {
	case err := <-s.quitChan:
		return err
	case <-time.After(500 * time.Millisecond):
		return nil
	}
}

func (s *ScrcpyService) getRemoteAbstractName() string {
	if s.scid <= 0 {
		return "localabstract:scrcpy"
	}
	return fmt.Sprintf("localabstract:scrcpy_%08x", s.scid) // 16进制
}

func (s *ScrcpyService) connectToServerWithRetry() (net.Conn, error) {
	var conn net.Conn
	var err error
	// Use device.OpenSocket to directly connect to scrcpy server socket
	for i := 0; i < 30; i++ {
		conn, err = s.device.OpenSocket(s.getRemoteAbstractName())
		if err == nil {
			return conn, nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return nil, err
}

func (s *ScrcpyService) pipeVideo(writer io.Writer) error {
	conn, err := s.connectToServerWithRetry()
	if err != nil {
		return err
	}

	var dummyByte [1]byte
	_, err = conn.Read(dummyByte[:])
	if err != nil {
		conn.Close()
		return err
	}
	if dummyByte[0] != 0x00 {
		conn.Close()
		return errors.New("invalid scrcpy server response")
	}
	slog.Info("scrcpy video stream started", "serial", s.serial)
	go func() {
		_, err := io.Copy(writer, conn)
		conn.Close()
		slog.Debug("pipeVideo finished")
		s.quitChan <- errors.Wrap(err, "pipeVideo")
	}()
	return nil
}

func (s *ScrcpyService) pipeControl(reader io.Reader) error {
	conn, err := s.device.OpenSocket(s.getRemoteAbstractName())
	if err != nil {
		return err
	}
	go func() {
		_, err := io.Copy(conn, reader)
		conn.Close()
		slog.Debug("pipeControl finished")
		s.quitChan <- errors.Wrap(err, "pipeControl")
	}()
	return nil
}

type WebsocketRWWrapper struct {
	conn *websocket.Conn
}

func (w *WebsocketRWWrapper) Read(p []byte) (n int, err error) {
	_, reader, err := w.conn.NextReader()
	if err != nil {
		return 0, err
	}
	return reader.Read(p)
}

func (w *WebsocketRWWrapper) Write(p []byte) (n int, err error) {
	writer, err := w.conn.NextWriter(websocket.BinaryMessage)
	if err != nil {
		return 0, err
	}
	n, err = writer.Write(p)
	if err != nil {
		return n, err
	}
	err = writer.Close()
	return n, err
}

// HandleScrcpyWebSocket bridges a websocket to an Android scrcpy session.
func HandleScrcpyWebSocket(ctx context.Context, conn *websocket.Conn, serial string, extraArgs []string, readOnly bool) error {
	return handleAndroidScrcpyWebSocket(ctx, conn, serial, extraArgs, readOnly)
}

func handleAndroidScrcpyWebSocket(ctx context.Context, conn *websocket.Conn, serial string, extraArgs []string, readOnly bool) error {
	// 1. push scrcpy.jar to device
	// 2. start scrcpy server on device
	// 3. forward port
	// 4. start scrcpy client and connect to forwarded port
	// 5. relay data between websocket and scrcpy client
	scrcpyService, err := NewScrcpyService(ctx, serial, extraArgs)
	if err != nil {
		closeWithReason(conn, err)
		return err
	}
	slog.Info("Starting scrcpy websocket service", "serial", serial)
	if err = scrcpyService.Start(&WebsocketRWWrapper{conn: conn}, !readOnly); err != nil {
		closeWithReason(conn, err)
		return err
	}
	defer scrcpyService.Stop()
	err2 := scrcpyService.Wait()
	slog.Info("scrcpy websocket service exited", "err", err2)
	if err2 != nil && !clientClosed(err2) {
		closeWithReason(conn, err2)
	} else {
		// A stream that ended on its own (the tab was closed, the server exited
		// after the last frame) is not a failure: use the normal close code so
		// the client keeps showing the retry countdown, not an error.
		closeNormal(conn)
	}
	conn.Close()
	return nil
}

// clientClosed reports whether err is the websocket close handshake the client
// started, for example when the tab is closed or the screen component unmounts.
// That is a normal end of the stream, not something to report as a failure.
func clientClosed(err error) bool {
	var closeErr *websocket.CloseError
	if !errors.As(err, &closeErr) {
		return false
	}
	switch closeErr.Code {
	case websocket.CloseNormalClosure, websocket.CloseGoingAway, websocket.CloseNoStatusReceived:
		return true
	}
	return false
}

// Known causes are sent as stable tokens and translated by the client, so a
// localized dashboard never mixes an English adb message into the page.
const (
	closeReasonDeviceOffline      = "device_offline"
	closeReasonDeviceUnauthorized = "device_unauthorized"
	closeReasonDeviceMissing      = "device_missing"
)

// closeWithReason tells the client why the stream could not start instead of
// letting the stream reconnect forever with no explanation. Failures are
// retryable, so the close code says "try again later".
func closeWithReason(conn *websocket.Conn, err error) {
	_ = conn.WriteControl(
		websocket.CloseMessage,
		websocket.FormatCloseMessage(websocket.CloseTryAgainLater, scrcpyCloseReason(err)),
		time.Now().Add(time.Second),
	)
}

// closeNormal ends a stream that finished without an error, for example when the
// scrcpy server exits after the client went away. A reason here would be
// rendered as "reconnect failed: ..." before the first retry even starts.
func closeNormal(conn *websocket.Conn) {
	_ = conn.WriteControl(
		websocket.CloseMessage,
		websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""),
		time.Now().Add(time.Second),
	)
}

// scrcpyCloseReason turns err into a close reason known to the client. The ones
// it can translate become tokens; everything else is flattened and truncated to
// fit the 123 byte close frame so a new failure stays diagnosable.
func scrcpyCloseReason(err error) string {
	message := err.Error()
	lower := strings.ToLower(message)
	switch {
	case strings.Contains(lower, "unauthorized"):
		return closeReasonDeviceUnauthorized
	case strings.Contains(lower, "offline"):
		return closeReasonDeviceOffline
	case strings.Contains(lower, "not found"):
		return closeReasonDeviceMissing
	}
	return flattenCloseReason(message, 120)
}

// flattenCloseReason replaces line breaks and truncates a message for a
// websocket close frame, which is limited to 123 bytes of UTF-8.
func flattenCloseReason(message string, limit int) string {
	var b strings.Builder
	for _, r := range message {
		if r < 0x20 || r == 0x7f {
			r = ' '
		}
		if b.Len()+utf8.RuneLen(r) > limit {
			break
		}
		b.WriteRune(r)
	}
	return b.String()
}
