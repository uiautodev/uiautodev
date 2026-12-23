package webserver

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/uiautodev/uiautodev/webserver/device"
)

type stubMYTConnectDevice struct {
	*device.DemoDevice
}

func (d *stubMYTConnectDevice) AcquireDeviceConnect() (*device.DeviceConnectInfo, error) {
	return &device.DeviceConnectInfo{
		Type:      "tcp",
		Transport: "adb",
		Endpoint:  "192.168.10.200:30200",
	}, nil
}

func (d *stubMYTConnectDevice) ReleaseDeviceConnect() (bool, error) { return false, nil }

// TestMYTConnectEndpointPreservesExternalHost locks the contract that the
// connect endpoint is the cloud phone host:adbPort and is not rewritten to the
// server's Host header.
func TestMYTConnectEndpointPreservesExternalHost(t *testing.T) {
	useTempConfig(t)
	useSyntheticDevices(t)
	const deviceID = "m-192.168.10.200:cloudhash"
	deviceManagerInstance.ReleaseDevice(deviceID)
	t.Cleanup(func() {
		device.RegisterRemoteDeviceResolver(nil)
		presenceManagerInstance.ReleaseDevice(deviceID)
		deviceManagerInstance.ReleaseDevice(deviceID)
	})
	e := CreateEchoServerWithConfig(ServerConfig{DisableDeviceListing: true})
	device.RegisterRemoteDeviceResolver(func(id string) (device.Device, bool) {
		if id != deviceID {
			return nil, false
		}
		return &stubMYTConnectDevice{DemoDevice: device.NewDemoDevice("myt")}, true
	})

	req := httptest.NewRequest(http.MethodGet, "/api/v1/devices/"+deviceID+"/connect", nil)
	req.Host = "master.example.com:8443"
	req.Header.Set("Authorization", "Bearer token-connect")
	req.AddCookie(nicknameCookie("connect-tester"))
	attachTestSession(t, e, deviceID, req, "control")
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var body struct {
		Data device.DeviceConnectInfo `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Equal(t, "tcp", body.Data.Type)
	require.Equal(t, "adb", body.Data.Transport)
	require.Equal(t, "192.168.10.200:30200", body.Data.Endpoint)
}
