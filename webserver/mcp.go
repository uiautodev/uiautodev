package webserver

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/uiautodev/uiautodev/webserver/device"
	"image/png"
	"io"
	"log"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/uiautodev/uiautodev/webserver/cluster"
)

const argDeviceID = "device_id"

// resolveMCPDeviceID returns the device behind the validated session context.
func resolveMCPDeviceID(ctx context.Context, req mcp.CallToolRequest) (string, error) {
	if sc, ok := ctx.Value(mcpSessionContextKey{}).(mcpSessionContext); ok && sc.DeviceID != "" {
		return sc.DeviceID, nil
	}
	// Direct handler tests may still pass device_id without the session
	// middleware; production tool calls always arrive with mcpSessionContext.
	if deviceID, ok := req.GetArguments()[argDeviceID].(string); ok && deviceID != "" {
		return deviceID, nil
	}
	sessionID, _ := req.GetArguments()[argSessionID].(string)
	if sessionID == "" {
		return "", errors.New("missing or invalid session_id argument; call acquire_device first")
	}
	identity := mcpIdentityFromContext(ctx)
	if identity == nil {
		return "", errors.New("identity required")
	}
	deviceID, _, perr := presenceManagerInstance.ResolveSessionDevice(sessionID, identity.ID)
	if perr != nil {
		return "", fmt.Errorf("%s: %s", perr.Code, perr.Message)
	}
	return deviceID, nil
}

// getDeviceFromArgs resolves the target device from the tool's session_id.
// It refuses devices hidden by the server's access filter so a client cannot
// bypass the device list by guessing an ID.
func getDeviceFromArgs(ctx context.Context, req mcp.CallToolRequest) (*device.DeviceWrapper, error) {
	deviceId, err := resolveMCPDeviceID(ctx, req)
	if err != nil {
		return nil, err
	}
	filter := deviceFilterFromContext(ctx)
	if filter != nil && !filter.Allowed(deviceId) {
		return nil, fmt.Errorf("device %q is not allowed", deviceId)
	}
	d, err := device.NewDevice(deviceId)
	if err != nil {
		return nil, err
	}
	return d, nil
}

func mcpWindowSizeHandler(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	d, err := getDeviceFromArgs(ctx, req)
	if err != nil {
		return nil, err
	}
	w, h, err := d.GetScreenSizeContext(ctx)
	if err != nil {
		return nil, err
	}
	return mcp.NewToolResultText(fmt.Sprintf("Width: %d, Height: %d", w, h)), nil
}

func mcpDeviceInfoHandler(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	d, err := getDeviceFromArgs(ctx, req)
	if err != nil {
		return nil, err
	}
	info := d.Info()
	infoJson, err := json.MarshalIndent(info, "", "  ")
	if err != nil {
		return nil, err
	}
	return mcp.NewToolResultText(string(infoJson)), nil
}

func mcpDeviceTapHandler(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	d, err := getDeviceFromArgs(ctx, req)
	if err != nil {
		return nil, err
	}
	xFloat, ok := req.GetArguments()["x"].(float64)
	if !ok {
		return nil, fmt.Errorf("invalid x argument")
	}
	yFloat, ok := req.GetArguments()["y"].(float64)
	if !ok {
		return nil, fmt.Errorf("invalid y argument")
	}
	x, y, err := normalizeTapCoordsContext(ctx, xFloat, yFloat, req.GetArguments()["width"], req.GetArguments()["height"], d)
	if err != nil {
		return nil, err
	}
	err = d.TapContext(ctx, x, y)
	if err != nil {
		return nil, err
	}
	return mcp.NewToolResultText(fmt.Sprintf("Tapped at (%d, %d)", x, y)), nil
}

// getNormalizedScale resolves the width/height normalization arguments and
// returns the x/y scale factors to convert coordinates from the normalized
// width x height space to device pixels. Returns 1,1 when width/height are
// absent, meaning coordinates are treated as device pixels directly.
func getNormalizedScale(widthArg, heightArg any, d *device.DeviceWrapper) (float64, float64, error) {
	return getNormalizedScaleContext(context.Background(), widthArg, heightArg, d)
}

