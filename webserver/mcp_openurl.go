package webserver

import (
	"context"
	"errors"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"

	"github.com/uiautodev/uiautodev/webserver/device"
)

func mcpOpenURLHandler(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	d, err := getDeviceFromArgs(ctx, req)
	if err != nil {
		return nil, err
	}
	rawURL, ok := req.GetArguments()["url"].(string)
	if !ok {
		return nil, errors.New("missing or invalid url argument")
	}
	if err := device.ValidateOpenURL(rawURL); err != nil {
		return nil, err
	}
	opener, err := openURLDevice(d)
	if err != nil {
		return nil, err
	}
	if err := device.OpenURLContext(ctx, opener, strings.TrimSpace(rawURL)); err != nil {
		return nil, err
	}
	return mcp.NewToolResultJSON(map[string]any{"url": strings.TrimSpace(rawURL)})
}
