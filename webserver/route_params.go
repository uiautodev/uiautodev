package webserver

import (
	"net/url"

	"github.com/labstack/echo/v4"
)

// isDevicePathParam reports whether a route parameter carries a device or app
// identifier. These must be decoded before any handler, filter or presence
// lookup reads them.
func isDevicePathParam(name string) bool {
	switch name {
	case "device_id", "app_id":
		return true
	}
	return false
}

// unescapeDevicePathParams decodes the device and app route parameters. Echo
// matches routes against the raw URL path, so a serial that contains a colon
// (network adb, wireless debugging) arrives as "<ip>%3A<port>" in "device_id".
// Without decoding, the encoded text is used verbatim as the adb serial and
// every device lookup fails.
//
// It is registered with echo.Use, which runs after routing and before the
// handlers, so device access, presence and cluster routing all key on the same
// decoded ID. Parameters without escapes are left untouched.
func unescapeDevicePathParams() echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			names := c.ParamNames()
			values := c.ParamValues()
			changed := false
			for i, name := range names {
				if !isDevicePathParam(name) {
					continue
				}
				decoded, err := url.PathUnescape(values[i])
				if err != nil || decoded == values[i] {
					continue
				}
				values[i] = decoded
				changed = true
			}
			if changed {
				c.SetParamNames(names...)
				c.SetParamValues(values...)
			}
			return next(c)
		}
	}
}
