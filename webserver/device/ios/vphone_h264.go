package ios

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/gorilla/websocket"
	"github.com/pkg/errors"
	"github.com/uiautodev/uiautodev/webserver/device/internal/core"
)

// vphone H.264 streaming talks to vphone-vm's host screen WebSocket
// (/v1/host/screen). The VM encodes the display with VideoToolbox without
// involving the guest, so it is much faster than polling guest JPEG
// screenshots. The endpoint only exists when the VM was launched with
// --api-listen, and every request needs the API token.

const (
	vphoneH264FPS        = 60
	vphoneH264Bitrate    = 6_000_000
	vphoneH264BitrateMin = 500_000
	vphoneH264BitrateMax = 20_000_000
)

// vphoneH264StreamBitrate returns the requested screen bitrate, or the
// default when the client did not choose a clarity level. It clamps to the
// same 500k-20M range as the native iOS stream so an oversized ?bitrate=
// cannot overflow int or reach the host encoder.
func vphoneH264StreamBitrate(ctx context.Context) int {
	bitrate := core.ScreenStreamBitrateFromContext(ctx)
	if bitrate == 0 {
		return vphoneH264Bitrate
	}
	if bitrate < vphoneH264BitrateMin {
		bitrate = vphoneH264BitrateMin
	} else if bitrate > vphoneH264BitrateMax {
		bitrate = vphoneH264BitrateMax
	}
	return int(bitrate)
}

// errVPhoneH264NotStarted marks failures that happened before any video
// message reached the browser, so the caller can still fall back to the
// screenshot stream on the same websocket.
var errVPhoneH264NotStarted = errors.New("vphone host screen stream did not start")

// errVPhoneH264APINotListening narrows the pre-start failure to a host API port
// that refused the connection. Only this case can mean the machine was started
// without --api-listen; protocol errors after connecting must never restart a
// running VM.
var errVPhoneH264APINotListening = fmt.Errorf("%w: host API is not listening", errVPhoneH264NotStarted)

type vphoneHostScreenRequest struct {
	ID      uint64 `json:"id"`
	Codec   string `json:"codec"`
	Box     [2]int `json:"box"`
	FPS     int    `json:"fps"`
	Bitrate int    `json:"bitrate"`
	Key     bool   `json:"key"`
}

type vphoneHostScreenError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type vphoneHostScreenHeader struct {
	ID      uint64                 `json:"id"`
	Error   *vphoneHostScreenError `json:"error,omitempty"`
	Status  string                 `json:"status,omitempty"`
	Session int                    `json:"session,omitempty"`
	Key     bool                   `json:"key,omitempty"`
	Width   int                    `json:"width,omitempty"`
	Height  int                    `json:"height,omitempty"`
	Record  string                 `json:"record,omitempty"`
}

// vphoneBrowserVideoConfig is the text message that tells the browser to
// switch from JPEG frames to H.264 access units. It carries the avcC decoder
// configuration record from the host encoder, base64 encoded.
type vphoneBrowserVideoConfig struct {
	Type        string `json:"type"`
	Codec       string `json:"codec"`
	Width       int    `json:"width"`
	Height      int    `json:"height"`
	Description string `json:"description"`
}

// vphoneScreenStream picks the fastest stream the client and machine support:
// H.264 over the host screen WebSocket when the browser asked for it and the
// vphone API is available, otherwise guest JPEG screenshots.
func vphoneScreenStream(ctx context.Context, udid string, conn *websocket.Conn) error {
	if core.ScreenStreamCodecFromContext(ctx) == core.ScreenStreamCodecH264 {
		if err := vphoneH264ForDevice(ctx, udid, conn); err == nil {
			return nil
		} else if !errors.Is(err, errVPhoneH264NotStarted) {
			return err
		} else {
			slog.Debug("vphone host screen unavailable; falling back to screenshots", "udid", udid, "error", err)
		}
	}
	return vphoneScreenshotStream(ctx, udid, conn)
}

func vphoneH264ForDevice(ctx context.Context, udid string, conn *websocket.Conn) error {
	wsURL, token, explicit := vphoneH264Endpoint()
	if explicit {
		if wsURL == "" {
			return fmt.Errorf("%w: invalid VPHONE_API_URL or VPHONE_API_TOKEN", errVPhoneH264NotStarted)
		}
		return vphoneH264Stream(ctx, udid, conn, wsURL, token)
	}
	return vphoneManagedH264Stream(ctx, udid, conn)
}

