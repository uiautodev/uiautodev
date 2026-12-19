# UIAutoDev Plugin 开发指南

## 目录结构

```
plugins/
  my-plugin/
    plugin.json    # 插件清单
    index.html     # 入口页面
    ...            # 其他静态资源
```

默认从以下目录加载插件（按优先级从高到低，同名插件高优先级覆盖低优先级）：

- 用户目录：`<config-dir>/plugins`（默认为 `~/.config/uiautodev/plugins`，可卸载；可用 `uiautodev-server -config-dir <dir>` 整体切换配置目录，或用 `-plugin-dir <dir>` 单独覆盖插件目录，部署多个 server 时用不同目录隔离插件）
- 二进制所在的`plugins/`目录（内置插件，仅可禁用，不可卸载）

## 官方插件

官方身份由**签名**决定，与安装来源和插件 ID 无关。官方包在插件根目录包含 `signature.json`，
客户端用内置的 Ed25519 公钥验签：

- 验签通过：显示「官方」；
- 没有签名：显示「第三方」；
- 有签名但内容被改：显示「签名无效」，安装时直接拒绝；
- 签名来自未知公钥：按第三方处理。

`signature.json` 的签名覆盖插件 ID、插件版本以及除系统垃圾文件外的所有普通文件。
安装后的插件 ID（目录名）与版本必须和签名里的 `plugin_id` / `plugin_version` 一致，否则按
「签名无效」处理；因此给官方包目录改名或修改 `plugin.json` 里的 id/version 都会失去官方身份。
插件从插件市场安装、手动上传 zip，或直接把目录复制进插件目录（目录名与插件 ID 一致时），
只要签名有效都显示官方。签名由市场服务器在发布时生成，插件作者不需要手动处理。

安装来源是另一个独立维度，显示为「市场安装」或「用户导入」，不参与官方判定。

## 插件市场

「设置 → 插件 → 插件市场」可浏览官方插件市场（https://get.uiauto.dev），并一键安装或更新插件。
自定义市场源不在界面中修改：把 `config.json` 的 `plugin_market_source` 改为自己的地址即可，
留空或删除该字段则恢复官方源；界面中的官方链接始终指向默认市场。

## plugin.json

```jsonc
{
  "$schema": "http://localhost:33299/plugin.schema.json",
  "id": "my-plugin",            // 可选，插件唯一ID；zip安装时按 id → zip顶层插件目录名 → name 的顺序决定目录名，同名覆盖安装
  "name": "My Plugin",          // 可选，默认目录名称
  "version": "1.0.0",           // 可选，版本号
  "description": "插件描述",     // 可选，在卡片中显示
  "homepage": "https://...",    // 可选，插件主页链接
  "main": "index.html",         // 可选，入口文件，默认 index.html
  "height": 300,                // 可选，卡片固定高度（px），默认 300，最大不超过窗口/显示器较小高度的一半；插件也可用 $u.setHeight 在运行时覆盖
  "platforms": ["android"],     // 可选，支持的平台，空数组或不填表示全平台
  "display": "card",            // 可选，默认展示方式：card（网格卡片，默认）或 tab（独立标签页）
}
```

插件会出现在设备页面的「插件」标签页中，以 iframe 形式加载。

`display` 只是插件的默认展示方式。设置 → 插件里每个插件都有「展示方式」选择（卡片 / 标签页），用户的选择会持久化到 `config.json` 并优先于 `plugin.json`；覆盖安装会保留该偏好，卸载插件时记录随插件一起删除，重新安装后恢复 `plugin.json` 的默认值。

## $u API 参考

插件 iframe 中可通过全局对象 `$u` 调用宿主能力。除 `$u.setHeight`、`$u.onScreenTap`、`$u.onModeChange` 外，其余方法均为异步，返回 Promise。

### 属性

