package cluster

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/uiautodev/uiautodev/webserver/device"
)

type remoteDevice struct {
	master   *Master
	slaveID  string
	localID  string
	globalID string
}

var _ device.RemoteDevice = (*remoteDevice)(nil)

func newRemoteDevice(master *Master, slaveID, localID, globalID string) device.Device {
	return &remoteDevice{
		master:   master,
		slaveID:  slaveID,
		localID:  localID,
		globalID: globalID,
	}
}

func (d *remoteDevice) doJSON(ctx context.Context, method, path string, body any, out any) error {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
	}

	var reader *bytes.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(data)
	} else {
		reader = bytes.NewReader(nil)
	}
	req, err := d.master.newSlaveRequest(ctx, method, d.slaveID, path, reader)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := d.master.newClient(d.slaveID, SessionControl).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	var envelope apiEnvelope
	if err := json.NewDecoder(resp.Body).Decode(&envelope); err != nil {
		if resp.StatusCode/100 != 2 {
			return &SlaveAPIError{Status: resp.StatusCode, Message: fmt.Sprintf("slave returned HTTP %d", resp.StatusCode)}
		}
		return err
	}
	if resp.StatusCode/100 != 2 || envelope.Code != 0 {
		message := envelope.Message
		if message == "" {
			message = fmt.Sprintf("slave returned HTTP %d", resp.StatusCode)
		}
		return &SlaveAPIError{Status: resp.StatusCode, Message: message}
	}
	if out != nil && len(envelope.Data) > 0 {
		return json.Unmarshal(envelope.Data, out)
	}
	return nil
}

// doJSONCompat retries the deprecated path when an old slave does not know a
// canonical route yet. New slaves keep the legacy aliases registered, so this
// only adds one extra request during a rolling upgrade.
func (d *remoteDevice) doJSONCompat(ctx context.Context, method, path, legacyPath string, body, out any) error {
	err := d.doJSON(ctx, method, path, body, out)
	if err == nil {
		return nil
	}
	var responseErr *SlaveAPIError
	if errors.As(err, &responseErr) &&
		(responseErr.Status == http.StatusNotFound || responseErr.Status == http.StatusMethodNotAllowed) {
		return d.doJSON(ctx, method, legacyPath, body, out)
	}
	return err
}

func (d *remoteDevice) Info() device.DeviceInfo {
	var data device.DeviceInfo
	if err := d.doJSON(context.Background(), http.MethodGet, "/api/v1/devices/"+d.localID, nil, &data); err != nil {
		platform, kind := platformFromID(d.localID), deviceKindFromID(d.localID)
		return device.DeviceInfo{ID: d.globalID, Platform: platform, DeviceType: kind}
	}
	if data.Platform == "" {
		data.Platform = platformFromID(d.localID)
	}
	data.Platform = device.NormalizePlatform(data.Platform)
	if data.DeviceType == "" {
		data.DeviceType = device.DeviceKindFromProps(data.Platform, d.localID, data.Props)
	}
	if data.DeviceType == "" {
		data.DeviceType = deviceKindFromID(d.localID)
	}
	disabled := data.Disabled
	if !d.master.slaveOnline(d.slaveID) {
		disabled = true
	}
	return device.DeviceInfo{
		Platform:   data.Platform,
		DeviceType: data.DeviceType,
		ID:         d.globalID,
		Props:      data.Props,
		Disabled:   disabled,
	}
}

func platformFromID(localID string) string {
	if len(localID) < 2 {
		return ""
	}
	switch localID[:2] {
	case "a-":
		return "android"
	case "i-":
		return "ios"
	case "h-":
		return "harmony"
	case "d-":
		return "demo"
	case "m-":
		return "android"
	default:
		return ""
	}
}

func deviceKindFromID(localID string) device.DeviceKind {
	if len(localID) < 2 {
		return ""
	}
	switch localID[:2] {
	case "m-":
		return device.DeviceKindMyT
	case "d-":
		return device.DeviceKindDemo
	default:
		return ""
	}
}

func (d *remoteDevice) GetScreenSize() (int, int, error) {
	return d.GetScreenSizeContext(context.Background())
}

