package device

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/danielpaulus/go-ios/ios"
	dtx "github.com/danielpaulus/go-ios/ios/dtx_codec"
	"github.com/danielpaulus/go-ios/ios/nskeyedarchiver"
	"howett.net/plist"
)

func stubIOSVersion(t *testing.T, version string) {
	t.Helper()
	orig := iosProductVersionLookup
	iosProductVersionLookup = func(string) string { return version }
	resetIOSVersionCacheForTest()
	t.Cleanup(func() {
		iosProductVersionLookup = orig
		resetIOSVersionCacheForTest()
	})
}

func TestIOSMajorVersion(t *testing.T) {
	cases := map[string]int{
		"27.0": 27, "27": 27, "26.6.2": 26, "17.4.1": 17, "": 0, "unknown": 0, ".1": 0,
	}
	for input, want := range cases {
		if got := iosMajorVersion(input); got != want {
			t.Errorf("iosMajorVersion(%q) = %d, want %d", input, got, want)
		}
	}
}

func TestIOSNativeControlSelection(t *testing.T) {
	t.Run("iOS 27 physical uses native", func(t *testing.T) {
		stubIOSVersion(t, "27.0")
		if !(&IOSDevice{udid: "phys-27"}).usesIOSNativeControl() {
			t.Fatal("iOS 27.0 physical device should use native control")
		}
	})
	for _, version := range []string{"26.6.2", "26.0", "", "unknown"} {
		t.Run("version "+version+" falls back to WDA", func(t *testing.T) {
			stubIOSVersion(t, version)
			if (&IOSDevice{udid: "phys-" + version}).usesIOSNativeControl() {
				t.Fatalf("version %q should not use native control", version)
			}
		})
	}
	t.Run("simulator stays on devicekit", func(t *testing.T) {
		stubIOSVersion(t, "27.0")
		if (&IOSDevice{udid: "sim", simulator: true}).usesIOSNativeControl() {
			t.Fatal("simulator must not use native control")
		}
	})
	t.Run("vphone stays on machine socket", func(t *testing.T) {
		stubIOSVersion(t, "27.0")
		if (&IOSDevice{udid: "vphone", vphone: true}).usesIOSNativeControl() {
			t.Fatal("vphone must not use native control")
		}
	})
}

type fakeNativeControl struct {
	ensureErr         error
	tree              *Node
	screenW, screenH  int
	ensureCalls       int
	tapX, tapY        int
	swipeArgs         [5]int
	inputText         string
	clearCalls        int
	key               KeyName
	keyMeta           MetaState
	startedApp        string
	stoppedApp        string
	currentApp        string
	location          DeviceLocation
	clearLocationCall int
}

func (f *fakeNativeControl) Ensure() error { f.ensureCalls++; return f.ensureErr }
func (f *fakeNativeControl) Close() error  { return nil }
func (f *fakeNativeControl) GetScreenSize() (int, int, error) {
	return f.screenW, f.screenH, nil
}
func (f *fakeNativeControl) GetUITree() (*Node, error) { return f.tree, nil }
func (f *fakeNativeControl) Tap(x, y int) error        { f.tapX, f.tapY = x, y; return nil }
func (f *fakeNativeControl) Swipe(x1, y1, x2, y2, durationMs int) error {
	f.swipeArgs = [5]int{x1, y1, x2, y2, durationMs}
	return nil
}
func (f *fakeNativeControl) InputText(text string) error { f.inputText = text; return nil }
func (f *fakeNativeControl) ClearText() error            { f.clearCalls++; return nil }
func (f *fakeNativeControl) PressKey(k KeyName, m MetaState) error {
	f.key, f.keyMeta = k, m
	return nil
}
func (f *fakeNativeControl) StartApp(appID string) (CurrentApp, error) {
	f.startedApp = appID
	return CurrentApp{AppID: appID}, nil
}
func (f *fakeNativeControl) StopApp(appID string) error { f.stoppedApp = appID; return nil }
func (f *fakeNativeControl) CurrentApp() (CurrentApp, error) {
	return CurrentApp{AppID: f.currentApp}, nil
}
func (f *fakeNativeControl) SetLocation(location DeviceLocation) error {
	f.location = location
	return nil
}
func (f *fakeNativeControl) ClearLocation() error {
	f.clearLocationCall++
	return nil
}

func TestIOSNativeControlDispatch(t *testing.T) {
	stubIOSVersion(t, "27.0")
	fake := &fakeNativeControl{
		tree:    &Node{TagName: "Application", Props: map[string]string{}, Children: []Node{}},
		screenW: 390, screenH: 844, currentApp: "com.example.front",
	}
	device := &IOSDevice{udid: "dispatch-27", nativeCtl: fake}

	tree, err := device.GetUITree()
	if err != nil || tree != fake.tree {
		t.Fatalf("GetUITree = %v, %v; want fake tree", tree, err)
	}
	if w, h, err := device.GetScreenSize(); err != nil || w != 390 || h != 844 {
		t.Fatalf("GetScreenSize = %d,%d,%v", w, h, err)
	}
	if err := device.Tap(10, 20); err != nil || fake.tapX != 10 || fake.tapY != 20 {
		t.Fatalf("Tap routed to (%d,%d) err=%v", fake.tapX, fake.tapY, err)
	}
	if err := device.Swipe(1, 2, 3, 4, 500); err != nil || fake.swipeArgs != [5]int{1, 2, 3, 4, 500} {
		t.Fatalf("Swipe routed to %v err=%v", fake.swipeArgs, err)
	}
	if err := device.InputText("你好"); err != nil || fake.inputText != "你好" {
		t.Fatalf("InputText routed to %q err=%v", fake.inputText, err)
	}
	if err := device.ClearText(); err != nil || fake.clearCalls != 1 {
		t.Fatalf("ClearText calls=%d err=%v", fake.clearCalls, err)
	}
	if err := device.PressKey(KeyHome, MetaNone); err != nil || fake.key != KeyHome {
		t.Fatalf("PressKey routed to %q err=%v", fake.key, err)
	}
	if app, err := device.StartApp("com.example.app", ""); err != nil || app.AppID != "com.example.app" || fake.startedApp != "com.example.app" {
		t.Fatalf("StartApp = %+v, %v; fake=%q", app, err, fake.startedApp)
	}
	if err := device.StopApp("com.example.app"); err != nil || fake.stoppedApp != "com.example.app" {
		t.Fatalf("StopApp fake=%q err=%v", fake.stoppedApp, err)
	}
	if app, err := device.CurrentApp(); err != nil || app.AppID != "com.example.front" {
		t.Fatalf("CurrentApp = %+v, %v", app, err)
	}
	alt := 12.5
	if err := device.SetLocation(DeviceLocation{Latitude: 31.2, Longitude: 121.4, Altitude: &alt}); err != nil {
		t.Fatalf("SetLocation: %v", err)
	}
	if fake.location.Latitude != 31.2 || fake.location.Longitude != 121.4 {
		t.Fatalf("SetLocation routed to %+v", fake.location)
	}
	if err := device.ClearLocation(); err != nil || fake.clearLocationCall != 1 {
		t.Fatalf("ClearLocation calls=%d err=%v", fake.clearLocationCall, err)
	}
	if fake.ensureCalls == 0 {
		t.Fatal("native Ensure() was not called")
	}
}