func getNormalizedScaleContext(ctx context.Context, widthArg, heightArg any, d *device.DeviceWrapper) (float64, float64, error) {
	widthAbsent := widthArg == nil
	heightAbsent := heightArg == nil
	if widthAbsent && heightAbsent {
		return 1, 1, nil
	}
	if widthAbsent != heightAbsent {
		return 0, 0, errors.New("width and height must be provided together for normalized coordinates")
	}
	width, ok := widthArg.(float64)
	if !ok {
		return 0, 0, fmt.Errorf("width must be a number, got %T", widthArg)
	}
	height, ok := heightArg.(float64)
	if !ok {
		return 0, 0, fmt.Errorf("height must be a number, got %T", heightArg)
	}
	if width <= 0 || height <= 0 {
		return 0, 0, errors.New("width and height must be positive for normalized coordinates")
	}
	devW, devH, err := d.GetScreenSizeContext(ctx)
	if err != nil {
		return 0, 0, fmt.Errorf("failed to get device screen size for coordinate scaling: %w", err)
	}
	sx, sy := normalizedScaleFactors(devW, devH, width, height)
	return sx, sy, nil
}

// normalizedScaleFactors computes x/y scale factors for converting normalized
// coordinates in a width x height space to devW x devH device pixels.
func normalizedScaleFactors(devW, devH int, width, height float64) (float64, float64) {
	return float64(devW) / width, float64(devH) / height
}

func normalizeTapCoords(x, y float64, widthArg, heightArg any, d *device.DeviceWrapper) (int, int, error) {
	return normalizeTapCoordsContext(context.Background(), x, y, widthArg, heightArg, d)
}

func normalizeTapCoordsContext(ctx context.Context, x, y float64, widthArg, heightArg any, d *device.DeviceWrapper) (int, int, error) {
	sx, sy, err := getNormalizedScaleContext(ctx, widthArg, heightArg, d)
	if err != nil {
		return 0, 0, err
	}
	return int(x * sx), int(y * sy), nil
}

func normalizeSwipeCoords(x1, y1, x2, y2 float64, widthArg, heightArg any, d *device.DeviceWrapper) (int, int, int, int, error) {
	return normalizeSwipeCoordsContext(context.Background(), x1, y1, x2, y2, widthArg, heightArg, d)
}

func normalizeSwipeCoordsContext(ctx context.Context, x1, y1, x2, y2 float64, widthArg, heightArg any, d *device.DeviceWrapper) (int, int, int, int, error) {
	sx, sy, err := getNormalizedScaleContext(ctx, widthArg, heightArg, d)
	if err != nil {
		return 0, 0, 0, 0, err
	}
	return int(x1 * sx), int(y1 * sy), int(x2 * sx), int(y2 * sy), nil
}

func mcpScreenshotHandler(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	d, err := getDeviceFromArgs(ctx, req)
	if err != nil {
		return nil, err
	}
	img, err := d.ScreenshotContext(ctx)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	// Encode the image data as base64 for proper transport
	base64Data := base64.StdEncoding.EncodeToString(buf.Bytes())
	return mcp.NewToolResultImage("screenshot", base64Data, "image/png"), nil
}

func mcpDumpXMLHandler(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	d, err := getDeviceFromArgs(ctx, req)
	if err != nil {
		return nil, err
	}
	xmlData, err := d.DumpXMLContext(ctx)
	if err != nil {
		return nil, err
	}
	return mcp.NewToolResultText(xmlData), nil
}

func mcpSwipeHandler(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	d, err := getDeviceFromArgs(ctx, req)
	if err != nil {
		return nil, err
	}
	x1Float, ok := req.GetArguments()["x1"].(float64)
	if !ok {
		return nil, fmt.Errorf("invalid x1 argument")
	}
	y1Float, ok := req.GetArguments()["y1"].(float64)
	if !ok {
		return nil, fmt.Errorf("invalid y1 argument")
	}
	x2Float, ok := req.GetArguments()["x2"].(float64)
	if !ok {
		return nil, fmt.Errorf("invalid x2 argument")
	}
	y2Float, ok := req.GetArguments()["y2"].(float64)
	if !ok {
		return nil, fmt.Errorf("invalid y2 argument")
	}
	durationFloat, ok := req.GetArguments()["durationMs"].(float64)
	if !ok {
		durationFloat = 500 // default duration
	}
	x1, y1, x2, y2, err := normalizeSwipeCoordsContext(ctx, x1Float, y1Float, x2Float, y2Float,
		req.GetArguments()["width"], req.GetArguments()["height"], d)
	if err != nil {
		return nil, err
	}
	durationMs := int(durationFloat)
	err = d.SwipeContext(ctx, x1, y1, x2, y2, durationMs)
	if err != nil {
		return nil, err
	}
	return mcp.NewToolResultText(fmt.Sprintf("Swiped from (%d, %d) to (%d, %d) over %d ms", x1, y1, x2, y2, durationMs)), nil
}

