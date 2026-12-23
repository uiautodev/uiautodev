package webserver

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/labstack/echo/v4"

	"github.com/uiautodev/uiautodev/webserver/emulator"
)

// Package-level indirection keeps handler tests independent from the real
// Android SDK / simctl on the test machine.
var (
	emulatorListFn   = emulator.List
	emulatorCreateFn = emulator.Create
	emulatorStartFn  = emulator.Start
	emulatorStopFn   = emulator.Stop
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

func emulatorConfigView(cfg emulator.Config) emulator.ConfigView {
	effective, status, images := emulator.Resolve(cfg)
	return emulator.ConfigView{
		Config:              effective,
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
	if err := updateEmulatorConfig(req); err != nil {
		slog.Error("failed to save emulator config", "error", err)
		return emulatorError(c, err)
	}
	return c.JSONPretty(http.StatusOK, APIResponse{
		Code:    0,
		Message: "ok",
		Data:    emulatorConfigView(req),
	}, "  ")
}

// Lists Android AVDs and iOS simulators with running state and create options.
//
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
	return c.JSONPretty(http.StatusOK, APIResponse{
		Code:    0,
		Message: "ok",
		Data:    result,
	}, "  ")
}

// Creates an Android AVD or an iOS simulator. Names allow letters, numbers,
// '.', '_' and '-', must start with a letter or number, and must be unique.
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
// can control them without a local window.
//
// Request: none
// Params: path id: string "Emulator ID (a-<AVD> or i-<UDID>)."
// Response: APIResponse<emulator.Emulator>
func emulatorStartHandler(c echo.Context) error {
	cfg, err := getEmulatorConfig()
	if err != nil {
		return emulatorError(c, err)
	}
	started, err := emulatorStartFn(cfg, c.Param("id"))
	if err != nil {
		return emulatorError(c, err)
	}
	return c.JSONPretty(http.StatusOK, APIResponse{
		Code:    0,
		Message: "ok",
		Data:    started,
	}, "  ")
}

// Stops a running emulator. Stopping a stopped emulator is a no-op.
//
// Request: none
// Params: path id: string "Emulator ID (a-<AVD> or i-<UDID>)."
// Response: APIResponse<emulator.Emulator>
func emulatorStopHandler(c echo.Context) error {
	cfg, err := getEmulatorConfig()
	if err != nil {
		return emulatorError(c, err)
	}
	stopped, err := emulatorStopFn(cfg, c.Param("id"))
	if err != nil {
		return emulatorError(c, err)
	}
	return c.JSONPretty(http.StatusOK, APIResponse{
		Code:    0,
		Message: "ok",
		Data:    stopped,
	}, "  ")
}

// Deletes an emulator. Android AVDs must be stopped before deletion; iOS
// simulators are shut down first.
//
// Request: none
// Params: path id: string "Emulator ID (a-<AVD> or i-<UDID>)."
// Response: APIResponse<{id: string = "a-Pixel_7_API_34"}>
func emulatorDeleteHandler(c echo.Context) error {
	cfg, err := getEmulatorConfig()
	if err != nil {
		return emulatorError(c, err)
	}
	id := c.Param("id")
	if err := emulatorDeleteFn(cfg, id); err != nil {
		return emulatorError(c, err)
	}
	return c.JSONPretty(http.StatusOK, APIResponse{
		Code:    0,
		Message: "ok",
		Data:    map[string]string{"id": id},
	}, "  ")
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