func (d *remoteDevice) GetScreenSizeContext(ctx context.Context) (int, int, error) {
	var data device.ScreenSize
	if err := d.doJSON(ctx, http.MethodGet, "/api/v1/devices/"+d.localID+"/window/size", nil, &data); err != nil {
		return 0, 0, err
	}
	return data.Width, data.Height, nil
}

func (d *remoteDevice) Tap(x, y int) error {
	return d.TapContext(context.Background(), x, y)
}

func (d *remoteDevice) TapContext(ctx context.Context, x, y int) error {
	return d.doJSON(ctx, http.MethodPost, "/api/v1/devices/"+d.localID+"/actions/tap", device.TapRequest{
		X: float64(x),
		Y: float64(y),
	}, nil)
}

func (d *remoteDevice) LongPress(x, y, durationMs int) error {
	return d.LongPressContext(context.Background(), x, y, durationMs)
}

func (d *remoteDevice) LongPressContext(ctx context.Context, x, y, durationMs int) error {
	return d.doJSON(ctx, http.MethodPost, "/api/v1/devices/"+d.localID+"/actions/long-press", device.LongPressRequest{
		X:          float64(x),
		Y:          float64(y),
		DurationMs: durationMs,
	}, nil)
}

func (d *remoteDevice) Swipe(x1, y1, x2, y2, durationMs int) error {
	return d.SwipeContext(context.Background(), x1, y1, x2, y2, durationMs)
}

func (d *remoteDevice) SwipeContext(ctx context.Context, x1, y1, x2, y2, durationMs int) error {
	return d.doJSON(ctx, http.MethodPost, "/api/v1/devices/"+d.localID+"/actions/swipe", device.SwipeRequest{
		X1:         float64(x1),
		Y1:         float64(y1),
		X2:         float64(x2),
		Y2:         float64(y2),
		DurationMs: durationMs,
	}, nil)
}

func (d *remoteDevice) InputText(text string) error {
	return d.InputTextContext(context.Background(), text)
}

func (d *remoteDevice) InputTextContext(ctx context.Context, text string) error {
	return d.doJSONCompat(ctx, http.MethodPost,
		"/api/v1/devices/"+d.localID+"/actions/input-text",
		"/api/v1/devices/"+d.localID+"/actions/input_text",
		device.InputTextRequest{Text: text}, nil)
}

func (d *remoteDevice) ClearText() error {
	return d.ClearTextContext(context.Background())
}

func (d *remoteDevice) ClearTextContext(ctx context.Context) error {
	return d.doJSONCompat(ctx, http.MethodPost,
		"/api/v1/devices/"+d.localID+"/actions/clear-text",
		"/api/v1/devices/"+d.localID+"/actions/clear_text",
		nil, nil)
}

func (d *remoteDevice) PressKey(keyName device.KeyName, metaState device.MetaState) error {
	return d.PressKeyContext(context.Background(), keyName, metaState)
}

func (d *remoteDevice) PressKeyContext(ctx context.Context, keyName device.KeyName, metaState device.MetaState) error {
	return d.doJSONCompat(ctx, http.MethodPost,
		"/api/v1/devices/"+d.localID+"/actions/press-key",
		"/api/v1/devices/"+d.localID+"/actions/press_key",
		device.PressKeyRequest{
			Key:       keyName,
			MetaState: metaState,
		}, nil)
}

func (d *remoteDevice) Screenshot() (image.Image, error) {
	return d.ScreenshotContext(context.Background())
}

func (d *remoteDevice) ScreenshotContext(ctx context.Context) (image.Image, error) {
	var encoded string
	if err := d.doJSON(ctx, http.MethodGet, "/api/v1/devices/"+d.localID+"/screenshot", nil, &encoded); err != nil {
		return nil, err
	}
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, err
	}
	return png.Decode(bytes.NewReader(raw))
}

func (d *remoteDevice) GetScreens() ([]device.Screen, error) {
	var screens []device.Screen
	if err := d.doJSON(context.Background(), http.MethodGet, "/api/v1/devices/"+d.localID+"/screens", nil, &screens); err != nil {
		return nil, err
	}
	return screens, nil
}