| 属性 | 类型 | 说明 |
|------|------|------|
| `$u.deviceId` | `string` | 当前连接设备的 ID |
| `$u.plugin` | `object` | 当前插件信息（来自 plugin.json） |
| `$u.plugin.id` | `string` | 插件唯一 ID |
| `$u.plugin.name` | `string` | 插件名称 |
| `$u.plugin.version` | `string` | 插件版本 |
| `$u.plugin.description` | `string` | 插件描述 |

### 方法

#### `$u.shell(cmd): Promise<{ output: string }>`

在设备上执行 shell 命令。`cmd` 可以是字符串，或 `{ command, timeoutMs? }` 对象，单位毫秒，默认 30000（30s）。

```js
// 简单形式
const result = await $u.shell("pm list packages");
console.log(result.output);

// 带超时
const result = await $u.shell({ command: "sleep 60", timeoutMs: 120000 });
```

#### `$u.screenshotAsBase64(): Promise<string>`

截取设备屏幕，返回 `data:image/png;base64,...` 字符串，适合持久化或传输。

```js
const base64 = await $u.screenshotAsBase64();
localStorage.setItem("last-screenshot", base64);
```

#### `$u.setScreenImage(image: Blob | null): Promise<void>`

将指定图片显示为 screen 上的静止画面（覆盖在实时画面上，作用同 Freeze 冻结）。传入 `Blob` 对象；传 `null` 清除静止画面。

```js
// 上传本地图片作为静止画面
const input = document.createElement("input");
input.type = "file";
input.accept = "image/*";
input.onchange = async () => {
  const file = input.files[0];
  await $u.setScreenImage(file);
};
input.click();

// 清除静止画面
await $u.setScreenImage(null);
```

#### `$u.inputText(text: string): Promise<void>`

向设备当前焦点输入文本。

```js
await $u.inputText("hello world");
```

#### `$u.pressKey(key: string, metaState?: number): Promise<void>`

按下设备按键。`key` 支持 `home`、`back`、`enter`、`tab`、`volume_up` 等；`metaState` 为组合键修饰符位掩码（可选）。

```js
await $u.pressKey("enter");
await $u.pressKey("a", 0x1000); // Ctrl + A
```

#### `$u.tap(x, y, screenWidth, screenHeight): Promise<void>`

在设备屏幕上执行一次点击。`x`/`y` 与 `screenWidth`/`screenHeight` 使用同一坐标系（即视频坐标系，通常等于设备分辨率；开启裁剪时为裁剪后尺寸）。后端据此按比例缩放到真实设备分辨率。与 `$u.onScreenTap` 回调返回的字段一致，可直接用于回放。

```js
await $u.tap(540, 1200, 1080, 2400);
```

#### `$u.appList(scope?): Promise<string[]>`

列出设备上已安装的应用 ID。`scope` 取值：

| 取值 | 说明 |
|------|------|
| `user` | 用户应用（默认） |
| `system` | 系统应用 |
| `all` | 全部应用 |

返回 app ID 数组（Android 包名 / iOS bundle ID / HarmonyOS bundle name）。

```js
const apps = await $u.appList("user");
const all = await $u.appList("all");
```

#### `$u.appStart(appId, activity?): Promise<{ app_id, activity? }>`

启动应用。Android 未传 `activity` 时会自动解析启动入口，解析失败直接报错；iOS/HarmonyOS 会自行解析。返回实际启动的应用信息。

```js
await $u.appStart("com.example.app");
await $u.appStart("com.example.app", "com.example.app.MainActivity");
```

#### `$u.appStop(appId): Promise<void>`

停止应用。

```js
await $u.appStop("com.example.app");
```

#### `$u.appUninstall(appId): Promise<void>`

卸载应用（Android / iOS / HarmonyOS / 魔云腾）。系统应用或因权限、设备策略无法卸载时会抛出服务端返回的错误信息。

```js
await $u.appUninstall("com.example.app");
```

#### `$u.appCurrent(): Promise<{ app_id, activity? }>`

