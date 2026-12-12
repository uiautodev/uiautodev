//go:build !devtools || (darwin && !private_mac_apis)

package main

import "github.com/wailsapp/wails/v3/pkg/application"

// addDevToolsMenu is a no-op when the build does not enable Wails' devtools
// tag, and on macOS builds without private_mac_apis where opening the WebKit
// inspector programmatically cannot work.
func addDevToolsMenu(_ *application.Menu, _ nativeLabels, _ *App) {}