func mcpInputTextHandler(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	d, err := getDeviceFromArgs(ctx, req)
	if err != nil {
		return nil, err
	}
	text, ok := req.GetArguments()["text"].(string)
	if !ok {
		return nil, fmt.Errorf("invalid text argument")
	}
	err = d.InputTextContext(ctx, text)
	if err != nil {
		return nil, err
	}
	return mcp.NewToolResultText(fmt.Sprintf("Input text: %s", text)), nil
}

func mcpClearTextHandler(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	d, err := getDeviceFromArgs(ctx, req)
	if err != nil {
		return nil, err
	}
	err = d.ClearTextContext(ctx)
	if err != nil {
		return nil, err
	}
	return mcp.NewToolResultText("Cleared text"), nil
}

func mcpPressKeyHandler(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	d, err := getDeviceFromArgs(ctx, req)
	if err != nil {
		return nil, err
	}
	keyStr, ok := req.GetArguments()["key"].(string)
	if !ok {
		return nil, fmt.Errorf("invalid key argument")
	}
	key, err := device.ParseKeyName(keyStr)
	if err != nil {
		return nil, err
	}
	var metaState device.MetaState
	if ms, ok := req.GetArguments()["metaState"].(float64); ok {
		metaState = device.MetaState(int64(ms))
	}
	err = d.PressKeyContext(ctx, key, metaState)
	if err != nil {
		return nil, err
	}
	return mcp.NewToolResultText(fmt.Sprintf("Pressed key: %s (metaState: %d)", key, metaState)), nil
}

func mcpShellHandler(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	d, err := getDeviceFromArgs(ctx, req)
	if err != nil {
		return nil, err
	}
	command, ok := req.GetArguments()["command"].(string)
	if !ok || command == "" {
		return nil, fmt.Errorf("invalid command argument")
	}
	var timeoutMs int64
	if timeout, ok := req.GetArguments()["timeout"].(float64); ok {
		timeoutMs = int64(timeout)
	}
	out, err := runDeviceShell(d, command, timeoutMs)
	if err != nil {
		return nil, err
	}
	return mcp.NewToolResultText(out), nil
}

// screenElementsHeader documents the text layout of list_elements_on_screen.
const screenElementsHeader = "One element per line: Type text= label= name= value= id= at=x,y size=WxH center=x,y [focused] [selected] [checked] [disabled]"

func mcpListElementsOnScreenHandler(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	d, err := getDeviceFromArgs(ctx, req)
	if err != nil {
		return nil, err
	}
	root, err := d.GetUITreeContext(ctx)
	if err != nil {
		return nil, err
	}
	// Clip to the real screen: some platform sources also report off-screen
	// pages. Fall back to the tree root bounds when the size lookup fails.
	screen := root.Rect
	if w, h, err := d.GetScreenSizeContext(ctx); err == nil {
		screen = device.Rect{Width: w, Height: h}
	}
	elements := device.CollectScreenElements(root, screen)
	format, _ := req.GetArguments()["format"].(string)
	switch format {
	case "", "text":
		return mcp.NewToolResultText(formatScreenElementsText(elements)), nil
	case "json":
		return mcp.NewToolResultJSON(map[string]any{"elements": elements})
	default:
		return nil, fmt.Errorf("invalid format %q, valid values: text, json", format)
	}
}

// formatScreenElementsText renders elements as one compact line each, the
// default list_elements_on_screen output.
func formatScreenElementsText(elements []device.ScreenElement) string {
	if len(elements) == 0 {
		return "No elements found on screen."
	}
	lines := make([]string, 0, len(elements)+1)
	lines = append(lines, screenElementsHeader)
	for _, element := range elements {
		lines = append(lines, formatScreenElementLine(element))
	}
	return strings.Join(lines, "\n")
}