func (d *remoteDevice) GetUITree() (*device.Node, error) {
	return d.GetUITreeContext(context.Background())
}

func (d *remoteDevice) GetUITreeContext(ctx context.Context) (*device.Node, error) {
	return d.GetUITreeWithBackendContext(ctx, "")
}

func (d *remoteDevice) GetUITreeWithBackend(backend device.UITreeBackend) (*device.Node, error) {
	return d.GetUITreeWithBackendContext(context.Background(), backend)
}

func (d *remoteDevice) GetUITreeWithBackendContext(ctx context.Context, backend device.UITreeBackend) (*device.Node, error) {
	path := "/api/v1/devices/" + d.localID + "/uitree"
	if backend != "" {
		path += "?backend=" + url.QueryEscape(string(backend))
	}
	var node device.Node
	if err := d.doJSON(ctx, http.MethodGet, path, nil, &node); err != nil {
		return nil, err
	}
	return &node, nil
}

func (d *remoteDevice) AcquireDeviceConnect() (*device.DeviceConnectInfo, error) {
	var data device.DeviceConnectInfo
	if err := d.doJSON(context.Background(), http.MethodGet, "/api/v1/devices/"+d.localID+"/connect", nil, &data); err != nil {
		return nil, err
	}
	return &data, nil
}

func (d *remoteDevice) ReleaseDeviceConnect() (bool, error) {
	if err := d.doJSON(context.Background(), http.MethodDelete, "/api/v1/devices/"+d.localID+"/connect", nil, nil); err != nil {
		return false, err
	}
	return true, nil
}

// IsRemoteDevice marks the proxy so per-identity cleanup does not close the
// slave endpoint this master shares between its users.
func (d *remoteDevice) IsRemoteDevice() bool { return true }

func (d *remoteDevice) Connect(socketAddr string) (net.Conn, error) {
	session := d.master.currentSession(d.slaveID, SessionMedia)
	if session == nil {
		return nil, ErrSlaveOffline
	}
	return openRawStream(session, RawTarget{DeviceID: d.localID, SocketAddr: socketAddr})
}

// RunShell lets the master's MCP shell tool operate on remote devices.
func (d *remoteDevice) RunShell(command string, timeoutMs int64) (string, error) {
	var data device.ShellResult
	body := device.ShellRequest{Command: command, Timeout: timeoutMs}
	if err := d.doJSON(context.Background(), http.MethodPost, "/api/v1/devices/"+d.localID+"/shell", body, &data); err != nil {
		return "", err
	}
	return data.Output, nil
}

// ReadClipboard forwards the clipboard read to the slave that owns the device.
func (d *remoteDevice) ReadClipboard() (device.ClipboardContent, error) {
	var data device.ClipboardContent
	if err := d.doJSON(context.Background(), http.MethodGet, "/api/v1/devices/"+d.localID+"/clipboard", nil, &data); err != nil {
		return device.ClipboardContent{}, err
	}
	return data, nil
}

// WriteClipboard forwards the clipboard write to the slave that owns the device.
func (d *remoteDevice) WriteClipboard(content device.ClipboardContent) error {
	return d.doJSON(context.Background(), http.MethodPut, "/api/v1/devices/"+d.localID+"/clipboard", content, nil)
}

// forwardLocationError maps the slave's flattened error message back to the
// sentinel the master handler uses to choose 400 vs 500.
func forwardLocationError(err error) error {
	if err == nil {
		return nil
	}
	message := err.Error()
	for _, known := range []error{device.ErrLocationUnsupported, device.ErrLocationClearUnsupported, device.ErrLocationAltitudeUnsupported} {
		if strings.Contains(message, known.Error()) {
			return known
		}
	}
	return err
}

// SetLocation forwards the simulated-location update to the owning slave.
func (d *remoteDevice) SetLocation(location device.DeviceLocation) error {
	return d.SetLocationContext(context.Background(), location)
}