// vphoneManagedH264Stream handles machines managed by uiautodev itself: each
// machine gets a persistent port, and a running machine launched without
// --api-listen can be restarted with the flag before retrying. Restarting
// interrupts the running VM and drops launch arguments supplied outside
// uiautodev, so it only happens after a connection refused and only when
// VPHONE_API_AUTO_RESTART is enabled.
func vphoneManagedH264Stream(ctx context.Context, udid string, conn *websocket.Conn) error {
	machine, err := vphoneMachineName(udid)
	if err != nil {
		return fmt.Errorf("%w: %v", errVPhoneH264NotStarted, err)
	}
	endpoint, err := vphoneManagedEndpointFor(machine)
	if err != nil {
		return fmt.Errorf("%w: %v", errVPhoneH264NotStarted, err)
	}
	err = vphoneH264Stream(ctx, udid, conn, endpoint.wsURL(), vphoneManagedAPIToken)
	if err == nil {
		return nil
	}
	if !errors.Is(err, errVPhoneH264APINotListening) {
		return err
	}
	if !vphoneAPIRestartEnabled() {
		slog.Debug("vphone host screen API not listening; automatic restart disabled", "machine", machine,
			"hint", "set VPHONE_API_AUTO_RESTART=1 to allow restarting the VM with --api-listen")
		return err
	}
	if ctx.Err() != nil {
		return nil
	}
	slog.Debug("vphone host screen API not listening; restarting with --api-listen", "machine", machine, "error", err)
	if restartErr := vphoneRestartWithAPI(ctx, udid, machine, endpoint); restartErr != nil {
		return fmt.Errorf("%w: %v", errVPhoneH264NotStarted, restartErr)
	}
	if ctx.Err() != nil {
		return nil
	}
	return vphoneH264Stream(ctx, udid, conn, endpoint.wsURL(), vphoneManagedAPIToken)
}

// vphoneAPIRestartEnabled reports whether VPHONE_API_AUTO_RESTART opted in to
// stopping and relaunching a running VM that lacks --api-listen.
func vphoneAPIRestartEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("VPHONE_API_AUTO_RESTART"))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

// vphoneH264Endpoint resolves an explicit host screen WebSocket override from
// environment variables. Setting either variable selects explicit mode: the
// machine is used as-is and never restarted automatically.
func vphoneH264Endpoint() (string, string, bool) {
	endpoint := strings.TrimSpace(os.Getenv("VPHONE_API_URL"))
	token := strings.TrimSpace(os.Getenv("VPHONE_API_TOKEN"))
	if endpoint == "" && token == "" {
		return "", "", false
	}
	if endpoint == "" || token == "" {
		slog.Debug("incomplete vphone API override", "hasUrl", endpoint != "", "hasToken", token != "")
		return "", "", true
	}
	wsURL, err := vphoneHostScreenWSURL(endpoint)
	if err != nil {
		slog.Debug("invalid vphone API URL", "value", endpoint, "error", err)
		return "", "", true
	}
	return wsURL, token, true
}

// vphoneHostScreenWSURL turns the configured API address into the host screen
// WebSocket URL. A missing scheme is treated as http, matching what the CLI
// prints.
func vphoneHostScreenWSURL(endpoint string) (string, error) {
	if !strings.Contains(endpoint, "://") {
		endpoint = "http://" + endpoint
	}
	parsed, err := url.Parse(endpoint)
	if err != nil || parsed.Host == "" {
		return "", fmt.Errorf("invalid vphone API URL %q", endpoint)
	}
	switch parsed.Scheme {
	case "http":
		parsed.Scheme = "ws"
	case "https":
		parsed.Scheme = "wss"
	case "ws", "wss":
	default:
		return "", fmt.Errorf("unsupported vphone API URL scheme %q", parsed.Scheme)
	}
	if !strings.HasSuffix(parsed.Path, "/v1/host/screen") {
		parsed.Path = strings.TrimRight(parsed.Path, "/") + "/v1/host/screen"
	}
	parsed.RawQuery = ""
	parsed.Fragment = ""
	return parsed.String(), nil
}

// vphoneHostScreenBox fits either orientation of the display at native
// resolution without enlarging it: a square box as large as the longer screen
// side leaves portrait and landscape frames untouched.
func vphoneHostScreenBox(screen vphoneScreen) [2]int {
	n := 0
	if screen.Width > 0 && screen.Height > 0 {
		n = max(screen.Width, screen.Height) * vphonePixelScale(screen)
	}
	n = min(max(n, 240), 8192)
	return [2]int{n, n}
}

// parseVPhoneHostScreenResponse splits one host screen reply: a 4-byte
// little-endian header length, the JSON header, and the optional payload.
func parseVPhoneHostScreenResponse(message []byte) (vphoneHostScreenHeader, []byte, error) {
	var header vphoneHostScreenHeader
	if len(message) < 4 {
		return header, nil, errors.New("short vphone host screen reply")
	}
	headerLen := int(binary.LittleEndian.Uint32(message[:4]))
	if headerLen < 0 || 4+headerLen > len(message) {
		return header, nil, fmt.Errorf("invalid vphone host screen header length %d", headerLen)
	}
	if err := json.Unmarshal(message[4:4+headerLen], &header); err != nil {
		return header, nil, errors.Wrap(err, "decode vphone host screen header")
	}
	if header.Error != nil {
		return header, nil, fmt.Errorf("vphone host screen %s: %s", header.Error.Code, header.Error.Message)
	}
	return header, message[4+headerLen:], nil
}

// vphoneDialNotListening recognizes a refused loopback connection, the only
// dial failure that means the host API listener is absent rather than busy or
// unreachable for another reason.
func vphoneDialNotListening(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "connection refused") || strings.Contains(msg, "actively refused")
}