func formatScreenElementLine(element device.ScreenElement) string {
	parts := []string{shortElementType(element.Type)}
	if element.Text != "" {
		parts = append(parts, fmt.Sprintf("text=%q", element.Text))
	}
	if element.Label != "" {
		parts = append(parts, fmt.Sprintf("label=%q", element.Label))
	}
	if element.Name != "" {
		parts = append(parts, fmt.Sprintf("name=%q", element.Name))
	}
	if element.Value != "" {
		parts = append(parts, fmt.Sprintf("value=%q", element.Value))
	}
	if element.Identifier != "" {
		parts = append(parts, fmt.Sprintf("id=%q", element.Identifier))
	}
	parts = append(parts,
		fmt.Sprintf("at=%d,%d", element.Rect.X, element.Rect.Y),
		fmt.Sprintf("size=%dx%d", element.Rect.Width, element.Rect.Height),
		fmt.Sprintf("center=%d,%d", element.CenterX, element.CenterY),
	)
	for _, state := range []struct {
		on   bool
		name string
	}{
		{element.Focused, "focused"},
		{element.Selected, "selected"},
		{element.Checked, "checked"},
		{element.Disabled, "disabled"},
	} {
		if state.on {
			parts = append(parts, state.name)
		}
	}
	return strings.Join(parts, " ")
}

// shortElementType drops the platform package prefix from a node type, e.g.
// "android.widget.Button" becomes "Button".
func shortElementType(typ string) string {
	if i := strings.LastIndex(typ, "."); i >= 0 {
		return typ[i+1:]
	}
	return typ
}

func mcpFindElementByXpathHandler(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	d, err := getDeviceFromArgs(ctx, req)
	if err != nil {
		return nil, err
	}
	xpath, ok := req.GetArguments()["xpath"].(string)
	if !ok {
		return nil, fmt.Errorf("invalid xpath argument")
	}
	xmlContents, err := d.FindElementsByXpathContext(ctx, xpath)
	if err != nil {
		return nil, err
	}
	// Wrap array in an object as MCP expects a record (object), not an array
	result := map[string]interface{}{
		"elements": xmlContents,
	}
	return mcp.NewToolResultJSON(result)
}

func appControllerFromArgs(ctx context.Context, req mcp.CallToolRequest) (device.AppController, error) {
	deviceID, err := resolveMCPDeviceID(ctx, req)
	if err != nil {
		return nil, err
	}
	if filter := deviceFilterFromContext(ctx); filter != nil && !filter.Allowed(deviceID) {
		return nil, fmt.Errorf("device %q is not allowed", deviceID)
	}
	_, controller, err := device.GetAppController(deviceID)
	return controller, err
}

func mcpAppListHandler(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	controller, err := appControllerFromArgs(ctx, req)
	if err != nil {
		return nil, err
	}
	scopeValue, _ := req.GetArguments()["scope"].(string)
	scope, err := device.ParseAppScope(scopeValue)
	if err != nil {
		return nil, err
	}
	apps, err := device.ListAppsContext(ctx, controller, scope)
	if err != nil {
		return nil, err
	}
	return mcp.NewToolResultJSON(map[string]any{"apps": apps})
}

func mcpAppStartHandler(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	controller, err := appControllerFromArgs(ctx, req)
	if err != nil {
		return nil, err
	}
	appID, ok := req.GetArguments()["app_id"].(string)
	if !ok || appID == "" {
		return nil, errors.New("missing or invalid app_id argument")
	}
	activity, _ := req.GetArguments()["activity"].(string)
	current, err := device.StartAppContext(ctx, controller, appID, activity)
	if err != nil {
		return nil, err
	}
	return mcp.NewToolResultJSON(current)
}

func mcpAppStopHandler(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	controller, err := appControllerFromArgs(ctx, req)
	if err != nil {
		return nil, err
	}
	appID, ok := req.GetArguments()["app_id"].(string)
	if !ok || appID == "" {
		return nil, errors.New("missing or invalid app_id argument")
	}
	if err := device.StopAppContext(ctx, controller, appID); err != nil {
		return nil, err
	}
	return mcp.NewToolResultJSON(map[string]any{"app_id": appID})
}

func mcpAppCurrentHandler(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	controller, err := appControllerFromArgs(ctx, req)
	if err != nil {
		return nil, err
	}
	current, err := device.CurrentAppContext(ctx, controller)
	if err != nil {
		return nil, err
	}
	return mcp.NewToolResultJSON(current)
}

