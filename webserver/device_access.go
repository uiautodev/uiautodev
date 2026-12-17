package webserver

import (
	"bufio"
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/labstack/echo/v4"

	"github.com/uiautodev/uiautodev/webserver/cluster"
	"github.com/uiautodev/uiautodev/webserver/device"
)

// DeviceAccessFilter restricts which device IDs the server exposes and serves.
//
// Exact device IDs are matched: "a-SERIAL", "i-UDID" and, for devices
// aggregated from a slave, the global form "r-<slave>-<local>". A nil filter
// allows every device. An empty whitelist means "all devices except the
// blacklisted ones"; an entry in the blacklist always wins.
type DeviceAccessFilter struct {
	whitelist   map[string]struct{}
	blacklist   map[string]struct{}
	allowRemote bool
}

// LoadDeviceAccessFilter reads the whitelist and blacklist files. Either path
// may be empty, which yields an empty list. A configured but unreadable file is
// an error: silently ignoring it would leave devices exposed while the operator
// believes they are restricted.
func LoadDeviceAccessFilter(whitelistFile, blacklistFile string) (*DeviceAccessFilter, error) {
	whitelist, err := readDeviceIDFile(whitelistFile)
	if err != nil {
		return nil, fmt.Errorf("whitelist file: %w", err)
	}
	blacklist, err := readDeviceIDFile(blacklistFile)
	if err != nil {
		return nil, fmt.Errorf("blacklist file: %w", err)
	}
	return newDeviceAccessFilter(whitelist, blacklist), nil
}

func newDeviceAccessFilter(whitelist, blacklist []string) *DeviceAccessFilter {
	filter := &DeviceAccessFilter{
		whitelist: make(map[string]struct{}, len(whitelist)),
		blacklist: make(map[string]struct{}, len(blacklist)),
	}
	for _, id := range whitelist {
		if id = strings.TrimSpace(id); id != "" {
			filter.whitelist[id] = struct{}{}
		}
	}
	for _, id := range blacklist {
		if id = strings.TrimSpace(id); id != "" {
			filter.blacklist[id] = struct{}{}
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
	if !f.allowRemote && isNetworkAndroidDeviceID(deviceID) {
		return false
	}
	if _, blacklisted := f.blacklist[deviceID]; blacklisted {
		return false
	}
	if len(f.whitelist) == 0 {
		return true
	}
	_, whitelisted := f.whitelist[deviceID]
	return whitelisted
}

// isNetworkAndroidDeviceID reports whether deviceID names an Android device
// connected over the network (host:port), including cluster global IDs.
func isNetworkAndroidDeviceID(deviceID string) bool {
	for strings.HasPrefix(deviceID, "r-") {
		_, localID, ok := cluster.ParseGlobalDeviceID(deviceID)
		if !ok {
			return false
		}
		deviceID = localID
	}
	serial, ok := strings.CutPrefix(deviceID, "a-")
	if !ok {
		return false
	}
	return device.IsNetworkAndroidSerial(serial)
}

// Restricted reports whether the filter hides at least one device.
func (f *DeviceAccessFilter) Restricted() bool {
	return f != nil && (len(f.whitelist) > 0 || len(f.blacklist) > 0)
}

func (f *DeviceAccessFilter) counts() (whitelist, blacklist int) {
	if f == nil {
		return 0, 0
	}
	return len(f.whitelist), len(f.blacklist)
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
// APIs; listing handlers read the filter to hide the same devices. The filter
// is published even when no access lists are configured so remote Android
// hiding reaches MCP handlers too.
func deviceAccessMiddleware(filter *DeviceAccessFilter) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			if filter != nil {
				if deviceID := c.Param("device_id"); deviceID != "" && !filter.Allowed(deviceID) {
					return c.JSONPretty(http.StatusForbidden, APIResponse{
						Code:    http.StatusForbidden,
						Message: "device is not allowed",
					}, "  ")
				}
				c.Set(deviceAccessContextKey, filter)
				ctx := context.WithValue(c.Request().Context(), deviceAccessFilterContextKey{}, filter)
				c.SetRequest(c.Request().WithContext(ctx))
			}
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