func TestIOSNativeInitErrorIsActionable(t *testing.T) {
	stubIOSVersion(t, "27.0")
	fake := &fakeNativeControl{ensureErr: errors.New("service not found")}
	device := &IOSDevice{udid: "err-27", nativeCtl: fake}
	err := device.EnsureWDA()
	if err == nil {
		t.Fatal("expected native init error")
	}
	if !strings.Contains(err.Error(), "Developer Mode") || !strings.Contains(err.Error(), "Developer Disk Image") {
		t.Fatalf("error lacks Developer Mode/DDI hint: %v", err)
	}
}

// encodeTestKeyedArchive wraps an NSKeyedArchiver object table in a binary plist.
func encodeTestKeyedArchive(t *testing.T, root int, objects []interface{}) []byte {
	t.Helper()
	archive := map[string]interface{}{
		"$version":  uint64(100000),
		"$archiver": "NSKeyedArchiver",
		"$top":      map[string]interface{}{"root": plist.UID(root)},
		"$objects":  objects,
	}
	raw, err := plist.Marshal(archive, plist.BinaryFormat)
	if err != nil {
		t.Fatalf("marshal test archive: %v", err)
	}
	return raw
}

func TestAXTreeDumpParsing(t *testing.T) {
	// Build a synthetic remoteAXService dump with a foreground app, a button,
	// a static text child, and a SpringBoard overlay button.
	objects := []interface{}{"$null"}
	add := func(v interface{}) plist.UID {
		objects = append(objects, v)
		return plist.UID(len(objects) - 1)
	}
	// Classes first; references filled after.
	responseClass := add(map[string]interface{}{"$classname": "AXPTranslatorResponse", "$classes": []interface{}{"AXPTranslatorResponse", "NSObject"}})
	objectClass := add(map[string]interface{}{"$classname": "AXPTranslationObject", "$classes": []interface{}{"AXPTranslationObject", "NSObject"}})
	dictClass := add(map[string]interface{}{"$classname": "NSDictionary", "$classes": []interface{}{"NSDictionary", "NSObject"}})
	arrayClass := add(map[string]interface{}{"$classname": "NSArray", "$classes": []interface{}{"NSArray", "NSObject"}})
	nsvalueClass := add(map[string]interface{}{"$classname": "NSValue", "$classes": []interface{}{"NSValue", "NSObject"}})

	makeObject := func(pid int64, id uint64, isApp bool) plist.UID {
		return add(map[string]interface{}{
			"$class":               objectClass,
			"pid":                  pid,
			"objectID":             id,
			"isApplicationElement": isApp,
		})
	}
	makeDict := func(pairs map[int64]interface{}) plist.UID {
		keys := make([]interface{}, 0, len(pairs))
		vals := make([]interface{}, 0, len(pairs))
		for k, v := range pairs {
			keys = append(keys, add(int64(k)))
			vals = append(vals, add(v))
		}
		return add(map[string]interface{}{
			"$class":     dictClass,
			"NS.keys":    keys,
			"NS.objects": vals,
		})
	}
	makeArray := func(items ...interface{}) plist.UID {
		refs := make([]interface{}, len(items))
		for i, item := range items {
			refs[i] = add(item)
		}
		return add(map[string]interface{}{
			"$class":     arrayClass,
			"NS.objects": refs,
		})
	}
	makeRect := func(s string) plist.UID {
		return add(map[string]interface{}{
			"$class":     nsvalueClass,
			"NS.rectval": s,
		})
	}

	appObj := makeObject(51, 500, true)
	appRef := add(map[string]interface{}{
		"$class":               objectClass,
		"pid":                  int64(51),
		"objectID":             uint64(500),
		"isApplicationElement": true,
	})
	btnObj := makeObject(51, 501, false)
	textObj := makeObject(51, 502, false)
	alertObj := makeObject(50, 600, false)

	childrenArray := makeArray(
		map[string]interface{}{"$class": objectClass, "pid": int64(51), "objectID": uint64(501), "isApplicationElement": false},
		map[string]interface{}{"$class": objectClass, "pid": int64(51), "objectID": uint64(502), "isApplicationElement": false},
	)
	appAttrs := makeDict(map[int64]interface{}{
		nativeAXAttrChildren:  childrenArray,
		nativeAXAttrFrame:     makeRect("{{0, 0}, {390, 844}}"),
		nativeAXAttrAutoType:  "XCUIElementTypeApplication",
		nativeAXAttrEnabled:   1,
		nativeAXAttrIsElement: 1,
	})
	btnAttrs := makeDict(map[int64]interface{}{
		nativeAXAttrLabelPlain: "Tap Me",
		nativeAXAttrValue:      "Tap Value",
		nativeAXAttrIdentifier: "tap-me",
		nativeAXAttrFrame:      makeRect("{{50, 100}, {200, 50}}"),
		nativeAXAttrAutoType:   "XCUIElementTypeButton",
		nativeAXAttrEnabled:    1,
		nativeAXAttrFocused:    1,
	})
	textAttrs := makeDict(map[int64]interface{}{
		nativeAXAttrLabel:      "Hello",
		nativeAXAttrFrame:      makeRect("{{60, 200}, {120, 30}}"),
		nativeAXAttrTraitsText: []interface{}{"Static Text", 0},
		nativeAXAttrVisible:    1,
	})
	alertAttrs := makeDict(map[int64]interface{}{
		nativeAXAttrLabelPlain: "Allow Paste",
		nativeAXAttrFrame:      makeRect("{{100, 400}, {120, 44}}"),
		nativeAXAttrRole:       "Button",
	})

	appResponse := add(map[string]interface{}{
		"$class":                responseClass,
		"associatedRequestType": int64(nativeAXRequestFrontmostApp),
		"notification":          int64(0),
		"error":                 int64(0),
		"resultData":            appRef,
	})
	appAttrsResponse := add(map[string]interface{}{
		"$class":                      responseClass,
		"associatedRequestType":       int64(nativeAXRequestAttributes),
		"associatedTranslationObject": appRef,
		"resultData":                  appAttrs,
	})
	btnResponse := add(map[string]interface{}{
		"$class":                      responseClass,
		"associatedRequestType":       int64(nativeAXRequestAttributes),
		"associatedTranslationObject": add(map[string]interface{}{"$class": objectClass, "pid": int64(51), "objectID": uint64(501), "isApplicationElement": false}),
		"resultData":                  btnAttrs,
	})
	textResponse := add(map[string]interface{}{
		"$class":                      responseClass,
		"associatedRequestType":       int64(nativeAXRequestAttributes),
		"associatedTranslationObject": add(map[string]interface{}{"$class": objectClass, "pid": int64(51), "objectID": uint64(502), "isApplicationElement": false}),
		"resultData":                  textAttrs,
	})
	alertResponse := add(map[string]interface{}{
		"$class":                      responseClass,
		"associatedRequestType":       int64(nativeAXRequestAttributes),
		"associatedTranslationObject": add(map[string]interface{}{"$class": objectClass, "pid": int64(50), "objectID": uint64(600), "isApplicationElement": false}),
		"resultData":                  alertAttrs,
	})
	_ = appObj
	_ = btnObj
	_ = textObj
	_ = alertObj

	treeDumpArray := add(map[string]interface{}{
		"$class": arrayClass,
		"NS.objects": []interface{}{
			appResponse, appAttrsResponse, btnResponse, textResponse, alertResponse,
		},
	})
	keyDump := add("treeDump")
	valDump := treeDumpArray
	keyType := add("treeDumpType")
	valType := add("AXPTreeDumpTypeAdditionalData")
	resultData := add(map[string]interface{}{
		"$class":     dictClass,
		"NS.keys":    []interface{}{keyDump, keyType},
		"NS.objects": []interface{}{valDump, valType},
	})
	innerRoot := add(map[string]interface{}{
		"$class":                responseClass,
		"associatedRequestType": int64(nativeAXRequestTreeDump),
		"notification":          int64(0),
		"error":                 int64(0),
		"resultData":            resultData,
	})
	inner := encodeTestKeyedArchive(t, int(innerRoot), objects)

	// Outer archive: root NSData wrapping the inner archive.
	outerObjects := []interface{}{
		"$null",
		map[string]interface{}{
			"$class":  plist.UID(2),
			"NS.data": inner,
		},
		map[string]interface{}{"$classname": "NSMutableData", "$classes": []interface{}{"NSMutableData", "NSData", "NSObject"}},
	}
	outer := encodeTestKeyedArchive(t, 1, outerObjects)

	root, pid, err := decodeNativeAXTreeDump(outer)
	if err != nil {
		t.Fatalf("decodeNativeAXTreeDump: %v", err)
	}
	if pid != 51 {
		t.Errorf("foreground pid = %d, want 51", pid)
	}
	if root.TagName != "Application" || root.Props["class"] != "Application" {
		t.Errorf("root = %q props=%v", root.TagName, root.Props)
	}
	if root.Rect.Width != 390 || root.Rect.Height != 844 {
		t.Errorf("root rect = %+v", root.Rect)
	}
	if len(root.Children) != 3 {
		t.Fatalf("root children = %d, want 3", len(root.Children))
	}
	button := root.Children[0]
	if button.TagName != "Button" || button.Props["label"] != "Tap Me" || button.Props["value"] != "Tap Value" || button.Props["identifier"] != "tap-me" {
		t.Errorf("button node = %+v", button)
	}
	if button.Rect != (Rect{X: 50, Y: 100, Width: 200, Height: 50}) {
		t.Errorf("button rect = %+v", button.Rect)
	}
	if button.Props["isEnabled"] != "1" || button.Props["isFocused"] != "1" {
		t.Errorf("button state props = %v", button.Props)
	}
	text := root.Children[1]
	if text.TagName != "StaticText" || text.Props["label"] != "Hello" || text.Rect.Y != 200 {
		t.Errorf("text node = %+v", text)
	}
	alert := root.Children[2]
	if alert.TagName != "Button" || alert.Props["label"] != "Allow Paste" {
		t.Errorf("SpringBoard alert node = %+v", alert)
	}
}

