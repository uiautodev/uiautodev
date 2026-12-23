package webserver

import (
	"strings"

	"github.com/labstack/echo/v4"
)

const (
	sessionPathIDKey       = "session-path-id"
	sessionPathDeviceIDKey = "session-path-device-id"
)

func sessionPathSessionID(c echo.Context) string {
	v, _ := c.Get(sessionPathIDKey).(string)
	return v
}

func sessionPathDeviceID(c echo.Context, fallback string) string {
	if v, ok := c.Get(sessionPathDeviceIDKey).(string); ok && v != "" {
		return v
	}
	return fallback
}

// sessionPathMiddleware accepts /api/v1/devices/s-<session_id>/...,
// /stream/devices/s-<session_id>/... and /proxy/devices/s-<session_id>/...
// paths by resolving the session's device into the device_id route parameter.
func sessionPathMiddleware() echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			raw := c.Param("device_id")
			if !strings.HasPrefix(raw, sessionIDPrefix) {
				return next(c)
			}
			c.Set(sessionPathIDKey, raw)
			if deviceID, ok := presenceManagerInstance.SessionDevice(raw); ok {
				c.Set(sessionPathDeviceIDKey, deviceID)
				vals := c.ParamValues()
				names := c.ParamNames()
				for i, name := range names {
					if name == "device_id" && i < len(vals) {
						vals[i] = deviceID
					}
				}
				c.SetParamValues(vals...)
				// Downstream cluster proxying and stream dispatch inspect the
				// URL path, so replace the session segment with the real device ID.
				path := c.Request().URL.Path
				if strings.Contains(path, "/"+raw+"/") {
					c.Request().URL.Path = strings.Replace(path, "/"+raw+"/", "/"+deviceID+"/", 1)
				} else if strings.HasSuffix(path, "/"+raw) {
					c.Request().URL.Path = strings.TrimSuffix(path, "/"+raw) + "/" + deviceID
				}
				c.Request().URL.RawPath = ""
			}
			return next(c)
		}
	}
}
