package webserver

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/uiautodev/uiautodev/webserver/device"
)

func TestGetDeviceFromArgs(t *testing.T) {
	tests := []struct {
		name    string
		args    map[string]any
		wantErr bool
	}{
		{name: "missing device_id", args: map[string]any{}, wantErr: true},
		{name: "empty device_id", args: map[string]any{argDeviceID: ""}, wantErr: true},
		{name: "non-string device_id", args: map[string]any{argDeviceID: 123}, wantErr: true},
		{name: "invalid device_id prefix", args: map[string]any{argDeviceID: "zz-invalid"}, wantErr: true},
		{name: "valid android device", args: map[string]any{argDeviceID: "a-test"}, wantErr: false},
		{name: "valid harmony device", args: map[string]any{argDeviceID: "h-test"}, wantErr: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := mcp.CallToolRequest{
				Params: mcp.CallToolParams{
					Name:      "test",
					Arguments: tt.args,
				},
			}
			_, err := getDeviceFromArgs(context.Background(), req)
			if (err != nil) != tt.wantErr {
				t.Errorf("getDeviceFromArgs() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestNormalizedScaleFactors(t *testing.T) {
	tests := []struct {
		name   string
		width  float64
		height float64
		devW   int
		devH   int
		wantSX float64
		wantSY float64
	}{
		{name: "identity when canvas matches device", width: 1080, height: 1920, devW: 1080, devH: 1920, wantSX: 1, wantSY: 1},
		{name: "scaled down canvas", width: 540, height: 960, devW: 1080, devH: 1920, wantSX: 2, wantSY: 2},
		{name: "scaled up canvas", width: 2160, height: 3840, devW: 1080, devH: 1920, wantSX: 0.5, wantSY: 0.5},
		{name: "non-uniform scale", width: 1000, height: 2000, devW: 100, devH: 200, wantSX: 0.1, wantSY: 0.1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotSX, gotSY := normalizedScaleFactors(tt.devW, tt.devH, tt.width, tt.height)
			if gotSX != tt.wantSX || gotSY != tt.wantSY {
				t.Errorf("normalizedScaleFactors(%d, %d, %v, %v) = (%v, %v), want (%v, %v)",
					tt.devW, tt.devH, tt.width, tt.height, gotSX, gotSY, tt.wantSX, tt.wantSY)
			}
		})
	}
}

func TestNormalizeTapCoords(t *testing.T) {
	dev, err := device.NewDevice("a-test")
	if err != nil {
		t.Fatalf("failed to create test device: %v", err)
	}
	t.Run("no width/height passes through", func(t *testing.T) {
		x, y, err := normalizeTapCoords(100.5, 200.5, nil, nil, dev)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if x != 100 || y != 200 {
			t.Errorf("got (%d, %d), want (100, 200)", x, y)
		}
	})
	t.Run("non-numeric width with numeric height errors", func(t *testing.T) {
		_, _, err := normalizeTapCoords(1, 1, "1080", 1920.0, dev)
		if err == nil {
			t.Fatal("expected error for non-numeric width with numeric height, got nil")
		}
	})
	t.Run("missing height errors", func(t *testing.T) {
		_, _, err := normalizeTapCoords(1, 1, 1080.0, nil, dev)
		if err == nil {
			t.Fatal("expected error when only width is provided, got nil")
		}
	})
	t.Run("missing width errors", func(t *testing.T) {
		_, _, err := normalizeTapCoords(1, 1, nil, 1920.0, dev)
		if err == nil {
			t.Fatal("expected error when only height is provided, got nil")
		}
	})
	t.Run("zero width errors", func(t *testing.T) {
		_, _, err := normalizeTapCoords(1, 1, 0.0, 1920.0, dev)
		if err == nil {
			t.Fatal("expected error for non-positive width, got nil")
		}
	})
}

func TestNormalizeSwipeCoords(t *testing.T) {
	dev, err := device.NewDevice("a-test")
	if err != nil {
		t.Fatalf("failed to create test device: %v", err)
	}
	t.Run("no width/height passes through", func(t *testing.T) {
		x1, y1, x2, y2, err := normalizeSwipeCoords(10.5, 20.5, 30.5, 40.5, nil, nil, dev)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if x1 != 10 || y1 != 20 || x2 != 30 || y2 != 40 {
			t.Errorf("got (%d, %d, %d, %d), want (10, 20, 30, 40)", x1, y1, x2, y2)
		}
	})
	t.Run("missing height errors", func(t *testing.T) {
		_, _, _, _, err := normalizeSwipeCoords(1, 1, 2, 2, 1080.0, nil, dev)
		if err == nil {
			t.Fatal("expected error when only width is provided, got nil")
		}
	})
	t.Run("zero height errors", func(t *testing.T) {
		_, _, _, _, err := normalizeSwipeCoords(1, 1, 2, 2, 1080.0, 0.0, dev)
		if err == nil {
			t.Fatal("expected error for non-positive height, got nil")
		}
	})
}

func TestMcpListAvailableDevicesHandler(t *testing.T) {
	stdioIdentity := testMCPIdentity("mcp:list", "mcp-list")
	// The stdio server lists every visible device.
	stdioCtx := context.WithValue(context.Background(), mcpIdentityContextKey{}, stdioIdentity)

	req := mcp.CallToolRequest{Params: mcp.CallToolParams{
		Name:      "list_devices",
		Arguments: map[string]any{},
	}}
	result, err := mcpListDevicesHandler(stdioCtx, req)
	require.NoError(t, err)
	var body struct {
		Devices []mcpListedDevice `json:"devices"`
	}
	text, ok := result.Content[0].(mcp.TextContent)
	require.True(t, ok)
	require.NotEmpty(t, text.Text)
	require.NoError(t, json.Unmarshal([]byte(text.Text), &body))
	for _, entry := range body.Devices {
		assert.NotEmpty(t, entry.DeviceID)
		assert.NotEmpty(t, entry.Platform)
	}

	// The tool takes no arguments, so a requirement for identity is the only
	// failure mode.
	_, err = mcpListDevicesHandler(context.Background(), req)
	require.Error(t, err)
}

// TestMcpToolSignatures locks the tool schemas that changed: the availability
// list takes no arguments and open_url is addressed by session_id.
func TestMcpToolSignatures(t *testing.T) {
	mcpServer, _ := buildMCPServer(false)
	tools := mcpServer.ListTools()

	list, ok := tools["list_devices"]
	require.True(t, ok)
	assert.Empty(t, list.Tool.InputSchema.Properties)

	openURL, ok := tools["open_url"]
	require.True(t, ok)
	_, hasSession := openURL.Tool.InputSchema.Properties[argSessionID]
	_, hasDevice := openURL.Tool.InputSchema.Properties[argDeviceID]
	assert.True(t, hasSession, "open_url must take a session_id")
	assert.False(t, hasDevice, "open_url must not take a device_id")
	assert.Contains(t, openURL.Tool.InputSchema.Required, argSessionID)
}

func TestMcpListAvailableDevicesLegacyAlias(t *testing.T) {
	mcpServer, _ := buildMCPServer(false)
	tools := mcpServer.ListTools()
	legacy, ok := tools[toolListAvailableDevices]
	require.True(t, ok, "legacy list_available_devices alias must stay registered")
	assert.Empty(t, legacy.Tool.InputSchema.Properties)
	assert.Contains(t, legacy.Tool.Description, "Deprecated")
	assert.Contains(t, legacy.Tool.Description, toolListDevices)

	disabledServer, _ := buildMCPServer(true)
	disabledTools := disabledServer.ListTools()
	_, hasList := disabledTools[toolListDevices]
	_, hasLegacy := disabledTools[toolListAvailableDevices]
	assert.False(t, hasList)
	assert.False(t, hasLegacy)

	gate := newMCPToolGate()
	called := false
	handler := gate.middleware()(func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		called = true
		return mcp.NewToolResultText("ok"), nil
	})
	gate.register(legacy.Tool)
	result, err := handler(mcpContextWithTestIdentity(testMCPIdentity("mcp:legacy", "sess-legacy")), mcp.CallToolRequest{
		Params: mcp.CallToolParams{Name: toolListAvailableDevices},
	})
	require.NoError(t, err)
	require.False(t, result.IsError)
	assert.True(t, called)
}

// TestMcpListAvailableDevicesTokenSeesOnlyAcquired locks the token semantics:
// unlike the stdio inventory view, an API token only sees sessions it holds.
func TestMcpListAvailableDevicesTokenSeesOnlyAcquired(t *testing.T) {
	useTempConfig(t)
	useSyntheticDevices(t)
	const ownedDevice = "d-list-owned"
	const otherDevice = "d-list-other"
	presenceManagerInstance.ReleaseDevice(ownedDevice)
	presenceManagerInstance.ReleaseDevice(otherDevice)
	t.Cleanup(func() {
		presenceManagerInstance.ReleaseDevice(ownedDevice)
		presenceManagerInstance.ReleaseDevice(otherDevice)
	})

	owner := requestIdentity{
		Identity: Identity{ID: "token:list-owner", Name: "owner"},
		Source:   AuthSourceToken,
	}
	other := requestIdentity{
		Identity: Identity{ID: "token:list-other", Name: "other"},
		Source:   AuthSourceToken,
	}
	occ, perr := presenceManagerInstance.Acquire(ownedDevice, owner, AccessModeControl, false, "ip", "ua")
	require.Nil(t, perr)
	_, perr = presenceManagerInstance.Acquire(otherDevice, other, AccessModeControl, false, "ip", "ua")
	require.Nil(t, perr)

	req := mcp.CallToolRequest{Params: mcp.CallToolParams{Name: "list_devices"}}
	ctx := context.WithValue(context.Background(), mcpIdentityContextKey{}, &owner)
	result, err := mcpListDevicesHandler(ctx, req)
	require.NoError(t, err)
	text, ok := result.Content[0].(mcp.TextContent)
	require.True(t, ok)
	var body struct {
		Devices []mcpListedDevice `json:"devices"`
	}
	require.NoError(t, json.Unmarshal([]byte(text.Text), &body))
	require.Len(t, body.Devices, 1, "a token only sees the device it acquired: %s", text.Text)
	assert.Equal(t, ownedDevice, body.Devices[0].DeviceID)
	assert.Equal(t, occ.SessionID, body.Devices[0].SessionID)
	assert.Equal(t, AccessModeControl, body.Devices[0].Mode)
	assert.Equal(t, "demo", body.Devices[0].Platform)
}

// TestMcpListAvailableDevicesNestedClusterDevice ensures a session on a
// nested cluster remote device is still listed with its platform.
func TestMcpListAvailableDevicesNestedClusterDevice(t *testing.T) {
	useTempConfig(t)
	useSyntheticDevices(t)
	const nestedID = "r-s1-r-nested-d-2"
	presenceManagerInstance.ReleaseDevice(nestedID)
	t.Cleanup(func() { presenceManagerInstance.ReleaseDevice(nestedID) })

	owner := requestIdentity{
		Identity: Identity{ID: "token:list-nested", Name: "nested-owner"},
		Source:   AuthSourceToken,
	}
	occ, perr := presenceManagerInstance.Acquire(nestedID, owner, AccessModeControl, false, "ip", "ua")
	require.Nil(t, perr)

	req := mcp.CallToolRequest{Params: mcp.CallToolParams{Name: "list_devices"}}
	ctx := context.WithValue(context.Background(), mcpIdentityContextKey{}, &owner)
	result, err := mcpListDevicesHandler(ctx, req)
	require.NoError(t, err)
	text, ok := result.Content[0].(mcp.TextContent)
	require.True(t, ok)
	var body struct {
		Devices []mcpListedDevice `json:"devices"`
	}
	require.NoError(t, json.Unmarshal([]byte(text.Text), &body))
	require.Len(t, body.Devices, 1, "nested remote device must be listed: %s", text.Text)
	assert.Equal(t, nestedID, body.Devices[0].DeviceID)
	assert.Equal(t, "demo", body.Devices[0].Platform)
	assert.Equal(t, occ.SessionID, body.Devices[0].SessionID)
	assert.Equal(t, AccessModeControl, body.Devices[0].Mode)
}

func TestDeviceTypeForID(t *testing.T) {
	tests := []struct {
		id   string
		want device.DeviceType
		ok   bool
	}{
		{id: "d-demo", want: device.Demo, ok: true},
		{id: "r-s1-a-serial", want: device.Android, ok: true},
		{id: "r-s1-r-nested-i-udid", want: device.IOS, ok: true},
		{id: "r-s1-r-s2-r-nested-d-2", want: device.Demo, ok: true},
		{id: "r-s1-unknown", ok: false},
	}
	for _, tt := range tests {
		got, ok := deviceTypeForID(tt.id)
		assert.Equal(t, tt.ok, ok, tt.id)
		if tt.ok {
			assert.Equal(t, tt.want, got, tt.id)
		}
	}
}

func TestMcpListElementsOnScreenHandler(t *testing.T) {
	newRequest := func(args map[string]any) mcp.CallToolRequest {
		return mcp.CallToolRequest{
			Params: mcp.CallToolParams{
				Name:      "list_elements_on_screen",
				Arguments: args,
			},
		}
	}

	t.Run("text format is the default", func(t *testing.T) {
		result, err := mcpListElementsOnScreenHandler(context.Background(), newRequest(map[string]any{argDeviceID: "d-demo"}))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		text, ok := result.Content[0].(mcp.TextContent)
		if !ok {
			t.Fatalf("result has no text content: %v", result.Content)
		}
		if !strings.HasPrefix(text.Text, screenElementsHeader) {
			t.Errorf("missing header, got %q", text.Text)
		}
		for _, want := range []string{`text="Wi-Fi"`, "center=", `label="Save"`} {
			if !strings.Contains(text.Text, want) {
				t.Errorf("expected %q in output, got:\n%s", want, text.Text)
			}
		}
		if strings.Contains(text.Text, ":id/list") {
			t.Errorf("identifier-only container should be skipped, got:\n%s", text.Text)
		}
	})

	t.Run("json format returns structured elements", func(t *testing.T) {
		result, err := mcpListElementsOnScreenHandler(context.Background(), newRequest(map[string]any{argDeviceID: "d-demo", "format": "json"}))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		text, ok := result.Content[0].(mcp.TextContent)
		if !ok {
			t.Fatalf("result has no text content: %v", result.Content)
		}
		var body struct {
			Elements []device.ScreenElement `json:"elements"`
		}
		if err := json.Unmarshal([]byte(text.Text), &body); err != nil {
			t.Fatalf("result is not valid JSON: %v", err)
		}
		if len(body.Elements) == 0 {
			t.Fatalf("expected elements, got none")
		}
		if body.Elements[0].Index != 1 {
			t.Errorf("expected first element index 1, got %d", body.Elements[0].Index)
		}
	})

	t.Run("invalid format", func(t *testing.T) {
		if _, err := mcpListElementsOnScreenHandler(context.Background(), newRequest(map[string]any{argDeviceID: "d-demo", "format": "xml"})); err == nil {
			t.Fatalf("expected error for invalid format")
		}
	})
}

func TestFormatScreenElementLine(t *testing.T) {
	element := device.ScreenElement{
		Type:       "android.widget.Switch",
		Text:       "On",
		Label:      "Wi-Fi toggle",
		Identifier: "com.example:id/switch_wifi",
		Rect:       device.Rect{X: 852, Y: 430, Width: 136, Height: 88},
		CenterX:    920,
		CenterY:    474,
		Checked:    true,
		Focused:    true,
		Disabled:   true,
	}
	want := `Switch text="On" label="Wi-Fi toggle" id="com.example:id/switch_wifi" at=852,430 size=136x88 center=920,474 focused checked disabled`
	if got := formatScreenElementLine(element); got != want {
		t.Errorf("formatScreenElementLine() = %q, want %q", got, want)
	}
}

func TestFormatScreenElementsTextEmpty(t *testing.T) {
	if got := formatScreenElementsText(nil); got != "No elements found on screen." {
		t.Errorf("unexpected empty output: %q", got)
	}
}

func TestMcpShellHandler(t *testing.T) {
	tests := []struct {
		name    string
		args    map[string]any
		wantErr bool
	}{
		{name: "missing command", args: map[string]any{argDeviceID: "d-test"}, wantErr: true},
		{name: "empty command", args: map[string]any{argDeviceID: "d-test", "command": ""}, wantErr: true},
		{name: "non-string command", args: map[string]any{argDeviceID: "d-test", "command": 123}, wantErr: true},
		{name: "unsupported platform", args: map[string]any{argDeviceID: "d-test", "command": "echo hi"}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := mcp.CallToolRequest{
				Params: mcp.CallToolParams{
					Name:      "shell",
					Arguments: tt.args,
				},
			}
			_, err := mcpShellHandler(context.Background(), req)
			if (err != nil) != tt.wantErr {
				t.Errorf("mcpShellHandler() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
	t.Run("unsupported platform returns sentinel error", func(t *testing.T) {
		req := mcp.CallToolRequest{
			Params: mcp.CallToolParams{
				Name:      "shell",
				Arguments: map[string]any{argDeviceID: "d-test", "command": "echo hi"},
			},
		}
		_, err := mcpShellHandler(context.Background(), req)
		if !errors.Is(err, errShellUnsupported) {
			t.Errorf("expected errShellUnsupported, got %v", err)
		}
	})
}

func TestBuildSSEServerTools(t *testing.T) {
	ts := httptest.NewServer(buildSSEServer(false))
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/mcp/tools")
	if err != nil {
		t.Fatalf("GET /mcp/tools failed: %v", err)
	}
	defer resp.Body.Close()

	var body struct {
		Code int `json:"code"`
		Data []struct {
			Name        string `json:"name"`
			Description string `json:"description"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if body.Code != 0 {
		t.Fatalf("unexpected code: %d", body.Code)
	}

	names := make([]string, 0, len(body.Data))
	for _, tool := range body.Data {
		names = append(names, tool.Name)
	}
	if len(names) == 0 {
		t.Fatalf("expected at least one tool, got none")
	}
	if names[0] != "list_devices" {
		t.Errorf("expected list_devices as first tool, got %q", names[0])
	}
	expected := []string{"get_window_size", "get_device_info", "screenshot", "dump_xml",
		"list_elements_on_screen", "tap", "swipe", "input_text", "clear_text", "press_key", "set_location", "clear_location", "open_url", "set_language", "set_country", "set_timezone", "shell", "find_elements_by_xpath"}
	for _, name := range expected {
		found := false
		for _, got := range names {
			if got == name {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("expected tool %q in list, got %v", name, names)
		}
	}
}

func TestBuildSSEServerToolsDisabled(t *testing.T) {
	ts := httptest.NewServer(buildSSEServer(true))
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/mcp/tools")
	if err != nil {
		t.Fatalf("GET /mcp/tools failed: %v", err)
	}
	defer resp.Body.Close()

	var body struct {
		Code int `json:"code"`
		Data []struct {
			Name string `json:"name"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if body.Code != 0 {
		t.Fatalf("unexpected code: %d", body.Code)
	}
	for _, tool := range body.Data {
		if tool.Name == "list_devices" {
			t.Fatalf("list_devices should be disabled, got %v", tool.Name)
		}
	}
	if len(body.Data) == 0 {
		t.Fatalf("expected tools to still be present, got none")
	}
}

func TestBuildSSEServerUnifiedEndpoint(t *testing.T) {
	ts := httptest.NewServer(buildSSEServer(false))
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/mcp/sse")
	if err != nil {
		t.Fatalf("GET /mcp/sse failed: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("unexpected status: %d", resp.StatusCode)
	}
	scanner := bufio.NewScanner(resp.Body)
	// The first event is the endpoint event telling the client where to POST messages.
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "data: ") {
			endpoint := strings.TrimPrefix(line, "data: ")
			if !strings.HasPrefix(endpoint, "/mcp/message?sessionId=") {
				t.Errorf("unexpected message endpoint: %q", endpoint)
			}
			return
		}
	}
	t.Fatal("no endpoint event received from /mcp/sse")
}

func TestStreamableHTTPEndpoint(t *testing.T) {
	ts := httptest.NewServer(buildSSEServer(false))
	defer ts.Close()

	assertStreamableClient(t, ts.URL+"/mcp/http")
}

func TestStreamableHTTPOverLegacySSEPath(t *testing.T) {
	ts := httptest.NewServer(buildSSEServer(false))
	defer ts.Close()

	assertStreamableClient(t, ts.URL+"/mcp/sse")
}

func assertStreamableClient(t *testing.T, endpoint string) {
	t.Helper()

	c, err := client.NewStreamableHttpClient(endpoint)
	if err != nil {
		t.Fatalf("create streamable client failed: %v", err)
	}
	defer c.Close()

	ctx := context.Background()
	if err := c.Start(ctx); err != nil {
		t.Fatalf("start client failed: %v", err)
	}
	if _, err := c.Initialize(ctx, mcp.InitializeRequest{
		Params: mcp.InitializeParams{
			ProtocolVersion: mcp.LATEST_PROTOCOL_VERSION,
			ClientInfo: mcp.Implementation{
				Name:    "test-client",
				Version: "1.0.0",
			},
		},
	}); err != nil {
		t.Fatalf("initialize failed: %v", err)
	}

	res, err := c.ListTools(ctx, mcp.ListToolsRequest{})
	if err != nil {
		t.Fatalf("list tools failed: %v", err)
	}
	for _, tool := range res.Tools {
		if tool.Name == "list_devices" {
			return
		}
	}
	t.Fatalf("expected list_devices tool over streamable HTTP, got %v", res.Tools)
}

// TestMcpHTTPListAvailableDevicesAfterAcquire is the end-to-end contract of the
// token view: after acquire_device the tool lists the device with its session;
// before that it lists nothing even though the inventory is visible to the web
// UI.
func TestMcpHTTPListAvailableDevicesAfterAcquire(t *testing.T) {
	useTempConfig(t)
	useSyntheticDevices(t)
	const deviceID = "d-demo"
	presenceManagerInstance.ReleaseDevice(deviceID)
	t.Cleanup(func() { presenceManagerInstance.ReleaseDevice(deviceID) })

	token, err := createAPIToken("mcp-list", TokenRoleAdmin)
	require.NoError(t, err)

	e := CreateEchoServerWithConfig(ServerConfig{})
	server := httptest.NewServer(e)
	defer server.Close()

	c, err := client.NewStreamableHttpClient(server.URL + "/mcp/http?token=" + token.Token)
	require.NoError(t, err)
	defer c.Close()
	ctx := context.Background()
	require.NoError(t, c.Start(ctx))
	_, err = c.Initialize(ctx, mcp.InitializeRequest{Params: mcp.InitializeParams{
		ProtocolVersion: mcp.LATEST_PROTOCOL_VERSION,
		ClientInfo:      mcp.Implementation{Name: "list-test", Version: "1.0.0"},
	}})
	require.NoError(t, err)

	call := func() []mcpListedDevice {
		t.Helper()
		res, callErr := c.CallTool(ctx, mcp.CallToolRequest{Params: mcp.CallToolParams{
			Name: "list_devices",
		}})
		require.NoError(t, callErr)
		text, ok := res.Content[0].(mcp.TextContent)
		require.True(t, ok)
		var body struct {
			Devices []mcpListedDevice `json:"devices"`
		}
		require.NoError(t, json.Unmarshal([]byte(text.Text), &body))
		return body.Devices
	}

	assert.Empty(t, call(), "an unacquired device must not be listed for a token")

	acquire := httptest.NewRequest(http.MethodPut, "/api/v1/devices/"+deviceID+"/presence",
		strings.NewReader(`{"mode":"control"}`))
	acquire.Header.Set("Content-Type", "application/json")
	acquire.Header.Set("Authorization", "Bearer "+token.Token)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, acquire)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	sessionID := decodeOccupancy(t, rec).SessionID

	devices := call()
	require.Len(t, devices, 1)
	assert.Equal(t, deviceID, devices[0].DeviceID)
	assert.Equal(t, sessionID, devices[0].SessionID)
	assert.Equal(t, AccessModeControl, devices[0].Mode)
	assert.NotNil(t, devices[0].ExpiresAt)
}