type fakeClipboard struct {
	snapshot     nativeClipboardSnapshot
	pullErr      error
	setErr       error
	restoreErr   error
	setTexts     []string
	restored     nativeClipboardSnapshot
	restoreCalls int
}

func (f *fakeClipboard) Pull() (nativeClipboardSnapshot, error) {
	if f.pullErr != nil {
		return nativeClipboardSnapshot{}, f.pullErr
	}
	return f.snapshot, nil
}
func (f *fakeClipboard) SetText(text string) error {
	if f.setErr != nil {
		return f.setErr
	}
	f.setTexts = append(f.setTexts, text)
	return nil
}
func (f *fakeClipboard) Restore(snapshot nativeClipboardSnapshot) error {
	f.restoreCalls++
	f.restored = snapshot
	return f.restoreErr
}

func TestInputTextClipboardRestoresOnPasteFailure(t *testing.T) {
	clip := &fakeClipboard{snapshot: nativeClipboardSnapshot{text: "original clipboard"}}
	err := inputTextWithClipboard("输入文本",
		clip,
		func() error { return errors.New("paste shortcut failed") },
		func() error { return nil },
		func() (string, error) { t.Fatal("readBack should not run after paste failure"); return "", nil },
	)
	if err == nil || !strings.Contains(err.Error(), "paste shortcut failed") {
		t.Fatalf("err = %v, want paste failure", err)
	}
	if len(clip.setTexts) != 1 || clip.setTexts[0] != "输入文本" {
		t.Fatalf("clipboard writes = %v", clip.setTexts)
	}
	if clip.restoreCalls != 1 || clip.restored.text != "original clipboard" {
		t.Fatalf("clipboard restore = calls %d snapshot %+v", clip.restoreCalls, clip.restored)
	}
}

