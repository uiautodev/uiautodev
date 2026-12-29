package webserver

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/labstack/echo/v4"

	"github.com/uiautodev/uiautodev/webserver/cluster"
	"github.com/uiautodev/uiautodev/webserver/emulator"
)

// Package-level indirection keeps handler tests independent from the real
// Android SDK / simctl on the test machine.
var (
	emulatorListFn   = emulator.List
	emulatorCreateFn = emulator.Create
	emulatorStartFn  = emulator.Start
	emulatorStopFn   = emulator.Stop
	emulatorResetFn  = emulator.Reset
	emulatorDeleteFn = emulator.Delete
)

func getEmulatorConfig() (emulator.Config, error) {
	cfg, err := loadConfig()
	if err != nil {
		return emulator.Config{}, err
	}
	if cfg.Emulator == nil {
		return emulator.Config{}, nil
	}
	return *cfg.Emulator, nil
}

func updateEmulatorConfig(cfg emulator.Config) error {
	copyCfg := cfg
	return mutateConfig(func(app *appConfig) {
		app.Emulator = &copyCfg
	})
}

// applyEmulatorConfigFromDisk applies persisted vphone path overrides at
// startup so device listing and management use the configured vphone-cli.
func applyEmulatorConfigFromDisk() {
	cfg, err := getEmulatorConfig()
	if err != nil {
		slog.Warn("failed to load emulator config", "error", err)
		return
	}
	emulator.ApplyVPhoneConfig(cfg)
}

func emulatorConfigView(saved emulator.Config) emulator.ConfigView {
	effective, status, images := emulator.Resolve(saved)
	return emulator.ConfigView{
		Config:              effective,
		Saved:               saved,
		Detected:            emulator.Detect(),
		Status:              status,
		AndroidSystemImages: images,
	}
}

// Returns the emulator tool path configuration. Empty fields are prefilled
// with auto-detected paths and their availability is reported in status.
//
// Request: none
// Response: APIResponse<emulator.ConfigView>
func emulatorConfigGetHandler(c echo.Context) error {
	cfg, err := getEmulatorConfig()
	if err != nil {
		return emulatorError(c, err)
	}
	return c.JSONPretty(http.StatusOK, APIResponse{
		Code:    0,
		Message: "ok",
		Data:    emulatorConfigView(cfg),
	}, "  ")
}

// Saves the emulator tool paths. Empty fields fall back to auto-detection.
// max_emulators holds per-platform overrides (null, omitted or negative means
// automatic capacity, 0 disallows creating that platform). Requires a
// management session; admin API tokens cannot change executable paths.
//
// Request: JSON emulator.Config
// Response: APIResponse<emulator.ConfigView>
func emulatorConfigPutHandler(c echo.Context) error {
	var req emulator.Config
	if err := c.Bind(&req); err != nil {
		return emulatorError(c, &emulator.ValidationError{Message: "invalid request body: " + err.Error()})
	}
	req.AndroidSDK = strings.TrimSpace(req.AndroidSDK)
	req.AndroidEmulator = strings.TrimSpace(req.AndroidEmulator)
	req.AndroidAvdManager = strings.TrimSpace(req.AndroidAvdManager)
	req.AndroidSystemImage = strings.TrimSpace(req.AndroidSystemImage)
	req.IOSSimctl = strings.TrimSpace(req.IOSSimctl)
	req.VPhoneCLI = strings.TrimSpace(req.VPhoneCLI)
	req.VPhoneLibraryRoot = strings.TrimSpace(req.VPhoneLibraryRoot)
	req.VPhoneLaunchpadCLI = strings.TrimSpace(req.VPhoneLaunchpadCLI)
	if err := updateEmulatorConfig(req); err != nil {
		slog.Error("failed to save emulator config", "error", err)
		return emulatorError(c, err)
	}
	emulator.ApplyVPhoneConfig(req)
	return c.JSONPretty(http.StatusOK, APIResponse{
		Code:    0,
		Message: "ok",
		Data:    emulatorConfigView(req),
	}, "  ")
}