// mcpAvailableDevice is one entry of list_available_devices: the device and,
// when the caller holds a session on it, that session.
type mcpAvailableDevice struct {
	DeviceID  string           `json:"device_id"`
	Platform  string           `json:"platform,omitempty"`
	SessionID string           `json:"session_id,omitempty"`
	Mode      DeviceAccessMode `json:"mode,omitempty"`
	ExpiresAt *time.Time       `json:"expires_at,omitempty"`
}

// mcpListAvailableDevicesHandler lists the devices a caller can use. A stdio
// MCP server reports every visible device; every other caller reports only the
// devices it has already acquired, because listing the rest is done by the
// acquire flow and must not leak the inventory.
func mcpListAvailableDevicesHandler(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	identity := mcpIdentityFromContext(ctx)
	if identity == nil {
		return nil, errors.New("identity required")
	}
	filter := deviceFilterFromContext(ctx)

	devices := make(map[string]mcpAvailableDevice)
	stdioInventory := identity.Source == AuthSourceMCP
	if stdioInventory {
		for platform, ids := range listDevicesByPlatform(ctx, allDeviceTypes()) {
			for _, id := range ids {
				devices[id] = mcpAvailableDevice{DeviceID: id, Platform: platform}
			}
		}
	}
	for _, session := range presenceManagerInstance.SessionsByIdentity(identity.Identity.ID) {
		if filter != nil && !filter.Allowed(session.DeviceID) {
			continue
		}
		deviceType, ok := deviceTypeForID(session.DeviceID)
		if !ok {
			continue
		}
		entry, known := devices[session.DeviceID]
		// The stdio view is the visible inventory, so a session on a device
		// that is no longer visible must not add it back.
		if stdioInventory && !known {
			continue
		}
		entry.DeviceID = session.DeviceID
		if entry.Platform == "" {
			entry.Platform = deviceType.Platform()
		}
		entry.SessionID = session.SessionID
		entry.Mode = session.Mode
		entry.ExpiresAt = session.ExpiresAt
		devices[session.DeviceID] = entry
	}

	list := make([]mcpAvailableDevice, 0, len(devices))
	for _, entry := range devices {
		list = append(list, entry)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].Platform != list[j].Platform {
			return list[i].Platform < list[j].Platform
		}
		return list[i].DeviceID < list[j].DeviceID
	})
	return mcp.NewToolResultJSON(map[string]any{"devices": list})
}

// deviceTypeForID derives the device type backing a device ID, including the
// slave-local ID of a cluster remote device. Nested clusters add one
// r-<slave>- prefix per level, so every global prefix is stripped.
func deviceTypeForID(deviceID string) (device.DeviceType, bool) {
	local := deviceID
	for {
		_, localID, ok := cluster.ParseGlobalDeviceID(local)
		if !ok {
			break
		}
		local = localID
	}
	info, err := device.ParseDeviceID(local)
	if err != nil {
		return 0, false
	}
	return info.Type, true
}

// mcpSSEHandler multiplexes a single URL between the legacy SSE transport and
// the streamable HTTP transport. Requests that can only belong to streamable
// HTTP (POST, or a GET/DELETE carrying a session id) are forwarded there;
// everything else falls back to the legacy SSE handler.
func mcpSSEHandler(sse, streamable http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost || r.Header.Get(server.HeaderKeySessionID) != "" {
			streamable.ServeHTTP(w, r)
			return
		}
		sse.ServeHTTP(w, r)
	})
}