func TestInputTextClipboardRestoresAndVerifies(t *testing.T) {
	clip := &fakeClipboard{snapshot: nativeClipboardSnapshot{text: "keep me"}}
	allowed := false
	err := inputTextWithClipboard("hello",
		clip,
		func() error { return nil },
		func() error { allowed = true; return nil },
		func() (string, error) { return "hello world", nil },
	)
	if err != nil {
		t.Fatalf("inputTextWithClipboard: %v", err)
	}
	if !allowed {
		t.Fatal("allowPaste was not called")
	}
	if clip.restoreCalls != 1 || clip.restored.text != "keep me" {
		t.Fatalf("restore = calls %d snapshot %+v", clip.restoreCalls, clip.restored)
	}

	mismatch := &fakeClipboard{snapshot: nativeClipboardSnapshot{text: "keep me"}}
	err = inputTextWithClipboard("hello", mismatch,
		func() error { return nil },
		nil,
		func() (string, error) { return "something else", nil },
	)
	if err == nil || !strings.Contains(err.Error(), "verification failed") {
		t.Fatalf("err = %v, want verification failure", err)
	}
	if mismatch.restoreCalls != 1 || mismatch.restored.text != "keep me" {
		t.Fatalf("mismatch restore = calls %d snapshot %+v", mismatch.restoreCalls, mismatch.restored)
	}
}

func TestInputTextClipboardSkipsSecureFieldVerification(t *testing.T) {
	clip := &fakeClipboard{snapshot: nativeClipboardSnapshot{text: "secret-safe"}}
	err := inputTextWithClipboard("correct horse",
		clip,
		func() error { return nil },
		nil,
		func() (string, error) { return "", errNativeVerificationSkipped },
	)
	if err != nil {
		t.Fatalf("secure field input should skip plaintext verification: %v", err)
	}
	if clip.restoreCalls != 1 || clip.restored.text != "secret-safe" {
		t.Fatalf("restore = calls %d snapshot %+v", clip.restoreCalls, clip.restored)
	}
}

func TestNativeAppRequestParameters(t *testing.T) {
	launch := buildCoreDeviceLaunchInput("com.example.demo")
	spec, ok := launch["applicationSpecifier"].(map[string]interface{})
	if !ok {
		t.Fatalf("applicationSpecifier = %T", launch["applicationSpecifier"])
	}
	bundle := spec["bundleIdentifier"].(map[string]interface{})
	if bundle["_0"] != "com.example.demo" {
		t.Fatalf("bundleIdentifier = %v", bundle)
	}
	options := launch["options"].(map[string]interface{})
	if options["terminateExisting"] != false || options["startStopped"] != false {
		t.Fatalf("options = %v", options)
	}
	signal := buildCoreDeviceSignalInput(4321)
	proc := signal["process"].(map[string]interface{})
	if proc["processIdentifier"] != int64(4321) || signal["signal"] != int64(9) {
		t.Fatalf("signal request = %v", signal)
	}

	req := buildCoreDeviceListProcessesRequest("device-uuid")
	if req["CoreDevice.featureIdentifier"] != nativeFeatureListProcesses {
		t.Fatalf("listprocesses request = %v", req)
	}
	resp := map[string]interface{}{
		"CoreDevice.output": map[string]interface{}{
			"processTokens": []interface{}{
				map[string]interface{}{
					"processIdentifier": int64(99),
					"bundleIdentifier":  "com.example.foreground",
					"executableURL":     map[string]interface{}{"relative": "/private/var/containers/Bundle/Application/x/Demo.app/Demo"},
				},
				map[string]interface{}{"processIdentifier": int64(100), "bundleIdentifier": ""},
			},
		},
	}
	procs, err := parseNativeProcesses(resp)
	if err != nil {
		t.Fatalf("parseNativeProcesses: %v", err)
	}
	if len(procs) != 2 || procs[0].PID != 99 || procs[0].BundleID != "com.example.foreground" {
		t.Fatalf("processes = %+v", procs)
	}
}

type fakeRSDPorts map[string]int

func (f fakeRSDPorts) GetPort(service string) int { return f[service] }
func (f fakeRSDPorts) GetService(port int) string {
	for name, p := range f {
		if p == port {
			return name
		}
	}
	return ""
}
func (f fakeRSDPorts) GetServices() map[string]ios.RsdServiceEntry {
	out := map[string]ios.RsdServiceEntry{}
	for name, port := range f {
		out[name] = ios.RsdServiceEntry{Port: uint32(port)}
	}
	return out
}

type fakeLocationService struct {
	lat, lon  float64
	setCalls  int
	stopCalls int
}

func (f *fakeLocationService) StartSimulateLocation(lat, lon float64) error {
	f.lat, f.lon = lat, lon
	f.setCalls++
	return nil
}
func (f *fakeLocationService) StopSimulateLocation() error {
	f.stopCalls++
	return nil
}

func TestNativeLocationRequestParameters(t *testing.T) {
	origEnsure := nativeEnsureTunnel
	origGetDevice := nativeGetDevice
	origLoc := newNativeLocationService
	t.Cleanup(func() {
		nativeEnsureTunnel = origEnsure
		nativeGetDevice = origGetDevice
		newNativeLocationService = origLoc
		nativeClientsMu.Lock()
		nativeClients = map[string]*iosNativeClient{}
		nativeClientsMu.Unlock()
	})
	nativeEnsureTunnel = func(string) error { return nil }
	device := ios.DeviceEntry{Rsd: fakeRSDPorts{
		nativeAXServiceName:                  50001,
		nativeLocationServiceName:            50002,
		"com.apple.instruments.dtservicehub": 50003,
	}}
	nativeGetDevice = func(string) (ios.DeviceEntry, error) { return device, nil }
	loc := &fakeLocationService{}
	newNativeLocationService = func(ios.DeviceEntry) (nativeLocationService, error) { return loc, nil }

	client := &iosNativeClient{udid: "location-27"}
	alt := 12.5
	if err := client.SetLocation(DeviceLocation{Latitude: 31.2304, Longitude: 121.4737, Altitude: &alt}); err == nil || !strings.Contains(err.Error(), "altitude") {
		t.Fatalf("SetLocation with altitude = %v, want explicit altitude error", err)
	}
	if loc.setCalls != 0 {
		t.Fatalf("location service called with unsupported altitude: %d", loc.setCalls)
	}
	if err := client.SetLocation(DeviceLocation{Latitude: 31.2304, Longitude: 121.4737}); err != nil {
		t.Fatalf("SetLocation: %v", err)
	}
	if loc.setCalls != 1 || loc.lat != 31.2304 || loc.lon != 121.4737 {
		t.Fatalf("location service got calls=%d lat=%v lon=%v", loc.setCalls, loc.lat, loc.lon)
	}
	if err := client.ClearLocation(); err != nil {
		t.Fatalf("ClearLocation: %v", err)
	}
	if loc.stopCalls != 1 {
		t.Fatalf("stopCalls = %d, want 1", loc.stopCalls)
	}
}