func vphoneH264Stream(ctx context.Context, udid string, conn *websocket.Conn, wsURL string, token string) error {
	header := http.Header{}
	header.Set("Authorization", "Bearer "+token)
	dialer := *websocket.DefaultDialer
	dialer.HandshakeTimeout = 5 * time.Second
	hostConn, resp, err := dialer.DialContext(ctx, wsURL, header)
	if err != nil {
		if resp != nil && resp.Body != nil {
			resp.Body.Close()
		}
		if vphoneDialNotListening(err) {
			return fmt.Errorf("%w: %v", errVPhoneH264APINotListening, err)
		}
		return fmt.Errorf("%w: %v", errVPhoneH264NotStarted, err)
	}
	defer hostConn.Close()
	stopClose := context.AfterFunc(ctx, func() { hostConn.Close() })
	defer stopClose()

	client, err := vphoneClient(udid)
	if err != nil {
		return fmt.Errorf("%w: %v", errVPhoneH264NotStarted, err)
	}
	autoLockCtx, autoLockCancel := context.WithTimeout(ctx, 5*time.Second)
	autoLockDisabled, releaseAutoLock := vphoneHoldAutoLockNever(autoLockCtx, udid, client)
	autoLockCancel()
	defer releaseAutoLock()
	if !autoLockDisabled && ctx.Err() == nil {
		slog.Debug("vphone auto-lock unavailable", "udid", udid)
	}
	wakeCtx, wakeCancel := context.WithTimeout(ctx, 15*time.Second)
	screen, _, err := vphoneAwakeScreen(wakeCtx, client)
	wakeCancel()
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return fmt.Errorf("%w: %v", errVPhoneH264NotStarted, err)
	}
	box := vphoneHostScreenBox(screen)
	frameInterval := time.Second / vphoneH264FPS
	var nextWakeCheck time.Time
	if !autoLockDisabled {
		nextWakeCheck = time.Now().Add(vphoneStreamWakeInterval)
	}

	started := false
	fail := func(err error) error {
		if err == nil || started {
			return err
		}
		return fmt.Errorf("%w: %v", errVPhoneH264NotStarted, err)
	}
	var lastSession int
	var lastRecord string
	var lastWidth, lastHeight int

	for id := uint64(1); ; id++ {
		if ctx.Err() != nil {
			return nil
		}
		frameStart := time.Now()
		if !nextWakeCheck.IsZero() && !frameStart.Before(nextWakeCheck) {
			nextWakeCheck = frameStart.Add(vphoneStreamWakeInterval)
			checkCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			if _, _, err := vphoneAwakeScreen(checkCtx, client); err != nil && ctx.Err() == nil {
				slog.Debug("vphone h264 stream wake check failed", "udid", udid, "error", err)
			}
			cancel()
		}

		request, err := json.Marshal(vphoneHostScreenRequest{
			ID:      id,
			Codec:   "h264",
			Box:     box,
			FPS:     vphoneH264FPS,
			Bitrate: vphoneH264StreamBitrate(ctx),
			Key:     !started,
		})
		if err != nil {
			return err
		}
		hostConn.SetWriteDeadline(time.Now().Add(5 * time.Second))
		if err := hostConn.WriteMessage(websocket.TextMessage, request); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fail(errors.Wrap(err, "write vphone host screen request"))
		}

		hostConn.SetReadDeadline(time.Now().Add(10 * time.Second))
		messageType, data, err := hostConn.ReadMessage()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fail(errors.Wrap(err, "read vphone host screen reply"))
		}
		if messageType != websocket.BinaryMessage {
			return fail(fmt.Errorf("unexpected vphone host screen message type %d", messageType))
		}
		header, payload, err := parseVPhoneHostScreenResponse(data)
		if err != nil {
			return fail(err)
		}
		if header.ID != id {
			return fail(fmt.Errorf("vphone host screen reply id %d, want %d", header.ID, id))
		}

		if header.Status == "frame" {
			if !started && (!header.Key || header.Record == "") {
				return fail(errors.New("vphone host screen first frame is not a configured key frame"))
			}
			if header.Record != "" && (header.Session != lastSession || header.Record != lastRecord || header.Width != lastWidth || header.Height != lastHeight) {
				config, err := json.Marshal(vphoneBrowserVideoConfig{
					Type:        "video",
					Codec:       "h264",
					Width:       header.Width,
					Height:      header.Height,
					Description: header.Record,
				})
				if err != nil {
					return err
				}
				if err := conn.WriteMessage(websocket.TextMessage, config); err != nil {
					return errors.Wrap(err, "write vphone video config")
				}
				lastSession = header.Session
				lastRecord = header.Record
				lastWidth = header.Width
				lastHeight = header.Height
			}
			frame := make([]byte, 1+len(payload))
			if header.Key {
				frame[0] = 1
			}
			copy(frame[1:], payload)
			if err := conn.WriteMessage(websocket.BinaryMessage, frame); err != nil {
				return err
			}
			started = true
		}

		if !sleepUntil(ctx, frameStart.Add(frameInterval)) {
			return nil
		}
	}
}
