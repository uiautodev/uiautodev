package webserver

import (
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/labstack/echo/v4"

	"github.com/uiautodev/uiautodev/webserver/device"
)

const (
	harmonyWirelessConnectTimeout = 35 * time.Second
	harmonyWirelessListTimeout    = 5 * time.Second
	harmonyWirelessReconnectEvery = 30 * time.Second
)

var (
	harmonyListTargets        = device.ListHarmonyTargets
	harmonyConnectWireless    = device.ConnectHarmonyWireless
	harmonyDisconnectWireless = device.DisconnectHarmonyWireless
)

// HarmonyWirelessTarget is a persisted HarmonyOS wireless debugging endpoint.
type HarmonyWirelessTarget struct {
	Address string `json:"address" example:"192.168.1.100:5555"`
}

// HarmonyWirelessConfig persists HarmonyOS wireless debugging targets that
// should be reconnected automatically.
type HarmonyWirelessConfig struct {
	Targets []HarmonyWirelessTarget `json:"targets,omitempty"`
}

// HarmonyWirelessConnectRequest is the body of POST /api/v1/harmony/wireless.
type HarmonyWirelessConnectRequest struct {
	Address string `json:"address" example:"192.168.1.100:5555"`
}

// HarmonyWirelessTargetState is a saved target with its current hdc status.
type HarmonyWirelessTargetState struct {
	Address   string `json:"address" example:"192.168.1.100:5555"`
	Connected bool   `json:"connected" example:"true"`
}

// allowHarmonyWirelessWrite rejects read-only observer callers from changing
// the shared HarmonyOS wireless configuration or reconnecting devices.
// Anonymous callers stay governed by the global require_identity setting.
func allowHarmonyWirelessWrite(c echo.Context) bool {
	cfg := getAccessConfig()
	identity, ok := identityFrom(c)
	if !ok {
		if cfg.Auth.RequireIdentity {
			_ = c.JSONPretty(http.StatusUnauthorized, APIResponse{
				Code:    401,
				Message: "identity required",
			}, "  ")
			return false
		}
		return true
	}
	if identity.Anonymous && cfg.Auth.RequireIdentity {
		_ = c.JSONPretty(http.StatusUnauthorized, APIResponse{
			Code:    401,
			Message: "identity required",
		}, "  ")
		return false
	}
	if isObserverIdentity(&identity.Identity) {
		_ = c.JSONPretty(http.StatusForbidden, APIResponse{
			Code:    http.StatusForbidden,
			Message: "observer role is read-only",
		}, "  ")
		return false
	}
	return true
}

func getHarmonyWirelessTargets() ([]HarmonyWirelessTarget, error) {
	cfg, err := loadConfig()
	if err != nil {
		return nil, err
	}
	if cfg.HarmonyWireless == nil {
		return []HarmonyWirelessTarget{}, nil
	}
	return append([]HarmonyWirelessTarget(nil), cfg.HarmonyWireless.Targets...), nil
}

func addHarmonyWirelessTarget(address string) error {
	return mutateConfigIfChanged(func(cfg *appConfig) bool {
		if cfg.HarmonyWireless == nil {
			cfg.HarmonyWireless = &HarmonyWirelessConfig{}
		}
		for _, target := range cfg.HarmonyWireless.Targets {
			if target.Address == address {
				return false
			}
		}
		cfg.HarmonyWireless.Targets = append(cfg.HarmonyWireless.Targets, HarmonyWirelessTarget{Address: address})
		return true
	})
}

func removeHarmonyWirelessTarget(address string) error {
	return mutateConfigIfChanged(func(cfg *appConfig) bool {
		if cfg.HarmonyWireless == nil {
			return false
		}
		targets := cfg.HarmonyWireless.Targets[:0]
		for _, target := range cfg.HarmonyWireless.Targets {
			if target.Address != address {
				targets = append(targets, target)
			}
		}
		if len(targets) == len(cfg.HarmonyWireless.Targets) {
			return false
		}
		cfg.HarmonyWireless.Targets = targets
		return true
	})
}

// Lists saved HarmonyOS wireless debugging targets and whether each is
// currently connected in hdc.
//
// Request: none
// Response: APIResponse{data: {targets: []HarmonyWirelessTargetState}}
func harmonyWirelessListHandler(c echo.Context) error {
	saved, err := getHarmonyWirelessTargets()
	if err != nil {
		return c.JSONPretty(http.StatusInternalServerError, APIResponse{
			Code:    500,
			Message: "failed to load harmony wireless targets: " + err.Error(),
		}, "  ")
	}

	connected := map[string]bool{}
	if len(saved) > 0 {
		ctx, cancel := context.WithTimeout(c.Request().Context(), harmonyWirelessListTimeout)
		targets, listErr := harmonyListTargets(ctx)
		cancel()
		if listErr != nil {
			slog.Debug("failed to list hdc targets", "error", listErr)
		} else {
			for _, target := range targets {
				connected[strings.TrimSpace(target)] = true
			}
		}
	}

	states := make([]HarmonyWirelessTargetState, 0, len(saved))
	for _, target := range saved {
		states = append(states, HarmonyWirelessTargetState{
			Address:   target.Address,
			Connected: connected[target.Address],
		})
	}
	return c.JSONPretty(http.StatusOK, APIResponse{
		Code:    0,
		Message: "ok",
		Data: map[string]any{
			"targets": states,
		},
	}, "  ")
}