func TestNativeHIDReports(t *testing.T) {
	touch := buildNativeTouchscreenReport(nativeTouchContact, 0x1234, 0x5678, 0x0000aabbccddeeff)
	if len(touch) != 58 || touch[0] != 0x09 || touch[1] != 1 || touch[2] != 5 || touch[3] != nativeTouchContact {
		t.Fatalf("touch report header = %x", touch[:8])
	}
	if binary.LittleEndian.Uint16(touch[4:6]) != 0x1234 || binary.LittleEndian.Uint16(touch[6:8]) != 0x5678 {
		t.Fatalf("touch coordinates = %x %x", touch[4:6], touch[6:8])
	}
	kb := buildNativeKeyboardReport([]byte{0x04}, 0x010203040506)
	if len(kb) != 39 || kb[0] != 1 || kb[1]&0x10 == 0 {
		t.Fatalf("keyboard report header = %x", kb[:8])
	}
	if got := kb[31:37]; string(got) != string([]byte{6, 5, 4, 3, 2, 1}) {
		t.Fatalf("keyboard timestamp = %x", got)
	}
	if got := normalizeNativeCoordinate(195, 390); got != 32768 {
		t.Fatalf("normalize midpoint = %d, want 32768", got)
	}
	labels := nativeAllowPasteLabels()
	if labels["allow paste"] != true || labels["允许粘贴"] != true {
		t.Fatal("allow paste labels missing")
	}
	if labels["allow"] || labels["允许"] {
		t.Fatal("generic allow labels must not be treated as paste confirmation")
	}
	_ = fmt.Sprintf
}

func TestBuildAXRequestArchive(t *testing.T) {
	raw, err := buildAXRequestArchive(nativeAXRequestAttributes, []int64{nativeAXAttrLabelPlain, nativeAXAttrFrame, nativeAXAttrChildren}, 51, 700)
	if err != nil {
		t.Fatalf("buildAXRequestArchive: %v", err)
	}
	a, root, err := openAXKeyedArchive(raw)
	if err != nil {
		t.Fatalf("open archive: %v", err)
	}
	if a.className(root) != "AXPTranslatorRequest" {
		t.Fatalf("root class = %q", a.className(root))
	}
	if reqType, _ := axInt(a.field(root, "requestType")); reqType != nativeAXRequestAttributes {
		t.Fatalf("requestType = %d", reqType)
	}
	if clientType, _ := axInt(a.field(root, "clientType")); clientType != nativeAXClientType {
		t.Fatalf("clientType = %d", clientType)
	}
	translation := a.field(root, "translation")
	if pid, _ := axInt(a.field(translation, "pid")); pid != 51 {
		t.Fatalf("translation pid = %d", pid)
	}
	if id, _ := axUint(a.field(translation, "objectID")); id != 700 {
		t.Fatalf("translation objectID = %d", id)
	}
	params := a.field(root, "parameters")
	keys, vals := a.dictPairs(params)
	if len(keys) != 1 || keys[0] != "attributes" {
		t.Fatalf("parameters keys = %v", keys)
	}
	attrs := a.list(vals[0])
	if len(attrs) != 3 {
		t.Fatalf("attributes len = %d", len(attrs))
	}
	if v, _ := axInt(a.deref(attrs[1])); v != nativeAXAttrFrame {
		t.Fatalf("second attribute = %v", attrs[1])
	}
}

func buildMinimalAXDumpArchive(t *testing.T) []byte {
	t.Helper()
	objects := []interface{}{"$null"}
	add := func(v interface{}) plist.UID {
		objects = append(objects, v)
		return plist.UID(len(objects) - 1)
	}
	respClass := add(map[string]interface{}{"$classname": "AXPTranslatorResponse", "$classes": []interface{}{"AXPTranslatorResponse", "NSObject"}})
	objClass := add(map[string]interface{}{"$classname": "AXPTranslationObject", "$classes": []interface{}{"AXPTranslationObject", "NSObject"}})
	dictClass := add(map[string]interface{}{"$classname": "NSDictionary", "$classes": []interface{}{"NSDictionary", "NSObject"}})
	arrClass := add(map[string]interface{}{"$classname": "NSArray", "$classes": []interface{}{"NSArray", "NSObject"}})

	appRef := add(map[string]interface{}{"$class": objClass, "pid": int64(51), "objectID": uint64(500), "isApplicationElement": true})
	btnRef := add(map[string]interface{}{"$class": objClass, "pid": int64(51), "objectID": uint64(501), "isApplicationElement": false})
	addValue := func(v interface{}) interface{} {
		if uid, ok := v.(plist.UID); ok {
			return uid
		}
		return add(v)
	}
	makeDict := func(pairs [][2]interface{}) plist.UID {
		keys := make([]interface{}, 0, len(pairs))
		vals := make([]interface{}, 0, len(pairs))
		for _, pair := range pairs {
			keys = append(keys, add(pair[0]))
			vals = append(vals, addValue(pair[1]))
		}
		return add(map[string]interface{}{"$class": dictClass, "NS.keys": keys, "NS.objects": vals})
	}
	makeArray := func(items ...interface{}) plist.UID {
		refs := make([]interface{}, len(items))
		for i, item := range items {
			refs[i] = addValue(item)
		}
		return add(map[string]interface{}{"$class": arrClass, "NS.objects": refs})
	}

	children := makeArray(btnRef)
	appAttrs := makeDict([][2]interface{}{
		{nativeAXAttrChildren, children},
		{nativeAXAttrFrame, map[string]interface{}{"NS.rectval": "{{0, 0}, {390, 844}}"}},
		{nativeAXAttrAutoType, "XCUIElementTypeApplication"},
		{nativeAXAttrEnabled, int64(1)},
	})
	btnAttrs := makeDict([][2]interface{}{
		{nativeAXAttrLabelPlain, "Tap Me"},
		{nativeAXAttrIdentifier, "tap-me"},
		{nativeAXAttrFrame, map[string]interface{}{"NS.rectval": "{{50, 100}, {200, 50}}"}},
		{nativeAXAttrAutoType, "XCUIElementTypeButton"},
		{nativeAXAttrEnabled, int64(1)},
	})
	appResponse := add(map[string]interface{}{
		"$class":                respClass,
		"associatedRequestType": int64(nativeAXRequestFrontmostApp),
		"resultData":            appRef,
	})
	appAttrsResponse := add(map[string]interface{}{
		"$class":                      respClass,
		"associatedRequestType":       int64(nativeAXRequestAttributes),
		"associatedTranslationObject": appRef,
		"resultData":                  appAttrs,
	})
	btnResponse := add(map[string]interface{}{
		"$class":                      respClass,
		"associatedRequestType":       int64(nativeAXRequestAttributes),
		"associatedTranslationObject": btnRef,
		"resultData":                  btnAttrs,
	})
	treeDump := makeArray(appResponse, appAttrsResponse, btnResponse)
	resultData := makeDict([][2]interface{}{
		{"treeDump", treeDump},
		{"treeDumpType", "AXPTreeDumpTypeAdditionalData"},
	})
	innerRoot := add(map[string]interface{}{
		"$class":                respClass,
		"associatedRequestType": int64(nativeAXRequestTreeDump),
		"resultData":            resultData,
	})
	inner := encodeTestKeyedArchive(t, int(innerRoot), objects)
	outerObjects := []interface{}{
		"$null",
		map[string]interface{}{"$class": plist.UID(2), "NS.data": inner},
		map[string]interface{}{"$classname": "NSMutableData", "$classes": []interface{}{"NSMutableData", "NSData", "NSObject"}},
	}
	return encodeTestKeyedArchive(t, 1, outerObjects)
}

