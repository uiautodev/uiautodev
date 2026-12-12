//go:build darwin && devtools && private_mac_apis

package main

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework Cocoa -framework WebKit

#import <Cocoa/Cocoa.h>
#import <WebKit/WebKit.h>

static void enableWebInspector(void *window) {
	if (window == NULL) {
		return;
	}
	WKWebView *webView = nil;
	@try {
		webView = [(NSWindow *)window valueForKey:@"webView"];
	} @catch (NSException *exception) {
		NSLog(@"Could not get the Wails webview: %@", exception.reason);
		return;
	}
	if (webView == nil) {
		return;
	}
	@try {
		[webView.configuration.preferences setValue:@YES forKey:@"developerExtrasEnabled"];
	} @catch (NSException *exception) {
		NSLog(@"Could not enable WebKit developer extras: %@", exception.reason);
	}
}
*/
import "C"

import "unsafe"

// enableMacWebInspector enables WebKit's developer extras on the native window.
//
// This is a temporary workaround for https://github.com/wailsapp/wails/issues/6121:
// Wails documents `production,devtools,private_mac_apis` as enough to open the
// inspector, but on macOS 26/27 windowEnableDevTools takes the 13.3+ early-return
// branch that only sets the public `inspectable` flag, so window.OpenDevTools()
// silently does nothing. Setting `developerExtrasEnabled` ourselves makes the
// in-app inspector open again.
//
// Delete this file (and its call site in main.go) once upstream stops
// early-returning for 13.3+ and sets developerExtrasEnabled itself. It is not
// duplicated Wails code.
//
// The caller must be on the main thread: AppKit only allows NSWindow/WKWebView
// access there, hence the application.InvokeSync around the call.
func enableMacWebInspector(nativeWindow unsafe.Pointer) {
	C.enableWebInspector(nativeWindow)
}
