package webserver

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/uiautodev/uiautodev/webserver/device"
)

type stubDeviceSettingsDevice struct {
	device.Device
	language string
	country  string
	timezone string
	getErr   error
	setErr   error
}

func (s *stubDeviceSettingsDevice) GetLanguage() (string, error) {
	if s.getErr != nil {
		return "", s.getErr
	}
	return s.language, nil
}

func (s *stubDeviceSettingsDevice) SetLanguage(language string) error {
	if s.setErr != nil {
		return s.setErr
	}
	s.language = language
	return nil
}

func (s *stubDeviceSettingsDevice) SetCountry(country string) error {
	if s.setErr != nil {
		return s.setErr
	}
	s.country = country
	return nil
}

func (s *stubDeviceSettingsDevice) SetTimezone(timezone string) error {
	if s.setErr != nil {
		return s.setErr
	}
	s.timezone = timezone
	return nil
}

func withSettingsTestServer(t *testing.T, dev device.Device) *echo.Echo {
	t.Helper()
	device.RegisterRemoteDeviceResolver(func(deviceID string) (device.Device, bool) {
		return dev, deviceID == "x-test"
	})
	t.Cleanup(func() { device.RegisterRemoteDeviceResolver(nil) })
	e := echo.New()
	e.GET("/api/v1/devices/:device_id/settings", deviceSettingsGetHandler)
	e.PATCH("/api/v1/devices/:device_id/settings", deviceSettingsPatchHandler)
	return e
}

func settingsGetRequest(e *echo.Echo) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, "/api/v1/devices/x-test/settings", nil)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	return rec
}

func settingsPatchRequest(e *echo.Echo, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPatch, "/api/v1/devices/x-test/settings", strings.NewReader(body))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	return rec
}

func TestDeviceSettingsGetHandler(t *testing.T) {
	stub := &stubDeviceSettingsDevice{language: "en-US"}
	e := withSettingsTestServer(t, stub)

	rec := settingsGetRequest(e)
	require.Equal(t, http.StatusOK, rec.Code)
	resp := decodeLocationResponse(t, rec)
	assert.Equal(t, 0, resp.Code)
	data, ok := resp.Data.(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "en-US", data["language"])
}

func TestDeviceSettingsGetHandlerUnsupportedDevice(t *testing.T) {
	e := withSettingsTestServer(t, &stubTapDevice{})
	rec := settingsGetRequest(e)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, decodeLocationResponse(t, rec).Message, "not supported")
}

func TestDeviceSettingsGetHandlerErrors(t *testing.T) {
	t.Run("generic failure", func(t *testing.T) {
		stub := &stubDeviceSettingsDevice{getErr: errors.New("boom")}
		e := withSettingsTestServer(t, stub)
		rec := settingsGetRequest(e)
		assert.Equal(t, http.StatusInternalServerError, rec.Code)
		assert.Contains(t, decodeLocationResponse(t, rec).Message, "failed to read language")
	})
	t.Run("unsupported failure", func(t *testing.T) {
		stub := &stubDeviceSettingsDevice{getErr: device.ErrSettingsUnsupported}
		e := withSettingsTestServer(t, stub)
		rec := settingsGetRequest(e)
		assert.Equal(t, http.StatusBadRequest, rec.Code)
	})
}

func TestDeviceSettingsPatchHandler(t *testing.T) {
	stub := &stubDeviceSettingsDevice{}
	e := withSettingsTestServer(t, stub)

	rec := settingsPatchRequest(e, `{"language":"zh-CN","country":"cn","timezone":"Asia/Shanghai"}`)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "zh-CN", stub.language)
	assert.Equal(t, "CN", stub.country)
	assert.Equal(t, "Asia/Shanghai", stub.timezone)
	resp := decodeLocationResponse(t, rec)
	assert.Equal(t, 0, resp.Code)
	data, ok := resp.Data.(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "zh-CN", data["language"])
	assert.Equal(t, "CN", data["country"])
	assert.Equal(t, "Asia/Shanghai", data["timezone"])
}

func TestDeviceSettingsPatchHandlerPartialUpdate(t *testing.T) {
	stub := &stubDeviceSettingsDevice{}
	e := withSettingsTestServer(t, stub)

	rec := settingsPatchRequest(e, `{"timezone":"UTC"}`)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Empty(t, stub.language)
	assert.Empty(t, stub.country)
	assert.Equal(t, "UTC", stub.timezone)
}

func TestDeviceSettingsPatchHandlerValidation(t *testing.T) {
	for _, body := range []string{
		`{}`,
		`{"language":"bad language"}`,
		`{"country":"CHN"}`,
		`{"timezone":"../UTC"}`,
	} {
		t.Run(body, func(t *testing.T) {
			stub := &stubDeviceSettingsDevice{}
			e := withSettingsTestServer(t, stub)
			rec := settingsPatchRequest(e, body)
			assert.Equal(t, http.StatusBadRequest, rec.Code)
			assert.Empty(t, stub.language)
			assert.Empty(t, stub.country)
			assert.Empty(t, stub.timezone)
		})
	}
}

func TestDeviceSettingsPatchHandlerUnsupportedDevice(t *testing.T) {
	e := withSettingsTestServer(t, &stubTapDevice{})
	rec := settingsPatchRequest(e, `{"language":"zh-CN"}`)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, decodeLocationResponse(t, rec).Message, "not supported")
}

func TestDeviceSettingsPatchHandlerErrors(t *testing.T) {
	t.Run("generic failure", func(t *testing.T) {
		stub := &stubDeviceSettingsDevice{setErr: errors.New("boom")}
		e := withSettingsTestServer(t, stub)
		rec := settingsPatchRequest(e, `{"language":"zh-CN"}`)
		assert.Equal(t, http.StatusInternalServerError, rec.Code)
		assert.Contains(t, decodeLocationResponse(t, rec).Message, "failed to set language")
	})
	t.Run("unsupported failure", func(t *testing.T) {
		stub := &stubDeviceSettingsDevice{setErr: device.ErrSettingsUnsupported}
		e := withSettingsTestServer(t, stub)
		rec := settingsPatchRequest(e, `{"country":"CN"}`)
		assert.Equal(t, http.StatusBadRequest, rec.Code)
	})
}

func TestDeviceSettingsEndpointIsControlRequest(t *testing.T) {
	req := httptest.NewRequest(http.MethodPatch, "/api/v1/devices/x-test/settings", nil)
	c := echo.New().NewContext(req, httptest.NewRecorder())
	assert.True(t, isControlRequest(c))

	getReq := httptest.NewRequest(http.MethodGet, "/api/v1/devices/x-test/settings", nil)
	getCtx := echo.New().NewContext(getReq, httptest.NewRecorder())
	assert.False(t, isControlRequest(getCtx))
}
