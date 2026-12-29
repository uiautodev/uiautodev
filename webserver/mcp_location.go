package webserver

import (
	"context"
	"errors"
	"fmt"

	"github.com/mark3labs/mcp-go/mcp"

	"github.com/uiautodev/uiautodev/webserver/device"
)

func mcpSetLocationHandler(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	d, err := getDeviceFromArgs(ctx, req)
	if err != nil {
		return nil, err
	}
	latitude, ok := req.GetArguments()["latitude"].(float64)
	if !ok {
		return nil, errors.New("missing or invalid latitude argument")
	}
	longitude, ok := req.GetArguments()["longitude"].(float64)
	if !ok {
		return nil, errors.New("missing or invalid longitude argument")
	}
	location := device.DeviceLocation{Latitude: latitude, Longitude: longitude}
	if raw, exists := req.GetArguments()["altitude"]; exists {
		altitude, ok := raw.(float64)
		if !ok {
			return nil, fmt.Errorf("invalid altitude argument")
		}
		location.Altitude = &altitude
	}
	if err := location.Validate(); err != nil {
		return nil, err
	}
	locator, err := locationDevice(d)
	if err != nil {
		return nil, err
	}
	if err := device.SetLocationContext(ctx, locator, location); err != nil {
		return nil, err
	}
	return mcp.NewToolResultJSON(location)
}

func mcpClearLocationHandler(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	d, err := getDeviceFromArgs(ctx, req)
	if err != nil {
		return nil, err
	}
	locator, err := locationDevice(d)
	if err != nil {
		return nil, err
	}
	if err := device.ClearLocationContext(ctx, locator); err != nil {
		return nil, err
	}
	return mcp.NewToolResultJSON(map[string]any{"cleared": true})
}
