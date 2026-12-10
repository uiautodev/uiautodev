# a11y-helper

Android 的无障碍接口可以在一次连接后反复读取全部窗口，适合替代每次都启动
JVM 的 `uiautomator dump`。这个 `app_process` 小工具常驻在设备上，监听抽象
UNIX socket `uiautodev_a11y`，每次连接返回一份与 `uiautomator dump --windows`
兼容的 `<hierarchy>` XML（主屏所有窗口，按从下到上的层级顺序合并）。

```bash
adb shell app_process -Djava.class.path=/data/local/tmp/uiautodev-a11y-2.jar \
  /data/local/tmp com.uiautodev.a11y.Main uiautodev_a11y_2
```

节点属性沿用 uiautomator 的命名（`text`、`resource-id`、`class`、`package`、
`content-desc`、`bounds` 等），并额外带上 android_world 使用的
`visible-to-user`、`window-id`、`window-type`、`window-layer`、`drawing-order`
等字段。窗口本身也是一个 `<node>`，带 `window-*` 属性。

`../a11y-helper.jar` 是编译产物，由 Go 端嵌入并在设备上缺失或大小不一致时
推送。修改 `Main.java` 后执行 `./build.sh` 重新生成（需要 Android SDK），并同时
提升 `webserver/device/android_a11y.go` 里的 `a11yHelperVersion`，让设备上的
旧副本被替换。
