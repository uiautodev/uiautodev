package myt

import (
	"context"
	"fmt"
	"net/url"
	"strconv"

	"github.com/uiautodev/uiautodev/webserver/device/internal/core"
)

// SetLocation sets the simulated GPS coordinate through the MYT container API
// (`GET /modifydev?cmd=12&lat=&lng=`).
func (d *MYTDevice) SetLocation(location core.DeviceLocation) error {
	ctx, cancel := context.WithTimeout(context.Background(), mytRPCTimeout)
	defer cancel()

	query := url.Values{}
	query.Set("cmd", "12")
	query.Set("lat", strconv.FormatFloat(location.Latitude, 'f', -1, 64))
	query.Set("lng", strconv.FormatFloat(location.Longitude, 'f', -1, 64))

	var result struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
	}
	if err := d.doAPIGetJSON(ctx, "/modifydev", query, &result); err != nil {
		return fmt.Errorf("set myt location: %w", err)
	}
	if result.Code != 0 && result.Code != 200 {
		return fmt.Errorf("set myt location failed: code=%d msg=%s", result.Code, result.Msg)
	}
	return nil
}

// ClearLocation reports that the MYT container API has no command to clear a
// simulated location.
func (d *MYTDevice) ClearLocation() error {
	return core.ErrLocationClearUnsupported
}