// Lists Android AVDs and iOS simulators with running state and create options.
// On a cluster master the list and create options also include online slaves;
// pass scope=local to return only this node.
//
// Params: query scope: string enum(local) "Set to local to return only this node's emulators."
// Request: none
// Response: APIResponse<emulator.ListResult>
func emulatorsListHandler(c echo.Context) error {
	cfg, err := getEmulatorConfig()
	if err != nil {
		return emulatorError(c, err)
	}
	result, err := emulatorListFn(cfg)
	if err != nil {
		return emulatorError(c, err)
	}
	master := clusterMasterFrom(c)
	if master != nil && c.QueryParam("scope") != "local" {
		for _, slaveID := range master.SlaveIDs() {
			var remote emulator.ListResult
			ctx, cancel := context.WithTimeout(c.Request().Context(), 5*time.Second)
			err := master.GetJSON(ctx, slaveID, "/api/v1/emulators?scope=local", &remote)
			cancel()
			if err != nil {
				continue
			}
			slaveName := master.SlaveDisplayName(slaveID)
			if slaveName == "" {
				slaveName = slaveID
			}
			for _, emu := range remote.Emulators {
				markRemoteEmulator(&emu, slaveID, slaveName)
				result.Emulators = append(result.Emulators, emu)
			}
			result.Nodes = append(result.Nodes, emulator.Node{
				SlaveID:            slaveID,
				Name:               slaveName,
				AndroidReady:       remote.AndroidReady,
				AndroidCreateReady: remote.AndroidCreateReady,
				IOSReady:           remote.IOSReady,
				Options:            remote.Options,
				Android:            remote.Android,
				IOS:                remote.IOS,
			})
		}
		sort.SliceStable(result.Emulators, func(i, j int) bool {
			if result.Emulators[i].Platform != result.Emulators[j].Platform {
				return result.Emulators[i].Platform < result.Emulators[j].Platform
			}
			if result.Emulators[i].Name != result.Emulators[j].Name {
				return strings.ToLower(result.Emulators[i].Name) < strings.ToLower(result.Emulators[j].Name)
			}
			return result.Emulators[i].ID < result.Emulators[j].ID
		})
	}
	return c.JSONPretty(http.StatusOK, APIResponse{
		Code:    0,
		Message: "ok",
		Data:    result,
	}, "  ")
}

// Creates an Android AVD or an iOS simulator. Names allow letters, numbers,
// '.', '_' and '-', must start with a letter or number, and must be unique.
// With slave_id the emulator is created on that cluster slave; otherwise it
// is created locally and refused once the node capacity is reached. Creation
// is serialized per node with about a 5-second cooldown between attempts to
// limit disk I/O.
//
// Request: JSON emulator.CreateRequest
// Response: APIResponse<emulator.Emulator>
func emulatorCreateHandler(c echo.Context) error {
	var req emulator.CreateRequest
	if err := c.Bind(&req); err != nil {
		return emulatorError(c, &emulator.ValidationError{Message: "invalid request body: " + err.Error()})
	}
	cfg, err := getEmulatorConfig()
	if err != nil {
		return emulatorError(c, err)
	}
	if slaveID := strings.TrimSpace(req.SlaveID); slaveID != "" {
		master := clusterMasterFrom(c)
		if master == nil || master.SlaveDisplayName(slaveID) == "" {
			return emulatorError(c, &emulator.ValidationError{Message: "unknown cluster slave: " + slaveID})
		}
		req.SlaveID = ""
		var created emulator.Emulator
		ctx, cancel := context.WithTimeout(c.Request().Context(), 30*time.Minute)
		err := master.DoJSON(ctx, slaveID, http.MethodPost, "/api/v1/emulators", req, &created)
		cancel()
		if err != nil {
			return emulatorSlaveError(c, err)
		}
		slaveName := master.SlaveDisplayName(slaveID)
		if slaveName == "" {
			slaveName = slaveID
		}
		markRemoteEmulator(&created, slaveID, slaveName)
		return c.JSONPretty(http.StatusCreated, APIResponse{
			Code:    0,
			Message: "ok",
			Data:    created,
		}, "  ")
	}
	created, err := emulatorCreateFn(cfg, req)
	if err != nil {
		return emulatorError(c, err)
	}
	return c.JSONPretty(http.StatusCreated, APIResponse{
		Code:    0,
		Message: "ok",
		Data:    created,
	}, "  ")
}