func fragmentNativeDTX(full []byte, fragments int) [][]byte {
	if fragments < 2 || len(full) < 32+fragments {
		return [][]byte{full}
	}
	payload := full[32:]
	chunkSize := (len(payload) + fragments - 2) / (fragments - 1)
	if chunkSize < 1 {
		chunkSize = 1
	}
	frameHeader := func(index int, messageLength int) []byte {
		h := make([]byte, 32)
		copy(h, full[:32])
		binary.LittleEndian.PutUint16(h[8:10], uint16(index))
		binary.LittleEndian.PutUint16(h[10:12], uint16(fragments))
		binary.LittleEndian.PutUint32(h[12:16], uint32(messageLength))
		return h
	}
	frames := [][]byte{frameHeader(0, len(payload))}
	offset := 0
	for i := 1; i < fragments; i++ {
		end := offset + chunkSize
		if i == fragments-1 || end > len(payload) {
			end = len(payload)
		}
		chunk := payload[offset:end]
		offset = end
		frame := append(frameHeader(i, len(chunk)), chunk...)
		frames = append(frames, frame)
	}
	return frames
}

type fakeNativeDeviceConn struct {
	mu      sync.Mutex
	reader  io.Reader
	written bytes.Buffer
	closed  bool
	writeCh chan []byte
}

func (c *fakeNativeDeviceConn) recordWrite(p []byte) (int, error) {
	c.mu.Lock()
	n, err := c.written.Write(p)
	c.mu.Unlock()
	if c.writeCh != nil {
		select {
		case c.writeCh <- append([]byte(nil), p...):
		default:
		}
	}
	return n, err
}
func (c *fakeNativeDeviceConn) Read(p []byte) (int, error)  { return c.reader.Read(p) }
func (c *fakeNativeDeviceConn) Write(p []byte) (int, error) { return c.recordWrite(p) }
func (c *fakeNativeDeviceConn) Send(p []byte) error         { _, err := c.recordWrite(p); return err }
func (c *fakeNativeDeviceConn) Reader() io.Reader           { return c.reader }
func (c *fakeNativeDeviceConn) Writer() io.Writer           { return c }
func (c *fakeNativeDeviceConn) Close() error {
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()
	if closer, ok := c.reader.(io.Closer); ok {
		_ = closer.Close()
	}
	return nil
}
func (c *fakeNativeDeviceConn) EnableSessionSsl(ios.PairRecord) error              { return nil }
func (c *fakeNativeDeviceConn) EnableSessionSslServerMode(ios.PairRecord) error    { return nil }
func (c *fakeNativeDeviceConn) EnableSessionSslHandshakeOnly(ios.PairRecord) error { return nil }
func (c *fakeNativeDeviceConn) EnableSessionSslServerModeHandshakeOnly(ios.PairRecord) error {
	return nil
}
func (c *fakeNativeDeviceConn) DisableSessionSSL() {}
func (c *fakeNativeDeviceConn) Conn() net.Conn     { return nil }
func (c *fakeNativeDeviceConn) Written() []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]byte(nil), c.written.Bytes()...)
}

func TestNativeAXSessionReassemblesFragmentedPush(t *testing.T) {
	dump := buildMinimalAXDumpArchive(t)
	aux := dtx.NewPrimitiveDictionary()
	aux.AddNsKeyedArchivedObject(dump)
	payload, err := nskeyedarchiver.ArchiveBin("processDataFromRemoteDevice:")
	if err != nil {
		t.Fatalf("archive selector: %v", err)
	}
	full, err := dtx.Encode(9, 0, 0, false, dtx.Methodinvocation, payload, aux)
	if err != nil {
		t.Fatalf("encode message: %v", err)
	}
	frames := fragmentNativeDTX(full, 3)
	if len(frames) != 3 {
		t.Fatalf("fragment count = %d, want 3", len(frames))
	}
	session := &nativeAXSession{
		pending:   map[int]chan dtx.Message{},
		pushCh:    make(chan []byte, 1),
		fragments: map[int]*dtx.FragmentDecoder{},
		done:      make(chan struct{}),
	}
	reader := bufio.NewReader(bytes.NewReader(bytes.Join(frames, nil)))
	for i := range frames {
		msg, err := dtx.ReadMessage(reader)
		if err != nil {
			t.Fatalf("read fragment %d: %v", i, err)
		}
		session.processMessage(msg)
	}
	select {
	case raw := <-session.pushCh:
		root, pid, err := decodeNativeAXTreeDump(raw)
		if err != nil {
			t.Fatalf("decode reassembled push: %v", err)
		}
		if pid != 51 || root.TagName != "Application" || len(root.Children) != 1 || root.Children[0].Props["label"] != "Tap Me" {
			t.Fatalf("reassembled tree = pid %d root %+v", pid, root)
		}
	default:
		t.Fatal("fragmented push was not reassembled onto pushCh")
	}
}

