package webserver

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/uiautodev/uiautodev/webserver/device"
)

func TestMYTConfigGetSetHandlers(t *testing.T) {
	useTempConfig(t)
	restoreLoop := device.SetMYTLoopDisabledForTest(true)
	t.Cleanup(restoreLoop)
	device.ResetMYTForTest()
	t.Cleanup(device.ResetMYTForTest)

	// GET returns an empty host list when nothing is configured.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/settings/myt", nil)
	rec := httptest.NewRecorder()
	c := echo.New().NewContext(req, rec)
	require.NoError(t, mytConfigGetHandler(c))
	require.Equal(t, http.StatusOK, rec.Code)
	var empty struct {
		Data MYTConfig `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &empty))
	assert.Empty(t, empty.Data.Hosts)
	assert.False(t, empty.Data.AutoDiscover)

	// Invalid hosts are rejected (IPv6, hostname, empty).
	for _, invalid := range []string{"::1", "example.com", ""} {
		body, _ := json.Marshal(MYTConfig{Hosts: []MYTHost{{IP: invalid}}, AutoDiscover: true})
		req := httptest.NewRequest(http.MethodPut, "/api/v1/settings/myt", bytes.NewReader(body))
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		rec := httptest.NewRecorder()
		c := echo.New().NewContext(req, rec)
		require.NoError(t, mytConfigPutHandler(c))
		assert.Equal(t, http.StatusBadRequest, rec.Code, "host %q should be rejected", invalid)
	}

	// Deduplicated valid IPv4 hosts are persisted in config.json -> myt.
	body, _ := json.Marshal(MYTConfig{
		Hosts:        []MYTHost{{IP: " 127.0.0.1 "}, {IP: "127.0.0.1"}, {IP: "127.0.0.2"}},
		AutoDiscover: true,
	})
	req = httptest.NewRequest(http.MethodPut, "/api/v1/settings/myt", bytes.NewReader(body))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	rec = httptest.NewRecorder()
	c = echo.New().NewContext(req, rec)
	require.NoError(t, mytConfigPutHandler(c))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	cfg, err := getMYTConfig()
	require.NoError(t, err)
	require.True(t, cfg.AutoDiscover)
	require.Equal(t, []MYTHost{{IP: "127.0.0.1"}, {IP: "127.0.0.2"}}, cfg.Hosts)

	// The persisted file has the required myt section shape.
	stored, err := loadConfig()
	require.NoError(t, err)
	require.NotNil(t, stored.MyT)
	assert.Equal(t, "127.0.0.1", stored.MyT.Hosts[0].IP)
	assert.True(t, stored.MyT.AutoDiscover)
}
