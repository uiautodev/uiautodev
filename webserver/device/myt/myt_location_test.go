package myt

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/uiautodev/uiautodev/webserver/device/internal/core"
)

func newMYTLocationTestServer(t *testing.T, handler http.HandlerFunc) (*MYTDevice, *httptest.Server) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	parsed, err := url.Parse(server.URL)
	require.NoError(t, err)
	port, err := strconv.Atoi(parsed.Port())
	require.NoError(t, err)
	return &MYTDevice{machine: mytMachine{HostIP: parsed.Hostname(), APIPort: port}}, server
}

func TestMYTSetLocation(t *testing.T) {
	for _, code := range []int{0, 200} {
		t.Run("code "+strconv.Itoa(code), func(t *testing.T) {
			var gotMethod, gotPath string
			var gotQuery url.Values
			device, _ := newMYTLocationTestServer(t, func(w http.ResponseWriter, r *http.Request) {
				gotMethod = r.Method
				gotPath = r.URL.Path
				gotQuery = r.URL.Query()
				_ = json.NewEncoder(w).Encode(map[string]any{"code": code, "msg": "ok"})
			})

			require.NoError(t, device.SetLocation(core.DeviceLocation{Latitude: -23.5505, Longitude: -46.6333}))
			assert.Equal(t, http.MethodGet, gotMethod)
			assert.Equal(t, "/modifydev", gotPath)
			assert.Equal(t, "12", gotQuery.Get("cmd"))
			assert.Equal(t, "-23.5505", gotQuery.Get("lat"))
			assert.Equal(t, "-46.6333", gotQuery.Get("lng"))
		})
	}
}

func TestMYTSetLocationErrors(t *testing.T) {
	t.Run("api error code", func(t *testing.T) {
		device, _ := newMYTLocationTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 500, "msg": "denied"})
		})
		err := device.SetLocation(core.DeviceLocation{Latitude: 1, Longitude: 2})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "code=500")
		assert.Contains(t, err.Error(), "denied")
	})

	t.Run("http error", func(t *testing.T) {
		device, _ := newMYTLocationTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "boom", http.StatusInternalServerError)
		})
		err := device.SetLocation(core.DeviceLocation{Latitude: 1, Longitude: 2})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "HTTP 500")
	})
}

func TestMYTClearLocationUnsupported(t *testing.T) {
	device := &MYTDevice{machine: mytMachine{HostIP: "192.0.2.1", APIPort: 9082}}
	assert.ErrorIs(t, device.ClearLocation(), core.ErrLocationClearUnsupported)
}
