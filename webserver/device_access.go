package webserver

import (
	"bufio"
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/labstack/echo/v4"
)

// DeviceAccessFilter restricts which device IDs the server exposes and serves.
//
// Exact device IDs are matched: "a-SERIAL", "i-UDID" and, for devices
// aggregated from a slave, the global form "r-<slave>-<local>". A nil filter
// allows every device. An empty allow list means "all devices except the denied
// ones"; an entry in the deny list always wins.
type DeviceAccessFilter struct {
	allow map[string]struct{}
	deny  map[string]struct{}
}

// LoadDeviceAccessFilter reads the allow and deny list files. Either path may
// be empty, which yields an empty list. A configured but unreadable file is an
// error: silently ignoring it would leave devices exposed while the operator
// believes they are restricted.
func LoadDeviceAccessFilter(allowFile, denyFile string) (*DeviceAccessFilter, error) {
	allow, err := readDeviceIDFile(allowFile)
	if err != nil {
		return nil, fmt.Errorf("allow devices list: %w", err)
	}
	deny, err := readDeviceIDFile(denyFile)
	if err != nil {
		return nil, fmt.Errorf("deny devices list: %w", err)
	}
	return newDeviceAccessFilter(allow, deny), nil
}

func newDeviceAccessFilter(allow, deny []string) *DeviceAccessFilter {
	filter := &DeviceAccessFilter{
		allow: make(map[string]struct{}, len(allow)),
		deny:  make(map[string]struct{}, len(deny)),
	}
	for _, id := range allow {
		if id = strings.TrimSpace(id); id != "" {
			filter.allow[id] = struct{}{}
		}
	}
	for _, id := range deny {
		if id = strings.TrimSpace(id); id != "" {
			filter.deny[id] = struct{}{}
		}
	}
	return filter
}

// readDeviceIDFile parses one device ID per line. Blank lines and everything
// from '#' to the end of a line are ignored so lists can carry comments. The
// lists are read once at startup; changing them requires a restart.
func readDeviceIDFile(path string) ([]string, error) {
	if strings.TrimSpace(path) == "" {
		return nil, nil
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	var ids []string
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := scanner.Text()
		if comment := strings.IndexByte(line, '#'); comment >= 0 {
			line = line[:comment]
		}
		if line = strings.TrimSpace(line); line != "" {
			ids = append(ids, line)
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return ids, nil
}

// Allowed reports whether the device ID may be listed or operated on.
func (f *DeviceAccessFilter) Allowed(deviceID string) bool {
	if f == nil {
		return true
	}
	if _, denied := f.deny[deviceID]; denied {
		return false
	}
	if len(f.allow) == 0 {
		return true
	}
	_, allowed := f.allow[deviceID]
	return allowed
}

// Restricted reports whether the filter hides at least one device.
func (f *DeviceAccessFilter) Restricted() bool {
	return f != nil && (len(f.allow) > 0 || len(f.deny) > 0)
}

func (f *DeviceAccessFilter) counts() (allow, deny int) {
	if f == nil {
		return 0, 0
	}
	return len(f.allow), len(f.deny)
}

// deviceAccessContextKey carries the filter to handlers that only receive an
// echo context (REST, streams) or a context.Context (MCP tools).
const deviceAccessContextKey = "device-access-filter"

// deviceAccessFilterContextKey is the context.Context key used to reach MCP
// tool handlers, which never see the echo context.
type deviceAccessFilterContextKey struct{}

// deviceAccessMiddleware rejects requests that target a device outside the
// filter and publishes the filter to the handlers. Every device route carries a
// :device_id parameter, so one middleware covers the REST, stream and proxy
// APIs; listing handlers read the filter to hide the same devices.
func deviceAccessMiddleware(filter *DeviceAccessFilter) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			if !filter.Restricted() {
				return next(c)
			}
			if deviceID := c.Param("device_id"); deviceID != "" && !filter.Allowed(deviceID) {
				return c.JSONPretty(http.StatusForbidden, APIResponse{
					Code:    http.StatusForbidden,
					Message: "device is not allowed",
				}, "  ")
			}
			c.Set(deviceAccessContextKey, filter)
			ctx := context.WithValue(c.Request().Context(), deviceAccessFilterContextKey{}, filter)
			c.SetRequest(c.Request().WithContext(ctx))
			return next(c)
		}
	}
}

// deviceAccessFrom returns the request's filter. A missing filter means the
// server is unrestricted.
func deviceAccessFrom(c echo.Context) *DeviceAccessFilter {
	filter, _ := c.Get(deviceAccessContextKey).(*DeviceAccessFilter)
	return filter
}

// deviceFilterFromContext returns the filter published by the middleware for
// handlers that only receive a context.Context.
func deviceFilterFromContext(ctx context.Context) *DeviceAccessFilter {
	filter, _ := ctx.Value(deviceAccessFilterContextKey{}).(*DeviceAccessFilter)
	return filter
}
