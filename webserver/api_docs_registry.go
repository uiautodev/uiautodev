package webserver

import (
	"net/http"

	"github.com/uiautodev/uiautodev/webserver/device"
)

// docTags is the ordered list of documentation groups shown in the UI.
var docTags = []DocTagInfo{
	{Key: DocTagSystem, Description: "服务信息、全局配置与更新"},
	{Key: DocTagAccess, Description: "访问控制、身份与设备占用"},
	{Key: DocTagDevices, Description: "设备发现、信息、元数据与连接"},
	{Key: DocTagApps, Description: "设备上的应用列表、安装与启停"},
	{Key: DocTagUI, Description: "UI 树获取、XPath 查询与输入操作"},
	{Key: DocTagStream, Description: "实时画面与终端（WebSocket / MJPEG）"},
	{Key: DocTagPlugins, Description: "插件安装、管理与静态资源"},
	{Key: DocTagMarket, Description: "插件市场列表与安装"},
	{Key: DocTagOpenAI, Description: "OpenAI 兼容能力与配置"},
	{Key: DocTagJev, Description: "Jev 决策服务与配置"},
	{Key: DocTagMCP, Description: "MCP 服务端点"},
	{Key: DocTagCluster, Description: "多节点集群与远程设备"},
	{Key: DocTagProxy, Description: "HTTP 代理（插件 / 设备 socket）"},
}

// docDeviceIDDescription is reused by every device-scoped endpoint.
const docDeviceIDDescription = "设备 ID，前缀区分平台：a- Android、i- iOS、h- HarmonyOS、d- Demo；集群设备为 <slave>.<platform>-<serial>"