// Starts an emulator. Android emulators start headlessly from the clean
// snapshot with -read-only, -no-window, -no-audio and -gpu host so the browser
// can control them without a local window. A global r-<slave>-<id> is
// forwarded to that cluster slave.
//
// Request: none
// Response: APIResponse<emulator.Emulator>
func emulatorStartHandler(c echo.Context) error {
	return emulatorLifecycleHandler(c, http.MethodPost, "start", emulatorStartFn)
}

// Stops a running emulator. Stopping a stopped emulator is a no-op. Remote
// emulators are forwarded to their cluster slave.
//
// Request: none
// Response: APIResponse<emulator.Emulator>
func emulatorStopHandler(c echo.Context) error {
	return emulatorLifecycleHandler(c, http.MethodPost, "stop", emulatorStopFn)
}

// Resets an emulator to a clean state. Android emulators are stopped and
// started again from the clean snapshot (a stopped one is started from the
// clean snapshot). iOS simulators are shut down, erased with simctl erase and
// booted fresh, which clears all simulator data. vphone machines are destroyed
// and recreated with the same name, which can take a long time. Remote
// emulators are forwarded to their cluster slave.
//
// Request: none
// Response: APIResponse<emulator.Emulator>
func emulatorResetHandler(c echo.Context) error {
	return emulatorLifecycleHandler(c, http.MethodPost, "reset", emulatorResetFn)
}

// Deletes an emulator. Android AVDs must be stopped before deletion; iOS
// simulators are shut down first. Remote emulators are forwarded to their
// cluster slave.
//
// Request: none
// Response: APIResponse<{id: string = "a-Pixel_7_API_34"}>
func emulatorDeleteHandler(c echo.Context) error {
	id := c.Param("id")
	master := clusterMasterFrom(c)
	if slaveID, localID, ok := remoteEmulatorTarget(master, id); ok {
		var ignored struct {
			ID string `json:"id"`
		}
		ctx, cancel := context.WithTimeout(c.Request().Context(), 2*time.Minute)
		err := master.DoJSON(ctx, slaveID, http.MethodDelete, "/api/v1/emulators/"+url.PathEscape(localID), nil, &ignored)
		cancel()
		if err != nil {
			return emulatorSlaveError(c, err)
		}
		return c.JSONPretty(http.StatusOK, APIResponse{
			Code:    0,
			Message: "ok",
			Data:    map[string]string{"id": id},
		}, "  ")
	}
	cfg, err := getEmulatorConfig()
	if err != nil {
		return emulatorError(c, err)
	}
	if err := emulatorDeleteFn(cfg, id); err != nil {
		return emulatorError(c, err)
	}
	return c.JSONPretty(http.StatusOK, APIResponse{
		Code:    0,
		Message: "ok",
		Data:    map[string]string{"id": id},
	}, "  ")
}

type emulatorLifecycleFunc func(emulator.Config, string) (emulator.Emulator, error)

func emulatorLifecycleHandler(c echo.Context, method, action string, local emulatorLifecycleFunc) error {
	id := c.Param("id")
	master := clusterMasterFrom(c)
	if slaveID, localID, ok := remoteEmulatorTarget(master, id); ok {
		var result emulator.Emulator
		ctx, cancel := context.WithTimeout(c.Request().Context(), 30*time.Minute)
		path := "/api/v1/emulators/" + url.PathEscape(localID) + "/" + action
		err := master.DoJSON(ctx, slaveID, method, path, nil, &result)
		cancel()
		if err != nil {
			return emulatorSlaveError(c, err)
		}
		slaveName := master.SlaveDisplayName(slaveID)
		if slaveName == "" {
			slaveName = slaveID
		}
		markRemoteEmulator(&result, slaveID, slaveName)
		return c.JSONPretty(http.StatusOK, APIResponse{
			Code:    0,
			Message: "ok",
			Data:    result,
		}, "  ")
	}
	cfg, err := getEmulatorConfig()
	if err != nil {
		return emulatorError(c, err)
	}
	result, err := local(cfg, id)
	if err != nil {
		return emulatorError(c, err)
	}
	return c.JSONPretty(http.StatusOK, APIResponse{
		Code:    0,
		Message: "ok",
		Data:    result,
	}, "  ")
}

