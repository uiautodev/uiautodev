package webserver

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"path/filepath"
	"sync"
	"time"

	"github.com/uiautodev/uiautodev/internal/update"
	"github.com/uiautodev/uiautodev/version"
	"github.com/uiautodev/uiautodev/webserver/cluster"

	"github.com/labstack/echo/v4"
)

// updateManifestURL is the stable entry point for release metadata. Tests
// replace it with a stub server.
var updateManifestURL = "https://dl.uiauto.dev/updates/latest.json"

// updateBaseURL is where versioned release directories live.
var updateBaseURL = "https://dl.uiauto.dev"

var (
	updateClientMu sync.Mutex
	updateClient   *update.Client
	updateApplyMu  sync.Mutex
)

func configureUpdateClient(config ServerConfig) {
	updateClientMu.Lock()
	defer updateClientMu.Unlock()
	updateClient = update.New(update.Options{
		ManifestURL: updateManifestURL,
		BaseURL:     updateBaseURL,
		DataDir:     filepath.Join(GetUserConfigDir(), "updates"),
		Desktop:     config.Audience == AudienceDesktop,
		Quit:        config.Quit,
	})
}

func currentUpdateClient() (*update.Client, error) {
	updateClientMu.Lock()
	defer updateClientMu.Unlock()
	if updateClient == nil {
		return nil, errors.New("updater is not configured")
	}
	return updateClient, nil
}

// CheckForUpdate exposes the configured updater to the native menu.
func CheckForUpdate(ctx context.Context) (update.Info, error) {
	client, err := currentUpdateClient()
	if err != nil {
		return update.Info{}, err
	}
	return client.Check(ctx, version.Version)
}

// setUpdateClient is used by tests to inject a client with a stub manifest URL.
func setUpdateClient(client *update.Client) {
	updateClientMu.Lock()
	defer updateClientMu.Unlock()
	updateClient = client
}

// StartUpdate starts a background install for the given update info. It is
// shared by the HTTP handler and the native menu dialog.
func StartUpdate(info update.Info) error {
	client, err := currentUpdateClient()
	if err != nil {
		return err
	}
	if !info.Desktop {
		return errors.New("in-app updates are only available in the desktop app")
	}
	if !info.Available {
		return errors.New("already up to date")
	}
	if !updateApplyMu.TryLock() {
		return errors.New("an update is already in progress")
	}
	client.ResetProgress()
	go func() {
		defer updateApplyMu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
		defer cancel()
		result, err := client.Apply(ctx, info)
		if err != nil {
			slog.Error("apply update failed", "error", err)
			return
		}
		slog.Info("update installed", "version", info.Latest, "path", result.Path)
		time.Sleep(1200 * time.Millisecond)
		if err := client.Restart(); err != nil {
			slog.Error("restart after update failed", "error", err)
		}
	}()
	return nil
}

// Checks the release service for a newer version.
//
// Request: none
// Response: APIResponse<update.Info>
func updateInfoHandler() echo.HandlerFunc {
	return func(c echo.Context) error {
		client, err := currentUpdateClient()
		if err != nil {
			return updateError(c, http.StatusInternalServerError, err)
		}
		info, err := client.Check(c.Request().Context(), version.Version)
		if err != nil {
			return updateError(c, http.StatusBadGateway, err)
		}
		return c.JSONPretty(http.StatusOK, APIResponse{Code: 0, Message: "ok", Data: info}, "  ")
	}
}

// Lists the release notes for every version between the running version and
// the latest release.
//
// Request: none
// Response: APIResponse<update.ReleaseList>
func updateReleasesHandler() echo.HandlerFunc {
	return func(c echo.Context) error {
		client, err := currentUpdateClient()
		if err != nil {
			return updateError(c, http.StatusInternalServerError, err)
		}
		releases, err := client.Releases(c.Request().Context(), version.Version)
		if err != nil {
			return updateError(c, http.StatusBadGateway, err)
		}
		return c.JSONPretty(http.StatusOK, APIResponse{Code: 0, Message: "ok", Data: releases}, "  ")
	}
}

