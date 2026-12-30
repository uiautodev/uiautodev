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
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/uiautodev/uiautodev/webserver/cluster"
)

const argDeviceID = "device_id"

// ClipboardAction is the action argument of the clipboard tool.
type ClipboardAction string

const (
	// ClipboardActionRead returns the current clipboard content.
	ClipboardActionRead ClipboardAction = "read"
	// ClipboardActionWrite replaces the clipboard with the text argument.
	ClipboardActionWrite ClipboardAction = "write"
)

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
	x, y, ref, err := tapPointFromArgs(ctx, req, d)
	if err != nil {
		return nil, err
	}
	if err := d.TapContext(ctx, x, y); err != nil {
		return nil, err
	}
	if ref != "" {
		return mcp.NewToolResultText(fmt.Sprintf("Tapped %s at (%d, %d)", ref, x, y)), nil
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

// toolNumberArg reads one numeric argument, naming it in the error.
func toolNumberArg(req mcp.CallToolRequest, name string) (float64, error) {
	value, ok := req.GetArguments()[name].(float64)
	if !ok {
		return 0, fmt.Errorf("invalid %s argument", name)
	}
	return value, nil
}

// tapPointFromArgs resolves a gesture point from either an element ref or an
// x/y pair normalized against the optional width/height space, matching tap.
func tapPointFromArgs(ctx context.Context, req mcp.CallToolRequest, d *device.DeviceWrapper) (int, int, string, error) {
	x, y, ref, found, err := elementRefPoint(ctx, req)
	if err != nil {
		return 0, 0, "", err
	}
	if found {
		if err := rejectRefWithNormalizedSpace(req); err != nil {
			return 0, 0, "", err
		}
		return x, y, ref, nil
	}
	if req.GetArguments()["x"] == nil && req.GetArguments()["y"] == nil {
		return 0, 0, "", errors.New("missing x/y or ref argument")
	}
	xf, err := toolNumberArg(req, "x")
	if err != nil {
		return 0, 0, "", err
	}
	yf, err := toolNumberArg(req, "y")
	if err != nil {
		return 0, 0, "", err
	}
	x, y, err = normalizeTapCoordsContext(ctx, xf, yf, req.GetArguments()["width"], req.GetArguments()["height"], d)
	return x, y, "", err
}

func mcpDoubleTapHandler(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	d, err := getDeviceFromArgs(ctx, req)
	if err != nil {
		return nil, err
	}
	x, y, ref, err := tapPointFromArgs(ctx, req, d)
	if err != nil {
		return nil, err
	}
	if err := d.TapContext(ctx, x, y); err != nil {
		return nil, err
	}
	// Android recognizes a double tap only when the second one lands inside the
	// tap timeout, which every supported platform keeps above 100ms.
	select {
	case <-time.After(80 * time.Millisecond):
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if err := d.TapContext(ctx, x, y); err != nil {
		return nil, err
	}
	if ref != "" {
		return mcp.NewToolResultText(fmt.Sprintf("Double-tapped %s at (%d, %d)", ref, x, y)), nil
	}
	return mcp.NewToolResultText(fmt.Sprintf("Double-tapped at (%d, %d)", x, y)), nil
}

func mcpLongPressHandler(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	d, err := getDeviceFromArgs(ctx, req)
	if err != nil {
		return nil, err
	}
	x, y, ref, err := tapPointFromArgs(ctx, req, d)
	if err != nil {
		return nil, err
	}
	durationMs := 1000
	if ms, ok := req.GetArguments()["durationMs"].(float64); ok && ms > 0 {
		durationMs = int(ms)
	}
	if err := d.LongPressContext(ctx, x, y, durationMs); err != nil {
		return nil, err
	}
	if ref != "" {
		return mcp.NewToolResultText(fmt.Sprintf("Long-pressed %s at (%d, %d) for %d ms", ref, x, y, durationMs)), nil
	}
	return mcp.NewToolResultText(fmt.Sprintf("Long-pressed (%d, %d) for %d ms", x, y, durationMs)), nil
}

func mcpDragHandler(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	d, err := getDeviceFromArgs(ctx, req)
	if err != nil {
		return nil, err
	}
	x1, y1, ref, foundStart, err := elementRefPoint(ctx, req)
	if err != nil {
		return nil, err
	}
	if !foundStart {
		x1f, err := toolNumberArg(req, "x1")
		if err != nil {
			return nil, errors.New("missing x1/y1 or ref argument")
		}
		y1f, err := toolNumberArg(req, "y1")
		if err != nil {
			return nil, errors.New("missing x1/y1 or ref argument")
		}
		x1, y1 = int(x1f), int(y1f)
	} else if err := rejectRefWithNormalizedSpace(req); err != nil {
		return nil, err
	}
	x2f, err := toolNumberArg(req, "x2")
	if err != nil {
		return nil, err
	}
	y2f, err := toolNumberArg(req, "y2")
	if err != nil {
		return nil, err
	}
	x2, y2 := int(x2f), int(y2f)
	durationMs := 600
	if ms, ok := req.GetArguments()["durationMs"].(float64); ok && ms > 0 {
		durationMs = int(ms)
	}
	nx1, ny1, nx2, ny2, err := normalizeSwipeCoordsContext(ctx, float64(x1), float64(y1), float64(x2), float64(y2),
		req.GetArguments()["width"], req.GetArguments()["height"], d)
	if err != nil {
		return nil, err
	}
	if err := d.SwipeContext(ctx, nx1, ny1, nx2, ny2, durationMs); err != nil {
		return nil, err
	}
	if ref != "" {
		return mcp.NewToolResultText(fmt.Sprintf("Dragged %s at (%d, %d) to (%d, %d) over %d ms", ref, nx1, ny1, nx2, ny2, durationMs)), nil
	}
	return mcp.NewToolResultText(fmt.Sprintf("Dragged from (%d, %d) to (%d, %d) over %d ms", nx1, ny1, nx2, ny2, durationMs)), nil
}

func mcpFillTextHandler(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	d, err := getDeviceFromArgs(ctx, req)
	if err != nil {
		return nil, err
	}
	text, ok := req.GetArguments()["text"].(string)
	if !ok {
		return nil, errors.New("missing or invalid text argument")
	}
	if err := d.ClearTextContext(ctx); err != nil {
		return nil, err
	}
	if err := d.InputTextContext(ctx, text); err != nil {
		return nil, err
	}
	return mcp.NewToolResultText(fmt.Sprintf("Filled text: %s", text)), nil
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
	if err := d.InputTextContext(ctx, text); err != nil {
		return nil, err
	}
	submit, _ := req.GetArguments()["submit"].(bool)
	if submit {
		if err := d.PressKeyContext(ctx, device.KeyEnter, 0); err != nil {
			return nil, err
		}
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

func mcpClipboardHandler(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	d, err := getDeviceFromArgs(ctx, req)
	if err != nil {
		return nil, err
	}
	clipboard, err := clipboardDevice(d)
	if err != nil {
		return nil, err
	}
	action, _ := req.GetArguments()["action"].(string)
	switch ClipboardAction(action) {
	case ClipboardActionRead:
		content, err := clipboard.ReadClipboard()
		if err != nil {
			return nil, err
		}
		if content.Kind == device.ClipboardKindImage {
			bytes, mime := 0, ""
			if content.Image != nil {
				mime = content.Image.Mime
				bytes = len(content.Image.Data) * 3 / 4
			}
			return mcp.NewToolResultJSON(map[string]any{"kind": "image", "mime": mime, "bytes": bytes})
		}
		return mcp.NewToolResultJSON(map[string]any{"kind": "text", "text": content.Text})
	case ClipboardActionWrite:
		text, ok := req.GetArguments()["text"].(string)
		if !ok {
			return nil, errors.New("missing or invalid text argument; action=write needs text")
		}
		content := device.NormalizeClipboardContent(device.ClipboardContent{
			Kind: device.ClipboardKindText,
			Text: text,
		})
		if err := content.Validate(); err != nil {
			return nil, err
		}
		if err := clipboard.WriteClipboard(content); err != nil {
			return nil, err
		}
		return mcp.NewToolResultJSON(map[string]any{"kind": "text", "text": text})
	default:
		return nil, fmt.Errorf("invalid action %q, valid values: read, write", action)
	}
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
const screenElementsHeader = "One element per line: ref Type text= label= name= value= id= at=x,y size=WxH center=x,y [focused] [selected] [checked] [disabled]"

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
	// Remember this listing so tap/long_press/drag can address elements by ref.
	if key, err := elementRefKey(ctx, req); err == nil {
		mcpElementRefs.store(key, elements)
	}
	format, _ := req.GetArguments()["format"].(string)
	switch format {
	case "", "text":
		return mcp.NewToolResultText(formatScreenElementsText(elements)), nil
	case "json":
		return mcp.NewToolResultJSON(map[string]any{"elements": screenElementsWithRefs(elements)})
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
		lines = append(lines, elementRef(element.Index)+" "+formatScreenElementLine(element))
	}
	return strings.Join(lines, "\n")
}

// mcpScreenElement is a ScreenElement annotated with the ref that
// list_elements_on_screen accepts for gestures.
type mcpScreenElement struct {
	device.ScreenElement
	Ref string `json:"ref"`
}

func screenElementsWithRefs(elements []device.ScreenElement) []mcpScreenElement {
	annotated := make([]mcpScreenElement, 0, len(elements))
	for _, element := range elements {
		annotated = append(annotated, mcpScreenElement{ScreenElement: element, Ref: elementRef(element.Index)})
	}
	return annotated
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

func mcpAppInstallHandler(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	packagePath, _ := req.GetArguments()["path"].(string)
	packageURL, _ := req.GetArguments()["url"].(string)
	if (packagePath == "") == (packageURL == "") {
		return nil, errors.New("exactly one of path or url is required")
	}
	// A host path is a filesystem capability: only the local stdio server may
	// read it. HTTP/SSE callers are remote by definition and must fetch the
	// package over URL instead, so a leaked token cannot install arbitrary
	// files from the server disk.
	if packagePath != "" {
		identity := mcpIdentityFromContext(ctx)
		if identity == nil || identity.Source != AuthSourceMCP {
			return nil, errors.New("path is only supported by the stdio MCP server; HTTP/SSE callers must pass url")
		}
	}
	controller, err := appControllerFromArgs(ctx, req)
	if err != nil {
		return nil, err
	}
	installedSource := packagePath
	appName := filepath.Base(packagePath)
	if packageURL != "" {
		source, name, err := parseAppPackageURL(packageURL, controller.PackageExtension())
		if err != nil {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		downloaded, err := downloadAppPackage(ctx, appPackageHTTPClient, source, controller.PackageExtension(), nil)
		if err != nil {
			return nil, err
		}
		defer os.Remove(downloaded)
		packagePath = downloaded
		installedSource = source
		if filepath.Ext(name) == "" {
			name += controller.PackageExtension()
		}
		appName = name
	}
	path := packagePath
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("cannot read package %q: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("package %q is not a regular file", path)
	}
	if info.Size() == 0 {
		return nil, fmt.Errorf("package %q is empty", path)
	}
	if info.Size() > maxAppPackageBytes {
		return nil, fmt.Errorf("package is larger than %d bytes", maxAppPackageBytes)
	}
	ext := controller.PackageExtension()
	if !strings.EqualFold(filepath.Ext(path), ext) {
		return nil, fmt.Errorf("package %q must have the %s extension for this device", path, ext)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// The installer interface is blocking, so a batch timeout cannot interrupt
	// an install already streaming; the check above only shortens the window.
	if err := device.InstallAppWithProgress(controller, path, nil); err != nil {
		return nil, err
	}
	return mcp.NewToolResultJSON(map[string]any{"installed": installedSource, "app": appName})
}

func mcpAppUninstallHandler(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	controller, err := appControllerFromArgs(ctx, req)
	if err != nil {
		return nil, err
	}
	appID, ok := req.GetArguments()["app_id"].(string)
	if !ok || appID == "" {
		return nil, errors.New("missing or invalid app_id argument")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := controller.UninstallApp(appID); err != nil {
		return nil, err
	}
	return mcp.NewToolResultJSON(map[string]any{"app_id": appID, "uninstalled": true})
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

// mcpListedDevice is one entry of list_devices: the device and, when the
// caller holds a session on it, that session.
type mcpListedDevice struct {
	DeviceID  string           `json:"device_id"`
	Platform  string           `json:"platform,omitempty"`
	SessionID string           `json:"session_id,omitempty"`
	Mode      DeviceAccessMode `json:"mode,omitempty"`
	ExpiresAt *time.Time       `json:"expires_at,omitempty"`
}

// mcpListDevicesHandler lists the devices a caller can use. A stdio
// MCP server reports every visible device; every other caller reports only the
// devices it has already acquired, because listing the rest is done by the
// acquire flow and must not leak the inventory.
func mcpListDevicesHandler(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	identity := mcpIdentityFromContext(ctx)
	if identity == nil {
		return nil, errors.New("identity required")
	}
	filter := deviceFilterFromContext(ctx)

	devices := make(map[string]mcpListedDevice)
	stdioInventory := identity.Source == AuthSourceMCP
	if stdioInventory {
		for platform, ids := range listDevicesByPlatform(ctx, allDeviceTypes()) {
			for _, id := range ids {
				devices[id] = mcpListedDevice{DeviceID: id, Platform: platform}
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

	list := make([]mcpListedDevice, 0, len(devices))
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
	// handlers keeps the wrapped handlers so batch_commands runs a step through
	// exactly the same presence, read-only and timeout checks as a direct call.
	handlers := make(map[string]server.ToolHandlerFunc)
	addTool := func(tool mcp.Tool, handler server.ToolHandlerFunc) {
		gate.register(tool)
		wrapped := withMCPToolTimeout(tool.Name, mcpToolTimeout(tool.Name), handler)
		mcpServer.AddTool(tool, wrapped)
		handlers[tool.Name] = wrapped
		toolsOrder = append(toolsOrder, tool.Name)
	}

	deviceIDDesc := `The device ID to operate on, e.g. "a-SERIAL" for a local device or "r-SLAVEID-a-SERIAL" for a remote device.`
	if !disableDeviceListing {
		deviceIDDesc += ` Use acquire_device to get a session_id for it; list_devices shows the sessions you already hold.`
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
		addTool(mcp.NewTool(toolListDevices,
			mcp.WithReadOnlyHintAnnotation(true),
			mcp.WithDescription("Lists devices. The stdio MCP server returns every visible device, annotating the ones it holds a session on. HTTP/SSE callers see only devices they already acquired with acquire_device, including their session_id, mode and expires_at."),
		), mcpListDevicesHandler)
		addTool(mcp.NewTool(toolListAvailableDevices,
			mcp.WithReadOnlyHintAnnotation(true),
			mcp.WithDescription("Deprecated alias of list_devices; use list_devices instead."),
		), mcpListDevicesHandler)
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
		mcp.WithDescription("Taps an element by its ref from the latest list_elements_on_screen call, or taps pixel/normalized coordinates. Prefer ref: it survives layout differences between devices"),
		sessionIDOption(),
		mcp.WithString("ref",
			mcp.Description("Element reference from the latest list_elements_on_screen result, e.g. \"@e5\". When given, x and y are ignored"),
		),
		mcp.WithNumber("x",
			mcp.Description("The x coordinate; required unless ref is given"),
		),
		mcp.WithNumber("y",
			mcp.Description("The y coordinate; required unless ref is given"),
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

	addTool(mcp.NewTool("double_tap",
		mcp.WithDescription("Double-taps an element by ref, or at x,y. Coordinates accept the same width/height normalization as tap"),
		sessionIDOption(),
		mcp.WithString("ref", mcp.Description("Element reference from the latest list_elements_on_screen result, e.g. \"@e5\". When given, x and y are ignored")),
		mcp.WithNumber("x", mcp.Description("The x coordinate in device pixels, or in the normalized space when width is provided; required unless ref is given")),
		mcp.WithNumber("y", mcp.Description("The y coordinate in device pixels, or in the normalized space when height is provided; required unless ref is given")),
		mcp.WithNumber("width", mcp.Description("Normalized coordinate space width; omit to pass device pixels")),
		mcp.WithNumber("height", mcp.Description("Normalized coordinate space height; omit to pass device pixels")),
	), mcpDoubleTapHandler)

	addTool(mcp.NewTool("long_press",
		mcp.WithDescription("Long-presses an element by ref, or at x,y, for durationMs: to open a context menu, select text or enter reorder mode. Coordinates accept the same width/height normalization as tap"),
		sessionIDOption(),
		mcp.WithString("ref", mcp.Description("Element reference from the latest list_elements_on_screen result, e.g. \"@e5\". When given, x and y are ignored")),
		mcp.WithNumber("x", mcp.Description("The x coordinate in device pixels, or in the normalized space when width is provided; required unless ref is given")),
		mcp.WithNumber("y", mcp.Description("The y coordinate in device pixels, or in the normalized space when height is provided; required unless ref is given")),
		mcp.WithNumber("durationMs", mcp.Description("How long to hold, in milliseconds (default 1000)")),
		mcp.WithNumber("width", mcp.Description("Normalized coordinate space width; omit to pass device pixels")),
		mcp.WithNumber("height", mcp.Description("Normalized coordinate space height; omit to pass device pixels")),
	), mcpLongPressHandler)

	addTool(mcp.NewTool("drag",
		mcp.WithDescription("Drags one finger from (x1,y1) or from an element ref to (x2,y2), for sliders, reordering and drag-and-drop. Coordinates accept the same width/height normalization as swipe"),
		sessionIDOption(),
		mcp.WithString("ref", mcp.Description("Optional start element ref from the latest list_elements_on_screen result; when given, x1 and y1 are ignored")),
		mcp.WithNumber("x1", mcp.Description("Start x in device pixels, or in the normalized space when width is provided; required unless ref is given")),
		mcp.WithNumber("y1", mcp.Description("Start y in device pixels, or in the normalized space when height is provided; required unless ref is given")),
		mcp.WithNumber("x2", mcp.Required(), mcp.Description("End x in device pixels, or in the normalized space when width is provided")),
		mcp.WithNumber("y2", mcp.Required(), mcp.Description("End y in device pixels, or in the normalized space when height is provided")),
		mcp.WithNumber("durationMs", mcp.Description("How long the drag takes, in milliseconds (default 600)")),
		mcp.WithNumber("width", mcp.Description("Normalized coordinate space width; omit to pass device pixels")),
		mcp.WithNumber("height", mcp.Description("Normalized coordinate space height; omit to pass device pixels")),
	), mcpDragHandler)

	addTool(mcp.NewTool("input_text",
		mcp.WithDescription("Send input text to device. Set submit to press Enter afterwards"),
		sessionIDOption(),
		mcp.WithString("text",
			mcp.Required(),
			mcp.Description("The text to send"),
		),
		mcp.WithBoolean("submit", mcp.Description("Press Enter after typing, e.g. to submit a search or login form")),
	), mcpInputTextHandler)

	addTool(mcp.NewTool("fill_text",
		mcp.WithDescription("Replaces the focused text field with text: clears the current content first, then types the new value"),
		sessionIDOption(),
		mcp.WithString("text", mcp.Required(), mcp.Description("The new text for the focused field")),
	), mcpFillTextHandler)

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

	addTool(mcp.NewTool("clipboard",
		mcp.WithDescription("Reads or replaces the device clipboard text. Android and HarmonyOS support this; iOS and the demo device return unsupported"),
		sessionIDOption(),
		mcp.WithString("action", mcp.Required(), mcp.Enum("read", "write"), mcp.Description("read returns the current clipboard content; write replaces it with text")),
		mcp.WithString("text", mcp.Description("The text to write; required when action is write")),
	), mcpClipboardHandler)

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

	addTool(mcp.NewTool("app_install",
		mcp.WithDescription("Installs a package from a path on the uiautodev host or from an http(s) URL. Pass exactly one of path or url. The extension must match the platform package file: apk for Android and MYT cloud phones, hap for HarmonyOS, ipa for iOS; URL downloads use that extension even when the URL has none"),
		sessionIDOption(),
		mcp.WithString("path", mcp.Description("Absolute path to the package on the machine running uiautodev. Only accepted by the stdio MCP server; HTTP/SSE callers must use url")),
		mcp.WithString("url", mcp.Description("http(s) URL the uiautodev server downloads and installs; use this from remote HTTP/SSE clients that cannot share a filesystem. Non-public addresses are rejected")),
	), mcpAppInstallHandler)

	addTool(mcp.NewTool("app_uninstall",
		mcp.WithDescription("Uninstalls an app by its package ID / bundle ID"),
		sessionIDOption(),
		mcp.WithString("app_id", mcp.Required(), mcp.Description("Package name (Android), bundle ID (iOS) or bundle name (HarmonyOS)")),
	), mcpAppUninstallHandler)

	addTool(mcp.NewTool("batch_commands",
		mcp.WithDescription("Runs several tool calls in one round trip, e.g. tap, wait, type, submit then list_elements_on_screen. Steps run in order, each step reuses the batch session_id unless it sets its own, and execution stops at the first failing step"),
		sessionIDOption(),
		mcp.WithArray("commands",
			mcp.Required(),
			mcp.Description("Ordered steps: [{\"tool\": \"tap\", \"arguments\": {\"ref\": \"@e5\"}, \"delayMs\": 300}]. acquire_device, release_device, list_devices, list_available_devices and batch_commands cannot be used as steps"),
			mcp.Items(map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tool":      map[string]any{"type": "string", "description": "Tool name to run"},
					"arguments": map[string]any{"type": "object", "description": "Tool arguments; session_id is added automatically"},
					"delayMs":   map[string]any{"type": "number", "description": "Delay before this step, in milliseconds"},
				},
				"required": []string{"tool"},
			}),
		),
		mcp.WithNumber("delayMs", mcp.Description("Default delay before each step after the first, in milliseconds")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return mcpBatchCommandsHandler(ctx, req, mcpToolDispatcher{gate: gate, handlers: handlers})
	})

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