获取当前前台应用（Android/HarmonyOS 同时返回 activity/ability）。

```js
const current = await $u.appCurrent();
console.log(current.app_id);
```

#### `$u.appInstall(url): Promise<AppInstallTask>`

从 URL 下载应用包并安装。`url` 必须是 `http(s)` 地址。下载由服务端完成，包会按当前设备平台的后缀（`.apk` / `.ipa` / `.hap`）保存，大小上限与上传安装一致，随后进入与上传安装相同的设备任务队列；下载地址不需要带文件后缀。

调用会在任务入队后立即返回，不会等待下载或安装结束。用 `$u.appTask(task.id)` 查询下载/安装进度和最终结果；任务进行中 `progress.stage` 会依次为 `downloading`、`installing`、`finalizing`。

出于安全考虑，解析到 loopback、私有网段或 link-local 地址（包括 `169.254.169.254` 云元数据地址）的 URL 会被拒绝，且没有关闭该限制的配置项；内网制品库需要通过公网入口或反向代理提供。这类失败会体现为任务失败的错误信息。

```js
const task = await $u.appInstall("https://example.com/builds/app.apk");
const timer = setInterval(async () => {
  try {
    const current = await $u.appTask(task.id);
    if (current.status === "running") {
      console.log(current.progress.stage, current.progress.percent + "%");
    }
    if (current.status === "succeeded" || current.status === "failed") {
      clearInterval(timer);
      if (current.status === "failed") console.error(current.error);
    }
  } catch (err) {
    clearInterval(timer);
    console.error(err.message);
  }
}, 500);
```

#### `$u.appTask(taskId): Promise<AppInstallTask>`

查询应用安装任务的最新状态。任务进行中时轮询该方法；`progress.stage` 取值：

| 取值 | 说明 |
|------|------|
| `downloading` | 正在从 URL 下载安装包，`progress.percent` 为已下载百分比；服务端未返回长度时百分比为 0 |
| `installing` | 正在推送安装包并安装到设备 |
| `finalizing` | 字节已发送完，设备正在提交安装 |

`status` 为 `succeeded` 或 `failed` 时任务结束；失败原因在 `error` 字段。任务结束后仍可查询一段时间，超时或服务重启后会返回 404。

#### `$u.onScreenTap(callback): () => void`

订阅屏幕模式为 `recording` 时捕获的点击事件（通过 `$u.setMode("recording")` 开启录制）。该事件不会直接操作设备，而是交给插件，可用于实现操作录制。返回取消订阅函数；请在不再需要时调用它，避免监听器持续累积。

事件对象：

| 字段 | 类型 | 说明 |
|------|------|------|
| `x` | `number` | 点击位置 X（视频坐标系，与 `screenWidth` 对应） |
| `y` | `number` | 点击位置 Y（视频坐标系，与 `screenHeight` 对应） |
| `screenWidth` | `number` | 采集时的视频宽度（设备分辨率，开启裁剪时为裁剪后宽度） |
| `screenHeight` | `number` | 采集时的视频高度（设备分辨率，开启裁剪时为裁剪后高度） |
| `timestamp` | `number` | 事件时间戳（`Date.now()`） |

```js
const taps = [];
const unsubscribe = $u.onScreenTap((e) => {
  taps.push(e);
  console.log("tap", e.x, e.y);
});

// 回放录制结果，按时间戳差值还原点击节奏（taps 按发生顺序排列）
async function replay() {
  let prev = taps[0]?.timestamp ?? 0;
  for (const e of taps) {
    await new Promise((r) => setTimeout(r, e.timestamp - prev));
    prev = e.timestamp;
    await $u.tap(e.x, e.y, e.screenWidth, e.screenHeight);
  }
}

// 结束时取消订阅
// unsubscribe();
```

#### `$u.setMode(mode: "control" | "readonly" | "recording"): Promise<void>`

设置当前设备的屏幕模式：