// Starts downloading and installing the latest update.
//
// Request: none
// Response: APIResponse<{version: string = "1.2.4"}>
func updateApplyHandler() echo.HandlerFunc {
	return func(c echo.Context) error {
		client, err := currentUpdateClient()
		if err != nil {
			return updateError(c, http.StatusInternalServerError, err)
		}
		info, err := client.Check(c.Request().Context(), version.Version)
		if err != nil {
			return updateError(c, http.StatusBadGateway, err)
		}
		if err := StartUpdate(info); err != nil {
			return updateError(c, http.StatusConflict, err)
		}
		return c.JSONPretty(http.StatusAccepted, APIResponse{
			Code:    0,
			Message: "update started",
			Data:    map[string]any{"version": info.Latest},
		}, "  ")
	}
}

// Returns the progress of an update in flight.
//
// Request: none
// Response: APIResponse<update.Progress>
func updateStatusHandler() echo.HandlerFunc {
	return func(c echo.Context) error {
		client, err := currentUpdateClient()
		if err != nil {
			return updateError(c, http.StatusInternalServerError, err)
		}
		return c.JSONPretty(http.StatusOK, APIResponse{Code: 0, Message: "ok", Data: client.Progress()}, "  ")
	}
}

// Asks the server process to exit so a supervisor can start it again.
//
// Request: none
// Response: APIResponse<{status: string = "quitting"}>
//
// The dashboard cannot update a standalone server in place. Quitting lets the
// supervisor (for example `supervisor` running `npx uiautodev`) start the
// process again, which downloads the latest release. The handler answers
// before quitting so the caller sees the 202 instead of a dropped connection.
func serverQuitHandler(config ServerConfig) echo.HandlerFunc {
	return func(c echo.Context) error {
		if config.Audience != AudienceServer || config.Quit == nil {
			return updateError(c, http.StatusConflict, errors.New("quit is only available on the standalone server"))
		}
		scheduleQuit(config.Quit)
		return c.JSONPretty(http.StatusAccepted, acceptedQuitResponse("quitting", "quitting"), "  ")
	}
}

// Quits this node so a supervisor can restart it on the latest release. Unlike
// /api/v1/server/quit, which requires a management session, this endpoint is
// meant for the upstream master: tunnel requests are already authenticated by
// the slave token, while direct-mode masters must authenticate with an
// admin-role named API token. Login sessions (JWT/Basic Auth), persisted user
// tokens and user/observer API tokens are refused because restarting the
// process is a management-level action.
//
// Request: none
// Response: APIResponse<{status: string = "upgrading"}>
func clusterUpgradeHandler(config ServerConfig) echo.HandlerFunc {
	return func(c echo.Context) error {
		if config.Audience != AudienceServer || config.Quit == nil {
			return updateError(c, http.StatusConflict, errors.New("upgrade is only available on the standalone server"))
		}
		if !clusterUpgradeAuthorized(c) {
			return updateError(c, http.StatusForbidden, errors.New("cluster authentication required"))
		}
		scheduleQuit(config.Quit)
		return c.JSONPretty(http.StatusAccepted, acceptedQuitResponse("upgrade requested", "upgrading"), "  ")
	}
}

// scheduleQuit runs quit after the response has time to reach the caller so the
// listener does not close before Echo writes it.
func scheduleQuit(quit func()) {
	go func() {
		time.Sleep(200 * time.Millisecond)
		quit()
	}()
}

func acceptedQuitResponse(message, status string) APIResponse {
	return APIResponse{
		Code:    0,
		Message: message,
		Data:    map[string]any{"status": status},
	}
}

func clusterUpgradeAuthorized(c echo.Context) bool {
	if cluster.IsTunnelRequest(c.Request().Context()) {
		return true
	}
	identity, ok := identityFrom(c)
	if !ok || identity.Anonymous {
		return false
	}
	// Direct-mode masters use a named admin API token. Login sessions
	// (including Basic Auth users) and persisted per-user tokens are ordinary
	// device credentials and must not be able to stop the process; named
	// tokens are issued through the management API.
	if identity.Source != AuthSourceToken || identity.UserToken != "" {
		return false
	}
	return identity.TokenRole == TokenRoleAdmin
}

func updateError(c echo.Context, status int, err error) error {
	return c.JSONPretty(status, APIResponse{Code: status, Message: err.Error()}, "  ")
}
