package webserver

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/uiautodev/uiautodev/webserver/device"
)

// colonClipboardDevice is a remote device whose ID contains a colon, like the
// serial of a network adb device.
type colonClipboardDevice struct {
	device.Device
	reads int
}

func (d *colonClipboardDevice) ReadClipboard() (device.ClipboardContent, error) {
	d.reads++
	return device.ClipboardContent{Kind: device.ClipboardKindText, Text: "decoded"}, nil
}

func (d *colonClipboardDevice) WriteClipboard(device.ClipboardContent) error { return nil }

// TestEncodedDeviceIDReachesHandlerDecoded reproduces issue #111: the frontend
// percent-encodes the colon in network adb serials, so the handler received
// "a-192.0.2.10%3A5555" and used it verbatim as the adb serial.
func TestEncodedDeviceIDReachesHandlerDecoded(t *testing.T) {
	useTempConfig(t)
	useSyntheticDevices(t)
	const deviceID = "a-192.0.2.10:5555"
	stub := &colonClipboardDevice{}
	// The server installs the cluster resolver while it is built, so the stub
	// has to be registered afterwards.
	e := CreateEchoServerWithConfig(ServerConfig{DisableDeviceListing: true, AllowRemote: true})
	device.RegisterRemoteDeviceResolver(func(id string) (device.Device, bool) {
		if id != deviceID {
			return nil, false
		}
		return stub, true
	})
	t.Cleanup(func() {
		device.RegisterRemoteDeviceResolver(nil)
		presenceManagerInstance.ReleaseDevice(deviceID)
	})

	encodedID := strings.ReplaceAll(deviceID, ":", "%3A")
	req := httptest.NewRequest(http.MethodGet, "/api/v1/devices/"+encodedID+"/clipboard", nil)
	req.AddCookie(nicknameCookie("encoded-tester"))
	attachTestSession(t, e, deviceID, req, "control")
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, 1, stub.reads)
}

func TestUnescapeDevicePathParamsDecodesAppID(t *testing.T) {
	e := echo.New()
	e.Use(unescapeDevicePathParams())
	e.POST("/api/v1/devices/:device_id/apps/:app_id/start", func(c echo.Context) error {
		return c.String(http.StatusOK, c.Param("device_id")+"|"+c.Param("app_id"))
	})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/devices/a-192.0.2.10%3A5555/apps/com.example%3Aapp/start", nil)
	e.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "a-192.0.2.10:5555|com.example:app", rec.Body.String())
}
