package webserver

import (
	"context"
	"errors"

	"github.com/mark3labs/mcp-go/mcp"

	"github.com/uiautodev/uiautodev/webserver/device"
)

const deviceSettingsRestartNote = "Some devices require restarting apps or the device for the change to take effect."

func deviceSettingsFromArgs(ctx context.Context, req mcp.CallToolRequest) (device.DeviceSettings, error) {
	d, err := getDeviceFromArgs(ctx, req)
	if err != nil {
		return nil, err
	}
	settings, ok := d.Device.(device.DeviceSettings)
	if !ok {
		return nil, device.ErrSettingsUnsupported
	}
	return settings, nil
}

func mcpSetLanguageHandler(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	settings, err := deviceSettingsFromArgs(ctx, req)
	if err != nil {
		return nil, err
	}
	raw, ok := req.GetArguments()["language"].(string)
	if !ok {
		return nil, errors.New("missing or invalid language argument")
	}
	language, err := device.NormalizeLanguage(raw)
	if err != nil {
		return nil, err
	}
	if err := device.SetLanguageContext(ctx, settings, language); err != nil {
		return nil, err
	}
	return mcp.NewToolResultJSON(map[string]any{"language": language, "note": deviceSettingsRestartNote})
}

func mcpSetCountryHandler(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	settings, err := deviceSettingsFromArgs(ctx, req)
	if err != nil {
		return nil, err
	}
	raw, ok := req.GetArguments()["country"].(string)
	if !ok {
		return nil, errors.New("missing or invalid country argument")
	}
	country, err := device.NormalizeCountry(raw)
	if err != nil {
		return nil, err
	}
	if err := device.SetCountryContext(ctx, settings, country); err != nil {
		return nil, err
	}
	return mcp.NewToolResultJSON(map[string]any{"country": country, "note": deviceSettingsRestartNote})
}

func mcpSetTimezoneHandler(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	settings, err := deviceSettingsFromArgs(ctx, req)
	if err != nil {
		return nil, err
	}
	raw, ok := req.GetArguments()["timezone"].(string)
	if !ok {
		return nil, errors.New("missing or invalid timezone argument")
	}
	timezone, err := device.NormalizeTimezone(raw)
	if err != nil {
		return nil, err
	}
	if err := device.SetTimezoneContext(ctx, settings, timezone); err != nil {
		return nil, err
	}
	return mcp.NewToolResultJSON(map[string]any{"timezone": timezone, "note": deviceSettingsRestartNote})
}
