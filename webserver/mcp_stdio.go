package webserver

import (
	"context"
	"errors"
	"io"

	"github.com/mark3labs/mcp-go/server"

	"github.com/uiautodev/uiautodev/webserver/device"
)

// MCPStdioConfig configures the standalone stdio MCP server.
type MCPStdioConfig struct {
	DisableDeviceListing bool
	AllowRemote          bool
	StartIOSWDAWatcher   bool
	DeviceAccess         *DeviceAccessFilter
	Stdin                io.Reader
	Stdout               io.Writer
}

// newMCPStdioIdentity returns the local identity used for standalone stdio
// calls. It is non-anonymous so local sessions can occupy devices, and acts as
// admin so takeover policies behave like the desktop single-user client.
func newMCPStdioIdentity() *requestIdentity {
	return &requestIdentity{
		Identity: Identity{
			ID:        "mcp:stdio",
			Name:      "MCP Stdio",
			TokenRole: TokenRoleAdmin,
		},
		SessionID: "mcp-stdio",
		Source:    AuthSourceMCP,
	}
}

// RunMCPStdio serves MCP directly over stdio without starting the HTTP server.
func RunMCPStdio(ctx context.Context, cfg MCPStdioConfig) error {
	if cfg.DeviceAccess != nil {
		cfg.DeviceAccess.allowRemote = cfg.AllowRemote
	}
	device.SetAllowRemoteAndroid(cfg.AllowRemote)
	if cfg.StartIOSWDAWatcher {
		device.StartIOSWDAWatcher(ctx, 0)
	}
	applyMYTConfigFromDisk()

	mcpServer, _ := buildMCPServer(cfg.DisableDeviceListing)
	identity := newMCPStdioIdentity()
	stdioServer := server.NewStdioServer(mcpServer)
	stdioServer.SetContextFunc(func(ctx context.Context) context.Context {
		ctx = context.WithValue(ctx, mcpIdentityContextKey{}, identity)
		if cfg.DeviceAccess != nil {
			ctx = context.WithValue(ctx, deviceAccessFilterContextKey{}, cfg.DeviceAccess)
		}
		return ctx
	})
	err := stdioServer.Listen(ctx, cfg.Stdin, cfg.Stdout)
	if errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}
