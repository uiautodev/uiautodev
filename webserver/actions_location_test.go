package webserver

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/uiautodev/uiautodev/webserver/device"

	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type stubLocationDevice struct {
	device.Device
	locations []device.DeviceLocation
	clears    int
	setErr    error
	clearErr  error
}

func (s *stubLocationDevice) SetLocation(location device.DeviceLocation) error {
	if s.setErr != nil {
		return s.setErr
	}
	s.locations = append(s.locations, location)
	return nil
}

func (s *stubLocationDevice) ClearLocation() error {
	if s.clearErr != nil {
		return s.clearErr
	}
	s.clears++
	return nil
}

func newLocationTestServer(t *testing.T, dev device.Device) *echo.Echo {
	t.Helper()
	device.RegisterRemoteDeviceResolver(func(deviceID string) (device.Device, bool) {
		return dev, deviceID == "x-test"
	})
	t.Cleanup(func() { device.RegisterRemoteDeviceResolver(nil) })

	e := echo.New()
	e.PUT("/api/v1/devices/:device_id/location", deviceLocationPutHandler)
	e.DELETE("/api/v1/devices/:device_id/location", deviceLocationDeleteHandler)
	return e
}

func locationRequest(e *echo.Echo, method, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "/api/v1/devices/x-test/location", strings.NewReader(body))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	return rec
}

func decodeLocationResponse(t *testing.T, rec *httptest.ResponseRecorder) APIResponse {
	t.Helper()
	var resp APIResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	return resp
}

func TestDeviceLocationPutHandler(t *testing.T) {
	stub := &stubLocationDevice{}
	e := newLocationTestServer(t, stub)

	rec := locationRequest(e, http.MethodPut, `{"latitude":31.2304,"longitude":121.4737,"altitude":10}`)
	require.Equal(t, http.StatusOK, rec.Code)

	require.Len(t, stub.locations, 1)
	assert.InDelta(t, 31.2304, stub.locations[0].Latitude, 1e-9)
	assert.InDelta(t, 121.4737, stub.locations[0].Longitude, 1e-9)
	require.NotNil(t, stub.locations[0].Altitude)
	assert.InDelta(t, 10.0, *stub.locations[0].Altitude, 1e-9)

	resp := decodeLocationResponse(t, rec)
	assert.Equal(t, 0, resp.Code)
	data, err := json.Marshal(resp.Data)
	require.NoError(t, err)
	assert.JSONEq(t, `{"latitude":31.2304,"longitude":121.4737,"altitude":10}`, string(data))
}

func TestDeviceLocationPutHandlerInvalidBody(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{name: "malformed json", body: `{`},
		{name: "latitude too high", body: `{"latitude":90.1,"longitude":0}`},
		{name: "latitude too low", body: `{"latitude":-90.1,"longitude":0}`},
		{name: "longitude too high", body: `{"latitude":0,"longitude":180.1}`},
		{name: "longitude too low", body: `{"latitude":0,"longitude":-180.1}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stub := &stubLocationDevice{}
			e := newLocationTestServer(t, stub)
			rec := locationRequest(e, http.MethodPut, tt.body)
			assert.Equal(t, http.StatusBadRequest, rec.Code)
			assert.Empty(t, stub.locations)
		})
	}
}

func TestDeviceLocationPutHandlerErrors(t *testing.T) {
	t.Run("generic failure", func(t *testing.T) {
		stub := &stubLocationDevice{setErr: errors.New("boom")}
		e := newLocationTestServer(t, stub)
		rec := locationRequest(e, http.MethodPut, `{"latitude":1,"longitude":2}`)
		assert.Equal(t, http.StatusInternalServerError, rec.Code)
		assert.Contains(t, decodeLocationResponse(t, rec).Message, "failed to set location")
	})
	t.Run("unsupported device", func(t *testing.T) {
		stub := &stubLocationDevice{setErr: device.ErrLocationUnsupported}
		e := newLocationTestServer(t, stub)
		rec := locationRequest(e, http.MethodPut, `{"latitude":1,"longitude":2}`)
		assert.Equal(t, http.StatusBadRequest, rec.Code)
	})
	t.Run("altitude unsupported on physical iOS", func(t *testing.T) {
		stub := &stubLocationDevice{setErr: device.ErrLocationAltitudeUnsupported}
		e := newLocationTestServer(t, stub)
		rec := locationRequest(e, http.MethodPut, `{"latitude":1,"longitude":2,"altitude":10}`)
		assert.Equal(t, http.StatusBadRequest, rec.Code)
		assert.Contains(t, decodeLocationResponse(t, rec).Message, "altitude")
	})
	t.Run("device without location support", func(t *testing.T) {
		e := newLocationTestServer(t, &stubTapDevice{})
		rec := locationRequest(e, http.MethodPut, `{"latitude":1,"longitude":2}`)
		assert.Equal(t, http.StatusBadRequest, rec.Code)
		assert.Contains(t, decodeLocationResponse(t, rec).Message, "location is only supported")
	})
}

func TestDeviceLocationDeleteHandler(t *testing.T) {
	stub := &stubLocationDevice{}
	e := newLocationTestServer(t, stub)

	rec := locationRequest(e, http.MethodDelete, "")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, 1, stub.clears)
}

func TestDeviceLocationDeleteHandlerErrors(t *testing.T) {
	t.Run("generic failure", func(t *testing.T) {
		stub := &stubLocationDevice{clearErr: errors.New("boom")}
		e := newLocationTestServer(t, stub)
		rec := locationRequest(e, http.MethodDelete, "")
		assert.Equal(t, http.StatusInternalServerError, rec.Code)
		assert.Contains(t, decodeLocationResponse(t, rec).Message, "failed to clear location")
	})
	t.Run("clear unsupported", func(t *testing.T) {
		stub := &stubLocationDevice{clearErr: device.ErrLocationClearUnsupported}
		e := newLocationTestServer(t, stub)
		rec := locationRequest(e, http.MethodDelete, "")
		assert.Equal(t, http.StatusBadRequest, rec.Code)
	})
	t.Run("device without location support", func(t *testing.T) {
		e := newLocationTestServer(t, &stubTapDevice{})
		rec := locationRequest(e, http.MethodDelete, "")
		assert.Equal(t, http.StatusBadRequest, rec.Code)
	})
}