func remoteEmulatorTarget(master *cluster.Master, id string) (slaveID, localID string, ok bool) {
	if master == nil || !strings.HasPrefix(id, "r-") {
		return "", "", false
	}
	return cluster.ParseGlobalDeviceID(id)
}

func markRemoteEmulator(emu *emulator.Emulator, slaveID, slaveName string) {
	emu.ID = cluster.GlobalDeviceID(slaveID, emu.ID)
	if emu.DeviceID != "" {
		emu.DeviceID = cluster.GlobalDeviceID(slaveID, emu.DeviceID)
	}
	emu.SlaveID = slaveID
	emu.SlaveName = slaveName
	emu.Remote = true
}

func emulatorSlaveError(c echo.Context, err error) error {
	var apiErr *cluster.SlaveAPIError
	if errors.As(err, &apiErr) {
		status := apiErr.Status
		if status < 400 || status > 599 {
			status = http.StatusBadGateway
		}
		message := apiErr.Message
		if message == "" {
			message = http.StatusText(status)
		}
		if status == http.StatusUnauthorized || status == http.StatusForbidden {
			// Do not surface a slave authentication failure as a 401 to the
			// master's browser client; that would clear the local session.
			return c.JSONPretty(http.StatusBadGateway, APIResponse{
				Code:    http.StatusBadGateway,
				Message: "slave request failed: " + message,
			}, "  ")
		}
		return c.JSONPretty(status, APIResponse{
			Code:    status,
			Message: message,
		}, "  ")
	}
	return c.JSONPretty(http.StatusBadGateway, APIResponse{
		Code:    http.StatusBadGateway,
		Message: "slave request failed: " + err.Error(),
	}, "  ")
}

// emulatorAuthMiddleware guards emulator listing and lifecycle operations with
// the management session, an admin API token, or traffic authenticated by the
// cluster tunnel. Tool path configuration writes use managementAuthMiddleware
// instead so an API token cannot change executable paths.
func emulatorAuthMiddleware(config ServerConfig) echo.MiddlewareFunc {
	if config.DisablePluginAuth {
		return func(next echo.HandlerFunc) echo.HandlerFunc { return next }
	}
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			authHeader := c.Request().Header.Get(echo.HeaderAuthorization)
			token := strings.TrimSpace(strings.TrimPrefix(authHeader, "Bearer "))
			if globalSessionManager.valid(token) {
				return next(c)
			}
			if cluster.IsTunnelRequest(c.Request().Context()) {
				return next(c)
			}
			if identity, ok := identityFrom(c); ok && identity.TokenRole == TokenRoleAdmin {
				return next(c)
			}
			return c.JSONPretty(http.StatusUnauthorized, APIResponse{
				Code:    401,
				Message: "unauthorized: valid management session required",
			}, "  ")
		}
	}
}

func emulatorError(c echo.Context, err error) error {
	status := http.StatusInternalServerError
	code := 500
	var validationErr *emulator.ValidationError
	var conflictErr *emulator.ConflictError
	var notFoundErr *emulator.NotFoundError
	switch {
	case errors.As(err, &validationErr):
		status, code = http.StatusBadRequest, 400
	case errors.As(err, &conflictErr):
		status, code = http.StatusConflict, 409
	case errors.As(err, &notFoundErr):
		status, code = http.StatusNotFound, 404
	}
	return c.JSONPretty(status, APIResponse{
		Code:    code,
		Message: err.Error(),
	}, "  ")
}
