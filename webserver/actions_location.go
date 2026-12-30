package webserver

import (
	"errors"
	"net/http"

	"github.com/labstack/echo/v4"

	"github.com/uiautodev/uiautodev/webserver/device"
)

// locationDevice returns the simulated-location accessor for a device. Remote
// devices implement it by forwarding to the slave that owns the device.
func locationDevice(dev *device.DeviceWrapper) (device.LocationDevice, error) {
	if l, ok := dev.Device.(device.LocationDevice); ok {
		return l, nil
	}
	return nil, device.ErrLocationUnsupported
}

func locationErrorStatus(err error) int {
	if errors.Is(err, device.ErrLocationUnsupported) ||
		errors.Is(err, device.ErrLocationClearUnsupported) ||
		errors.Is(err, device.ErrLocationAltitudeUnsupported) {
		return http.StatusBadRequest
	}
	return http.StatusInternalServerError
}

// Sets the device's simulated location.
//
// Request: JSON device.DeviceLocation
// Response: APIResponse{data: device.DeviceLocation}
//
// Huawei CPH cloudphones inject the GPS fields into /data/gps/fifo. Physical iOS devices support latitude and longitude only; supplying altitude returns 400. iOS 27+ uses native control location, iOS 17-26 uses go-ios instruments over the RSD tunnel, and iOS 16 and earlier uses lockdown simulatelocation. Unknown versions retry the lookup and probe RSD before falling back. Connection failures are rebuilt and retried once.
func deviceLocationPutHandler(c echo.Context) error {
	deviceId := c.Param("device_id")
	if len(deviceId) < 2 {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: "invalid device id"}, "  ")
	}
	var location device.DeviceLocation
	if err := c.Bind(&location); err != nil {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: "invalid request body: " + err.Error()}, "  ")
	}
	if err := location.Validate(); err != nil {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: err.Error()}, "  ")
	}
	dev, err := device.NewDevice(deviceId)
	if err != nil {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: "invalid device: " + err.Error()}, "  ")
	}
	locator, err := locationDevice(dev)
	if err != nil {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: err.Error()}, "  ")
	}
	if err := locator.SetLocation(location); err != nil {
		status := locationErrorStatus(err)
		return c.JSONPretty(status, APIResponse{Code: status, Message: "failed to set location: " + err.Error()}, "  ")
	}
	return c.JSONPretty(http.StatusOK, APIResponse{Code: 0, Message: "ok", Data: location}, "  ")
}

// Clears the device's simulated location.
//
// Request: none
// Response: APIResponse{code, message}
//
// A failed clear returns an error; a later request reconnects and retries instead of reporting success.
func deviceLocationDeleteHandler(c echo.Context) error {
	deviceId := c.Param("device_id")
	if len(deviceId) < 2 {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: "invalid device id"}, "  ")
	}
	dev, err := device.NewDevice(deviceId)
	if err != nil {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: "invalid device: " + err.Error()}, "  ")
	}
	locator, err := locationDevice(dev)
	if err != nil {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: err.Error()}, "  ")
	}
	if err := locator.ClearLocation(); err != nil {
		status := locationErrorStatus(err)
		return c.JSONPretty(status, APIResponse{Code: status, Message: "failed to clear location: " + err.Error()}, "  ")
	}
	return c.JSONPretty(http.StatusOK, APIResponse{Code: 0, Message: "ok"}, "  ")
}
