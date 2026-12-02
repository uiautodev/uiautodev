package webserver

import (
	"net/http"
	"time"

	"github.com/labstack/echo/v4"

	"github.com/uiautodev/uiautodev/webserver/device"
)

// registerAPIRoutes mounts every HTTP route together with its documentation.
// A route and its summary live in the same statement: adding an endpoint here
// is all it takes for /api/v1/docs and the OpenAPI document to show it.
func registerAPIRoutes(e *echo.Echo, docs *docRoutes, config ServerConfig) {
	docs.GET("/healthz", func(c echo.Context) error {
		return c.JSON(http.StatusOK, map[string]interface{}{"ok": true, "ts": time.Now().Unix()})
	}, "健康检查", DocAuthPublic).
		desc("返回服务存活状态和服务器时间戳，不经过鉴权。").
		resp(DocResponse{Status: 200, Description: "服务正常", Example: map[string]any{"ok": true, "ts": 1730000000}})
	docs.GET("/api/v1/docs", apiDocsHandler(docs), "接口文档目录", DocAuthPublic).
		desc("返回按分组整理的接口目录，/docs 页面使用这份数据。").
		resp(docOK(map[string]any{"version": "1.0.0", "tags": []any{}, "endpoints": []any{}}))
	docs.GET("/api/v1/docs/openapi.json", openAPISpecHandler(docs), "OpenAPI 描述文件", DocAuthPublic).
		desc("返回 OpenAPI 3.1 文档，可直接导入 Postman、Swagger UI 等工具。").
		resp(DocResponse{Status: 200, Description: "OpenAPI 3.1 文档"})
	docs.GET("/api/v1/config", configHandler(config), "读取服务配置", DocAuthPublic).
		desc("返回当前进程的公开配置，例如版本、部署形态和设备列表开关。").
		resp(docOK(map[string]any{
			"version":                "1.0.0",
			"build_time":             "2026-01-01T00:00:00Z",
			"git_commit":             "abcdef1",
			"audience":               "server",
			"disable_device_listing": false,
		}))
	docs.GET("/api/v1/me", meHandler, "读取当前身份", DocAuthPublic).
		desc("返回当前请求的身份信息、登录状态、头像和是否开启设备占用等。").
		resp(docOK(map[string]any{
			"id":               "anon:1a2b3c4d",
			"name":             "匿名用户",
			"anonymous":        true,
			"auth_source":      "anonymous",
			"presence_enabled": true,
			"auth_required":    false,
		}))
	docs.GET("/api/v1/access/config", accessConfigGetHandler, "读取访问控制配置", DocAuthManagement, managementAuthMiddleware(config)).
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
		}))
	docs.PUT("/api/v1/access/config", accessConfigPutHandler, "更新访问控制配置", DocAuthManagement, managementAuthMiddleware(config)).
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
		resp(docOK(map[string]any{"config": map[string]any{}, "config_file": "/path/to/config.json"}))
	docs.GET("/api/v1/presence", presenceSnapshotHandler, "读取设备占用快照", DocAuthSession).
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
		}))
	docs.PUT("/api/v1/presence", presenceBatchPutHandler, "批量申请设备占用", DocAuthSession).
		desc("一次为多个设备申请占用，冲突的设备会在结果中标记，不会让整个请求失败。").
		body(docJSONBody("设备 ID 到占用参数的映射", []DocField{
			docField("devices", DocTypeObject, true, "设备 ID 到 {mode, takeover} 的映射"),
		}, map[string]any{
			"devices": map[string]any{
				"a-serial": map[string]any{"mode": "control", "takeover": false},
			},
		})).
		resp(docOK(map[string]any{"devices": map[string]any{"a-serial": map[string]any{"state": "mine"}}}))
	docs.PUT("/api/v1/devices/:device_id/presence", presencePutHandler, "申请设备占用", DocAuthSession).
		desc("为当前身份申请某个设备的控制权或观察权，可抢占他人会话。").
		params(docPathParam("device_id", docDeviceIDDescription)).
		body(docJSONBody("", []DocField{
			docEnumField("mode", DocTypeString, false, "占用模式，默认为 control", string(AccessModeControl), string(AccessModeReadOnly)),
			docField("takeover", DocTypeBoolean, false, "冲突时是否抢占"),
		}, map[string]any{"mode": "control", "takeover": false})).
		resp(
			docOK(map[string]any{"device_id": "a-serial", "state": "mine", "mode": "control"}),
			docError(http.StatusConflict, "设备已被占用"),
		)
	docs.DELETE("/api/v1/devices/:device_id/presence", presenceDeleteHandler, "释放设备占用", DocAuthSession).
		params(docPathParam("device_id", docDeviceIDDescription)).
		resp(docOK(nil))
	docs.GET("/api/v1/locale", localeGetHandler(), "读取界面语言", DocAuthPublic).
		resp(docOK(map[string]string{"locale": "zh-CN"}))
	docs.PUT("/api/v1/locale", localePutHandler(config), "设置界面语言", DocAuthPublic).
		desc("持久化界面语言，并为桌面端重建原生菜单。").
		body(docJSONBody("", []DocField{
			docEnumField("locale", DocTypeString, true, "界面语言", LocaleChinese, LocaleEnglish),
		}, map[string]any{"locale": "en-US"})).
		resp(docOK(map[string]string{"locale": "en-US"}))
	docs.GET("/api/v1/version/latest", versionLatestHandler(), "查询最新版本", DocAuthPublic).
		desc("查询上游发布服务，返回当前版本、最新版本和是否有更新。").
		resp(docOK(map[string]any{
			"current_version":  "1.0.0",
			"latest_version":   "1.1.0",
			"update_available": true,
		}))
	docs.GET("/api/v1/update", updateInfoHandler(), "检查更新详情", DocAuthPublic).
		desc("返回发布说明、下载地址和当前平台的更新包信息。").
		resp(docOK(map[string]any{
			"current":     "1.0.0",
			"latest":      "1.1.0",
			"available":   true,
			"release_url": "https://github.com/uiautodev/uiautodev/releases/tag/v1.1.0",
			"notes":       "更新内容",
		}))
	docs.POST("/api/v1/update", updateApplyHandler(), "开始更新", DocAuthManagement, managementAuthMiddleware(config)).
		desc("下载并安装最新版本。任务在后台执行，进度通过 /api/v1/update/status 查询。").
		resp(
			docOK(map[string]any{"version": "1.1.0"}),
			docError(http.StatusConflict, "已有更新在进行中"),
		)
	docs.GET("/api/v1/update/status", updateStatusHandler(), "查询更新进度", DocAuthPublic).
		resp(docOK(map[string]any{"active": true, "percent": 42.5}))
	docs.GET("/api/v1/mcp/token", mcpTokenGetHandler, "读取 MCP Token", DocAuthManagement, managementAuthMiddleware(config)).
		resp(docOK(map[string]string{"token": "mcp-token"}))
	docs.PUT("/api/v1/mcp/token", mcpTokenSetHandler, "设置 MCP Token", DocAuthManagement, managementAuthMiddleware(config)).
		desc("空字符串表示关闭 MCP Token 鉴权。").
		body(docJSONBody("", []DocField{
			docField("token", DocTypeString, false, "新的 MCP Token"),
		}, map[string]any{"token": "mcp-token"})).
		resp(docOK(map[string]string{"token": "mcp-token"}))
	if !config.DisableDeviceListing {
		docs.GET("/api/v1/devices", devicesHandler, "列出设备", DocAuthSession).
			desc("按平台分组返回设备 ID 列表。可选 platform 过滤，集群设备也会聚合进来。").
			params(docQueryParam("platform", DocTypeString, "只返回指定平台，例如 android / ios / harmonyos / demo")).
			resp(docOK(map[string]any{
				"android":   []string{"a-serial"},
				"ios":       []string{"i-udid"},
				"harmonyos": []string{},
				"demo":      []string{},
			}))
		docs.GET("/stream/devices", deviceListStreamHandler, "设备列表变更推送", DocAuthSession).
			desc("WebSocket 连接，设备列表变化时推送 {devices}，异常时推送 {error}。").
			websocket().
			params(docQueryParam("platform", DocTypeString, "只订阅指定平台")).
			resp(DocResponse{Status: 101, Description: "Switching Protocols，随后按变更推送 JSON"})
	}
	docs.GET("/api/v1/devices/:device_id", deviceInfoHandler, "读取设备信息", DocAuthSession).
		params(docPathParam("device_id", docDeviceIDDescription)).
		resp(docOK(map[string]any{
			"platform": "android",
			"id":       "a-serial",
			"props":    map[string]any{"serial": "serial", "model": "Pixel 8"},
			"disabled": false,
		}))
	docs.GET("/api/v1/devices/:device_id/meta", deviceMetaGetHandler, "读取设备元数据", DocAuthSession).
		desc("返回备注和 iOS WebDriverAgent 端口/Bundle ID 覆盖值。").
		params(docPathParam("device_id", docDeviceIDDescription)).
		resp(docOK(map[string]any{"remark": "测试机", "wda_port": 8100, "wda_mjpeg_port": 9100}))
	docs.PUT("/api/v1/devices/:device_id/meta", deviceMetaPutHandler, "保存设备元数据", DocAuthSession).
		desc("整体覆盖设备元数据；提交空对象等于删除。").
		params(docPathParam("device_id", docDeviceIDDescription)).
		body(docJSONBody("", []DocField{
			docField("remark", DocTypeString, false, "备注，最多 100 个字符"),
			docField("wda_port", DocTypeInteger, false, "iOS WebDriverAgent HTTP 端口"),
			docField("wda_mjpeg_port", DocTypeInteger, false, "iOS WebDriverAgent MJPEG 端口"),
			docField("wda_bundle_id", DocTypeString, false, "WebDriverAgent Runner Bundle ID"),
		}, map[string]any{"remark": "测试机", "wda_port": 8100})).
		resp(docOK(map[string]any{"remark": "测试机", "wda_port": 8100}))
	docs.DELETE("/api/v1/devices/:device_id/meta", deviceMetaDeleteHandler, "删除设备元数据", DocAuthSession).
		params(docPathParam("device_id", docDeviceIDDescription)).
		resp(docOK(nil))
	docs.GET("/api/v1/devices/:device_id/screenshot", deviceScreenshotHandler, "设备截图", DocAuthSession).
		desc("截取当前屏幕并以 base64 PNG 返回。").
		params(docPathParam("device_id", docDeviceIDDescription)).
		resp(docOK("<base64 png data>"))
	docs.GET("/api/v1/devices/:device_id/screens", deviceScreensHandler, "读取屏幕列表", DocAuthSession).
		params(docPathParam("device_id", docDeviceIDDescription)).
		resp(docOK([]any{}))
	docs.GET("/api/v1/devices/:device_id/clipboard", deviceClipboardGetHandler, "读取剪贴板", DocAuthSession).
		desc("返回 {kind, text} 或 {kind, image}。仅 Android / HarmonyOS 支持。").
		params(docPathParam("device_id", docDeviceIDDescription)).
		resp(docOK(map[string]any{"kind": "text", "text": "hello"}))
	docs.PUT("/api/v1/devices/:device_id/clipboard", deviceClipboardPutHandler, "写入剪贴板", DocAuthSession).
		params(docPathParam("device_id", docDeviceIDDescription)).
		body(docJSONBody("", []DocField{
			docEnumField("kind", DocTypeString, false, "内容类型，省略时按字段推断", "text", "image"),
			docField("text", DocTypeString, false, "文本内容"),
			docField("image", DocTypeObject, false, "图片内容 {mime, data(base64)}"),
		}, map[string]any{"kind": "text", "text": "hello"})).
		resp(docOK(map[string]any{"kind": "text", "text": "hello"}))
	docs.GET("/api/v1/devices/:device_id/window/size", deviceWindowSizeHandler, "读取屏幕尺寸", DocAuthSession).
		params(docPathParam("device_id", docDeviceIDDescription)).
		resp(docOK(map[string]any{"width": 1080, "height": 2400}))
	docs.GET("/api/v1/devices/:device_id/encoders", deviceEncodersHandler, "列出可用视频编码器", DocAuthSession).
		desc("仅 Android 设备支持，返回 scrcpy 可用的编码器名称。").
		params(docPathParam("device_id", docDeviceIDDescription)).
		resp(docOK([]string{"h264_mediacodec", "h264_omx"}))
	docs.GET("/api/v1/devices/:device_id/apps", appsListHandler, "列出应用", DocAuthSession).
		params(
			docPathParam("device_id", docDeviceIDDescription),
			docEnumQueryParam("scope", "应用范围", string(device.AppScopeUser), string(device.AppScopeSystem), string(device.AppScopeAll)),
		).
		resp(docOK(map[string]any{"apps": []string{"com.android.settings", "com.example.app"}}))
	docs.POST("/api/v1/devices/:device_id/apps", appInstallHandler, "安装应用", DocAuthSession).
		desc("上传 apk / ipa / hap 包并安装。使用 multipart/form-data 的 file 字段。").
		params(docPathParam("device_id", docDeviceIDDescription)).
		body(docMultipartBody("安装包", []DocField{
			docField("file", DocTypeString, true, "安装包文件"),
		})).
		resp(docOK(map[string]any{"file_name": "app.apk", "installed": true}))
	docs.GET("/api/v1/devices/:device_id/apps/current", appCurrentHandler, "读取当前应用", DocAuthSession).
		params(docPathParam("device_id", docDeviceIDDescription)).
		resp(docOK(map[string]any{"app_id": "com.example.app", "activity": ".MainActivity"}))
	docs.POST("/api/v1/devices/:device_id/apps/:app_id/start", appStartHandler, "启动应用", DocAuthSession).
		params(
			docPathParam("device_id", docDeviceIDDescription),
			docPathParam("app_id", "应用 ID，例如 com.example.app"),
		).
		body(docJSONBody("", []DocField{
			docField("activity", DocTypeString, false, "可选 Activity"),
		}, map[string]any{"activity": ".MainActivity"})).
		resp(docOK(map[string]any{"app_id": "com.example.app", "activity": ".MainActivity"}))
	docs.POST("/api/v1/devices/:device_id/apps/:app_id/stop", appStopHandler, "停止应用", DocAuthSession).
		params(
			docPathParam("device_id", docDeviceIDDescription),
			docPathParam("app_id", "应用 ID"),
		).
		resp(docOK(map[string]any{"app_id": "com.example.app"}))
	docs.GET("/api/v1/devices/:device_id/uitree", deviceUITreeHandler, "读取 UI 树", DocAuthSession).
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
		}))
	// Deprecated: use /uitree instead. Kept for backward compatibility.
	docs.GET("/api/v1/devices/:device_id/ui/tree", deviceUITreeHandler, "读取 UI 树（兼容路径）", DocAuthSession).
		desc("与 /uitree 等价，保留给旧客户端。").
		params(docPathParam("device_id", docDeviceIDDescription)).
		resp(docOK(map[string]any{"id": "0", "tagName": "hierarchy"}))
	docs.GET("/api/v1/devices/:device_id/connect", deviceConnectHandler, "建立设备调试连接", DocAuthSession).
		desc("为 Android 设备启动 adbkit 桥接并返回可连接的地址。").
		params(docPathParam("device_id", docDeviceIDDescription)).
		resp(docOK(map[string]any{"type": "tcp", "transport": "adbkit", "endpoint": "127.0.0.1:5037"}))
	docs.DELETE("/api/v1/devices/:device_id/connect", deviceDeleteHandler, "释放设备占用会话", DocAuthSession).
		desc("释放当前身份在该设备上的占用（历史接口，保留兼容）。").
		params(docPathParam("device_id", docDeviceIDDescription)).
		resp(docOK(nil))
	docs.POST("/api/v1/devices/:device_id/shell", deviceShellHandler, "执行 Shell 命令", DocAuthSession).
		desc("在 Android / HarmonyOS 设备上执行命令并返回输出。").
		params(docPathParam("device_id", docDeviceIDDescription)).
		body(docJSONBody("", []DocField{
			docField("command", DocTypeString, true, "要执行的命令"),
			docField("timeout", DocTypeInteger, false, "超时时间（毫秒）"),
		}, map[string]any{"command": "getprop ro.product.model", "timeout": 5000})).
		resp(docOK(map[string]any{"output": "Pixel 8\n"}))
	docs.POST("/api/v1/devices/:device_id/actions/tap", deviceTapHandler, "点击坐标", DocAuthSession).
		params(docPathParam("device_id", docDeviceIDDescription)).
		body(docJSONBody("", []DocField{
			docField("x", DocTypeNumber, true, "点击 X 坐标"),
			docField("y", DocTypeNumber, true, "点击 Y 坐标"),
			docField("screenWidth", DocTypeNumber, false, "客户端坐标系宽度，用于缩放"),
			docField("screenHeight", DocTypeNumber, false, "客户端坐标系高度，用于缩放"),
		}, map[string]any{"x": 540, "y": 1200})).
		resp(docOK(nil))
	docs.POST("/api/v1/devices/:device_id/actions/swipe", deviceSwipeHandler, "滑动", DocAuthSession).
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
		resp(docOK(nil))
	docs.POST("/api/v1/devices/:device_id/actions/press_key", devicePressKeyHandler, "按键", DocAuthSession).
		desc("按下逻辑按键，键名见 key 字段说明。").
		params(docPathParam("device_id", docDeviceIDDescription)).
		body(docJSONBody("", []DocField{
			docField("key", DocTypeString, true, "按键名，例如 home / back / enter / a-z / 0-9"),
			docField("metaState", DocTypeInteger, false, "修饰键位掩码（Shift/Alt 等）"),
		}, map[string]any{"key": "home"})).
		resp(docOK(nil))
	docs.POST("/api/v1/devices/:device_id/actions/input_text", deviceInputTextHandler, "输入文本", DocAuthSession).
		params(docPathParam("device_id", docDeviceIDDescription)).
		body(docJSONBody("", []DocField{
			docField("text", DocTypeString, true, "要输入的文本"),
		}, map[string]any{"text": "hello"})).
		resp(docOK(nil))
	docs.POST("/api/v1/devices/:device_id/actions/clear_text", deviceClearTextHandler, "清空输入框", DocAuthSession).
		params(docPathParam("device_id", docDeviceIDDescription)).
		resp(docOK(nil))
	docs.GET("/stream/devices/:device_id/screen/scrcpy", device.WSScrcpyHandler, "scrcpy 画面流", DocAuthSession).
		desc("Android 设备的 scrcpy WebSocket，二进制帧为 H.264，文本帧为控制消息。多余的 query 参数会透传给 scrcpy。").
		websocket().
		params(docPathParam("device_id", "Android 设备 ID（a- 前缀）")).
		resp(DocResponse{Status: 101, Description: "Switching Protocols"})
	docs.GET("/stream/devices/:device_id/screen/mjpeg", device.MJPEGHandler, "MJPEG 画面流", DocAuthSession).
		desc("iOS 设备的 MJPEG 视频流，响应为 multipart/x-mixed-replace。").
		stream().
		params(docPathParam("device_id", "iOS 设备 ID（i- 前缀）")).
		resp(DocResponse{Status: 200, Description: "multipart/x-mixed-replace 帧流"})
	docs.GET("/stream/devices/:device_id/screen/frames", device.WSScreenFramesHandler, "通用画面帧流", DocAuthSession).
		desc("HarmonyOS / Demo / iOS 设备的画面 WebSocket；可发送控制消息。").
		websocket().
		params(docPathParam("device_id", docDeviceIDDescription)).
		resp(DocResponse{Status: 101, Description: "Switching Protocols"})
	docs.GET("/stream/devices/:device_id/terminal", device.WSTerminalHandler, "交互式终端", DocAuthSession).
		desc("本地 Android / HarmonyOS 设备的 PTY WebSocket：文本帧为 resize/exit/error 消息，二进制帧为终端数据。").
		websocket().
		params(
			docPathParam("device_id", "本地 Android / HarmonyOS 设备 ID"),
			docQueryParam("rows", DocTypeInteger, "终端行数"),
			docQueryParam("cols", DocTypeInteger, "终端列数"),
		).
		resp(DocResponse{Status: 101, Description: "Switching Protocols"})
	// UI tree routes
	docs.POST("/api/v1/ui/xpath_query", uiXPathQueryHandler, "使用 XPath 查询 UI 树", DocAuthSession).
		body(docJSONBody("", []DocField{
			docField("xpath", DocTypeString, true, "XPath 表达式"),
			docField("uitree", DocTypeObject, true, "UI 树节点"),
		}, map[string]any{"xpath": "//node[@text='确定']", "uitree": map[string]any{"id": "0", "tagName": "hierarchy"}})).
		resp(docOK([]any{}))
	docs.POST("/api/v1/ui/xml", uiXMLHandler, "UI 树转 XML", DocAuthSession).
		desc("把 UI 树转换成 uiautomator 风格的 XML 文本。").
		body(docJSONBody("", []DocField{
			docField("uitree", DocTypeObject, true, "UI 树节点"),
		}, map[string]any{"uitree": map[string]any{"id": "0", "tagName": "hierarchy"}})).
		resp(docOK("<hierarchy>...</hierarchy>"))
	docs.Any("/proxy/request/*", proxyRequestHandler, "插件 HTTP 代理", DocAuthPublic).
		desc("插件通过该路径代理外部请求，需要 X-Target-Host 和 X-Plugin-ID；目标域名必须在插件清单的 allowed_hosts 内。").
		params(
			docPathParam("path", "转发到目标站点的路径"),
			docHeaderParam("X-Target-Host", "目标站点 origin，例如 https://api.example.com"),
			docHeaderParam("X-Plugin-ID", "发起代理请求的插件 ID"),
		).
		resp(DocResponse{Status: 200, Description: "目标站点响应"})
	docs.Any("/proxy/devices/:device_id/:socket_addr/*", deviceProxyHandler, "设备 Socket 代理", DocAuthSession).
		desc("把 HTTP 请求代理到设备的 socket，例如 tcp:8100，用于访问设备上的 Web 服务。").
		params(
			docPathParam("device_id", docDeviceIDDescription),
			docPathParam("socket_addr", "设备 socket 地址，例如 tcp:8100"),
			docPathParam("path", "请求路径"),
		).
		resp(DocResponse{Status: 200, Description: "设备服务响应"})
	mcpHandler := echo.WrapHandler(buildSSEServer(config.DisableDeviceListing))
	// Only register /mcp/* (not the exact /mcp path) so the standalone server's
	// frontend /mcp page route is not shadowed. All MCP endpoints live under
	// /mcp/ (sse, message, http).
	docs.Any("/mcp/*", mcpHandler, "MCP 服务端点", DocAuthMCP, MCPAuthMiddleware()).
		desc("Streamable HTTP / SSE 形式的 MCP 服务，使用 Authorization: Bearer <MCP Token> 或登录会话。").
		params(docPathParam("path", "MCP 子路径")).
		resp(DocResponse{Status: 200, Description: "MCP 响应（JSON 或 SSE）"})
	// e.Any("/proxy/*", echo.WrapHandler(http.HandlerFunc(handleProxy)))

	// Plugin routes
	docs.GET("/api/v1/plugins", pluginsHandler, "列出插件", DocAuthSession).
		params(
			docQueryParam("platform", DocTypeString, "只返回支持该平台的插件，例如 android"),
			docEnumQueryParam("enabled", "只返回启用的插件", "enabled"),
		).
		resp(docOK([]map[string]any{{
			"id":       "example",
			"enabled":  true,
			"manifest": map[string]any{"name": "示例插件", "version": "1.0.0"},
		}}))
	docs.POST("/api/v1/plugins", pluginInstallHandler, "安装插件", DocAuthManagement, managementAuthMiddleware(config)).
		desc("上传插件 zip 包（multipart/form-data 的 file 字段）。").
		body(docMultipartBody("插件压缩包", []DocField{
			docField("file", DocTypeString, true, "插件 zip 文件"),
		})).
		resp(docOK(map[string]any{"id": "example", "version": "1.0.0"}))
	docs.GET("/api/v1/plugins/auth", managementAuthStatusHandler, "读取管理密码状态", DocAuthPublic).
		desc("返回是否已设置管理密码、配置文件位置和插件目录；未设置时会给出推荐密码。").
		resp(docOK(map[string]any{
			"initialized":   true,
			"auth_required": true,
			"config_file":   "/path/to/config.json",
			"plugin_dir":    "/path/to/plugins",
		}))
	docs.POST("/api/v1/plugins/auth", managementAuthLoginHandler, "管理密码登录", DocAuthPublic).
		desc("校验管理密码并返回会话 Token，后续管理类接口用 Bearer Token 调用。").
		body(docJSONBody("", []DocField{
			docField("password", DocTypeString, true, "管理密码"),
		}, map[string]any{"password": "your-password"})).
		resp(
			docOK(map[string]any{"token": "management-session-token"}),
			docError(http.StatusUnauthorized, "密码错误"),
		)
	docs.POST("/api/v1/plugins/auth/setup", managementAuthSetupHandler, "首次设置管理密码", DocAuthPublic).
		desc("仅在尚未设置密码时可用，成功后返回会话 Token。").
		body(docJSONBody("", []DocField{
			docField("password", DocTypeString, true, "管理密码"),
		}, map[string]any{"password": "your-password"})).
		resp(
			docOK(map[string]any{"token": "management-session-token"}),
			docError(http.StatusConflict, "密码已设置"),
		)
	docs.PUT("/api/v1/plugins/:id", pluginSetEnabledHandler, "启用或禁用插件", DocAuthManagement, managementAuthMiddleware(config)).
		params(docPathParam("id", "插件 ID")).
		body(docJSONBody("", []DocField{
			docField("enabled", DocTypeBoolean, true, "是否启用"),
		}, map[string]any{"enabled": false})).
		resp(docOK(map[string]any{"id": "example", "enabled": false}))
	docs.DELETE("/api/v1/plugins/:id", pluginUninstallHandler, "卸载插件", DocAuthManagement, managementAuthMiddleware(config)).
		params(docPathParam("id", "插件 ID")).
		resp(docOK(nil))

	// Plugin market routes (client side of the registry, guarded by management auth)
	docs.GET("/api/v1/market/plugins", marketListHandler(), "浏览插件市场", DocAuthManagement, managementAuthMiddleware(config)).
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
		}))
	docs.POST("/api/v1/market/plugins/:id/install", marketInstallHandler(), "从市场安装插件", DocAuthManagement, managementAuthMiddleware(config)).
		params(docPathParam("id", "插件 ID")).
		body(docJSONBody("", []DocField{
			docField("version", DocTypeString, false, "指定版本，省略时取最新版"),
		}, map[string]any{"version": "1.0.0"})).
		resp(docOK(map[string]any{"id": "example", "version": "1.0.0"}))
	docs.GET("/api/v1/market/source", marketSourceGetHandler(), "读取插件市场源", DocAuthManagement, managementAuthMiddleware(config)).
		resp(docOK(map[string]any{
			"url":         "https://plugins.uiauto.dev",
			"default_url": "https://plugins.uiauto.dev",
			"is_custom":   false,
		}))
	docs.PUT("/api/v1/market/source", marketSourcePutHandler(), "设置插件市场源", DocAuthManagement, managementAuthMiddleware(config)).
		body(docJSONBody("", []DocField{
			docField("url", DocTypeString, true, "市场地址，非回环地址必须使用 https"),
		}, map[string]any{"url": "https://plugins.uiauto.dev"})).
		resp(docOK(map[string]any{"url": "https://plugins.uiauto.dev", "is_custom": false}))

	// OpenAI provider config routes (guarded by the same management auth)
	docs.GET("/api/v1/openai/config", openaiConfigGetHandler, "读取 OpenAI 配置", DocAuthManagement, managementAuthMiddleware(config)).
		desc("API Key 以首尾字符加掩码返回。").
		resp(docOK(map[string]any{
			"base_url":    "https://api.openai.com/v1",
			"api_key":     "sk-********ab",
			"api_key_set": true,
			"model":       "gpt-4o-mini",
			"proxy":       "",
		}))
	docs.PUT("/api/v1/openai/config", openaiConfigPutHandler, "保存 OpenAI 配置", DocAuthManagement, managementAuthMiddleware(config)).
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
		resp(docOK(map[string]any{"base_url": "https://api.openai.com/v1", "api_key_set": true}))
	docs.POST("/api/v1/openai/models", openaiModelsHandler, "列出模型", DocAuthManagement, managementAuthMiddleware(config)).
		desc("查询 OpenAI 兼容服务的模型列表；空字段回退到已保存的配置。").
		body(docJSONBody("", []DocField{
			docField("base_url", DocTypeString, false, "临时使用的接口地址"),
			docField("api_key", DocTypeString, false, "临时使用的 API Key"),
			docField("proxy", DocTypeString, false, "临时使用的代理"),
		}, map[string]any{"base_url": "https://api.openai.com/v1", "api_key": "sk-..."})).
		resp(docOK([]string{"gpt-4o-mini", "gpt-4o"}))
	// Chat completions proxy for plugins (open to plugins, no session token).
	docs.POST("/api/v1/openai/chat/completions", openAIChatCompletionsHandler, "Chat Completions 代理", DocAuthPublic).
		desc("转发 OpenAI 兼容的 chat completion 请求，自动注入已保存的地址、Key 和默认模型；stream=true 时原样转发 SSE。").
		body(docJSONBody("标准 OpenAI Chat Completions 请求体", []DocField{
			docField("model", DocTypeString, false, "省略时使用配置的默认模型"),
			docField("messages", DocTypeArray, true, "消息列表"),
			docField("stream", DocTypeBoolean, false, "是否流式返回"),
		}, map[string]any{
			"messages": []map[string]any{{"role": "user", "content": "你好"}},
			"stream":   false,
		})).
		resp(DocResponse{Status: 200, Description: "OpenAI 响应（JSON 或 SSE）"})

	// Jev provider config routes (guarded by the same management auth)
	docs.GET("/api/v1/jev/config", jevConfigGetHandler, "读取 Jev 配置", DocAuthManagement, managementAuthMiddleware(config)).
		resp(docOK(map[string]any{
			"endpoint_url": "https://api.typesafe.ai/v1/systemone",
			"api_key":      "sk-********ab",
			"api_key_set":  true,
			"model":        "systemone",
			"proxy":        "",
		}))
	docs.PUT("/api/v1/jev/config", jevConfigPutHandler, "保存 Jev 配置", DocAuthManagement, managementAuthMiddleware(config)).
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
		resp(docOK(map[string]any{"endpoint_url": "https://api.typesafe.ai/v1/systemone", "api_key_set": true}))
	// Jev decision proxy for plugins (open to plugins, no session token).
	docs.POST("/api/v1/jev/decisions", jevDecisionsHandler, "Jev 决策代理", DocAuthPublic).
		desc("转发 Jev System One 决策请求，自动注入已保存的地址、Key 和默认模型，响应原样返回。").
		body(docJSONBody("Jev 决策请求体", []DocField{
			docField("model", DocTypeString, false, "省略时使用配置的默认模型"),
			docField("system", DocTypeString, false, "系统提示词"),
			docField("messages", DocTypeArray, false, "消息列表"),
		}, map[string]any{
			"system":   "You are a helpful assistant.",
			"messages": []map[string]any{{"role": "user", "content": "1+1 等于几？"}},
		})).
		resp(DocResponse{Status: 200, Description: "Jev 决策响应"})

	// Serve plugin runtime type declarations and schema
	docs.GET("/plugin-runtime.d.ts", serveRuntimeDTS, "插件运行时类型声明", DocAuthPublic).
		resp(DocResponse{Status: 200, Description: "text/plain 类型声明"})
	docs.GET("/plugin.schema.json", servePluginSchema, "插件清单 Schema", DocAuthPublic).
		resp(DocResponse{Status: 200, Description: "plugin.json 的 JSON Schema"})

	// Serve plugin runtime JS (must be registered before the catch-all)
	docs.GET("/plugins/:id/__runtime.js", func(c echo.Context) error {
		return GetPluginManager().serveRuntimeJS(c, c.Param("id"))
	}, "插件运行时脚本", DocAuthPublic).
		desc("返回注入插件页面的运行时 JS，包含插件 ID 和 manifest。").
		params(docPathParam("id", "插件 ID")).
		resp(DocResponse{Status: 200, Description: "application/javascript"})

	// Serve plugin static files from multiple directories (catch-all)
	docs.GET("/plugins/:id/*", GetPluginManager().FileHandler(), "插件静态资源", DocAuthPublic).
		desc("托管插件目录下的 HTML/JS/CSS 和图片等文件；目录路径会注入运行时脚本。").
		params(
			docPathParam("id", "插件 ID"),
			docPathParam("path", "插件目录内的相对路径"),
		).
		resp(DocResponse{Status: 200, Description: "插件文件"})
}
