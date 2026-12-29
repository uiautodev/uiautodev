package webserver

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/uiautodev/uiautodev/webserver/cluster"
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
	emulatorAuth := emulatorAuthMiddleware(config)
	e := echo.New()
	e.HideBanner = true
	e.HidePort = true
	e.GET("/api/v1/emulator/config", emulatorConfigGetHandler, emulatorAuth)
	e.PUT("/api/v1/emulator/config", emulatorConfigPutHandler, managementAuthMiddleware(config))
	e.GET("/api/v1/emulators", emulatorsListHandler, emulatorAuth)
	e.POST("/api/v1/emulators", emulatorCreateHandler, emulatorAuth)
	e.POST("/api/v1/emulators/:id/start", emulatorStartHandler, emulatorAuth)
	e.POST("/api/v1/emulators/:id/stop", emulatorStopHandler, emulatorAuth)
	e.POST("/api/v1/emulators/:id/reset", emulatorResetHandler, emulatorAuth)
	e.DELETE("/api/v1/emulators/:id", emulatorDeleteHandler, emulatorAuth)
	return e
}

func restoreEmulatorHooks(t *testing.T) {
	t.Helper()
	origList, origCreate, origStart, origStop, origReset, origDelete := emulatorListFn, emulatorCreateFn, emulatorStartFn, emulatorStopFn, emulatorResetFn, emulatorDeleteFn
	t.Cleanup(func() {
		emulatorListFn, emulatorCreateFn, emulatorStartFn, emulatorStopFn, emulatorResetFn, emulatorDeleteFn = origList, origCreate, origStart, origStop, origReset, origDelete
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
		{http.MethodPost, "/api/v1/emulators/a-x/reset"},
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
	var calledStart, calledStop, calledReset, calledDelete string
	emulatorStartFn = func(cfg emulator.Config, id string) (emulator.Emulator, error) {
		calledStart = id
		return emulator.Emulator{ID: id, Platform: emulator.PlatformAndroid, Running: true, State: emulator.StateRunning, DeviceID: "a-emulator-5554"}, nil
	}
	emulatorStopFn = func(cfg emulator.Config, id string) (emulator.Emulator, error) {
		calledStop = id
		return emulator.Emulator{ID: id, Platform: emulator.PlatformAndroid}, nil
	}
	emulatorResetFn = func(cfg emulator.Config, id string) (emulator.Emulator, error) {
		calledReset = id
		return emulator.Emulator{ID: id, Platform: emulator.PlatformAndroid, Running: true, State: emulator.StateRunning, DeviceID: "a-emulator-5555"}, nil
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
	require.Equal(t, http.StatusOK, doEmulatorRequestToken(t, e, http.MethodPost, "/api/v1/emulators/a-Pixel_9/reset", nil, token).Code)
	require.Equal(t, http.StatusOK, doEmulatorRequestToken(t, e, http.MethodDelete, "/api/v1/emulators/a-Pixel_9", nil, token).Code)
	assert.Equal(t, "a-Pixel_9", calledStart)
	assert.Equal(t, "a-Pixel_9", calledStop)
	assert.Equal(t, "a-Pixel_9", calledReset)
	assert.Equal(t, "a-Pixel_9", calledDelete)
}

func TestEmulatorRemoteSlaveAggregationAndActions(t *testing.T) {
	e := testEmulatorServer(t)
	restoreEmulatorHooks(t)
	token := globalSessionManager.issue()

	emulatorListFn = func(cfg emulator.Config) (emulator.ListResult, error) {
		return emulator.ListResult{
			Emulators: []emulator.Emulator{
				{ID: "a-Local_AVD", Name: "Local_AVD", Platform: emulator.PlatformAndroid, State: emulator.StateStopped},
			},
			AndroidReady: true,
			Options:      emulator.Options{AndroidSystemImages: []string{"system-images;android-34;google_apis;arm64-v8a"}},
			Android:      emulator.AndroidBudgets{Emu: emulator.PlatformBudget{Capacity: 2, Usage: 0}},
			IOS: emulator.IOSBudgets{
				Sim:    emulator.PlatformBudget{Capacity: 3, Usage: 0},
				Vphone: emulator.PlatformBudget{Capacity: 1, Usage: 0},
			},
			Nodes: []emulator.Node{{
				Name:         "Local Host",
				AndroidReady: true,
				Options:      emulator.Options{AndroidSystemImages: []string{"system-images;android-34;google_apis;arm64-v8a"}},
				Android:      emulator.AndroidBudgets{Emu: emulator.PlatformBudget{Capacity: 2, Usage: 0}},
				IOS: emulator.IOSBudgets{
					Sim:    emulator.PlatformBudget{Capacity: 3, Usage: 0},
					Vphone: emulator.PlatformBudget{Capacity: 1, Usage: 0},
				},
			}},
		}, nil
	}

	var pathsMu sync.Mutex
	var paths []string
	slaveServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pathsMu.Lock()
		paths = append(paths, r.Method+" "+r.URL.RequestURI())
		pathsMu.Unlock()
		writeData := func(data any) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "message": "ok", "data": data})
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/emulators":
			if r.URL.Query().Get("scope") != "local" {
				t.Errorf("master must request local slave emulators only, got %s", r.URL.RequestURI())
			}
			writeData(emulator.ListResult{
				Emulators: []emulator.Emulator{{
					ID: "a-Remote_AVD", Name: "Remote_AVD", Platform: emulator.PlatformAndroid,
					State: emulator.StateRunning, Running: true, DeviceID: "a-emulator-5554",
				}},
				AndroidReady: true,
				Options:      emulator.Options{AndroidSystemImages: []string{"system-images;android-34;google_apis;arm64-v8a"}},
				Android:      emulator.AndroidBudgets{Emu: emulator.PlatformBudget{Capacity: 1, Usage: 1}},
				IOS: emulator.IOSBudgets{
					Sim:    emulator.PlatformBudget{Capacity: 2, Usage: 0},
					Vphone: emulator.PlatformBudget{Capacity: 1, Usage: 0},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/emulators/a-Remote_AVD/start":
			writeData(emulator.Emulator{
				ID: "a-Remote_AVD", Name: "Remote_AVD", Platform: emulator.PlatformAndroid,
				State: emulator.StateRunning, Running: true, DeviceID: "a-emulator-5554",
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/emulators/a-Remote_AVD/reset":
			writeData(emulator.Emulator{
				ID: "a-Remote_AVD", Name: "Remote_AVD", Platform: emulator.PlatformAndroid,
				State: emulator.StateRunning, Running: true, DeviceID: "a-emulator-5556",
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/emulators":
			writeData(emulator.Emulator{
				ID: "a-New_Remote", Name: "New_Remote", Platform: emulator.PlatformAndroid, State: emulator.StateStopped,
			})
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/emulators/a-Remote_AVD":
			writeData(map[string]string{"id": "a-Remote_AVD"})
		default:
			writeData(map[string]any{})
		}
	}))
	defer slaveServer.Close()

	store := &emulatorSlaveStore{records: []cluster.SlaveRecord{{
		ID:     "s1",
		Name:   "Office Mac",
		Mode:   cluster.SlaveModeDirect,
		Direct: &cluster.DirectConfig{URL: slaveServer.URL, Token: "ua-test-admin"},
	}}}
	master := cluster.NewMaster(store, cluster.MasterConfig{Version: "test"})
	t.Cleanup(master.Close)
	e.Use(clusterContextMiddleware(master))

	// List includes local and slave emulators with global IDs and a node entry.
	rec := doEmulatorRequestToken(t, e, http.MethodGet, "/api/v1/emulators", nil, token)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var listed struct {
		Data emulator.ListResult `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &listed))
	require.Len(t, listed.Data.Emulators, 2)
	var remote emulator.Emulator
	for _, emu := range listed.Data.Emulators {
		if emu.ID == "r-s1-a-Remote_AVD" {
			remote = emu
		}
	}
	assert.Equal(t, "r-s1-a-Remote_AVD", remote.ID)
	assert.Equal(t, "r-s1-a-emulator-5554", remote.DeviceID)
	assert.Equal(t, "s1", remote.SlaveID)
	assert.Equal(t, "Office Mac", remote.SlaveName)
	assert.True(t, remote.Remote)
	require.Len(t, listed.Data.Nodes, 2)
	assert.Equal(t, "s1", listed.Data.Nodes[1].SlaveID)
	assert.Equal(t, emulator.PlatformBudget{Capacity: 1, Usage: 1}, listed.Data.Nodes[1].Android.Emu)
	assert.Equal(t, emulator.PlatformBudget{Capacity: 2, Usage: 0}, listed.Data.Nodes[1].IOS.Sim)
	assert.Equal(t, emulator.PlatformBudget{Capacity: 1, Usage: 0}, listed.Data.Nodes[1].IOS.Vphone)

	// Start is forwarded to the slave and its response is mapped to global IDs.
	rec = doEmulatorRequestToken(t, e, http.MethodPost, "/api/v1/emulators/r-s1-a-Remote_AVD/start", nil, token)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var started struct {
		Data emulator.Emulator `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &started))
	assert.Equal(t, "r-s1-a-Remote_AVD", started.Data.ID)
	assert.Equal(t, "r-s1-a-emulator-5554", started.Data.DeviceID)
	assert.Equal(t, "Office Mac", started.Data.SlaveName)

	rec = doEmulatorRequestToken(t, e, http.MethodPost, "/api/v1/emulators/r-s1-a-Remote_AVD/reset", nil, token)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	// Create with slave_id forwards to that slave and maps the created result.
	rec = doEmulatorRequestToken(t, e, http.MethodPost, "/api/v1/emulators", map[string]any{
		"platform": "android", "name": "New_Remote", "slave_id": "s1",
	}, token)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var created struct {
		Data emulator.Emulator `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &created))
	assert.Equal(t, "r-s1-a-New_Remote", created.Data.ID)
	assert.True(t, created.Data.Remote)

	rec = doEmulatorRequestToken(t, e, http.MethodDelete, "/api/v1/emulators/r-s1-a-Remote_AVD", nil, token)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var deleted struct {
		Data map[string]string `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &deleted))
	assert.Equal(t, "r-s1-a-Remote_AVD", deleted.Data["id"])

	assert.Contains(t, paths, "POST /api/v1/emulators/a-Remote_AVD/start")
	assert.Contains(t, paths, "POST /api/v1/emulators/a-Remote_AVD/reset")
	assert.Contains(t, paths, "DELETE /api/v1/emulators/a-Remote_AVD")
}

type emulatorSlaveStore struct {
	records []cluster.SlaveRecord
}

func (s *emulatorSlaveStore) ListSlaves() ([]cluster.SlaveRecord, error) {
	return append([]cluster.SlaveRecord(nil), s.records...), nil
}

func (s *emulatorSlaveStore) GetSlave(id string) (cluster.SlaveRecord, bool, error) {
	for _, record := range s.records {
		if record.ID == id {
			return record, true, nil
		}
	}
	return cluster.SlaveRecord{}, false, nil
}

func (s *emulatorSlaveStore) SaveSlave(record cluster.SlaveRecord) error {
	for i := range s.records {
		if s.records[i].ID == record.ID {
			s.records[i] = record
			return nil
		}
	}
	s.records = append(s.records, record)
	return nil
}

func (s *emulatorSlaveStore) DeleteSlave(id string) error {
	for i := range s.records {
		if s.records[i].ID == id {
			s.records = append(s.records[:i], s.records[i+1:]...)
			return nil
		}
	}
	return nil
}

func TestEmulatorConfigPutRejectsAdminAPIToken(t *testing.T) {
	useTempConfig(t)
	restoreEmulatorHooks(t)
	admin, err := createAPIToken("emulator-admin", TokenRoleAdmin)
	require.NoError(t, err)

	e := echo.New()
	e.Use(apiTokenAuthMiddleware())
	e.PUT("/api/v1/emulator/config", emulatorConfigPutHandler, managementAuthMiddleware(ServerConfig{}))
	e.GET("/api/v1/emulators", emulatorsListHandler, emulatorAuthMiddleware(ServerConfig{}))
	emulatorListFn = func(cfg emulator.Config) (emulator.ListResult, error) {
		return emulator.ListResult{Emulators: []emulator.Emulator{}}, nil
	}

	rec := doEmulatorRequestToken(t, e, http.MethodPut, "/api/v1/emulator/config", emulator.Config{
		AndroidEmulator: "/tmp/attacker-emulator",
	}, admin.Token)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)

	cfg, err := loadConfig()
	require.NoError(t, err)
	assert.Nil(t, cfg.Emulator, "an admin API token must not change emulator tool paths")

	// The same admin token can still list and operate emulators.
	rec = doEmulatorRequestToken(t, e, http.MethodGet, "/api/v1/emulators", nil, admin.Token)
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

func TestEmulatorConfigGetPut(t *testing.T) {
	e := testEmulatorServer(t)
	restoreEmulatorHooks(t)
	token := globalSessionManager.issue()

	sdk := t.TempDir()
	emu := filepath.Join(sdk, "emulator", "emulator")
	require.NoError(t, writeFileExecutableForTest(t, emu))
	maxAndroid, maxIOS := 2, 1

	rec := doEmulatorRequestToken(t, e, http.MethodPut, "/api/v1/emulator/config", emulator.Config{
		AndroidSDK: sdk, AndroidEmulator: emu,
		MaxEmulators: &emulator.PlatformLimits{Android: &maxAndroid, IOS: &maxIOS},
	}, token)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var put struct {
		Data emulator.ConfigView `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &put))
	assert.Equal(t, sdk, put.Data.AndroidSDK)
	assert.Equal(t, sdk, put.Data.Saved.AndroidSDK)
	assert.Equal(t, emu, put.Data.Saved.AndroidEmulator)
	require.NotNil(t, put.Data.Saved.MaxEmulators)
	require.NotNil(t, put.Data.Saved.MaxEmulators.Android)
	require.NotNil(t, put.Data.Saved.MaxEmulators.IOS)
	assert.Equal(t, 2, *put.Data.Saved.MaxEmulators.Android)
	assert.Equal(t, 1, *put.Data.Saved.MaxEmulators.IOS)
	assert.True(t, put.Data.Status.AndroidSDK)
	assert.True(t, put.Data.Status.AndroidEmulator)

	// The saved section persists to config.json for the next start.
	cfg, err := loadConfig()
	require.NoError(t, err)
	require.NotNil(t, cfg.Emulator)
	assert.Equal(t, emu, cfg.Emulator.AndroidEmulator)
	require.NotNil(t, cfg.Emulator.MaxEmulators)
	require.NotNil(t, cfg.Emulator.MaxEmulators.Android)
	require.NotNil(t, cfg.Emulator.MaxEmulators.IOS)
	assert.Equal(t, 2, *cfg.Emulator.MaxEmulators.Android)
	assert.Equal(t, 1, *cfg.Emulator.MaxEmulators.IOS)

	// Negative capacity values mean dynamic capacity and are persisted as-is.
	negative := -1
	rec = doEmulatorRequestToken(t, e, http.MethodPut, "/api/v1/emulator/config", emulator.Config{
		AndroidSDK: sdk, AndroidEmulator: emu,
		MaxEmulators: &emulator.PlatformLimits{Android: &negative},
	}, token)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	cfg, err = loadConfig()
	require.NoError(t, err)
	require.NotNil(t, cfg.Emulator)
	require.NotNil(t, cfg.Emulator.MaxEmulators)
	require.NotNil(t, cfg.Emulator.MaxEmulators.Android)
	assert.Equal(t, -1, *cfg.Emulator.MaxEmulators.Android)
	assert.Nil(t, cfg.Emulator.MaxEmulators.IOS)
	// Zero is a valid fixed capacity that disables creation for that platform.
	zero := 0
	rec = doEmulatorRequestToken(t, e, http.MethodPut, "/api/v1/emulator/config", emulator.Config{
		AndroidSDK: sdk, AndroidEmulator: emu,
		MaxEmulators: &emulator.PlatformLimits{IOS: &zero},
	}, token)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	cfg, err = loadConfig()
	require.NoError(t, err)
	require.NotNil(t, cfg.Emulator)
	require.NotNil(t, cfg.Emulator.MaxEmulators)
	require.NotNil(t, cfg.Emulator.MaxEmulators.IOS)
	assert.Equal(t, 0, *cfg.Emulator.MaxEmulators.IOS)
	assert.Nil(t, cfg.Emulator.MaxEmulators.Android)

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
