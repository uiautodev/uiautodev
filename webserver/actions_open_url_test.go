package webserver

import (
	"encoding/json"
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

type stubOpenURLDevice struct {
	device.Device
	opens   []string
	openErr error
}

func (s *stubOpenURLDevice) OpenURL(rawURL string) error {
	if s.openErr != nil {
		return s.openErr
	}
	s.opens = append(s.opens, rawURL)
	return nil
}

func newOpenURLTestServer(t *testing.T, dev device.Device) *echo.Echo {
	t.Helper()
	device.RegisterRemoteDeviceResolver(func(deviceID string) (device.Device, bool) {
		return dev, deviceID == "x-test"
	})
	t.Cleanup(func() { device.RegisterRemoteDeviceResolver(nil) })

	e := echo.New()
	e.POST("/api/v1/devices/:device_id/actions/open_url", deviceOpenURLHandler)
	return e
}

func postOpenURLRequest(e *echo.Echo, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/devices/x-test/actions/open_url", strings.NewReader(body))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	return rec
}

func decodeOpenURLResponse(t *testing.T, rec *httptest.ResponseRecorder) APIResponse {
	t.Helper()
	var resp APIResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	return resp
}

func TestDeviceOpenURLHandler(t *testing.T) {
	stub := &stubOpenURLDevice{}
	e := newOpenURLTestServer(t, stub)

	rec := postOpenURLRequest(e, `{"url":"https://example.com/a?x=1&y=2"}`)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, []string{"https://example.com/a?x=1&y=2"}, stub.opens)
	resp := decodeOpenURLResponse(t, rec)
	assert.Equal(t, 0, resp.Code)
}

func TestDeviceOpenURLHandlerTrimsURL(t *testing.T) {
	stub := &stubOpenURLDevice{}
	e := newOpenURLTestServer(t, stub)

	rec := postOpenURLRequest(e, `{"url":"  https://example.com/path  "}`)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, []string{"https://example.com/path"}, stub.opens)
}

func TestDeviceOpenURLHandlerInvalidRequests(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{name: "malformed json", body: `{`},
		{name: "missing url", body: `{}`},
		{name: "empty url", body: `{"url":""}`},
		{name: "whitespace url", body: `{"url":"   "}`},
		{name: "ftp scheme", body: `{"url":"ftp://example.com/file"}`},
		{name: "javascript scheme", body: `{"url":"javascript:alert(1)"}`},
		{name: "missing scheme", body: `{"url":"example.com"}`},
		{name: "missing host", body: `{"url":"https:///path"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stub := &stubOpenURLDevice{}
			e := newOpenURLTestServer(t, stub)
			rec := postOpenURLRequest(e, tt.body)
			assert.Equal(t, http.StatusBadRequest, rec.Code)
			assert.Empty(t, stub.opens)
		})
	}
}

func TestDeviceOpenURLHandlerErrors(t *testing.T) {
	t.Run("unsupported device", func(t *testing.T) {
		e := newOpenURLTestServer(t, &stubTapDevice{})
		rec := postOpenURLRequest(e, `{"url":"https://example.com"}`)
		assert.Equal(t, http.StatusBadRequest, rec.Code)
		assert.Contains(t, decodeOpenURLResponse(t, rec).Message, "open_url is only supported")
	})
	t.Run("platform returns unsupported", func(t *testing.T) {
		stub := &stubOpenURLDevice{openErr: device.ErrOpenURLUnsupported}
		e := newOpenURLTestServer(t, stub)
		rec := postOpenURLRequest(e, `{"url":"https://example.com"}`)
		assert.Equal(t, http.StatusBadRequest, rec.Code)
		assert.Contains(t, decodeOpenURLResponse(t, rec).Message, "failed to open url")
	})
	t.Run("generic failure", func(t *testing.T) {
		stub := &stubOpenURLDevice{openErr: errors.New("boom")}
		e := newOpenURLTestServer(t, stub)
		rec := postOpenURLRequest(e, `{"url":"https://example.com"}`)
		assert.Equal(t, http.StatusInternalServerError, rec.Code)
		resp := decodeOpenURLResponse(t, rec)
		assert.Equal(t, 500, resp.Code)
		assert.Contains(t, resp.Message, "failed to open url")
		assert.Contains(t, resp.Message, "boom")
	})
	t.Run("unknown device", func(t *testing.T) {
		e := newOpenURLTestServer(t, &stubOpenURLDevice{})
		req := httptest.NewRequest(http.MethodPost, "/api/v1/devices/zz-test/actions/open_url", strings.NewReader(`{"url":"https://example.com"}`))
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusBadRequest, rec.Code)
		assert.Contains(t, decodeOpenURLResponse(t, rec).Message, "invalid device")
	})
}