// Connects a HarmonyOS device over the network with hdc tconn and remembers
// the address for automatic reconnect after server restarts.
//
// Request: JSON HarmonyWirelessConnectRequest
// Response: APIResponse<HarmonyWirelessTargetState>
func harmonyWirelessConnectHandler(c echo.Context) error {
	if !allowHarmonyWirelessWrite(c) {
		return nil
	}
	var req HarmonyWirelessConnectRequest
	if err := c.Bind(&req); err != nil {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{
			Code:    400,
			Message: "invalid request body: " + err.Error(),
		}, "  ")
	}
	address, err := device.NormalizeHarmonyWirelessAddress(req.Address)
	if err != nil {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{
			Code:    400,
			Message: err.Error(),
		}, "  ")
	}

	ctx, cancel := context.WithTimeout(c.Request().Context(), harmonyWirelessConnectTimeout)
	_, err = harmonyConnectWireless(ctx, address)
	cancel()
	if err != nil {
		return c.JSONPretty(http.StatusInternalServerError, APIResponse{
			Code:    500,
			Message: "failed to connect harmony device: " + err.Error(),
		}, "  ")
	}
	if err := addHarmonyWirelessTarget(address); err != nil {
		return c.JSONPretty(http.StatusInternalServerError, APIResponse{
			Code:    500,
			Message: "failed to save harmony wireless target: " + err.Error(),
		}, "  ")
	}
	notifyDeviceChange(device.HarmonyOS.String())
	return c.JSONPretty(http.StatusOK, APIResponse{
		Code:    0,
		Message: "ok",
		Data: HarmonyWirelessTargetState{
			Address:   address,
			Connected: true,
		},
	}, "  ")
}

// Disconnects a saved HarmonyOS wireless target and removes it from automatic
// reconnect. The saved address is removed even if hdc is currently unavailable.
//
// Request: none
// Response: APIResponse{code, message}
func harmonyWirelessDisconnectHandler(c echo.Context) error {
	if !allowHarmonyWirelessWrite(c) {
		return nil
	}
	raw, err := url.PathUnescape(c.Param("address"))
	if err != nil {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{
			Code:    400,
			Message: "invalid address: " + err.Error(),
		}, "  ")
	}
	address, err := device.NormalizeHarmonyWirelessAddress(raw)
	if err != nil {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{
			Code:    400,
			Message: err.Error(),
		}, "  ")
	}

	ctx, cancel := context.WithTimeout(c.Request().Context(), harmonyWirelessConnectTimeout)
	_, disconnectErr := harmonyDisconnectWireless(ctx, address)
	cancel()
	if disconnectErr != nil {
		slog.Warn("failed to disconnect harmony wireless target", "address", address, "error", disconnectErr)
	}
	if err := removeHarmonyWirelessTarget(address); err != nil {
		return c.JSONPretty(http.StatusInternalServerError, APIResponse{
			Code:    500,
			Message: "failed to remove harmony wireless target: " + err.Error(),
		}, "  ")
	}
	notifyDeviceChange(device.HarmonyOS.String())
	return c.JSONPretty(http.StatusOK, APIResponse{
		Code:    0,
		Message: "ok",
	}, "  ")
}

// StartHarmonyWirelessReconnect reconnects saved HarmonyOS wireless targets in
// the background, both at startup and periodically if hdc drops them.
func StartHarmonyWirelessReconnect() {
	go func() {
		reconnectHarmonyWirelessTargets(context.Background())
		ticker := time.NewTicker(harmonyWirelessReconnectEvery)
		defer ticker.Stop()
		for range ticker.C {
			reconnectHarmonyWirelessTargets(context.Background())
		}
	}()
}

func reconnectHarmonyWirelessTargets(ctx context.Context) {
	saved, err := getHarmonyWirelessTargets()
	if err != nil {
		slog.Warn("failed to load harmony wireless targets", "error", err)
		return
	}
	if len(saved) == 0 {
		return
	}

	listCtx, cancel := context.WithTimeout(ctx, harmonyWirelessListTimeout)
	targets, err := harmonyListTargets(listCtx)
	cancel()
	if err != nil {
		slog.Debug("skipping harmony wireless reconnect: failed to list hdc targets", "error", err)
		return
	}
	connected := make(map[string]bool, len(targets))
	for _, target := range targets {
		connected[strings.TrimSpace(target)] = true
	}

	for _, target := range saved {
		if connected[target.Address] {
			continue
		}
		connectCtx, cancel := context.WithTimeout(ctx, harmonyWirelessConnectTimeout)
		_, err := harmonyConnectWireless(connectCtx, target.Address)
		cancel()
		if err != nil {
			slog.Debug("harmony wireless reconnect failed", "address", target.Address, "error", err)
			continue
		}
		slog.Info("harmony wireless target reconnected", "address", target.Address)
		notifyDeviceChange(device.HarmonyOS.String())
	}
}