// buildMCPServer registers every MCP tool on a transport-agnostic server.
func buildMCPServer(disableDeviceListing bool) (*server.MCPServer, []string) {
	gate := newMCPToolGate()
	mcpServer := server.NewMCPServer("Mobile UI Automation", "0.0.1",
		server.WithToolHandlerMiddleware(gate.middleware()))

	toolsOrder := []string{}
	addTool := func(tool mcp.Tool, handler server.ToolHandlerFunc) {
		gate.register(tool)
		mcpServer.AddTool(tool, withMCPToolTimeout(tool.Name, mcpToolTimeout(tool.Name), handler))
		toolsOrder = append(toolsOrder, tool.Name)
	}

	deviceIDDesc := `The device ID to operate on, e.g. "a-SERIAL" for a local device or "r-SLAVEID-a-SERIAL" for a remote device.`
	if !disableDeviceListing {
		deviceIDDesc += ` Use acquire_device to get a session_id for it; list_available_devices shows the sessions you already hold.`
	}
	deviceIDOption := func() mcp.ToolOption {
		return mcp.WithString(argDeviceID,
			mcp.Required(),
			mcp.Description(deviceIDDesc),
		)
	}
	sessionIDDesc := `The device session ID returned by acquire_device, e.g. "s-0123456789abcdef0123456789abcdef". Every device tool requires a session previously acquired with acquire_device.`
	sessionIDOption := func() mcp.ToolOption {
		return mcp.WithString(argSessionID,
			mcp.Required(),
			mcp.Description(sessionIDDesc),
		)
	}

	if !disableDeviceListing {
		addTool(mcp.NewTool("list_available_devices",
			mcp.WithReadOnlyHintAnnotation(true),
			mcp.WithDescription("Lists the devices available to this caller. Non-stdio callers (HTTP/SSE, any identity) see only the devices they have already acquired with acquire_device, including their session_id, mode and expires_at. The stdio MCP server instead lists every visible device, annotating the ones it holds a session on."),
		), mcpListAvailableDevicesHandler)
	}

	registerMCPPresenceTools(addTool, deviceIDOption, sessionIDOption)

	addTool(mcp.NewTool("get_window_size",
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithDescription("Gets the device window size"),
		sessionIDOption(),
	), mcpWindowSizeHandler)

	addTool(mcp.NewTool("get_device_info",
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithDescription("Gets the device information"),
		sessionIDOption(),
	), mcpDeviceInfoHandler)

	addTool(mcp.NewTool("screenshot",
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithDescription("Takes a screenshot of the device"),
		sessionIDOption(),
	), mcpScreenshotHandler)

	addTool(mcp.NewTool("dump_xml",
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithDescription("Dumps the UI hierarchy as XML"),
		sessionIDOption(),
	), mcpDumpXMLHandler)

	addTool(mcp.NewTool("list_elements_on_screen",
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithDescription("Lists the UI elements currently visible on screen with their type, text/label, id, bounds and center coordinates. Prefer this over dump_xml when locating a target to tap: use the reported center coordinates with tap, and list again after the screen changes"),
		sessionIDOption(),
		mcp.WithString("format",
			mcp.Enum("text", "json"),
			mcp.DefaultString("text"),
			mcp.Description("Output format: text (default) is one compact line per element, json is a structured array"),
		),
	), mcpListElementsOnScreenHandler)

	addTool(mcp.NewTool("tap",
		mcp.WithDescription("Simulates a tap on the device. Coordinates can be provided either in device pixels, or normalized against an image width/height (e.g. the screenshot dimensions) in which case they are scaled to the device screen automatically"),
		sessionIDOption(),
		mcp.WithNumber("x",
			mcp.Required(),
			mcp.Description("The x coordinate"),
		),
		mcp.WithNumber("y",
			mcp.Required(),
			mcp.Description("The y coordinate"),
		),
		mcp.WithNumber("width",
			mcp.Description("Optional width of the normalized coordinate space (e.g. screenshot width). Must be provided together with height"),
		),
		mcp.WithNumber("height",
			mcp.Description("Optional height of the normalized coordinate space (e.g. screenshot height). Must be provided together with width"),
		),
	), mcpDeviceTapHandler)

	addTool(mcp.NewTool("swipe",
		mcp.WithDescription("Simulates a swipe gesture on the device. Coordinates can be provided either in device pixels, or normalized against an image width/height (e.g. the screenshot dimensions) in which case they are scaled to the device screen automatically"),
		sessionIDOption(),
		mcp.WithNumber("x1",
			mcp.Required(),
			mcp.Description("The starting x coordinate"),
		),
		mcp.WithNumber("y1",
			mcp.Required(),
			mcp.Description("The starting y coordinate"),
		),
		mcp.WithNumber("x2",
			mcp.Required(),
			mcp.Description("The ending x coordinate"),
		),
		mcp.WithNumber("y2",
			mcp.Required(),
			mcp.Description("The ending y coordinate"),
		),
		mcp.WithNumber("durationMs",
			mcp.Description("Duration of the swipe in milliseconds, default 500"),
		),
		mcp.WithNumber("width",
			mcp.Description("Optional width of the normalized coordinate space (e.g. screenshot width). Must be provided together with height"),
		),
		mcp.WithNumber("height",
			mcp.Description("Optional height of the normalized coordinate space (e.g. screenshot height). Must be provided together with width"),
		),
	), mcpSwipeHandler)

	addTool(mcp.NewTool("input_text",
		mcp.WithDescription("Send input text to device"),
		sessionIDOption(),
		mcp.WithString("text",
			mcp.Required(),
			mcp.Description("The text to send"),
		),
	), mcpInputTextHandler)

	addTool(mcp.NewTool("clear_text",
		mcp.WithDescription("Select all text in the currently focused input field and delete it"),
		sessionIDOption(),
	), mcpClearTextHandler)

	addTool(mcp.NewTool("press_key",
		mcp.WithDescription("Press a hardware key on the device, optionally with modifier keys (metaState) for combination key events"),
		sessionIDOption(),
		mcp.WithString("key",
			mcp.Required(),
			mcp.Description("The key to press (case-insensitive). Supported: home, back, menu, recents, power, volume_up, volume_down, a-z, 0-9, tab, space, enter, escape, backspace, delete, dpad keys, dpad_center and common punctuation."),
		),
		mcp.WithNumber("metaState",
			mcp.Description("Optional bitmask of modifier keys (AndroidKeyEventMeta). e.g. Ctrl=0x1000, Alt=0x2, Shift=0x1. Combination key support is HarmonyOS only."),
		),
	), mcpPressKeyHandler)

	addTool(mcp.NewTool("set_location",
		mcp.WithDescription("Sets the device's simulated GPS location. Supported on Android emulators, Huawei CPH cloudphones, iOS simulators, iPhones, vphone devices and MYT cloud phones"),
		sessionIDOption(),
		mcp.WithNumber("latitude",
			mcp.Required(),
			mcp.Description("Latitude in degrees, from -90 to 90"),
		),
		mcp.WithNumber("longitude",
			mcp.Required(),
			mcp.Description("Longitude in degrees, from -180 to 180"),
		),
		mcp.WithNumber("altitude",
			mcp.Description("Optional altitude in meters. Physical iOS devices only support latitude and longitude and reject altitude"),
		),
	), mcpSetLocationHandler)

	addTool(mcp.NewTool("clear_location",
		mcp.WithDescription("Clears the device's simulated GPS location. Android emulators, Huawei CPH cloudphones and MYT cloud phones cannot clear a simulated location"),
		sessionIDOption(),
	), mcpClearLocationHandler)

	addTool(mcp.NewTool("open_url",
		mcp.WithDescription("Opens an http or https URL on the device. Supported on Android, MYT cloud phones, iOS simulators and vphone devices; other platforms return unsupported"),
		sessionIDOption(),
		mcp.WithString("url",
			mcp.Required(),
			mcp.Description("The http or https URL to open"),
		),
	), mcpOpenURLHandler)

	addTool(mcp.NewTool("set_language",
		mcp.WithDescription("Sets the device's system language. Supported on Android emulators, Huawei CPH cloudphones and iOS simulators; other devices return unsupported"),
		sessionIDOption(),
		mcp.WithString("language",
			mcp.Required(),
			mcp.Description("BCP-47 language tag, e.g. zh-CN or en-US"),
		),
	), mcpSetLanguageHandler)

	addTool(mcp.NewTool("set_country",
		mcp.WithDescription("Sets the device's system country/region. Supported on Android emulators and iOS simulators; other devices return unsupported"),
		sessionIDOption(),
		mcp.WithString("country",
			mcp.Required(),
			mcp.Description("ISO 3166-1 alpha-2 country code, e.g. CN or US"),
		),
	), mcpSetCountryHandler)

	addTool(mcp.NewTool("set_timezone",
		mcp.WithDescription("Sets the device's system timezone and disables automatic timezone updates where supported. Supported on Android emulators and iOS simulators; other devices return unsupported"),
		sessionIDOption(),
		mcp.WithString("timezone",
			mcp.Required(),
			mcp.Description("IANA timezone name, e.g. Asia/Shanghai or America/New_York"),
		),
	), mcpSetTimezoneHandler)

	addTool(mcp.NewTool("shell",
		mcp.WithDescription("Runs a shell command on the device and returns its output. Only supported on Android and HarmonyOS devices"),
		sessionIDOption(),
		mcp.WithString("command",
			mcp.Required(),
			mcp.Description("The shell command to run"),
		),
		mcp.WithNumber("timeout",
			mcp.Description("Optional timeout in milliseconds. Runs without a timeout when omitted or <= 0"),
		),
	), mcpShellHandler)

	addTool(mcp.NewTool("find_elements_by_xpath",
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithDescription("Finds elements by XPath and returns their XML representations as an array"),
		sessionIDOption(),
		mcp.WithString("xpath",
			mcp.Required(),
			mcp.Description("The XPath query to find elements"),
		),
	), mcpFindElementByXpathHandler)

	addTool(mcp.NewTool("app_list",
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithDescription("Lists installed app IDs on the device"),
		sessionIDOption(),
		mcp.WithString("scope",
			mcp.Enum("user", "system", "all"),
			mcp.Description("Which apps to list: user (default), system, or all"),
		),
	), mcpAppListHandler)

	addTool(mcp.NewTool("app_start",
		mcp.WithDescription("Starts an app by app_id. On Android, resolves the launcher activity when activity is omitted"),
		sessionIDOption(),
		mcp.WithString("app_id",
			mcp.Required(),
			mcp.Description("The app ID (Android package, iOS bundle ID, or HarmonyOS bundle name)"),
		),
		mcp.WithString("activity",
			mcp.Description("Optional activity/ability name. Android only; when omitted the launcher activity is resolved"),
		),
	), mcpAppStartHandler)

	addTool(mcp.NewTool("app_stop",
		mcp.WithDescription("Stops an app by app_id"),
		sessionIDOption(),
		mcp.WithString("app_id",
			mcp.Required(),
			mcp.Description("The app ID (Android package, iOS bundle ID, or HarmonyOS bundle name)"),
		),
	), mcpAppStopHandler)

	addTool(mcp.NewTool("app_current",
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithDescription("Returns the foreground app and activity/ability"),
		sessionIDOption(),
	), mcpAppCurrentHandler)

	return mcpServer, toolsOrder
}