// apiEndpointDocs is the human-authored metadata for the routes registered by
// this package and its cluster/plugin helpers. A test keeps it in sync with
// Echo's route table.
var apiEndpointDocs = []DocEndpoint{
	// --- system ---
	newDoc("GET", "/healthz", DocTagSystem, DocAuthPublic, "健康检查").
		desc("返回服务存活状态和服务器时间戳，不经过鉴权。").
		resp(DocResponse{Status: 200, Description: "服务正常", Example: map[string]any{"ok": true, "ts": 1730000000}}),
	newDoc("GET", "/api/v1/config", DocTagSystem, DocAuthPublic, "读取服务配置").
		desc("返回当前进程的公开配置，例如版本、部署形态和设备列表开关。").
		resp(docOK(map[string]any{
			"version":                "1.0.0",
			"build_time":             "2026-01-01T00:00:00Z",
			"git_commit":             "abcdef1",
			"audience":               "server",
			"disable_device_listing": false,
		})),
	newDoc("GET", "/api/v1/me", DocTagSystem, DocAuthPublic, "读取当前身份").
		desc("返回当前请求的身份信息、登录状态、头像和是否开启设备占用等。").
		resp(docOK(map[string]any{
			"id":               "anon:1a2b3c4d",
			"name":             "匿名用户",
			"anonymous":        true,
			"auth_source":      "anonymous",
			"presence_enabled": true,
			"auth_required":    false,
		})),
	newDoc("GET", "/api/v1/locale", DocTagSystem, DocAuthPublic, "读取界面语言").
		resp(docOK(map[string]string{"locale": "zh-CN"})),
	newDoc("PUT", "/api/v1/locale", DocTagSystem, DocAuthPublic, "设置界面语言").
		desc("持久化界面语言，并为桌面端重建原生菜单。").
		body(docJSONBody("", []DocField{
			docEnumField("locale", DocTypeString, true, "界面语言", LocaleChinese, LocaleEnglish),
		}, map[string]any{"locale": "en-US"})).
		resp(docOK(map[string]string{"locale": "en-US"})),
	newDoc("GET", "/api/v1/version/latest", DocTagSystem, DocAuthPublic, "查询最新版本").
		desc("查询上游发布服务，返回当前版本、最新版本和是否有更新。").
		resp(docOK(map[string]any{
			"current_version":  "1.0.0",
			"latest_version":   "1.1.0",
			"update_available": true,
		})),
	newDoc("GET", "/api/v1/update", DocTagSystem, DocAuthPublic, "检查更新详情").
		desc("返回发布说明、下载地址和当前平台的更新包信息。").
		resp(docOK(map[string]any{
			"current":     "1.0.0",
			"latest":      "1.1.0",
			"available":   true,
			"release_url": "https://github.com/uiautodev/uiautodev/releases/tag/v1.1.0",
			"notes":       "更新内容",
		})),
	newDoc("POST", "/api/v1/update", DocTagSystem, DocAuthManagement, "开始更新").
		desc("下载并安装最新版本。任务在后台执行，进度通过 /api/v1/update/status 查询。").
		resp(
			docOK(map[string]any{"version": "1.1.0"}),
			docError(http.StatusConflict, "已有更新在进行中"),
		),
	newDoc("GET", "/api/v1/update/status", DocTagSystem, DocAuthPublic, "查询更新进度").
		resp(docOK(map[string]any{"active": true, "percent": 42.5})),
	newDoc("GET", "/api/v1/docs", DocTagSystem, DocAuthPublic, "接口文档目录").
		desc("返回按分组整理的接口目录，/docs 页面使用这份数据。").
		resp(docOK(map[string]any{"version": "1.0.0", "tags": []any{}, "endpoints": []any{}})),
	newDoc("GET", "/api/v1/docs/openapi.json", DocTagSystem, DocAuthPublic, "OpenAPI 描述文件").
		desc("返回 OpenAPI 3.1 文档，可直接导入 Postman、Swagger UI 等工具。").
		resp(DocResponse{Status: 200, Description: "OpenAPI 3.1 文档"}),

	// --- access ---
	newDoc("GET", "/api/v1/access/config", DocTagAccess, DocAuthManagement, "读取访问控制配置").
		desc("返回持久化的访问控制配置和配置文件路径。").
		resp(docOK(map[string]any{
			"config": map[string]any{
				"auth": map[string]any{
					"trusted_proxies":  []string{"10.0.0.0/8"},
					"require_identity": false,
					"signout_url":      "",
				},
				"presence": map[string]any{
					"enabled":         true,
					"conflict_policy": "preempt",
					"idle_timeout":    "10m",
					"allow_observers": true,
				},
			},
			"config_file": "/path/to/config.json",
		})),
	newDoc("PUT", "/api/v1/access/config", DocTagAccess, DocAuthManagement, "更新访问控制配置").
		desc("整体覆盖访问控制配置，未提供的字段使用默认值。").
		body(docJSONBody("", []DocField{
			docField("auth", DocTypeObject, false, "身份来源配置"),
			docField("auth.trusted_proxies", DocTypeArray, false, "信任的代理 IP/CIDR 列表"),
			docField("auth.require_identity", DocTypeBoolean, false, "是否拒绝匿名 API 请求"),
			docField("auth.signout_url", DocTypeString, false, "退出登录跳转地址"),
			docField("presence", DocTypeObject, false, "设备占用配置"),
			docField("presence.enabled", DocTypeBoolean, false, "是否启用设备占用"),
			docEnumField("presence.conflict_policy", DocTypeString, false, "设备冲突策略", string(ConflictPolicyPreempt), string(ConflictPolicyExclusive)),
			docEnumField("presence.idle_timeout", DocTypeString, false, "空闲自动释放时间", "1m", "5m", "10m", "30m", "1h"),
			docField("presence.allow_observers", DocTypeBoolean, false, "是否允许只读观察者"),
		}, map[string]any{
			"auth": map[string]any{
				"trusted_proxies":  []string{"10.0.0.0/8"},
				"require_identity": false,
				"signout_url":      "",
			},
			"presence": map[string]any{
				"enabled":         true,
				"conflict_policy": "preempt",
				"idle_timeout":    "10m",
				"allow_observers": true,
			},
		})).
		resp(docOK(map[string]any{"config": map[string]any{}, "config_file": "/path/to/config.json"})),
	newDoc("GET", "/api/v1/presence", DocTagAccess, DocAuthSession, "读取设备占用快照").
		desc("返回当前身份可见设备的占用状态。隐藏设备不会出现在结果中。").
		resp(docOK(map[string]any{
			"devices": map[string]any{
				"a-serial": map[string]any{
					"device_id":  "a-serial",
					"state":      "mine",
					"mode":       "control",
					"owner":      "anon:1a2b3c4d",
					"updated_at": "2026-01-01T00:00:00Z",
				},
			},
		})),
	newDoc("PUT", "/api/v1/presence", DocTagAccess, DocAuthSession, "批量申请设备占用").
		desc("一次为多个设备申请占用，冲突的设备会在结果中标记，不会让整个请求失败。").
		body(docJSONBody("设备 ID 到占用参数的映射", []DocField{
			docField("devices", DocTypeObject, true, "设备 ID 到 {mode, takeover} 的映射"),
		}, map[string]any{
			"devices": map[string]any{
				"a-serial": map[string]any{"mode": "control", "takeover": false},
			},
		})).
		resp(docOK(map[string]any{"devices": map[string]any{"a-serial": map[string]any{"state": "mine"}}})),
	newDoc("PUT", "/api/v1/devices/{device_id}/presence", DocTagAccess, DocAuthSession, "申请设备占用").
		desc("为当前身份申请某个设备的控制权或观察权，可抢占他人会话。").
		params(docPathParam("device_id", docDeviceIDDescription)).
		body(docJSONBody("", []DocField{
			docEnumField("mode", DocTypeString, false, "占用模式，默认为 control", string(AccessModeControl), string(AccessModeView)),
			docField("takeover", DocTypeBoolean, false, "冲突时是否抢占"),
		}, map[string]any{"mode": "control", "takeover": false})).
		resp(
			docOK(map[string]any{"device_id": "a-serial", "state": "mine", "mode": "control"}),
			docError(http.StatusConflict, "设备已被占用"),
		),
	newDoc("DELETE", "/api/v1/devices/{device_id}/presence", DocTagAccess, DocAuthSession, "释放设备占用").
		params(docPathParam("device_id", docDeviceIDDescription)).
		resp(docOK(nil)),

	// --- devices ---
	newDoc("GET", "/api/v1/devices", DocTagDevices, DocAuthSession, "列出设备").
		desc("按平台分组返回设备 ID 列表。可选 platform 过滤，集群设备也会聚合进来。").
		params(docQueryParam("platform", DocTypeString, "只返回指定平台，例如 android / ios / harmonyos / demo")).
		resp(docOK(map[string]any{
			"android":   []string{"a-serial"},
			"ios":       []string{"i-udid"},
			"harmonyos": []string{},
			"demo":      []string{},
		})),
	newDoc("GET", "/api/v1/devices/{device_id}", DocTagDevices, DocAuthSession, "读取设备信息").
		params(docPathParam("device_id", docDeviceIDDescription)).
		resp(docOK(map[string]any{
			"platform": "android",
			"id":       "a-serial",
			"props":    map[string]any{"serial": "serial", "model": "Pixel 8"},
			"disabled": false,
		})),
	newDoc("GET", "/api/v1/devices/{device_id}/meta", DocTagDevices, DocAuthSession, "读取设备元数据").
		desc("返回备注和 iOS WebDriverAgent 端口/Bundle ID 覆盖值。").
		params(docPathParam("device_id", docDeviceIDDescription)).
		resp(docOK(map[string]any{"remark": "测试机", "wda_port": 8100, "wda_mjpeg_port": 9100})),
	newDoc("PUT", "/api/v1/devices/{device_id}/meta", DocTagDevices, DocAuthSession, "保存设备元数据").
		desc("整体覆盖设备元数据；提交空对象等于删除。").
		params(docPathParam("device_id", docDeviceIDDescription)).
		body(docJSONBody("", []DocField{
			docField("remark", DocTypeString, false, "备注，最多 100 个字符"),
			docField("wda_port", DocTypeInteger, false, "iOS WebDriverAgent HTTP 端口"),
			docField("wda_mjpeg_port", DocTypeInteger, false, "iOS WebDriverAgent MJPEG 端口"),
			docField("wda_bundle_id", DocTypeString, false, "WebDriverAgent Runner Bundle ID"),
		}, map[string]any{"remark": "测试机", "wda_port": 8100})).
		resp(docOK(map[string]any{"remark": "测试机", "wda_port": 8100})),
	newDoc("DELETE", "/api/v1/devices/{device_id}/meta", DocTagDevices, DocAuthSession, "删除设备元数据").
		params(docPathParam("device_id", docDeviceIDDescription)).
		resp(docOK(nil)),
	newDoc("GET", "/api/v1/devices/{device_id}/screenshot", DocTagDevices, DocAuthSession, "设备截图").
		desc("截取当前屏幕并以 base64 PNG 返回。").
		params(docPathParam("device_id", docDeviceIDDescription)).
		resp(docOK("<base64 png data>")),
	newDoc("GET", "/api/v1/devices/{device_id}/screens", DocTagDevices, DocAuthSession, "读取屏幕列表").
		params(docPathParam("device_id", docDeviceIDDescription)).
		resp(docOK([]any{})),
	newDoc("GET", "/api/v1/devices/{device_id}/window/size", DocTagDevices, DocAuthSession, "读取屏幕尺寸").
		params(docPathParam("device_id", docDeviceIDDescription)).
		resp(docOK(map[string]any{"width": 1080, "height": 2400})),
	newDoc("GET", "/api/v1/devices/{device_id}/encoders", DocTagDevices, DocAuthSession, "列出可用视频编码器").
		desc("仅 Android 设备支持，返回 scrcpy 可用的编码器名称。").
		params(docPathParam("device_id", docDeviceIDDescription)).
		resp(docOK([]string{"h264_mediacodec", "h264_omx"})),
	newDoc("GET", "/api/v1/devices/{device_id}/clipboard", DocTagDevices, DocAuthSession, "读取剪贴板").
		desc("返回 {kind, text} 或 {kind, image}。仅 Android / HarmonyOS 支持。").
		params(docPathParam("device_id", docDeviceIDDescription)).
		resp(docOK(map[string]any{"kind": "text", "text": "hello"})),
	newDoc("PUT", "/api/v1/devices/{device_id}/clipboard", DocTagDevices, DocAuthSession, "写入剪贴板").
		params(docPathParam("device_id", docDeviceIDDescription)).
		body(docJSONBody("", []DocField{
			docEnumField("kind", DocTypeString, false, "内容类型，省略时按字段推断", "text", "image"),
			docField("text", DocTypeString, false, "文本内容"),
			docField("image", DocTypeObject, false, "图片内容 {mime, data(base64)}"),
		}, map[string]any{"kind": "text", "text": "hello"})).
		resp(docOK(map[string]any{"kind": "text", "text": "hello"})),
	newDoc("GET", "/api/v1/devices/{device_id}/connect", DocTagDevices, DocAuthSession, "建立设备调试连接").
		desc("为 Android 设备启动 adbkit 桥接并返回可连接的地址。").
		params(docPathParam("device_id", docDeviceIDDescription)).
		resp(docOK(map[string]any{"type": "tcp", "transport": "adbkit", "endpoint": "127.0.0.1:5037"})),
	newDoc("DELETE", "/api/v1/devices/{device_id}/connect", DocTagDevices, DocAuthSession, "释放设备占用会话").
		desc("释放当前身份在该设备上的占用（历史接口，保留兼容）。").
		params(docPathParam("device_id", docDeviceIDDescription)).
		resp(docOK(nil)),
	newDoc("POST", "/api/v1/devices/{device_id}/shell", DocTagDevices, DocAuthSession, "执行 Shell 命令").
		desc("在 Android / HarmonyOS 设备上执行命令并返回输出。").
		params(docPathParam("device_id", docDeviceIDDescription)).
		body(docJSONBody("", []DocField{
			docField("command", DocTypeString, true, "要执行的命令"),
			docField("timeout", DocTypeInteger, false, "超时时间（毫秒）"),
		}, map[string]any{"command": "getprop ro.product.model", "timeout": 5000})).
		resp(docOK(map[string]any{"output": "Pixel 8\n"})),

	// --- apps ---
	newDoc("GET", "/api/v1/devices/{device_id}/apps", DocTagApps, DocAuthSession, "列出应用").
		params(
			docPathParam("device_id", docDeviceIDDescription),
			docEnumQueryParam("scope", "应用范围", string(device.AppScopeUser), string(device.AppScopeSystem), string(device.AppScopeAll)),
		).
		resp(docOK(map[string]any{"apps": []string{"com.android.settings", "com.example.app"}})),
	newDoc("POST", "/api/v1/devices/{device_id}/apps", DocTagApps, DocAuthSession, "安装应用").
		desc("上传 apk / ipa / hap 包并安装。使用 multipart/form-data 的 file 字段。").
		params(docPathParam("device_id", docDeviceIDDescription)).
		body(docMultipartBody("安装包", []DocField{
			docField("file", DocTypeString, true, "安装包文件"),
		})).
		resp(docOK(map[string]any{"file_name": "app.apk", "installed": true})),
	newDoc("GET", "/api/v1/devices/{device_id}/apps/current", DocTagApps, DocAuthSession, "读取当前应用").
		params(docPathParam("device_id", docDeviceIDDescription)).
		resp(docOK(map[string]any{"app_id": "com.example.app", "activity": ".MainActivity"})),
	newDoc("POST", "/api/v1/devices/{device_id}/apps/{app_id}/start", DocTagApps, DocAuthSession, "启动应用").
		params(
			docPathParam("device_id", docDeviceIDDescription),
			docPathParam("app_id", "应用 ID，例如 com.example.app"),
		).
		body(docJSONBody("", []DocField{
			docField("activity", DocTypeString, false, "可选 Activity"),
		}, map[string]any{"activity": ".MainActivity"})).
		resp(docOK(map[string]any{"app_id": "com.example.app", "activity": ".MainActivity"})),
	newDoc("POST", "/api/v1/devices/{device_id}/apps/{app_id}/stop", DocTagApps, DocAuthSession, "停止应用").
		params(
			docPathParam("device_id", docDeviceIDDescription),
			docPathParam("app_id", "应用 ID"),
		).
		resp(docOK(map[string]any{"app_id": "com.example.app"})),

	// --- ui ---
	newDoc("GET", "/api/v1/devices/{device_id}/uitree", DocTagUI, DocAuthSession, "读取 UI 树").
		desc("返回当前界面的 UI 层级。Android 可用 backend 选择 dump 方式。").
		params(
			docPathParam("device_id", docDeviceIDDescription),
			docEnumQueryParam("backend", "Android dump 方式", "yadb", "uiautomator"),
		).
		resp(docOK(map[string]any{
			"id":       "0",
			"tagName":  "hierarchy",
			"rect":     map[string]any{"x": 0, "y": 0, "width": 1080, "height": 2400},
			"children": []any{},
		})),
	newDoc("GET", "/api/v1/devices/{device_id}/ui/tree", DocTagUI, DocAuthSession, "读取 UI 树（兼容路径）").
		desc("与 /uitree 等价，保留给旧客户端。").
		params(docPathParam("device_id", docDeviceIDDescription)).
		resp(docOK(map[string]any{"id": "0", "tagName": "hierarchy"})),
	newDoc("POST", "/api/v1/ui/xml", DocTagUI, DocAuthSession, "UI 树转 XML").
		desc("把 UI 树转换成 uiautomator 风格的 XML 文本。").
		body(docJSONBody("", []DocField{
			docField("uitree", DocTypeObject, true, "UI 树节点"),
		}, map[string]any{"uitree": map[string]any{"id": "0", "tagName": "hierarchy"}})).
		resp(docOK("<hierarchy>...</hierarchy>")),
	newDoc("POST", "/api/v1/ui/xpath_query", DocTagUI, DocAuthSession, "使用 XPath 查询 UI 树").
		body(docJSONBody("", []DocField{
			docField("xpath", DocTypeString, true, "XPath 表达式"),
			docField("uitree", DocTypeObject, true, "UI 树节点"),
		}, map[string]any{"xpath": "//node[@text='确定']", "uitree": map[string]any{"id": "0", "tagName": "hierarchy"}})).
		resp(docOK([]any{})),
	newDoc("POST", "/api/v1/devices/{device_id}/actions/tap", DocTagUI, DocAuthSession, "点击坐标").
		params(docPathParam("device_id", docDeviceIDDescription)).
		body(docJSONBody("", []DocField{
			docField("x", DocTypeNumber, true, "点击 X 坐标"),
			docField("y", DocTypeNumber, true, "点击 Y 坐标"),
			docField("screenWidth", DocTypeNumber, false, "客户端坐标系宽度，用于缩放"),
			docField("screenHeight", DocTypeNumber, false, "客户端坐标系高度，用于缩放"),
		}, map[string]any{"x": 540, "y": 1200})).
		resp(docOK(nil)),
	newDoc("POST", "/api/v1/devices/{device_id}/actions/swipe", DocTagUI, DocAuthSession, "滑动").
		params(docPathParam("device_id", docDeviceIDDescription)).
		body(docJSONBody("", []DocField{
			docField("x1", DocTypeNumber, true, "起点 X"),
			docField("y1", DocTypeNumber, true, "起点 Y"),
			docField("x2", DocTypeNumber, true, "终点 X"),
			docField("y2", DocTypeNumber, true, "终点 Y"),
			docField("durationMs", DocTypeInteger, false, "滑动时长（毫秒）"),
			docField("screenWidth", DocTypeNumber, false, "客户端坐标系宽度"),
			docField("screenHeight", DocTypeNumber, false, "客户端坐标系高度"),
		}, map[string]any{"x1": 540, "y1": 1800, "x2": 540, "y2": 600, "durationMs": 300})).
		resp(docOK(nil)),
	newDoc("POST", "/api/v1/devices/{device_id}/actions/press_key", DocTagUI, DocAuthSession, "按键").
		desc("按下逻辑按键，键名见 key 字段说明。").
		params(docPathParam("device_id", docDeviceIDDescription)).
		body(docJSONBody("", []DocField{
			docField("key", DocTypeString, true, "按键名，例如 home / back / enter / a-z / 0-9"),
			docField("metaState", DocTypeInteger, false, "修饰键位掩码（Shift/Alt 等）"),
		}, map[string]any{"key": "home"})).
		resp(docOK(nil)),
	newDoc("POST", "/api/v1/devices/{device_id}/actions/input_text", DocTagUI, DocAuthSession, "输入文本").
		params(docPathParam("device_id", docDeviceIDDescription)).
		body(docJSONBody("", []DocField{
			docField("text", DocTypeString, true, "要输入的文本"),
		}, map[string]any{"text": "hello"})).
		resp(docOK(nil)),
	newDoc("POST", "/api/v1/devices/{device_id}/actions/clear_text", DocTagUI, DocAuthSession, "清空输入框").
		params(docPathParam("device_id", docDeviceIDDescription)).
		resp(docOK(nil)),

	// --- stream ---
	newDoc("GET", "/stream/devices", DocTagStream, DocAuthSession, "设备列表变更推送").
		desc("WebSocket 连接，设备列表变化时推送 {devices}，异常时推送 {error}。").
		websocket().
		params(docQueryParam("platform", DocTypeString, "只订阅指定平台")).
		resp(DocResponse{Status: 101, Description: "Switching Protocols，随后按变更推送 JSON"}),
	newDoc("GET", "/stream/devices/{device_id}/screen/scrcpy", DocTagStream, DocAuthSession, "scrcpy 画面流").
		desc("Android 设备的 scrcpy WebSocket，二进制帧为 H.264，文本帧为控制消息。多余的 query 参数会透传给 scrcpy。").
		websocket().
		params(docPathParam("device_id", "Android 设备 ID（a- 前缀）")).
		resp(DocResponse{Status: 101, Description: "Switching Protocols"}),
	newDoc("GET", "/stream/devices/{device_id}/screen/mjpeg", DocTagStream, DocAuthSession, "MJPEG 画面流").
		desc("iOS 设备的 MJPEG 视频流，响应为 multipart/x-mixed-replace。").
		stream().
		params(docPathParam("device_id", "iOS 设备 ID（i- 前缀）")).
		resp(DocResponse{Status: 200, Description: "multipart/x-mixed-replace 帧流"}),
	newDoc("GET", "/stream/devices/{device_id}/screen/frames", DocTagStream, DocAuthSession, "通用画面帧流").
		desc("HarmonyOS / Demo / iOS 设备的画面 WebSocket；可发送控制消息。").
		websocket().
		params(docPathParam("device_id", docDeviceIDDescription)).
		resp(DocResponse{Status: 101, Description: "Switching Protocols"}),
	newDoc("GET", "/stream/devices/{device_id}/terminal", DocTagStream, DocAuthSession, "交互式终端").
		desc("本地 Android / HarmonyOS 设备的 PTY WebSocket：文本帧为 resize/exit/error 消息，二进制帧为终端数据。").
		websocket().
		params(
			docPathParam("device_id", "本地 Android / HarmonyOS 设备 ID"),
			docQueryParam("rows", DocTypeInteger, "终端行数"),
			docQueryParam("cols", DocTypeInteger, "终端列数"),
		).
		resp(DocResponse{Status: 101, Description: "Switching Protocols"}),

	// --- plugins ---
	newDoc("GET", "/api/v1/plugins", DocTagPlugins, DocAuthSession, "列出插件").
		params(
			docQueryParam("platform", DocTypeString, "只返回支持该平台的插件，例如 android"),
			docEnumQueryParam("enabled", "只返回启用的插件", "enabled"),
		).
		resp(docOK([]map[string]any{{
			"id":       "example",
			"enabled":  true,
			"manifest": map[string]any{"name": "示例插件", "version": "1.0.0"},
		}})),
	newDoc("POST", "/api/v1/plugins", DocTagPlugins, DocAuthManagement, "安装插件").
		desc("上传插件 zip 包（multipart/form-data 的 file 字段）。").
		body(docMultipartBody("插件压缩包", []DocField{
			docField("file", DocTypeString, true, "插件 zip 文件"),
		})).
		resp(docOK(map[string]any{"id": "example", "version": "1.0.0"})),
	newDoc("PUT", "/api/v1/plugins/{id}", DocTagPlugins, DocAuthManagement, "启用或禁用插件").
		params(docPathParam("id", "插件 ID")).
		body(docJSONBody("", []DocField{
			docField("enabled", DocTypeBoolean, true, "是否启用"),
		}, map[string]any{"enabled": false})).
		resp(docOK(map[string]any{"id": "example", "enabled": false})),
	newDoc("DELETE", "/api/v1/plugins/{id}", DocTagPlugins, DocAuthManagement, "卸载插件").
		params(docPathParam("id", "插件 ID")).
		resp(docOK(nil)),
	newDoc("GET", "/api/v1/plugins/auth", DocTagPlugins, DocAuthPublic, "读取管理密码状态").
		desc("返回是否已设置管理密码、配置文件位置和插件目录；未设置时会给出推荐密码。").
		resp(docOK(map[string]any{
			"initialized":   true,
			"auth_required": true,
			"config_file":   "/path/to/config.json",
			"plugin_dir":    "/path/to/plugins",
		})),
	newDoc("POST", "/api/v1/plugins/auth", DocTagPlugins, DocAuthPublic, "管理密码登录").
		desc("校验管理密码并返回会话 Token，后续管理类接口用 Bearer Token 调用。").
		body(docJSONBody("", []DocField{
			docField("password", DocTypeString, true, "管理密码"),
		}, map[string]any{"password": "your-password"})).
		resp(
			docOK(map[string]any{"token": "management-session-token"}),
			docError(http.StatusUnauthorized, "密码错误"),
		),
	newDoc("POST", "/api/v1/plugins/auth/setup", DocTagPlugins, DocAuthPublic, "首次设置管理密码").
		desc("仅在尚未设置密码时可用，成功后返回会话 Token。").
		body(docJSONBody("", []DocField{
			docField("password", DocTypeString, true, "管理密码"),
		}, map[string]any{"password": "your-password"})).
		resp(
			docOK(map[string]any{"token": "management-session-token"}),
			docError(http.StatusConflict, "密码已设置"),
		),
	newDoc("GET", "/plugin-runtime.d.ts", DocTagPlugins, DocAuthPublic, "插件运行时类型声明").
		resp(DocResponse{Status: 200, Description: "text/plain 类型声明"}),
	newDoc("GET", "/plugin.schema.json", DocTagPlugins, DocAuthPublic, "插件清单 Schema").
		resp(DocResponse{Status: 200, Description: "plugin.json 的 JSON Schema"}),
	newDoc("GET", "/plugins/{id}/__runtime.js", DocTagPlugins, DocAuthPublic, "插件运行时脚本").
		desc("返回注入插件页面的运行时 JS，包含插件 ID 和 manifest。").
		params(docPathParam("id", "插件 ID")).
		resp(DocResponse{Status: 200, Description: "application/javascript"}),
	newDoc("GET", "/plugins/{id}/{path}", DocTagPlugins, DocAuthPublic, "插件静态资源").
		desc("托管插件目录下的 HTML/JS/CSS 和图片等文件；目录路径会注入运行时脚本。").
		params(
			docPathParam("id", "插件 ID"),
			docPathParam("path", "插件目录内的相对路径"),
		).
		resp(DocResponse{Status: 200, Description: "插件文件"}),

	// --- market ---
	newDoc("GET", "/api/v1/market/plugins", DocTagMarket, DocAuthManagement, "浏览插件市场").
		params(
			docQueryParam("q", DocTypeString, "搜索关键词"),
			docQueryParam("tag", DocTypeString, "标签过滤"),
			docQueryParam("platform", DocTypeString, "平台过滤"),
			docQueryParam("author", DocTypeString, "作者过滤"),
			docQueryParam("sort", DocTypeString, "排序字段"),
			docQueryParam("page", DocTypeInteger, "页码"),
			docQueryParam("page_size", DocTypeInteger, "每页数量"),
		).
		resp(docOK(map[string]any{
			"source":    "https://plugins.uiauto.dev",
			"total":     12,
			"page":      1,
			"page_size": 20,
			"items":     []any{},
		})),
	newDoc("POST", "/api/v1/market/plugins/{id}/install", DocTagMarket, DocAuthManagement, "从市场安装插件").
		params(docPathParam("id", "插件 ID")).
		body(docJSONBody("", []DocField{
			docField("version", DocTypeString, false, "指定版本，省略时取最新版"),
		}, map[string]any{"version": "1.0.0"})).
		resp(docOK(map[string]any{"id": "example", "version": "1.0.0"})),
	newDoc("GET", "/api/v1/market/source", DocTagMarket, DocAuthManagement, "读取插件市场源").
		resp(docOK(map[string]any{
			"url":         "https://plugins.uiauto.dev",
			"default_url": "https://plugins.uiauto.dev",
			"is_custom":   false,
		})),
	newDoc("PUT", "/api/v1/market/source", DocTagMarket, DocAuthManagement, "设置插件市场源").
		body(docJSONBody("", []DocField{
			docField("url", DocTypeString, true, "市场地址，非回环地址必须使用 https"),
		}, map[string]any{"url": "https://plugins.uiauto.dev"})).
		resp(docOK(map[string]any{"url": "https://plugins.uiauto.dev", "is_custom": false})),

	// --- openai ---
	newDoc("GET", "/api/v1/openai/config", DocTagOpenAI, DocAuthManagement, "读取 OpenAI 配置").
		desc("API Key 以首尾字符加掩码返回。").
		resp(docOK(map[string]any{
			"base_url":    "https://api.openai.com/v1",
			"api_key":     "sk-********ab",
			"api_key_set": true,
			"model":       "gpt-4o-mini",
			"proxy":       "",
		})),
	newDoc("PUT", "/api/v1/openai/config", DocTagOpenAI, DocAuthManagement, "保存 OpenAI 配置").
		desc("空值或掩码形式的 api_key 会保留已保存的 Key。").
		body(docJSONBody("", []DocField{
			docField("base_url", DocTypeString, true, "OpenAI 兼容接口地址"),
			docField("api_key", DocTypeString, false, "API Key"),
			docField("model", DocTypeString, false, "默认模型"),
			docField("proxy", DocTypeString, false, "可选的代理地址"),
		}, map[string]any{
			"base_url": "https://api.openai.com/v1",
			"api_key":  "sk-...",
			"model":    "gpt-4o-mini",
			"proxy":    "",
		})).
		resp(docOK(map[string]any{"base_url": "https://api.openai.com/v1", "api_key_set": true})),
	newDoc("POST", "/api/v1/openai/models", DocTagOpenAI, DocAuthManagement, "列出模型").
		desc("查询 OpenAI 兼容服务的模型列表；空字段回退到已保存的配置。").
		body(docJSONBody("", []DocField{
			docField("base_url", DocTypeString, false, "临时使用的接口地址"),
			docField("api_key", DocTypeString, false, "临时使用的 API Key"),
			docField("proxy", DocTypeString, false, "临时使用的代理"),
		}, map[string]any{"base_url": "https://api.openai.com/v1", "api_key": "sk-..."})).
		resp(docOK([]string{"gpt-4o-mini", "gpt-4o"})),
	newDoc("POST", "/api/v1/openai/chat/completions", DocTagOpenAI, DocAuthPublic, "Chat Completions 代理").
		desc("转发 OpenAI 兼容的 chat completion 请求，自动注入已保存的地址、Key 和默认模型；stream=true 时原样转发 SSE。").
		body(docJSONBody("标准 OpenAI Chat Completions 请求体", []DocField{
			docField("model", DocTypeString, false, "省略时使用配置的默认模型"),
			docField("messages", DocTypeArray, true, "消息列表"),
			docField("stream", DocTypeBoolean, false, "是否流式返回"),
		}, map[string]any{
			"messages": []map[string]any{{"role": "user", "content": "你好"}},
			"stream":   false,
		})).
		resp(DocResponse{Status: 200, Description: "OpenAI 响应（JSON 或 SSE）"}),

	// --- jev ---
	newDoc("GET", "/api/v1/jev/config", DocTagJev, DocAuthManagement, "读取 Jev 配置").
		resp(docOK(map[string]any{
			"endpoint_url": "https://api.typesafe.ai/v1/systemone",
			"api_key":      "sk-********ab",
			"api_key_set":  true,
			"model":        "systemone",
			"proxy":        "",
		})),
	newDoc("PUT", "/api/v1/jev/config", DocTagJev, DocAuthManagement, "保存 Jev 配置").
		body(docJSONBody("", []DocField{
			docField("endpoint_url", DocTypeString, true, "决策接口地址"),
			docField("api_key", DocTypeString, false, "API Key"),
			docField("model", DocTypeString, false, "默认模型"),
			docField("proxy", DocTypeString, false, "可选的代理地址"),
		}, map[string]any{
			"endpoint_url": "https://api.typesafe.ai/v1/systemone",
			"api_key":      "sk-...",
			"model":        "systemone",
			"proxy":        "",
		})).
		resp(docOK(map[string]any{"endpoint_url": "https://api.typesafe.ai/v1/systemone", "api_key_set": true})),
	newDoc("POST", "/api/v1/jev/decisions", DocTagJev, DocAuthPublic, "Jev 决策代理").
		desc("转发 Jev System One 决策请求，自动注入已保存的地址、Key 和默认模型，响应原样返回。").
		body(docJSONBody("Jev 决策请求体", []DocField{
			docField("model", DocTypeString, false, "省略时使用配置的默认模型"),
			docField("system", DocTypeString, false, "系统提示词"),
			docField("messages", DocTypeArray, false, "消息列表"),
		}, map[string]any{
			"system":   "You are a helpful assistant.",
			"messages": []map[string]any{{"role": "user", "content": "1+1 等于几？"}},
		})).
		resp(DocResponse{Status: 200, Description: "Jev 决策响应"}),

	// --- mcp ---
	newDoc("GET", "/api/v1/mcp/token", DocTagMCP, DocAuthManagement, "读取 MCP Token").
		resp(docOK(map[string]string{"token": "mcp-token"})),
	newDoc("PUT", "/api/v1/mcp/token", DocTagMCP, DocAuthManagement, "设置 MCP Token").
		desc("空字符串表示关闭 MCP Token 鉴权。").
		body(docJSONBody("", []DocField{
			docField("token", DocTypeString, false, "新的 MCP Token"),
		}, map[string]any{"token": "mcp-token"})).
		resp(docOK(map[string]string{"token": "mcp-token"})),
	newDoc("ANY", "/mcp/{path}", DocTagMCP, DocAuthMCP, "MCP 服务端点").
		desc("Streamable HTTP / SSE 形式的 MCP 服务，使用 Authorization: Bearer <MCP Token> 或登录会话。").
		params(docPathParam("path", "MCP 子路径")).
		resp(DocResponse{Status: 200, Description: "MCP 响应（JSON 或 SSE）"}),

	// --- cluster ---
	newDoc("GET", "/api/v1/cluster/connect", DocTagCluster, DocAuthSlaveToken, "从节点接入").
		desc("从节点通过此 WebSocket 接入主节点，使用 Authorization: Bearer <slave token>。").
		websocket().
		resp(DocResponse{Status: 101, Description: "Switching Protocols"}),
	newDoc("GET", "/api/v1/cluster/slaves", DocTagCluster, DocAuthManagement, "列出从节点").
		desc("返回已配置的从节点、在线状态、版本和设备数量。桌面端还需要 X-Uiautodev-Token。").
		resp(docOK([]map[string]any{{
			"id":           "slave-1",
			"name":         "办公室",
			"mode":         "direct",
			"online":       true,
			"device_count": 3,
		}})),
	newDoc("POST", "/api/v1/cluster/slaves", DocTagCluster, DocAuthManagement, "添加从节点").
		desc("mode=push 时返回从节点接入 Token；mode=direct 时直接配置从节点地址。").
		body(docJSONBody("", []DocField{
			docField("name", DocTypeString, true, "从节点名称"),
			docEnumField("mode", DocTypeString, false, "接入模式，默认为 push", "push", "direct"),
			docField("direct", DocTypeObject, false, "直连配置 {url, username, password, insecure_tls}"),
			docField("include_nested", DocTypeBoolean, false, "是否聚合从节点的下游设备"),
		}, map[string]any{
			"name": "办公室",
			"mode": "direct",
			"direct": map[string]any{
				"url":          "https://10.0.0.2:33299",
				"username":     "admin",
				"password":     "secret",
				"insecure_tls": true,
			},
		})).
		resp(docOK(map[string]any{"slave": map[string]any{"id": "slave-1", "name": "办公室"}})),
	newDoc("PATCH", "/api/v1/cluster/slaves/{slave_id}", DocTagCluster, DocAuthManagement, "更新从节点").
		params(docPathParam("slave_id", "从节点 ID")).
		body(docJSONBody("", []DocField{
			docField("name", DocTypeString, false, "新名称"),
			docField("disabled", DocTypeBoolean, false, "是否停用"),
			docField("direct", DocTypeObject, false, "直连配置，仅直连模式可改"),
			docField("include_nested", DocTypeBoolean, false, "是否聚合下游设备"),
		}, map[string]any{"name": "办公室-2", "disabled": false})).
		resp(docOK(map[string]any{"id": "slave-1", "name": "办公室-2"})),
	newDoc("DELETE", "/api/v1/cluster/slaves/{slave_id}", DocTagCluster, DocAuthManagement, "删除从节点").
		params(docPathParam("slave_id", "从节点 ID")).
		resp(docOK(nil)),
	newDoc("POST", "/api/v1/cluster/slaves/{slave_id}/rotate-token", DocTagCluster, DocAuthManagement, "轮换从节点 Token").
		desc("仅推送模式可用，旧连接会断开并需要新 Token 重连。").
		params(docPathParam("slave_id", "从节点 ID")).
		resp(docOK(map[string]any{"slave": map[string]any{"id": "slave-1"}, "token": "slave-1.secret"})),
	newDoc("GET", "/api/v1/cluster/devices", DocTagCluster, DocAuthSession, "聚合集群设备").
		resp(docOK(map[string]any{"devices": []any{}})),
	newDoc("GET", "/api/v1/cluster/info", DocTagCluster, DocAuthSession, "读取集群信息").
		resp(docOK(map[string]any{"node_id": "node-1", "version": "1.0.0"})),

	// --- proxy ---
	newDoc("ANY", "/proxy/request/{path}", DocTagProxy, DocAuthPublic, "插件 HTTP 代理").
		desc("插件通过该路径代理外部请求，需要 X-Target-Host 和 X-Plugin-ID；目标域名必须在插件清单的 allowed_hosts 内。").
		params(
			docPathParam("path", "转发到目标站点的路径"),
			docHeaderParam("X-Target-Host", "目标站点 origin，例如 https://api.example.com"),
			docHeaderParam("X-Plugin-ID", "发起代理请求的插件 ID"),
		).
		resp(DocResponse{Status: 200, Description: "目标站点响应"}),
	newDoc("ANY", "/proxy/devices/{device_id}/{socket_addr}/{path}", DocTagProxy, DocAuthSession, "设备 Socket 代理").
		desc("把 HTTP 请求代理到设备的 socket，例如 tcp:8100，用于访问设备上的 Web 服务。").
		params(
			docPathParam("device_id", docDeviceIDDescription),
			docPathParam("socket_addr", "设备 socket 地址，例如 tcp:8100"),
			docPathParam("path", "请求路径"),
		).
		resp(DocResponse{Status: 200, Description: "设备服务响应"}),
}