// SetLocationContext forwards the simulated-location update bounded by ctx.
func (d *remoteDevice) SetLocationContext(ctx context.Context, location device.DeviceLocation) error {
	if err := d.doJSON(ctx, http.MethodPut, "/api/v1/devices/"+d.localID+"/location", location, nil); err != nil {
		return forwardLocationError(err)
	}
	return nil
}

// ClearLocation forwards the simulated-location clear to the owning slave.
func (d *remoteDevice) ClearLocation() error {
	return d.ClearLocationContext(context.Background())
}

// ClearLocationContext forwards the simulated-location clear bounded by ctx.
func (d *remoteDevice) ClearLocationContext(ctx context.Context) error {
	if err := d.doJSON(ctx, http.MethodDelete, "/api/v1/devices/"+d.localID+"/location", nil, nil); err != nil {
		return forwardLocationError(err)
	}
	return nil
}

var _ device.OpenURLDevice = (*remoteDevice)(nil)

// forwardOpenURLError maps the slave's flattened error message back to the
// sentinel the master handler uses to choose 400 vs 500.
func forwardOpenURLError(err error) error {
	if err != nil && strings.Contains(err.Error(), device.ErrOpenURLUnsupported.Error()) {
		return device.ErrOpenURLUnsupported
	}
	return err
}

// OpenURL forwards opening a URL to the slave that owns the device.
func (d *remoteDevice) OpenURL(rawURL string) error {
	return d.OpenURLContext(context.Background(), rawURL)
}

// OpenURLContext forwards opening a URL bounded by ctx.
func (d *remoteDevice) OpenURLContext(ctx context.Context, rawURL string) error {
	body := map[string]string{"url": rawURL}
	if err := d.doJSONCompat(ctx, http.MethodPost,
		"/api/v1/devices/"+d.localID+"/actions/open-url",
		"/api/v1/devices/"+d.localID+"/actions/open_url",
		body, nil); err != nil {
		return forwardOpenURLError(err)
	}
	return nil
}

var _ device.DeviceSettings = (*remoteDevice)(nil)

// forwardSettingsError maps the slave's flattened error message back to the
// sentinel the master handler uses to choose 400 vs 500.
func forwardSettingsError(err error) error {
	if err != nil && strings.Contains(err.Error(), device.ErrSettingsUnsupported.Error()) {
		return device.ErrSettingsUnsupported
	}
	return err
}

func (d *remoteDevice) patchSettings(ctx context.Context, fields map[string]string) error {
	if err := d.doJSON(ctx, http.MethodPatch, "/api/v1/devices/"+d.localID+"/settings", fields, nil); err != nil {
		return forwardSettingsError(err)
	}
	return nil
}

// GetLanguage forwards a system language read to the owning slave.
func (d *remoteDevice) GetLanguage() (string, error) {
	var state device.DeviceSettingsState
	if err := d.doJSON(context.Background(), http.MethodGet, "/api/v1/devices/"+d.localID+"/settings", nil, &state); err != nil {
		return "", forwardSettingsError(err)
	}
	return state.Language, nil
}

// SetLanguage forwards a system language change to the owning slave.
func (d *remoteDevice) SetLanguage(language string) error {
	return d.SetLanguageContext(context.Background(), language)
}

// SetLanguageContext forwards a system language change bounded by ctx.
func (d *remoteDevice) SetLanguageContext(ctx context.Context, language string) error {
	return d.patchSettings(ctx, map[string]string{"language": language})
}

// SetCountry forwards a system country change to the owning slave.
func (d *remoteDevice) SetCountry(country string) error {
	return d.SetCountryContext(context.Background(), country)
}

// SetCountryContext forwards a system country change bounded by ctx.
func (d *remoteDevice) SetCountryContext(ctx context.Context, country string) error {
	return d.patchSettings(ctx, map[string]string{"country": country})
}

// SetTimezone forwards a system timezone change to the owning slave.
func (d *remoteDevice) SetTimezone(timezone string) error {
	return d.SetTimezoneContext(context.Background(), timezone)
}

// SetTimezoneContext forwards a system timezone change bounded by ctx.
func (d *remoteDevice) SetTimezoneContext(ctx context.Context, timezone string) error {
	return d.patchSettings(ctx, map[string]string{"timezone": timezone})
}