- `control`：控制模式（默认），触摸/按键可操作设备。
- `readonly`：只读模式，禁用触摸/按键注入，仅查看画面。
- `recording`：录制模式，点击会被捕获为 `onScreenTap` 事件，不操作设备；屏幕边框与光标变红。

```js
await $u.setMode("recording"); // 开始录制
await $u.setMode("readonly");   // 只读查看
await $u.setMode("control");    // 恢复控制
```

#### `$u.onModeChange(callback): () => void`

订阅屏幕模式变化。`callback` 接收当前模式（`"control"` / `"readonly"` / `"recording"`）。当用户点击屏幕顶部状态图标切换或结束模式时，插件可通过此事件收到通知以完成收尾（例如录制结束后保存已录制的操作序列）。返回取消订阅函数。

```js
const unsubscribe = $u.onModeChange((mode) => {
  if (mode !== "recording") {
    console.log("录制已结束");
    save(taps);
  }
});
```

#### `$u.setHeight(height: number): void`

声明插件卡片的高度（px）。宿主不再探测 iframe 内容高度，卡片高度只由插件决定：

- 未调用时使用 `plugin.json` 的 `height`，两者都没有则默认 300px；
- 调用后覆盖 `plugin.json` 的 `height`，调小也会生效；
- 内容发生变化后需要再次调用，否则卡片高度不会跟随；
- iframe 在切换主题或设备时会重新加载，插件应在页面加载完成时也调用一次 `$u.setHeight`。

传入非正数或非有限数会抛出 `TypeError`。卡片高度上限为窗口与显示器较小高度的一半，超出部分在插件内部滚动；`display: "tab"` 的插件铺满整个标签页，无需调用。

`document.body.scrollHeight` 不包含 body 的上下 margin。插件页面若使用浏览器默认 margin，请先清零，否则上报高度会比实际内容少 16px，卡片里会多出一条滚动条：

```css
html, body { margin: 0; }
```

```js
// 内容渲染完成后同步高度
$u.setHeight(document.body.scrollHeight);

// 内容变化后再次同步
new ResizeObserver(() => $u.setHeight(document.body.scrollHeight)).observe(document.body);
```

#### `$u.openai(params): Promise<OpenAIChatCompletion | AsyncIterable<OpenAIChatCompletionChunk>>`

调用「设置 → OpenAI 配置」中已配置的 OpenAI 兼容接口。入参与 OpenAI SDK 的 `client.chat.completions.create()` 一致：`messages` 必填，`model` 缺省时使用已配置的模型。密钥由宿主注入，插件无需也无法接触 api_key。

```js
// 非流式：直接返回完整回复
const res = await $u.openai({
  model: "gpt-4o", // 可选，缺省用配置的模型
  messages: [{ role: "user", content: "hello" }],
});
console.log(res.choices[0].message.content);

// 流式：返回异步可迭代的 chunk，逐块消费
const stream = await $u.openai({
  messages: [{ role: "user", content: "写出1到5" }],
  stream: true,
});
for await (const chunk of stream) {
  const delta = chunk.choices?.[0]?.delta?.content || "";
  process.stdout.write(delta); // 逐步打印
}
```

> 说明：`stream:true` 时返回的是可被 `for await` 迭代的流（SSE 解析后的 chunk 对象），使用方法与 OpenAI SDK 相同。

#### `$u.jev(params): Promise<JevDecision>`

调用「设置 → Jev 配置」中已配置的 Jev（TypeSafe System One）决策接口。入参为决策请求体：`state`（待判断的材料）、`questions`（按问题 id 组织的类型化问题集合），`model` 缺省时使用已配置的模型。密钥由宿主注入，插件无需也无法接触 api_key。

返回上游原始响应，可直接读取 `res.answers[questionId]` 拿到类型化决策（`noul` 返回 0~1 的概率，`choice` 返回选中项与各选项概率，`score` 返回分值与分布）。Jev 不支持流式。

