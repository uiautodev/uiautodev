package webserver

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/uiautodev/uiautodev/webserver/emulator"
)

// writeFileExecutableForTest writes an executable stub file, like a real
// emulator / avdmanager binary, without depending on the host tools.
func writeFileExecutableForTest(t *testing.T, path string) error {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), 0755)
}

func testEmulatorServer(t *testing.T) *echo.Echo {
	t.Helper()
	useTempConfig(t)
	config := ServerConfig{Audience: AudienceServer}
	e := echo.New()
	e.HideBanner = true
	e.HidePort = true
	e.GET("/api/v1/emulator/config", emulatorConfigGetHandler, managementAuthMiddleware(config))
	e.PUT("/api/v1/emulator/config", emulatorConfigPutHandler, managementAuthMiddleware(config))
	e.GET("/api/v1/emulators", emulatorsListHandler, managementAuthMiddleware(config))
	e.POST("/api/v1/emulators", emulatorCreateHandler, managementAuthMiddleware(config))
	e.POST("/api/v1/emulators/:id/start", emulatorStartHandler, managementAuthMiddleware(config))
	e.POST("/api/v1/emulators/:id/stop", emulatorStopHandler, managementAuthMiddleware(config))
	e.DELETE("/api/v1/emulators/:id", emulatorDeleteHandler, managementAuthMiddleware(config))
	return e
}

func restoreEmulatorHooks(t *testing.T) {
	t.Helper()
	origList, origCreate, origStart, origStop, origDelete := emulatorListFn, emulatorCreateFn, emulatorStartFn, emulatorStopFn, emulatorDeleteFn
	t.Cleanup(func() {
		emulatorListFn, emulatorCreateFn, emulatorStartFn, emulatorStopFn, emulatorDeleteFn = origList, origCreate, origStart, origStop, origDelete
	})
}

func doEmulatorRequest(t *testing.T, e *echo.Echo, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	return doEmulatorRequestToken(t, e, method, path, body, "")
}

func doEmulatorRequestToken(t *testing.T, e *echo.Echo, method, path string, body any, token string) *httptest.ResponseRecorder {
	t.Helper()
	var reader *bytes.Reader
	if body == nil {
		reader = bytes.NewReader(nil)
	} else {
		data, err := json.Marshal(body)
		require.NoError(t, err)
		reader = bytes.NewReader(data)
	}
	req := httptest.NewRequest(method, path, reader)
	if body != nil {
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	}
	if token != "" {
		req.Header.Set(echo.HeaderAuthorization, "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	return rec
}

func TestEmulatorRoutesRequireManagementAuth(t *testing.T) {
	e := testEmulatorServer(t)
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/emulators"},
		{http.MethodPost, "/api/v1/emulators"},
		{http.MethodPost, "/api/v1/emulators/a-x/start"},
		{http.MethodPost, "/api/v1/emulators/a-x/stop"},
		{http.MethodDelete, "/api/v1/emulators/a-x"},
		{http.MethodGet, "/api/v1/emulator/config"},
		{http.MethodPut, "/api/v1/emulator/config"},
	} {
		rec := doEmulatorRequest(t, e, tc.method, tc.path, nil)
		assert.Equal(t, http.StatusUnauthorized, rec.Code, "%s %s", tc.method, tc.path)
	}
}

func TestEmulatorListHandler(t *testing.T) {
	e := testEmulatorServer(t)
	restoreEmulatorHooks(t)
	token := globalSessionManager.issue()
	emulatorListFn = func(cfg emulator.Config) (emulator.ListResult, error) {
		return emulator.ListResult{
			Emulators: []emulator.Emulator{
				{ID: "a-Pixel_9_API_34", Name: "Pixel_9_API_34", Platform: emulator.PlatformAndroid, State: emulator.StateStopped},
				{ID: "i-AAAAAAAA-1111-2222-3333-444444444444", Name: "iPhone 16 Pro", Platform: emulator.PlatformIOS, State: emulator.StateRunning, Running: true},
			},
			AndroidReady: true,
			IOSReady:     true,
			Options: emulator.Options{
				AndroidSystemImages: []string{"system-images;android-34;google_apis;arm64-v8a"},
				IOSDeviceTypes:      []emulator.Option{{Identifier: "com.apple.CoreSimulator.SimDeviceType.iPhone-16-Pro", Name: "iPhone 16 Pro"}},
				IOSRuntimes:         []emulator.Option{{Identifier: "com.apple.CoreSimulator.SimRuntime.iOS-18-3", Name: "iOS 18.3"}},
			},
		}, nil
	}

	rec := doEmulatorRequestToken(t, e, http.MethodGet, "/api/v1/emulators", nil, token)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var payload struct {
		Data emulator.ListResult `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &payload))
	require.Len(t, payload.Data.Emulators, 2)
	assert.Equal(t, emulator.PlatformAndroid, payload.Data.Emulators[0].Platform)
	assert.Equal(t, emulator.StateRunning, payload.Data.Emulators[1].State)
	assert.Len(t, payload.Data.Options.IOSRuntimes, 1)
}

func TestEmulatorCreateHandlerMapsErrors(t *testing.T) {
	e := testEmulatorServer(t)
	restoreEmulatorHooks(t)
	token := globalSessionManager.issue()
	emulatorCreateFn = func(cfg emulator.Config, req emulator.CreateRequest) (emulator.Emulator, error) {
		switch req.Name {
		case "Good_Name":
			return emulator.Emulator{ID: "a-Good_Name", Name: req.Name, Platform: emulator.PlatformAndroid}, nil
		case "duplicate":
			return emulator.Emulator{}, &emulator.ConflictError{Message: "emulator name already exists"}
		case "missing":
			return emulator.Emulator{}, &emulator.NotFoundError{Message: "emulator not found"}
		default:
			return emulator.Emulator{}, &emulator.ValidationError{Message: "bad name"}
		}
	}

	rec := doEmulatorRequestToken(t, e, http.MethodPost, "/api/v1/emulators", map[string]any{"platform": "android", "name": "Good_Name"}, token)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var payload struct {
		Data emulator.Emulator `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &payload))
	assert.Equal(t, "a-Good_Name", payload.Data.ID)

	assert.Equal(t, http.StatusBadRequest, doEmulatorRequestToken(t, e, http.MethodPost, "/api/v1/emulators", map[string]any{"platform": "android", "name": "bad"}, token).Code)
	assert.Equal(t, http.StatusConflict, doEmulatorRequestToken(t, e, http.MethodPost, "/api/v1/emulators", map[string]any{"platform": "android", "name": "duplicate"}, token).Code)
	assert.Equal(t, http.StatusNotFound, doEmulatorRequestToken(t, e, http.MethodPost, "/api/v1/emulators", map[string]any{"platform": "android", "name": "missing"}, token).Code)
}

