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
// Wails only sets the public `inspectable` flag on macOS 13.3+, which is enough
// for Safari but leaves the in-app inspector closed. The extra preference is
// what makes window.OpenDevTools() work again.
func enableMacWebInspector(nativeWindow unsafe.Pointer) {
	C.enableWebInspector(nativeWindow)
}