func TestNativeAXCollectTreeRequestsDump(t *testing.T) {
	dump := buildMinimalAXDumpArchive(t)
	pr, pw := io.Pipe()
	conn := &fakeNativeDeviceConn{reader: pr, writeCh: make(chan []byte, 8)}
	session := &nativeAXSession{
		conn:      conn,
		reader:    bufio.NewReader(pr),
		pending:   map[int]chan dtx.Message{},
		pushCh:    make(chan []byte, 4),
		fragments: map[int]*dtx.FragmentDecoder{},
		done:      make(chan struct{}),
	}
	go session.readLoop()
	defer func() {
		_ = pw.Close()
		_ = session.Close()
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	state := newNativeAXTreeState()
	resultCh := make(chan struct {
		node *Node
		pid  int64
		err  error
	}, 1)
	go func() {
		node, pid, err := session.collectTree(ctx, state)
		resultCh <- struct {
			node *Node
			pid  int64
			err  error
		}{node, pid, err}
	}()

	sawProcessData := false
	sentResponse := false
	deadline := time.After(2 * time.Second)
	for {
		select {
		case chunk := <-conn.writeCh:
			if !sentResponse && bytes.Contains(chunk, []byte("deviceAPIVersion")) {
				respPayload, err := nskeyedarchiver.ArchiveBin(uint64(26))
				if err != nil {
					t.Fatalf("archive response: %v", err)
				}
				respMsg, err := dtx.Encode(2, 1, 0, false, dtx.ResponseWithReturnValueInPayload, respPayload, dtx.NewPrimitiveDictionary())
				if err != nil {
					t.Fatalf("encode response: %v", err)
				}
				if _, err := pw.Write(respMsg); err != nil {
					t.Fatalf("write version response: %v", err)
				}
				sentResponse = true
			}
			if bytes.Contains(chunk, []byte("processDataFromHost:")) {
				sawProcessData = true
				aux := dtx.NewPrimitiveDictionary()
				aux.AddNsKeyedArchivedObject(dump)
				payload, err := nskeyedarchiver.ArchiveBin("processDataFromRemoteDevice:")
				if err != nil {
					t.Fatalf("archive selector: %v", err)
				}
				pushMsg, err := dtx.Encode(9, 0, 0, false, dtx.Methodinvocation, payload, aux)
				if err != nil {
					t.Fatalf("encode push: %v", err)
				}
				if _, err := pw.Write(pushMsg); err != nil {
					t.Fatalf("write dump push: %v", err)
				}
			}
		case res := <-resultCh:
			if res.err != nil {
				t.Fatalf("collectTree: %v", res.err)
			}
			if !sawProcessData {
				t.Fatal("collectTree never sent processDataFromHost:")
			}
			if res.pid != 51 || res.node == nil || res.node.TagName != "Application" {
				t.Fatalf("collectTree result = pid %d node %+v", res.pid, res.node)
			}
			return
		case <-deadline:
			t.Fatal("timed out waiting for collectTree")
		}
	}
}

func TestNativeScreenSizeRefreshesAfterRotation(t *testing.T) {
	orig := nativeAXSnapshotFunc
	origDisplay := nativeDisplaySizeFunc
	t.Cleanup(func() {
		nativeAXSnapshotFunc = orig
		nativeDisplaySizeFunc = origDisplay
	})
	nativeDisplaySizeFunc = func(*iosNativeClient) (int, int, error) {
		return 0, 0, errors.New("deviceinfo unavailable in test")
	}
	calls := 0
	nativeAXSnapshotFunc = func(context.Context, ios.DeviceEntry) (*Node, int64, error) {
		calls++
		if calls == 1 {
			return &Node{TagName: "Application", Props: map[string]string{}, Rect: Rect{Width: 390, Height: 844}}, 51, nil
		}
		return &Node{TagName: "Application", Props: map[string]string{}, Rect: Rect{Width: 844, Height: 390}}, 51, nil
	}
	client := &iosNativeClient{udid: "rotate", device: ios.DeviceEntry{Rsd: fakeRSDPorts{nativeAXServiceName: 50001}}, hasDevice: true}
	w, h, err := client.GetScreenSize()
	if err != nil || w != 390 || h != 844 {
		t.Fatalf("first GetScreenSize = %d,%d,%v", w, h, err)
	}
	w, h, err = client.GetScreenSize()
	if err != nil || w != 844 || h != 390 {
		t.Fatalf("rotated GetScreenSize = %d,%d,%v", w, h, err)
	}
	if calls != 2 {
		t.Fatalf("snapshot calls = %d, want 2", calls)
	}
}

func TestNativeGetUITreeRetriesAfterReset(t *testing.T) {
	origSnapshot := nativeAXSnapshotFunc
	origEnsure := nativeEnsureTunnel
	origGetDevice := nativeGetDevice
	t.Cleanup(func() {
		nativeAXSnapshotFunc = origSnapshot
		nativeEnsureTunnel = origEnsure
		nativeGetDevice = origGetDevice
	})
	ensureCalls := 0
	snapshotCalls := 0
	device := ios.DeviceEntry{Rsd: fakeRSDPorts{nativeAXServiceName: 50001}}
	nativeEnsureTunnel = func(string) error { ensureCalls++; return nil }
	nativeGetDevice = func(string) (ios.DeviceEntry, error) { return device, nil }
	nativeAXSnapshotFunc = func(context.Context, ios.DeviceEntry) (*Node, int64, error) {
		snapshotCalls++
		if snapshotCalls == 1 {
			return nil, 0, errors.New("stale tunnel")
		}
		return &Node{TagName: "Application", Props: map[string]string{}}, 51, nil
	}
	client := &iosNativeClient{udid: "retry", device: device, hasDevice: true}
	node, err := client.GetUITree()
	if err != nil {
		t.Fatalf("GetUITree retry failed: %v", err)
	}
	if node == nil || node.TagName != "Application" {
		t.Fatalf("node = %+v", node)
	}
	if snapshotCalls != 2 || ensureCalls != 1 {
		t.Fatalf("snapshotCalls=%d ensureCalls=%d, want 2/1", snapshotCalls, ensureCalls)
	}
}

func TestNativeTextViewRoleAndFocusedTags(t *testing.T) {
	if got := normalizeAXRole("XCUIElementTypeTextView"); got != "TextView" {
		t.Fatalf("normalizeAXRole(TextView) = %q", got)
	}
	if got := normalizeAXRole("Text Area"); got != "TextView" {
		t.Fatalf("normalizeAXRole(Text Area) = %q", got)
	}
	for _, tag := range []string{"TextField", "SecureTextField", "SearchField", "TextView"} {
		if !isNativeTextInputTag(tag) {
			t.Errorf("isNativeTextInputTag(%q) = false", tag)
		}
	}
	if isNativeTextInputTag("StaticText") || isNativeTextInputTag("TextArea") {
		t.Fatal("StaticText/legacy TextArea must not be treated as input fields")
	}
}

func TestNativeConnectRejectsWDAForwarding(t *testing.T) {
	stubIOSVersion(t, "27.0")
	dev := &IOSDevice{udid: "native-connect-27", nativeCtl: &fakeNativeControl{}}
	if got := dev.connectTransport(); got != "native" {
		t.Fatalf("connectTransport() = %q, want native", got)
	}
	if _, err := dev.AcquireDeviceConnect(); err == nil || !strings.Contains(err.Error(), "native control") {
		t.Fatalf("AcquireDeviceConnect = %v, want explicit native error", err)
	}
	if _, err := dev.Connect("wda"); err == nil || !strings.Contains(err.Error(), "native control") {
		t.Fatalf("Connect(wda) = %v, want explicit native error", err)
	}
}

func TestNativeProcessBundleResolutionFallback(t *testing.T) {
	resp := map[string]interface{}{
		"CoreDevice.output": map[string]interface{}{
			"processTokens": []interface{}{
				map[string]interface{}{
					"processIdentifier": int64(77),
					"executableURL": map[string]interface{}{
						"relative": "/private/var/containers/Bundle/Application/X/Demo.app/Demo",
					},
				},
			},
		},
	}
	processes, err := parseNativeProcesses(resp)
	if err != nil {
		t.Fatalf("parseNativeProcesses: %v", err)
	}
	if len(processes) != 1 || processes[0].BundleID != "Demo" {
		t.Fatalf("fallback bundle id = %+v, want Demo", processes)
	}
	apps, err := parseNativeApps(map[string]interface{}{
		"CoreDevice.output": map[string]interface{}{
			"apps": []interface{}{
				map[string]interface{}{
					"bundleIdentifier": "com.example.demo",
					"path":             "/private/var/containers/Bundle/Application/X/Demo.app",
				},
			},
		},
	})
	if err != nil || len(apps) != 1 || apps[0].BundleID != "com.example.demo" {
		t.Fatalf("parseNativeApps = %+v, %v", apps, err)
	}
	resolved := resolveNativeProcessBundles(processes, apps)
	if resolved[0].BundleID != "com.example.demo" || resolved[0].BundleIDInferred {
		t.Fatalf("resolved process = %+v, want com.example.demo from listapps", resolved[0])
	}
	fallback := resolveNativeProcessBundles([]nativeProcess{{PID: 77, Path: processes[0].Path}}, nil)
	if fallback[0].BundleID != "Demo" {
		t.Fatalf("fallback process = %+v, want Demo", fallback[0])
	}
}

func TestNativeDisplaySizeParser(t *testing.T) {
	resp := map[string]interface{}{
		"CoreDevice.output": map[string]interface{}{
			"displays": []interface{}{
				map[string]interface{}{
					"active":     true,
					"primary":    true,
					"bounds":     []interface{}{[]interface{}{0, 0}, []interface{}{1179.0, 2556.0}},
					"pointScale": 3,
				},
				map[string]interface{}{
					"active":  false,
					"primary": false,
					"bounds":  []interface{}{[]interface{}{0, 0}, []interface{}{99.0, 99.0}},
				},
			},
		},
	}
	w, h, err := parseNativeDisplaySize(resp)
	if err != nil || w != 393 || h != 852 {
		t.Fatalf("parseNativeDisplaySize = %d,%d,%v, want 393,852", w, h, err)
	}
}

func TestNativePastePromptDetection(t *testing.T) {
	root := &Node{TagName: "Application", Props: map[string]string{"pid": "51"}, Children: []Node{
		{TagName: "Button", Props: map[string]string{"pid": "51", "label": "Allow"}, Rect: Rect{X: 10, Y: 10, Width: 50, Height: 30}},
		{TagName: "Alert", Props: map[string]string{"pid": "50"}, Children: []Node{
			{TagName: "Button", Props: map[string]string{"pid": "50", "label": "No permitir"}, Rect: Rect{X: 20, Y: 100, Width: 80, Height: 30}},
			{TagName: "Button", Props: map[string]string{"pid": "50", "label": "Permitir pegar"}, Rect: Rect{X: 120, Y: 100, Width: 80, Height: 30}},
		}},
	}}
	found := findPasteAllowButton(root, 51)
	if found == nil || found.Props["label"] != "Permitir pegar" {
		t.Fatalf("findPasteAllowButton = %+v", found)
	}
	unknown := &Node{TagName: "Application", Props: map[string]string{"pid": "51"}, Children: []Node{
		{TagName: "Button", Props: map[string]string{"pid": "51", "label": "Allow"}, Rect: Rect{X: 10, Y: 10, Width: 50, Height: 30}},
		{TagName: "Alert", Props: map[string]string{"pid": "50"}, Children: []Node{
			{TagName: "Button", Props: map[string]string{"pid": "50", "label": "OK"}, Rect: Rect{X: 20, Y: 100, Width: 80, Height: 30}},
		}},
	}}
	if got := findPasteAllowButton(unknown, 51); got == nil || got.Props["label"] != "OK" {
		t.Fatalf("SpringBoard alert allow button = %+v", got)
	}
	if got := findPasteAllowButton(&Node{TagName: "Application", Props: map[string]string{"pid": "51"}, Children: []Node{
		{TagName: "Button", Props: map[string]string{"pid": "51", "label": "Allow"}, Rect: Rect{X: 10, Y: 10, Width: 50, Height: 30}},
	}}, 51); got != nil {
		t.Fatalf("app-owned Allow button must not match: %+v", got)
	}
}

func TestNativeASCIIFallbackMapping(t *testing.T) {
	usage, mods, ok := nativeASCIIKeyUsage('A')
	if !ok || usage != 0x04 || len(mods) != 1 || mods[0] != 0xE1 {
		t.Fatalf("A mapping = %x %v %v", usage, mods, ok)
	}
	if usage, _, ok := nativeASCIIKeyUsage('a'); !ok || usage != 0x04 {
		t.Fatalf("a mapping = %x %v", usage, ok)
	}
	if usage, _, ok := nativeASCIIKeyUsage('?'); !ok || usage != 0x38 {
		t.Fatalf("? mapping = %x %v", usage, ok)
	}
	if !nativeIsASCII("Hello, 123!") {
		t.Fatal("ASCII text not detected")
	}
	if nativeIsASCII("你好") {
		t.Fatal("non-ASCII text must not use HID ASCII fallback")
	}
}