// docOK builds the standard success envelope example.
func docOK(data any) DocResponse {
	example := map[string]any{"code": 0, "message": "ok"}
	if data != nil {
		example["data"] = data
	}
	return DocResponse{Status: http.StatusOK, Description: "成功", Example: example}
}

// docError builds an error envelope example.
func docError(status int, message string) DocResponse {
	return DocResponse{
		Status:      status,
		Description: message,
		Example:     map[string]any{"code": status, "message": message},
	}
}

// docJSONBody documents an application/json request body.
func docJSONBody(description string, fields []DocField, example any) *DocBody {
	return &DocBody{
		ContentType: "application/json",
		Description: description,
		Fields:      fields,
		Example:     example,
	}
}

// docMultipartBody documents a multipart/form-data upload.
func docMultipartBody(description string, fields []DocField) *DocBody {
	return &DocBody{
		ContentType: "multipart/form-data",
		Description: description,
		Fields:      fields,
	}
}

func docPathParam(name, description string) DocParam {
	return DocParam{Name: name, In: DocParamPath, Type: DocTypeString, Required: true, Description: description}
}

func docQueryParam(name string, valueType DocValueType, description string) DocParam {
	return DocParam{Name: name, In: DocParamQuery, Type: valueType, Description: description}
}

func docEnumQueryParam(name, description string, values ...string) DocParam {
	return DocParam{Name: name, In: DocParamQuery, Type: DocTypeString, Description: description, Enum: values}
}

func docHeaderParam(name, description string) DocParam {
	return DocParam{Name: name, In: DocParamHeader, Type: DocTypeString, Required: true, Description: description}
}

func docField(name string, valueType DocValueType, required bool, description string) DocField {
	return DocField{Name: name, Type: valueType, Required: required, Description: description}
}

func docEnumField(name string, valueType DocValueType, required bool, description string, values ...string) DocField {
	return DocField{Name: name, Type: valueType, Required: required, Description: description, Enum: values}
}