func TestEmulatorStartStopDeleteHandlers(t *testing.T) {
	e := testEmulatorServer(t)
	restoreEmulatorHooks(t)
	token := globalSessionManager.issue()
	var calledStart, calledStop, calledDelete string
	emulatorStartFn = func(cfg emulator.Config, id string) (emulator.Emulator, error) {
		calledStart = id
		return emulator.Emulator{ID: id, Platform: emulator.PlatformAndroid, Running: true, State: emulator.StateRunning, DeviceID: "a-emulator-5554"}, nil
	}
	emulatorStopFn = func(cfg emulator.Config, id string) (emulator.Emulator, error) {
		calledStop = id
		return emulator.Emulator{ID: id, Platform: emulator.PlatformAndroid}, nil
	}
	emulatorDeleteFn = func(cfg emulator.Config, id string) error {
		calledDelete = id
		return nil
	}

	rec := doEmulatorRequestToken(t, e, http.MethodPost, "/api/v1/emulators/a-Pixel_9/start", nil, token)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var payload struct {
		Data emulator.Emulator `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &payload))
	assert.Equal(t, "a-emulator-5554", payload.Data.DeviceID)

	require.Equal(t, http.StatusOK, doEmulatorRequestToken(t, e, http.MethodPost, "/api/v1/emulators/a-Pixel_9/stop", nil, token).Code)
	require.Equal(t, http.StatusOK, doEmulatorRequestToken(t, e, http.MethodDelete, "/api/v1/emulators/a-Pixel_9", nil, token).Code)
	assert.Equal(t, "a-Pixel_9", calledStart)
	assert.Equal(t, "a-Pixel_9", calledStop)
	assert.Equal(t, "a-Pixel_9", calledDelete)
}

func TestEmulatorConfigGetPut(t *testing.T) {
	e := testEmulatorServer(t)
	restoreEmulatorHooks(t)
	token := globalSessionManager.issue()

	sdk := t.TempDir()
	emu := filepath.Join(sdk, "emulator", "emulator")
	require.NoError(t, writeFileExecutableForTest(t, emu))

	rec := doEmulatorRequestToken(t, e, http.MethodPut, "/api/v1/emulator/config", emulator.Config{AndroidSDK: sdk, AndroidEmulator: emu}, token)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var put struct {
		Data emulator.ConfigView `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &put))
	assert.Equal(t, sdk, put.Data.AndroidSDK)
	assert.Equal(t, sdk, put.Data.Saved.AndroidSDK)
	assert.Equal(t, emu, put.Data.Saved.AndroidEmulator)
	assert.True(t, put.Data.Status.AndroidSDK)
	assert.True(t, put.Data.Status.AndroidEmulator)

	// The saved section persists to config.json for the next start.
	cfg, err := loadConfig()
	require.NoError(t, err)
	require.NotNil(t, cfg.Emulator)
	assert.Equal(t, emu, cfg.Emulator.AndroidEmulator)

	rec = doEmulatorRequestToken(t, e, http.MethodGet, "/api/v1/emulator/config", nil, token)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var get struct {
		Data emulator.ConfigView `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &get))
	assert.Equal(t, sdk, get.Data.AndroidSDK)
	assert.Equal(t, sdk, get.Data.Saved.AndroidSDK)
	assert.True(t, get.Data.Status.AndroidEmulator)

	// Saving an empty config keeps every field auto-detected instead of
	// persisting the resolved paths as explicit overrides.
	rec = doEmulatorRequestToken(t, e, http.MethodPut, "/api/v1/emulator/config", emulator.Config{}, token)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var cleared struct {
		Data emulator.ConfigView `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &cleared))
	assert.Equal(t, emulator.Config{}, cleared.Data.Saved)
	cfg, err = loadConfig()
	require.NoError(t, err)
	require.NotNil(t, cfg.Emulator)
	assert.Equal(t, emulator.Config{}, *cfg.Emulator)
}