func buildSSEServer(disableDeviceListing bool) *http.ServeMux {
	mcpServer, toolsOrder := buildMCPServer(disableDeviceListing)

	sseServer := server.NewSSEServer(
		mcpServer,
		server.WithStaticBasePath("/mcp"),
		server.WithUseFullURLForMessageEndpoint(true),
		// Propagate the original query (including ?token=) to the message
		// endpoint so token-in-URL clients stay authenticated on POST.
		server.WithAppendQueryToMessageEndpoint(),
		// Copy the resolved identity into the context of tool handlers.
		server.WithSSEContextFunc(mcpContextWithIdentity),
	)

	// Modern streamable HTTP transport (MCP 2025-03-26), served at /mcp/http.
	// Legacy SSE clients use /mcp/sse; newer clients such as Pi require
	// streamable HTTP. The path lives under /mcp/ (rather than at /mcp) so it
	// does not collide with the frontend's /mcp page route.
	streamableServer := server.NewStreamableHTTPServer(
		mcpServer,
		server.WithEndpointPath("/mcp/http"),
		server.WithHTTPContextFunc(mcpContextWithIdentity),
	)

	mux := http.NewServeMux()
	// /mcp/sse serves both the legacy SSE transport and the streamable HTTP
	// transport so existing clients can keep their URL after upgrading. Legacy
	// SSE clients only GET /mcp/sse and POST to /mcp/message, whereas
	// streamable HTTP clients POST straight to the endpoint (and carry
	// Mcp-Session-Id on later GET/DELETE requests).
	mux.Handle("/mcp/sse", mcpSSEHandler(sseServer.SSEHandler(), streamableServer))
	mux.Handle("/mcp/message", sseServer.MessageHandler())
	mux.Handle("/mcp/http", streamableServer)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		log.Println(r.RequestURI)
		io.WriteString(w, "MCP Server is running.\n")
	})

	type ToolInfo struct {
		Name        string `json:"name"`
		Description string `json:"description"`
	}
	mux.HandleFunc("/mcp/tools", func(w http.ResponseWriter, r *http.Request) {
		tools := []ToolInfo{}
		for _, toolName := range toolsOrder {
			tool := mcpServer.GetTool(toolName)
			tools = append(tools, ToolInfo{
				Name:        tool.Tool.Name,
				Description: tool.Tool.Description,
			})
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]interface{}{
			"code": 0,
			"data": tools,
		})
	})
	return mux
}
