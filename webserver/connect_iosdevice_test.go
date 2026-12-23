package webserver

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/uiautodev/uiautodev/webserver/device"
)

type stubIOSConnectDevice struct {
	*device.DemoDevice
	info *device.DeviceConnectInfo
}

func (d *stubIOSConnectDevice) AcquireDeviceConnect() (*device.DeviceConnectInfo, error) {
	return d.info, nil
}

func (d *stubIOSConnectDevice) ReleaseDeviceConnect() (bool, error) { return false, nil }

// TestIOSConnectEndpointRewritesHost locks the contract that iOS endpoints
// keep their forwarded port but are rewritten to the requesting server host,
// for both WebDriverAgent devices and devicekit simulators.
func TestIOSConnectEndpointRewritesHost(t *testing.T) {
	useTempConfig(t)
	useSyntheticDevices(t)

	cases := []struct {
		name      string
		transport string
	}{
		{"wda", "wda"},
		{"devicekit", "devicekit"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			deviceID := "i-connect-" + tc.name
			deviceManagerInstance.ReleaseDevice(deviceID)
			e := CreateEchoServerWithConfig(ServerConfig{DisableDeviceListing: true})
			device.RegisterRemoteDeviceResolver(func(id string) (device.Device, bool) {
				if id != deviceID {
					return nil, false
				}
				return &stubIOSConnectDevice{
					DemoDevice: device.NewDemoDevice("ios"),
					info: &device.DeviceConnectInfo{
						Type:      "tcp",
						Transport: tc.transport,
						Endpoint:  "localhost:51234",
					},
				}, true
			})
			t.Cleanup(func() {
				device.RegisterRemoteDeviceResolver(nil)
				presenceManagerInstance.ReleaseDevice(deviceID)
				deviceManagerInstance.ReleaseDevice(deviceID)
			})

			req := httptest.NewRequest(http.MethodGet, "/api/v1/devices/"+deviceID+"/connect", nil)
			req.Host = "172.23.172.21:8080"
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
			require.Equal(t, tc.transport, body.Data.Transport)
			require.Equal(t, "172.23.172.21:51234", body.Data.Endpoint)
		})
	}
}
