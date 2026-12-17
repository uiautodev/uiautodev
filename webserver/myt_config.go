package webserver

import (
	"log/slog"
	"net/http"

	"github.com/labstack/echo/v4"

	"github.com/uiautodev/uiautodev/webserver/device"
)

// getMYTConfig returns the persisted MYT host configuration. A missing section
// yields an empty host list and auto discovery disabled.
func getMYTConfig() (MYTConfig, error) {
	cfg, err := loadConfig()
	if err != nil {
		return MYTConfig{}, err
	}
	if cfg.MyT == nil {
		return MYTConfig{Hosts: []MYTHost{}, AutoDiscover: false}, nil
	}
	out := MYTConfig{
		Hosts:        append([]MYTHost(nil), cfg.MyT.Hosts...),
		AutoDiscover: cfg.MyT.AutoDiscover,
	}
	if out.Hosts == nil {
		out.Hosts = []MYTHost{}
	}
	return out, nil
}

// updateMYTConfig persists the MYT host configuration.
func updateMYTConfig(cfg MYTConfig) error {
	copyCfg := cfg
	copyCfg.Hosts = append([]MYTHost(nil), cfg.Hosts...)
	if copyCfg.Hosts == nil {
		copyCfg.Hosts = []MYTHost{}
	}
	return mutateConfig(func(app *appConfig) {
		app.MyT = &copyCfg
	})
}

// normalizeMYTConfig validates and deduplicates host IPv4 addresses.
func normalizeMYTConfig(cfg MYTConfig) (MYTConfig, error) {
	out := MYTConfig{AutoDiscover: cfg.AutoDiscover, Hosts: make([]MYTHost, 0, len(cfg.Hosts))}
	seen := make(map[string]bool, len(cfg.Hosts))
	for _, host := range cfg.Hosts {
		ip, err := device.NormalizeMYTHostIP(host.IP)
		if err != nil {
			return MYTConfig{}, err
		}
		if seen[ip] {
			continue
		}
		seen[ip] = true
		out.Hosts = append(out.Hosts, MYTHost{IP: ip})
	}
	return out, nil
}

func applyMYTConfig(cfg MYTConfig) error {
	hosts := make([]string, 0, len(cfg.Hosts))
	for _, host := range cfg.Hosts {
		hosts = append(hosts, host.IP)
	}
	return device.ConfigureMYT(hosts, cfg.AutoDiscover)
}

func applyMYTConfigFromDisk() {
	cfg, err := getMYTConfig()
	if err != nil {
		slog.Warn("failed to load MYT config", "error", err)
		return
	}
	if err := applyMYTConfig(cfg); err != nil {
		slog.Warn("failed to apply MYT config", "error", err)
	}
}

// Returns the MYT host configuration.
//
// Request: none
// Response: APIResponse<MYTConfig>
func mytConfigGetHandler(c echo.Context) error {
	cfg, err := getMYTConfig()
	if err != nil {
		return c.JSONPretty(http.StatusInternalServerError, APIResponse{
			Code:    500,
			Message: "failed to load myt config: " + err.Error(),
		}, "  ")
	}
	return c.JSONPretty(http.StatusOK, APIResponse{
		Code:    0,
		Message: "ok",
		Data:    cfg,
	}, "  ")
}

// Saves the MYT host configuration. Hosts must be IPv4 addresses.
//
// Request: JSON MYTConfig
// Response: APIResponse<MYTConfig>
func mytConfigPutHandler(c echo.Context) error {
	var req MYTConfig
	if err := c.Bind(&req); err != nil {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{
			Code:    400,
			Message: "invalid request body: " + err.Error(),
		}, "  ")
	}
	normalized, err := normalizeMYTConfig(req)
	if err != nil {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{
			Code:    400,
			Message: "invalid myt config: " + err.Error(),
		}, "  ")
	}
	if err := updateMYTConfig(normalized); err != nil {
		return c.JSONPretty(http.StatusInternalServerError, APIResponse{
			Code:    500,
			Message: "failed to save myt config: " + err.Error(),
		}, "  ")
	}
	if err := applyMYTConfig(normalized); err != nil {
		slog.Warn("failed to apply MYT config", "error", err)
	}
	return c.JSONPretty(http.StatusOK, APIResponse{
		Code:    0,
		Message: "ok",
		Data:    normalized,
	}, "  ")
}
