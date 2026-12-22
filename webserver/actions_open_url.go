package webserver

import (
	"errors"
	"net/http"
	"strings"

	"github.com/labstack/echo/v4"

	"github.com/uiautodev/uiautodev/webserver/device"
)

// openURLDevice returns the open-URL accessor for a device. Remote devices
// implement it by forwarding to the slave that owns the device.
func openURLDevice(dev *device.DeviceWrapper) (device.OpenURLDevice, error) {
	if o, ok := dev.Device.(device.OpenURLDevice); ok {
		return o, nil
	}
	return nil, device.ErrOpenURLUnsupported
}

type openURLRequest struct {
	URL string `json:"url" example:"https://example.com"`
}

// Opens a URL on the device.
//
// Request: JSON {url: string}
// Response: APIResponse{code, message}
//
// Supported on Android, MYT cloud phones, iOS simulators and vphone devices;
// other platforms return 400.
func deviceOpenURLHandler(c echo.Context) error {
	deviceId := c.Param("device_id")
	if len(deviceId) < 2 {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: "invalid device id"}, "  ")
	}
	var req openURLRequest
	if err := c.Bind(&req); err != nil {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: "invalid request body: " + err.Error()}, "  ")
	}
	req.URL = strings.TrimSpace(req.URL)
	if err := device.ValidateOpenURL(req.URL); err != nil {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: err.Error()}, "  ")
	}
	dev, err := device.NewDevice(deviceId)
	if err != nil {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: "invalid device: " + err.Error()}, "  ")
	}
	opener, err := openURLDevice(dev)
	if err != nil {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: err.Error()}, "  ")
	}
	if err := opener.OpenURL(req.URL); err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, device.ErrOpenURLUnsupported) {
			status = http.StatusBadRequest
		}
		return c.JSONPretty(status, APIResponse{Code: status, Message: "failed to open url: " + err.Error()}, "  ")
	}
	return c.JSONPretty(http.StatusOK, APIResponse{Code: 0, Message: "ok"}, "  ")
}