```js
const res = await $u.jev({
  model: "jev-latest", // 可选，缺省用配置的模型
  state: "生产环境接口开始返回 500，订单无法处理。",
  questions: {
    needs_human: {
      type: "noul",
      instructions: "这条工单是否需要人工回复？",
    },
    queue: {
      type: "choice",
      instructions: "应转给哪个团队处理？",
      criteria: {
        billing: "发票、退款、重复扣费、套餐变更、税务。",
        technical: "接口报错、集成、故障、SDK。",
      },
    },
  },
});

if (res.answers.needs_human.noul > 0.8) {
  console.log("需要人工介入");
}
console.log(res.answers.queue.choice, res.answers.queue.confidence);
```

## 插件声明高度

父界面不再探测插件内容高度，卡片高度完全由插件自己声明，有两种方式：

1. **在 `plugin.json` 里固定高度**：`"height": 320`。适合内容高度固定的插件，无需写额外代码。
2. **运行时通过 `$u.setHeight(px)` 同步**：适合内容会变化的插件。内容变化（展开/收起、加载完成等）后需要再次调用，宿主不会自动跟进。

取值优先级为：`$u.setHeight` 上报值 > `plugin.json` 的 `height` > 默认 300px。

> **迁移提示**：旧版本依赖父界面自动探测内容高度，而且 `height` 只是最小高度（用于占位，内容更高时还会继续长高）。升级后：
>
> - 未声明 `height`、也未调用 `$u.setHeight` 的插件会固定为 300px 卡片；
> - 之前声明过 `height` 的插件现在会固定在声明值，内容不会再自动长高；请检查声明值是否足够，偏小就调大，或改用 `$u.setHeight`。
>
> 超出固定高度的内容都会在 iframe 内滚动。

卡片模式下 iframe 高度上限为窗口高度与显示器高度中较小值的一半，超过上限的内容在插件内部滚动；`display: "tab"` 的插件铺满整个标签页，不受该限制。

`$u.setHeight` 适合 body 高度随内容自适应的页面：设置 `html, body { margin: 0 }` 后上报 `document.body.scrollHeight`。若插件用 `html, body { height: 100% }` 铺满 iframe，body 的高度会被 iframe 当前高度托底，上报 `document.body.scrollHeight` 只能把卡片撑大、无法缩小，而且内容溢出时 body 盒子尺寸不变，`ResizeObserver` 也不会触发。这类页面请改用 `plugin.json` 的 `height` 固定高度，或让 body 自适应高度、只测量实际内容容器后再上报。

```js
// body 自适应高度时（并设置 html, body { margin: 0 }）
$u.setHeight(document.body.scrollHeight);

// 使用 html, body { height: 100% } 时不要测量 body，
// 改为测量实际内容容器，否则卡片只能变大、不能变小
const content = document.body.firstElementChild;
$u.setHeight(content.getBoundingClientRect().height);
```

## TypeScript 支持

在你的 JS/TS 项目中添加类型引用即可获得自动补全：

```ts
/// <reference types="http://localhost:33299/plugin-runtime.d.ts" />
```

## 完整示例

```html
<!DOCTYPE html>
<html>
<head>
  <meta charset="utf-8">
  <style>
    html, body { margin: 0; }
    body { padding: 12px; font-family: system-ui, sans-serif; }
  </style>
</head>
<body>
  <h1 id="name"></h1>
  <button onclick="run()">列出包名</button>
  <pre id="output"></pre>

  <script>
    function syncHeight() {
      $u.setHeight(document.body.scrollHeight);
    }

    document.getElementById("name").textContent = $u.plugin.name;
    syncHeight(); // 页面加载完成时同步一次（主题/设备切换导致 iframe 重新加载后也会执行）

    async function run() {
      const result = await $u.shell("pm list packages -3");
      document.getElementById("output").textContent = result.output;
      syncHeight(); // 内容变化后再次同步
    }
  </script>
</body>
</html>
```
