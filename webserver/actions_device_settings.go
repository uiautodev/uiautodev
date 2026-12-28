package webserver

import (
	"errors"
	"net/http"

	"github.com/labstack/echo/v4"

	"github.com/uiautodev/uiautodev/webserver/device"
)

// DeviceSettingsPatchRequest updates any subset of the device's system
// language, country and timezone.
type DeviceSettingsPatchRequest struct {
	Language *string `json:"language,omitempty" example:"zh-CN"`
	Country  *string `json:"country,omitempty" example:"CN"`
	Timezone *string `json:"timezone,omitempty" example:"Asia/Shanghai"`
}

// Returns the device's current system language.
//
// Request: none
// Response: APIResponse<device.DeviceSettingsState>
//
// Only Android emulators, Huawei CPH cloudphones and iOS simulators support
// device settings; other devices return 400.
func deviceSettingsGetHandler(c echo.Context) error {
	deviceID := c.Param("device_id")
	if len(deviceID) < 2 {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: "invalid device id"}, "  ")
	}
	dev, err := device.NewDevice(deviceID)
	if err != nil {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: "invalid device: " + err.Error()}, "  ")
	}
	settings, ok := dev.Device.(device.DeviceSettings)
	if !ok {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: device.ErrSettingsUnsupported.Error()}, "  ")
	}
	language, err := settings.GetLanguage()
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, device.ErrSettingsUnsupported) {
			status = http.StatusBadRequest
		}
		return c.JSONPretty(status, APIResponse{Code: status, Message: "failed to read language: " + err.Error()}, "  ")
	}
	return c.JSONPretty(http.StatusOK, APIResponse{Code: 0, Message: "ok", Data: device.DeviceSettingsState{Language: language}}, "  ")
}

// Updates the device's system language, country and/or timezone.
//
// Request: JSON DeviceSettingsPatchRequest
// Response: APIResponse<DeviceSettingsPatchRequest>
//
// Only provided fields are applied. Language is a BCP-47 tag such as zh-CN,
// country is an ISO 3166-1 alpha-2 code such as CN, and timezone is an IANA
// name such as Asia/Shanghai. Some devices require restarting apps or the
// device for changes to take effect. Huawei CPH cloudphones support language
// only; country and timezone stay emulator-only.
func deviceSettingsPatchHandler(c echo.Context) error {
	deviceID := c.Param("device_id")
	if len(deviceID) < 2 {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: "invalid device id"}, "  ")
	}
	var req DeviceSettingsPatchRequest
	if err := c.Bind(&req); err != nil {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: "invalid request body: " + err.Error()}, "  ")
	}
	if req.Language == nil && req.Country == nil && req.Timezone == nil {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: "at least one of language, country or timezone is required"}, "  ")
	}

	var language, country, timezone string
	var err error
	if req.Language != nil {
		if language, err = device.NormalizeLanguage(*req.Language); err != nil {
			return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: err.Error()}, "  ")
		}
	}
	if req.Country != nil {
		if country, err = device.NormalizeCountry(*req.Country); err != nil {
			return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: err.Error()}, "  ")
		}
	}
	if req.Timezone != nil {
		if timezone, err = device.NormalizeTimezone(*req.Timezone); err != nil {
			return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: err.Error()}, "  ")
		}
	}

	dev, err := device.NewDevice(deviceID)
	if err != nil {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: "invalid device: " + err.Error()}, "  ")
	}
	settings, ok := dev.Device.(device.DeviceSettings)
	if !ok {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: device.ErrSettingsUnsupported.Error()}, "  ")
	}

	applied := DeviceSettingsPatchRequest{}
	applyError := func(field string, err error) error {
		status := http.StatusInternalServerError
		if errors.Is(err, device.ErrSettingsUnsupported) {
			status = http.StatusBadRequest
		}
		return c.JSONPretty(status, APIResponse{Code: status, Message: "failed to set " + field + ": " + err.Error()}, "  ")
	}
	if req.Language != nil {
		if err := settings.SetLanguage(language); err != nil {
			return applyError("language", err)
		}
		applied.Language = &language
	}
	if req.Country != nil {
		if err := settings.SetCountry(country); err != nil {
			return applyError("country", err)
		}
		applied.Country = &country
	}
	if req.Timezone != nil {
		if err := settings.SetTimezone(timezone); err != nil {
			return applyError("timezone", err)
		}
		applied.Timezone = &timezone
	}
	return c.JSONPretty(http.StatusOK, APIResponse{Code: 0, Message: "ok", Data: applied}, "  ")
}
