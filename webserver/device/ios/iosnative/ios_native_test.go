package iosnative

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
	"github.com/google/uuid"
	"google.golang.org/protobuf/encoding/protowire"
	"howett.net/plist"

	"github.com/uiautodev/uiautodev/webserver/device/internal/core"
)

type fakeNativeControl struct {
	ensureErr         error
	tree              *Node
	screenW, screenH  int
	ensureCalls       int
	tapX, tapY        int
	longPressArgs     [3]int
	swipeArgs         [5]int
	touchPhases       []nativeTouchAction
	touchPoints       [][2]float64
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
func (f *fakeNativeControl) LongPress(x, y, durationMs int) error {
	f.longPressArgs = [3]int{x, y, durationMs}
	return nil
}
func (f *fakeNativeControl) Swipe(x1, y1, x2, y2, durationMs int) error {
	f.swipeArgs = [5]int{x1, y1, x2, y2, durationMs}
	return nil
}
func (f *fakeNativeControl) Touch(phase nativeTouchAction, x, y float64) error {
	f.touchPhases = append(f.touchPhases, phase)
	f.touchPoints = append(f.touchPoints, [2]float64{x, y})
	return nil
}
func (f *fakeNativeControl) InterfaceOrientation(context.Context) (int, error) {
	return 0, nil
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
	reads := 0
	err := inputTextWithClipboard("hello",
		clip,
		func() error { return nil },
		func() error { allowed = true; return nil },
		func() (string, error) {
			reads++
			if reads == 1 {
				return "old value", nil
			}
			return "hello world", nil
		},
	)
	if err != nil {
		t.Fatalf("inputTextWithClipboard: %v", err)
	}
	if !allowed {
		t.Fatal("allowPaste was not called after the paste did not land")
	}
	if reads != 2 {
		t.Fatalf("readBack calls = %d, want 2", reads)
	}
	if clip.restoreCalls != 1 || clip.restored.text != "keep me" {
		t.Fatalf("restore = calls %d snapshot %+v", clip.restoreCalls, clip.restored)
	}

	promptless := &fakeClipboard{snapshot: nativeClipboardSnapshot{text: "keep me"}}
	allowed = false
	err = inputTextWithClipboard("hello",
		promptless,
		func() error { return nil },
		func() error { allowed = true; return nil },
		func() (string, error) { return "hello world", nil },
	)
	if err != nil {
		t.Fatalf("inputTextWithClipboard promptless: %v", err)
	}
	if allowed {
		t.Fatal("allowPaste should be skipped when the text already landed")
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

func completeFakeRSDPorts() fakeRSDPorts {
	return fakeRSDPorts{
		nativeAXServiceName:                  50001,
		nativeAppServiceName:                 50002,
		nativeDisplayServiceName:             50003,
		nativeLocationServiceName:            50004,
		nativePasteboardService:              50005,
		nativeUniversalHIDName:               50006,
		nativeIndigoHIDName:                  50007,
		"com.apple.instruments.dtservicehub": 50008,
	}
}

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
	lat, lon   float64
	setCalls   int
	stopCalls  int
	closeCalls int
	startErr   error
	stopErr    error
}

func (f *fakeLocationService) StartSimulateLocation(lat, lon float64) error {
	f.setCalls++
	if f.startErr != nil {
		return f.startErr
	}
	f.lat, f.lon = lat, lon
	return nil
}
func (f *fakeLocationService) StopSimulateLocation() error {
	f.stopCalls++
	return f.stopErr
}
func (f *fakeLocationService) Close() {
	f.closeCalls++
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
	device := ios.DeviceEntry{Rsd: completeFakeRSDPorts()}
	nativeGetDevice = func(string) (ios.DeviceEntry, error) { return device, nil }
	loc := &fakeLocationService{}
	newNativeLocationService = func(ios.DeviceEntry) (nativeLocationService, error) { return loc, nil }

	client := &iosNativeClient{udid: "location-27"}
	alt := 12.5
	err := client.SetLocation(DeviceLocation{Latitude: 31.2304, Longitude: 121.4737, Altitude: &alt})
	if !errors.Is(err, core.ErrLocationAltitudeUnsupported) || !strings.Contains(err.Error(), "altitude") {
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

func TestNativeLocationRebuildsConnectionOnce(t *testing.T) {
	origEnsure := nativeEnsureTunnel
	origGetDevice := nativeGetDevice
	origLoc := newNativeLocationService
	t.Cleanup(func() {
		nativeEnsureTunnel = origEnsure
		nativeGetDevice = origGetDevice
		newNativeLocationService = origLoc
	})
	nativeEnsureTunnel = func(string) error { return nil }
	device := ios.DeviceEntry{Rsd: completeFakeRSDPorts()}
	nativeGetDevice = func(string) (ios.DeviceEntry, error) { return device, nil }

	brokenStart := &fakeLocationService{startErr: errors.New("dtx closed")}
	healthy := &fakeLocationService{stopErr: errors.New("dtx closed")}
	rebuiltStop := &fakeLocationService{}
	queue := []*fakeLocationService{brokenStart, healthy, rebuiltStop}
	factoryCalls := 0
	newNativeLocationService = func(ios.DeviceEntry) (nativeLocationService, error) {
		if factoryCalls >= len(queue) {
			t.Fatalf("unexpected location connection %d", factoryCalls)
		}
		svc := queue[factoryCalls]
		factoryCalls++
		return svc, nil
	}

	client := &iosNativeClient{udid: "location-rebuild-27"}
	if err := client.SetLocation(DeviceLocation{Latitude: 31.2304, Longitude: 121.4737}); err != nil {
		t.Fatalf("SetLocation after rebuild: %v", err)
	}
	if factoryCalls != 2 || brokenStart.closeCalls != 1 || healthy.setCalls != 1 {
		t.Fatalf("SetLocation rebuild calls=%d broken close=%d healthy set=%d", factoryCalls, brokenStart.closeCalls, healthy.setCalls)
	}
	if err := client.ClearLocation(); err != nil {
		t.Fatalf("ClearLocation after rebuild: %v", err)
	}
	if factoryCalls != 3 || healthy.stopCalls != 1 || rebuiltStop.stopCalls != 1 {
		t.Fatalf("ClearLocation rebuild calls=%d healthy stop=%d rebuilt stop=%d", factoryCalls, healthy.stopCalls, rebuiltStop.stopCalls)
	}
}

func TestNativeLocationClearFailureRetriesOnNextRequest(t *testing.T) {
	origEnsure := nativeEnsureTunnel
	origGetDevice := nativeGetDevice
	origLoc := newNativeLocationService
	t.Cleanup(func() {
		nativeEnsureTunnel = origEnsure
		nativeGetDevice = origGetDevice
		newNativeLocationService = origLoc
	})
	nativeEnsureTunnel = func(string) error { return nil }
	device := ios.DeviceEntry{Rsd: completeFakeRSDPorts()}
	nativeGetDevice = func(string) (ios.DeviceEntry, error) { return device, nil }

	active := &fakeLocationService{stopErr: errors.New("still offline")}
	failOne := &fakeLocationService{stopErr: errors.New("still offline")}
	recovered := &fakeLocationService{}
	queue := []*fakeLocationService{active, failOne, recovered}
	factoryCalls := 0
	newNativeLocationService = func(ios.DeviceEntry) (nativeLocationService, error) {
		if factoryCalls >= len(queue) {
			t.Fatalf("unexpected location connection %d", factoryCalls)
		}
		svc := queue[factoryCalls]
		factoryCalls++
		return svc, nil
	}

	client := &iosNativeClient{udid: "location-clear-27"}
	if err := client.SetLocation(DeviceLocation{Latitude: 31.2304, Longitude: 121.4737}); err != nil {
		t.Fatalf("SetLocation: %v", err)
	}
	if err := client.ClearLocation(); err == nil {
		t.Fatal("ClearLocation unexpectedly succeeded while offline")
	}
	if factoryCalls != 2 || active.stopCalls != 1 || failOne.stopCalls != 1 {
		t.Fatalf("first clear calls=%d active=%d fail=%d", factoryCalls, active.stopCalls, failOne.stopCalls)
	}
	if err := client.ClearLocation(); err != nil {
		t.Fatalf("retry ClearLocation: %v", err)
	}
	if factoryCalls != 3 || recovered.stopCalls != 1 {
		t.Fatalf("retry clear calls=%d recovered stop=%d", factoryCalls, recovered.stopCalls)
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

func TestNativeIndigoButtons(t *testing.T) {
	cases := []struct {
		key        KeyName
		page, code uint16
	}{
		{KeyHome, 12, 0x40},
		{KeyVolumeUp, 12, 0xE9},
		{KeyVolumeDown, 12, 0xEA},
		{KeyPower, 12, 0x30},
	}
	for _, tc := range cases {
		page, code, ok := nativeIndigoButton(tc.key)
		if !ok || page != tc.page || code != tc.code {
			t.Errorf("nativeIndigoButton(%s) = %d/%#x/%v, want %d/%#x", tc.key, page, code, ok, tc.page, tc.code)
		}
	}
	if _, _, ok := nativeIndigoButton(KeyRecents); ok {
		t.Error("recents should not map to an Indigo button")
	}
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

	sawSubscribe := false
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
			if !sawSubscribe && bytes.Contains(chunk, []byte("clientNeedsAccessibility:")) {
				sawSubscribe = true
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
			if !sawSubscribe {
				t.Fatal("collectTree never sent clientNeedsAccessibility:")
			}
			if bytes.Contains(conn.Written(), []byte("processDataFromHost:")) {
				t.Fatal("collectTree sent a tree dump request, which closes the connection")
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

func TestNativeXCUIRoleMapping(t *testing.T) {
	el := &nativeAXElement{attrs: map[int64]interface{}{
		nativeAXAttrAutoType: int64(45),
		nativeAXAttrTraits:   uint64(0x2200040400),
	}}
	if got := nativeAXNodeType(el); got != "SearchField" {
		t.Fatalf("numeric SearchField role = %q, want SearchField", got)
	}
	el = &nativeAXElement{attrs: map[int64]interface{}{
		nativeAXAttrAutoType:   int64(48),
		nativeAXAttrTraitsText: []interface{}{"标题"},
	}}
	if got := nativeAXNodeType(el); got != "StaticText" {
		t.Fatalf("numeric StaticText role = %q, want StaticText (not localized)", got)
	}
	el = &nativeAXElement{attrs: map[int64]interface{}{
		nativeAXAttrAutoType: int64(40),
	}}
	if got := nativeAXNodeType(el); got != "Switch" {
		t.Fatalf("numeric Switch role = %q, want Switch", got)
	}
	bits := &nativeAXElement{attrs: map[int64]interface{}{
		nativeAXAttrTraits: uint64(0x20000200000041),
	}}
	if got := nativeAXNodeType(bits); got != "Switch" {
		t.Fatalf("trait bit Switch role = %q, want Switch", got)
	}
}

func TestNativeRTPPayloadAndHEVCDepacketizer(t *testing.T) {
	payload := []byte{0x26, 0x01, 0xaa, 0xbb}
	packet := make([]byte, 20+len(payload))
	packet[0] = 0x90 // V=2, X=1
	packet[1] = 0x64 // payload type 100
	binary.BigEndian.PutUint16(packet[2:4], 42)
	binary.BigEndian.PutUint16(packet[14:16], 1) // extension length in words
	copy(packet[20:], payload)
	got, ok := rtpPayload(packet)
	if !ok || string(got) != string(payload) {
		t.Fatalf("rtpPayload = %x, %v", got, ok)
	}

	// Aggregation packet with two NALs; the second carries the display
	// service trailer that should be stripped.
	trailer := append([]byte{0x02, 0x01, 0x33}, nativeDisplayserviceNALTrailer...)
	apPayload := []byte{48 << 1, 0x01}
	apPayload = append(apPayload, 0, byte(len(payload)))
	apPayload = append(apPayload, payload...)
	apPayload = append(apPayload, 0, byte(len(trailer)))
	apPayload = append(apPayload, trailer...)
	var dep nativeHEVCDepacketizer
	var nals [][]byte
	dep.decodeNals(apPayload, &nals)
	if len(nals) != 2 || string(nals[0]) != string(payload) {
		t.Fatalf("AP nals = %x", nals)
	}
	if string(nals[1]) != string(trailer[:len(trailer)-len(nativeDisplayserviceNALTrailer)]) {
		t.Fatalf("AP trailer not stripped: %x", nals[1])
	}

	// Fragmentation unit: start + end reassembles an IDR NAL.
	fuStart := []byte{49 << 1, 0x01, 0x80 | 19, 0x11, 0x22}
	fuEnd := []byte{49 << 1, 0x01, 0x40 | 19, 0x33, 0x44}
	nals = nil
	dep.decodeNals(fuStart, &nals)
	if len(nals) != 0 {
		t.Fatalf("FU start emitted nals: %x", nals)
	}
	dep.decodeNals(fuEnd, &nals)
	if len(nals) != 1 || len(nals[0]) != 6 || nals[0][0] != 19<<1 || nals[0][1] != 0x01 {
		t.Fatalf("FU reassembled = %x", nals)
	}

	if got := extendNativeSequence(0x0001fffe, 0x0002); got != 0x00020002 {
		t.Fatalf("extendNativeSequence wrap = %#x", got)
	}
}

func TestNativeRCTLPackets(t *testing.T) {
	rr := buildNativeRTCPRR(0x11223344, 0x55667788, 1234)
	if len(rr) != 44 || rr[1] != 0xC9 || rr[33] != 0xCA {
		t.Fatalf("RR = %x", rr)
	}
	rctl := buildNativeRCTLReporter(0x11223344, 1234, 3, 99)
	if len(rctl) != 32 || rctl[1] != 0xCC || string(rctl[8:12]) != "RCTL" {
		t.Fatalf("RCTL = %x", rctl)
	}
	comp := buildNativeRCTLCompanion(0x11223344, 96000)
	if len(comp) != 16 || comp[1] != 0xCC {
		t.Fatalf("RCTL companion = %x", comp)
	}
}

func TestNativeVideoOfferEncoding(t *testing.T) {
	raw, err := buildNativeVideoNegotiatorOffer(uuid.UUID{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16}, 12345, nativeScreenBitrateDefault)
	if err != nil {
		t.Fatalf("buildNativeVideoNegotiatorOffer: %v", err)
	}
	var offer struct {
		Mode      int    `plist:"avcMediaStreamNegotiatorMode"`
		MediaBlob []byte `plist:"avcMediaStreamNegotiatorMediaBlob"`
		CallID    string `plist:"avcMediaStreamOptionCallID"`
	}
	if _, err := plist.Unmarshal(raw, &offer); err != nil {
		t.Fatalf("unmarshal offer: %v", err)
	}
	if offer.Mode != nativeNegotiatorModeVideo || len(offer.MediaBlob) == 0 || offer.CallID == "" {
		t.Fatalf("offer = %+v", offer)
	}
}

func mediaBlobBitrate(t *testing.T, raw []byte) uint64 {
	t.Helper()
	for len(raw) > 0 {
		field, typ, n := protowire.ConsumeTag(raw)
		if n < 0 {
			t.Fatalf("invalid media blob tag")
		}
		raw = raw[n:]
		if typ != protowire.BytesType {
			var vn int
			switch typ {
			case protowire.VarintType:
				_, vn = protowire.ConsumeVarint(raw)
			default:
				t.Fatalf("unexpected media blob wire type %d", typ)
			}
			if vn < 0 {
				t.Fatalf("invalid media blob field")
			}
			raw = raw[vn:]
			continue
		}
		data, vn := protowire.ConsumeBytes(raw)
		if vn < 0 {
			t.Fatalf("invalid media blob field")
		}
		raw = raw[vn:]
		if field != 9 {
			continue
		}
		var id, value, flags uint64
		for len(data) > 0 {
			f, ft, fn := protowire.ConsumeTag(data)
			if fn < 0 || ft != protowire.VarintType {
				t.Fatalf("invalid bitrate parameter")
			}
			data = data[fn:]
			v, vn := protowire.ConsumeVarint(data)
			if vn < 0 {
				t.Fatalf("invalid bitrate parameter value")
			}
			data = data[vn:]
			switch f {
			case 1:
				id = v
			case 2:
				value = v
			case 3:
				flags = v
			}
		}
		if id == 0 && flags == nativeScreenBitrateTierFlags {
			return value
		}
	}
	t.Fatal("bitrate parameter not found in media blob")
	return 0
}

func TestNativeHEVCCodecString(t *testing.T) {
	// 2-byte NAL header, 1 byte VPS/max-sub-layers/tid, then profile_tier_level:
	// profile 1, compat flags reversed to 6, constraint B0, level 150.
	sps := []byte{
		0x42, 0x01,
		0x01,
		0x01,
		0x60, 0x00, 0x00, 0x00,
		0xB0, 0x00, 0x00, 0x00, 0x00, 0x00,
		0x96,
	}
	got, err := hevcCodecString(sps)
	if err != nil {
		t.Fatalf("hevcCodecString: %v", err)
	}
	if got != "hvc1.1.6.L150.B0" {
		t.Fatalf("hevcCodecString = %q, want hvc1.1.6.L150.B0", got)
	}
}

func TestNativeVideoOfferBitrate(t *testing.T) {
	cases := []struct {
		input uint64
		want  uint64
	}{
		{0, nativeScreenBitrateDefault},
		{2_000_000, 2_000_000},
		{1, nativeScreenBitrateMin},
		{50_000_000, nativeScreenBitrateMax},
	}
	for _, tc := range cases {
		got := mediaBlobBitrate(t, nativeVideoMediaBlob(12345, tc.input))
		if got != tc.want {
			t.Fatalf("nativeVideoMediaBlob(%d) bitrate = %d, want %d", tc.input, got, tc.want)
		}
	}
}

func TestNativeDisplayPixelSizeParser(t *testing.T) {
	resp := map[string]interface{}{
		"CoreDevice.output": map[string]interface{}{
			"displays": []interface{}{
				map[string]interface{}{
					"primary":    true,
					"external":   false,
					"bounds":     []interface{}{[]interface{}{int64(0), int64(0)}, []interface{}{int64(1170), int64(2532)}},
					"pointScale": int64(3),
				},
				map[string]interface{}{
					"external": true,
					"bounds":   []interface{}{[]interface{}{int64(0), int64(0)}, []interface{}{int64(99), int64(99)}},
				},
			},
		},
	}
	w, h, err := parseNativeDisplayPixelSize(resp)
	if err != nil || w != 1170 || h != 2532 {
		t.Fatalf("parseNativeDisplayPixelSize = %d,%d,%v", w, h, err)
	}
}

func TestNativeLiveTouchControlMessage(t *testing.T) {
	fake := &fakeNativeControl{}
	native := &iosNativeClient{udid: "touch-27", device: ios.DeviceEntry{Rsd: fakeRSDPorts{nativeAXServiceName: 50001}}, hasDevice: true}
	native.touchMu.Lock()
	native.touchDown = false
	native.touchMu.Unlock()
	touchCtl = fake
	t.Cleanup(func() { touchCtl = nil })
	ctx := context.Background()

	down := `{"type":"touch","action":"down","x":100,"y":200,"screenWidth":400,"screenHeight":800}`
	move := `{"type":"touch","action":"move","x":200,"y":400,"screenWidth":400,"screenHeight":800}`
	up := `{"type":"touch","action":"up","x":300,"y":600,"screenWidth":400,"screenHeight":800}`

	// Stray moves and ups without a down are dropped.
	if err := native.HandleControlMessage(ctx, []byte(move), 0); err != nil {
		t.Fatalf("move without down: %v", err)
	}
	if err := native.HandleControlMessage(ctx, []byte(up), 0); err != nil {
		t.Fatalf("up without down: %v", err)
	}
	if len(fake.touchPhases) != 0 {
		t.Fatalf("stray touch phases = %v", fake.touchPhases)
	}

	if err := native.HandleControlMessage(ctx, []byte(down), 0); err != nil {
		t.Fatalf("down: %v", err)
	}
	if err := native.HandleControlMessage(ctx, []byte(move), 0); err != nil {
		t.Fatalf("move: %v", err)
	}
	if err := native.HandleControlMessage(ctx, []byte(up), 0); err != nil {
		t.Fatalf("up: %v", err)
	}
	if len(fake.touchPhases) != 3 || fake.touchPhases[0] != nativeTouchDown || fake.touchPhases[1] != nativeTouchMove || fake.touchPhases[2] != nativeTouchUp {
		t.Fatalf("touch phases = %v", fake.touchPhases)
	}
	// Portrait rotation: points pass through unchanged.
	wantPoints := [][2]float64{{0.25, 0.25}, {0.5, 0.5}, {0.75, 0.75}}
	for i, want := range wantPoints {
		if fake.touchPoints[i] != want {
			t.Fatalf("touch point %d = %v, want %v", i, fake.touchPoints[i], want)
		}
	}

	// Landscape (interface rotated 270, top edge left): points map back to
	// portrait coordinates via (1-y, x).
	fake.touchPhases, fake.touchPoints = nil, nil
	if err := native.HandleControlMessage(ctx, []byte(down), 270); err != nil {
		t.Fatalf("landscape down: %v", err)
	}
	if got := fake.touchPoints[0]; got != [2]float64{0.75, 0.25} {
		t.Fatalf("landscape point = %v, want {0.75 0.25}", got)
	}
	if err := native.HandleControlMessage(ctx, []byte(up), 270); err != nil {
		t.Fatalf("landscape up: %v", err)
	}

	// Session cleanup releases a finger still down at its last position.
	fake.touchPhases, fake.touchPoints = nil, nil
	if err := native.HandleControlMessage(ctx, []byte(down), 0); err != nil {
		t.Fatalf("down: %v", err)
	}
	if err := native.HandleControlMessage(ctx, []byte(move), 0); err != nil {
		t.Fatalf("move: %v", err)
	}
	if err := native.ReleaseControl(ctx); err != nil {
		t.Fatalf("ReleaseControl: %v", err)
	}
	if err := native.ReleaseControl(ctx); err != nil {
		t.Fatalf("second ReleaseControl: %v", err)
	}
	if err := native.HandleControlMessage(ctx, []byte(move), 0); err != nil {
		t.Fatalf("late move: %v", err)
	}
	if len(fake.touchPhases) != 3 || fake.touchPhases[2] != nativeTouchUp || fake.touchPoints[2] != [2]float64{0.5, 0.5} {
		t.Fatalf("release phases=%v points=%v", fake.touchPhases, fake.touchPoints)
	}

	// A repeated down lifts the stale touch before pressing the new point.
	fake.touchPhases, fake.touchPoints = nil, nil
	if err := native.HandleControlMessage(ctx, []byte(down), 0); err != nil {
		t.Fatalf("down: %v", err)
	}
	if err := native.HandleControlMessage(ctx, []byte(`{"type":"touch","action":"down","x":300,"y":600,"screenWidth":400,"screenHeight":800}`), 0); err != nil {
		t.Fatalf("second down: %v", err)
	}
	if err := native.HandleControlMessage(ctx, []byte(up), 0); err != nil {
		t.Fatalf("up: %v", err)
	}
	if len(fake.touchPhases) != 4 || fake.touchPhases[1] != nativeTouchUp || fake.touchPhases[2] != nativeTouchDown {
		t.Fatalf("repeated down phases=%v", fake.touchPhases)
	}

	for _, message := range []string{
		`not json`,
		`{"type":"key","action":"down"}`,
		`{"type":"touch","action":"hover","x":1,"y":1,"screenWidth":400,"screenHeight":800}`,
		`{"type":"touch","action":"down","x":1,"y":1,"screenWidth":0,"screenHeight":800}`,
	} {
		if err := native.HandleControlMessage(ctx, []byte(message), 0); err == nil {
			t.Fatalf("expected error for %s", message)
		}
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
		"CoreDevice.output": []interface{}{
			map[string]interface{}{
				"bundleIdentifier": "com.example.demo",
				"path":             "/private/var/containers/Bundle/Application/X/Demo.app",
			},
		},
	})
	if err != nil || len(apps) != 1 || apps[0].BundleID != "com.example.demo" {
		t.Fatalf("parseNativeApps = %+v, %v", apps, err)
	}
	if got := bundleIDFromExecutablePath("file:///System/Library/DriverExtensions/com.apple.DriverKit-AppleBCMWLAN.dext/com.apple.DriverKit-AppleBCMWLAN"); got != "" {
		t.Fatalf("bundleIDFromExecutablePath(dext) = %q, want empty", got)
	}
	if got := normalizeNativePath("file:///Applications/Preferences.app/Preferences"); got != "/Applications/Preferences.app/Preferences" {
		t.Fatalf("normalizeNativePath = %q", got)
	}
	input := buildNativeListAppsInput()
	for _, key := range []string{
		"includeAppClips", "includeRemovableApps", "includeHiddenApps",
		"includeInternalApps", "includeDefaultApps", "requireContainerAccess",
		"includeAppGroupIdentifiers", "includeContainerPaths",
	} {
		if _, ok := input[key]; !ok {
			t.Errorf("listapps input missing %s", key)
		}
	}
	processes[0].Path = "file:///private/var/containers/Bundle/Application/X/Demo.app/Demo"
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
	// Real iOS 27 responses omit "active" on the primary panel and describe it
	// with primary + backlightState instead.
	realResp := map[string]interface{}{
		"CoreDevice.output": map[string]interface{}{
			"displays": []interface{}{
				map[string]interface{}{
					"primary":        true,
					"backlightState": "activeOn",
					"bounds":         []interface{}{[]interface{}{int64(0), int64(0)}, []interface{}{int64(1170), int64(2532)}},
					"pointScale":     int64(3),
				},
				map[string]interface{}{
					"external":       true,
					"backlightState": "off",
					"bounds":         []interface{}{[]interface{}{int64(0), int64(0)}, []interface{}{int64(0), int64(0)}},
					"pointScale":     int64(1),
				},
			},
		},
	}
	if w, h, err := parseNativeDisplaySize(realResp); err != nil || w != 390 || h != 844 {
		t.Fatalf("parseNativeDisplaySize(real) = %d,%d,%v, want 390,844", w, h, err)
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

type fakeXPCResponse struct {
	msg map[string]interface{}
	err error
}

type fakeNativeXPCConn struct {
	mu            sync.Mutex
	sent          []map[string]interface{}
	sendErrs      []error
	sideResponses []fakeXPCResponse
	mainResponses []fakeXPCResponse
	sideCalls     int
	mainCalls     int
	closeCalls    int
}

func (f *fakeNativeXPCConn) Send(data map[string]interface{}, _ ...uint32) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, data)
	if len(f.sendErrs) == 0 {
		return nil
	}
	err := f.sendErrs[0]
	f.sendErrs = f.sendErrs[1:]
	return err
}

func (f *fakeNativeXPCConn) pop(responses *[]fakeXPCResponse) (map[string]interface{}, error) {
	if len(*responses) == 0 {
		return nil, errors.New("unexpected xpc receive")
	}
	resp := (*responses)[0]
	*responses = (*responses)[1:]
	return resp.msg, resp.err
}

func (f *fakeNativeXPCConn) ReceiveOnServerClientStream() (map[string]interface{}, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.mainCalls++
	return f.pop(&f.mainResponses)
}

func (f *fakeNativeXPCConn) ReceiveOnClientServerStream() (map[string]interface{}, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sideCalls++
	return f.pop(&f.sideResponses)
}

func (f *fakeNativeXPCConn) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closeCalls++
	return nil
}

func nativeStreamStatus(status map[string]interface{}) map[string]interface{} {
	return map[string]interface{}{
		"CoreDevice.XPCMessageKey.sideChannelStatus": status,
	}
}

func TestNativeStreamAppsRequestAndParsing(t *testing.T) {
	sideChannel := uuid.New()
	req := buildNativeStreamAppsRequest("device-uuid", sideChannel)
	if req["CoreDevice.featureIdentifier"] != nativeFeatureStreamAppList {
		t.Fatalf("feature = %v", req["CoreDevice.featureIdentifier"])
	}
	if req["CoreDevice.CoreDeviceDDIProtocolVersion"] != int64(2) {
		t.Fatalf("protocol = %v, want 2", req["CoreDevice.CoreDeviceDDIProtocolVersion"])
	}
	if action, ok := req["CoreDevice.action"].(map[string]interface{}); !ok || len(action) != 0 {
		t.Fatalf("action = %v, want empty dictionary", req["CoreDevice.action"])
	}
	version, ok := req["CoreDevice.coreDeviceVersion"].(map[string]interface{})
	if !ok || version["stringValue"] != "629.3" {
		t.Fatalf("version = %v", req["CoreDevice.coreDeviceVersion"])
	}
	if _, ok := version["components"].([]interface{}); !ok {
		t.Fatalf("version components = %T", version["components"])
	}
	input, ok := req["CoreDevice.input"].(map[string]interface{})
	if !ok {
		t.Fatalf("input = %T", req["CoreDevice.input"])
	}
	actual, ok := input["actualInput"].(map[string]interface{})
	if !ok || actual["includeRemovableApps"] != true || actual["includeAppClips"] != false {
		t.Fatalf("actualInput = %v", input["actualInput"])
	}
	proxy, ok := input["streamProxy"].(map[string]interface{})
	if !ok {
		t.Fatalf("streamProxy = %T", input["streamProxy"])
	}
	if got, ok := proxy["sideChannel"].(uuid.UUID); !ok || got != sideChannel {
		t.Fatalf("sideChannel = %#v, want UUID %s", proxy["sideChannel"], sideChannel)
	}

	done, elements, err := parseNativeStreamStatus(nativeStreamStatus(map[string]interface{}{
		"pushing": map[string]interface{}{
			"elements": []interface{}{map[string]interface{}{"bundleIdentifier": "com.example.one"}},
		},
	}), sideChannel.String())
	if err != nil || done || len(elements) != 1 {
		t.Fatalf("pushing status = done %v elements %v err %v", done, elements, err)
	}
	done, elements, err = parseNativeStreamStatus(nativeStreamStatus(map[string]interface{}{
		"finishStreaming": map[string]interface{}{},
	}), sideChannel.String())
	if err != nil || !done || len(elements) != 0 {
		t.Fatalf("finish status = done %v elements %v err %v", done, elements, err)
	}
	done, _, err = parseNativeStreamStatus(map[string]interface{}{}, sideChannel.String())
	if err != nil || done {
		t.Fatalf("empty ack = done %v err %v", done, err)
	}
	mismatch := nativeStreamStatus(map[string]interface{}{"finishStreaming": map[string]interface{}{}})
	mismatch["XPCSideChannel.uniqueIdentifier"] = uuid.New().String()
	done, elements, err = parseNativeStreamStatus(mismatch, sideChannel.String())
	if err != nil || done || elements != nil {
		t.Fatalf("mismatched side channel = done %v elements %v err %v", done, elements, err)
	}
	matched := nativeStreamStatus(map[string]interface{}{"finishStreaming": map[string]interface{}{}})
	matched["XPCSideChannel.uniqueIdentifier"] = strings.ToUpper(sideChannel.String())
	done, _, err = parseNativeStreamStatus(matched, sideChannel.String())
	if err != nil || !done {
		t.Fatalf("case-folded side channel = done %v err %v", done, err)
	}
	for name, resp := range map[string]map[string]interface{}{
		"receivedError": nativeStreamStatus(map[string]interface{}{"receivedError": "denied"}),
		"deviceError":   {"CoreDevice.error": "unsupported"},
		"missingStatus": {"unexpected": "response"},
	} {
		if _, _, err := parseNativeStreamStatus(resp, sideChannel.String()); err == nil {
			t.Errorf("%s status should fail", name)
		}
	}
}

func TestNativeStreamAppsUsesSideChannel(t *testing.T) {
	fake := &fakeNativeXPCConn{
		sideResponses: []fakeXPCResponse{
			{msg: nativeStreamStatus(map[string]interface{}{
				"pushing": map[string]interface{}{
					"elements": []interface{}{
						map[string]interface{}{"bundleIdentifier": "com.example.one", "path": "/Applications/One.app"},
					},
				},
			})},
			{msg: map[string]interface{}{}},
			{msg: nativeStreamStatus(map[string]interface{}{
				"pushing": map[string]interface{}{
					"elements": []interface{}{
						map[string]interface{}{
							"applicationList": []interface{}{
								map[string]interface{}{"bundleIdentifier": "com.example.two", "path": "/Applications/Two.app"},
							},
						},
					},
				},
			})},
			{msg: nativeStreamStatus(map[string]interface{}{
				"finishStreaming": map[string]interface{}{},
			})},
		},
		mainResponses: []fakeXPCResponse{{err: errors.New("old listapps must not be called")}},
	}
	conn := &nativeCoreDeviceConn{conn: fake, deviceID: "device-uuid"}
	apps, err := conn.listApps()
	if err != nil {
		t.Fatalf("listApps: %v", err)
	}
	if len(apps) != 2 || apps[0].BundleID != "com.example.one" || apps[1].BundleID != "com.example.two" {
		t.Fatalf("apps = %+v", apps)
	}
	if fake.mainCalls != 0 {
		t.Fatalf("old listapps called %d times on successful stream", fake.mainCalls)
	}
	if len(fake.sent) != 1 || fake.sent[0]["CoreDevice.featureIdentifier"] != nativeFeatureStreamAppList {
		t.Fatalf("sent = %+v", fake.sent)
	}
	input := fake.sent[0]["CoreDevice.input"].(map[string]interface{})
	proxy := input["streamProxy"].(map[string]interface{})
	if _, ok := proxy["sideChannel"].(uuid.UUID); !ok {
		t.Fatalf("sideChannel type = %T, want UUID", proxy["sideChannel"])
	}
}

type blockingNativeXPCConn struct {
	mu         sync.Mutex
	sent       []map[string]interface{}
	closed     chan struct{}
	closeOnce  sync.Once
	closeCalls int
}

func newBlockingNativeXPCConn() *blockingNativeXPCConn {
	return &blockingNativeXPCConn{closed: make(chan struct{})}
}

func (f *blockingNativeXPCConn) Send(data map[string]interface{}, _ ...uint32) error {
	f.mu.Lock()
	f.sent = append(f.sent, data)
	f.mu.Unlock()
	return nil
}

func (f *blockingNativeXPCConn) ReceiveOnServerClientStream() (map[string]interface{}, error) {
	<-f.closed
	return nil, errors.New("connection closed")
}

func (f *blockingNativeXPCConn) ReceiveOnClientServerStream() (map[string]interface{}, error) {
	<-f.closed
	return nil, errors.New("connection closed")
}

func (f *blockingNativeXPCConn) Close() error {
	f.mu.Lock()
	f.closeCalls++
	f.mu.Unlock()
	f.closeOnce.Do(func() { close(f.closed) })
	return nil
}

func TestNativeStreamAppsFailuresFallBackToListApps(t *testing.T) {
	cases := []struct {
		name          string
		sendErrs      []error
		sideResponses []fakeXPCResponse
	}{
		{
			name:     "send failure",
			sendErrs: []error{errors.New("stream send failed")},
		},
		{
			name:          "stream receive failure",
			sideResponses: []fakeXPCResponse{{err: errors.New("stream closed")}},
		},
		{
			name: "received error status",
			sideResponses: []fakeXPCResponse{{msg: nativeStreamStatus(map[string]interface{}{
				"receivedError": "denied",
			})}},
		},
		{
			name: "device error",
			sideResponses: []fakeXPCResponse{{msg: map[string]interface{}{
				"CoreDevice.error": "unknown feature",
			}}},
		},
		{
			name: "malformed status",
			sideResponses: []fakeXPCResponse{{msg: map[string]interface{}{
				"unexpected": "response",
			}}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			streamFake := &fakeNativeXPCConn{
				sendErrs:      tc.sendErrs,
				sideResponses: tc.sideResponses,
			}
			legacyFake := &fakeNativeXPCConn{
				mainResponses: []fakeXPCResponse{{msg: map[string]interface{}{
					"CoreDevice.output": map[string]interface{}{
						"applicationList": []interface{}{
							map[string]interface{}{"bundleIdentifier": "com.example.old", "bundlePath": "/Applications/Old.app"},
						},
					},
				}}},
			}
			invalidations := 0
			reconnects := 0
			conn := &nativeCoreDeviceConn{
				conn:         streamFake,
				deviceID:     "device-uuid",
				open:         func() (nativeXPCConnection, error) { return legacyFake, nil },
				onInvalidate: func() { invalidations++ },
				onReconnect:  func() { reconnects++ },
			}
			apps, err := conn.listApps()
			if err != nil {
				t.Fatalf("listApps fallback: %v", err)
			}
			if len(apps) != 1 || apps[0].BundleID != "com.example.old" || apps[0].Path != "/Applications/Old.app" {
				t.Fatalf("apps = %+v", apps)
			}
			if len(streamFake.sent) != 1 || streamFake.sent[0]["CoreDevice.featureIdentifier"] != nativeFeatureStreamAppList {
				t.Fatalf("stream sent = %+v", streamFake.sent)
			}
			if streamFake.mainCalls != 0 || streamFake.closeCalls != 1 {
				t.Fatalf("stream mainCalls=%d closeCalls=%d, want 0 and 1", streamFake.mainCalls, streamFake.closeCalls)
			}
			if len(legacyFake.sent) != 1 || legacyFake.sent[0]["CoreDevice.featureIdentifier"] != nativeFeatureListApps {
				t.Fatalf("legacy sent = %+v, want listapps", legacyFake.sent)
			}
			if legacyFake.mainCalls != 1 || legacyFake.closeCalls != 0 {
				t.Fatalf("legacy mainCalls=%d closeCalls=%d, want 1 and 0", legacyFake.mainCalls, legacyFake.closeCalls)
			}
			if invalidations != 1 || reconnects != 1 {
				t.Fatalf("invalidations=%d reconnects=%d, want 1 each", invalidations, reconnects)
			}
		})
	}
}

func TestNativeCoreDeviceConnChecksRealRsdProviders(t *testing.T) {
	jsonRSD, err := ios.NewRsdPortProvider(strings.NewReader(`{"Services":{}}`))
	if err != nil {
		t.Fatalf("NewRsdPortProvider: %v", err)
	}
	providers := map[string]ios.RsdPortProvider{
		"handshake": ios.RsdHandshakeResponse{},
		"json":      jsonRSD,
	}
	for name, rsd := range providers {
		if _, err := newNativeCoreDeviceConn(ios.DeviceEntry{Rsd: rsd}, nativeAppServiceName); err == nil ||
			!strings.Contains(err.Error(), "does not advertise") {
			t.Fatalf("%s provider connection error = %v, want missing service", name, err)
		}
	}
}

func TestNativeStreamAppsTimeoutFallsBackToListApps(t *testing.T) {
	origTimeout := nativeAppListTimeout
	nativeAppListTimeout = 20 * time.Millisecond
	t.Cleanup(func() { nativeAppListTimeout = origTimeout })

	streamFake := newBlockingNativeXPCConn()
	legacyFake := &fakeNativeXPCConn{
		mainResponses: []fakeXPCResponse{{msg: map[string]interface{}{
			"CoreDevice.output": map[string]interface{}{
				"applicationList": []interface{}{
					map[string]interface{}{"bundleIdentifier": "com.example.old", "bundlePath": "/Applications/Old.app"},
				},
			},
		}}},
	}
	invalidations := 0
	reconnects := 0
	conn := &nativeCoreDeviceConn{
		conn:         streamFake,
		deviceID:     "device-uuid",
		open:         func() (nativeXPCConnection, error) { return legacyFake, nil },
		onInvalidate: func() { invalidations++ },
		onReconnect:  func() { reconnects++ },
	}
	start := time.Now()
	apps, err := conn.listApps()
	if err != nil {
		t.Fatalf("listApps after stream timeout: %v", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("timed out stream fallback returned after %v", elapsed)
	}
	if len(apps) != 1 || apps[0].BundleID != "com.example.old" {
		t.Fatalf("apps = %+v", apps)
	}
	streamFake.mu.Lock()
	streamSent := append([]map[string]interface{}(nil), streamFake.sent...)
	streamCloseCalls := streamFake.closeCalls
	streamFake.mu.Unlock()
	if len(streamSent) != 1 || streamSent[0]["CoreDevice.featureIdentifier"] != nativeFeatureStreamAppList {
		t.Fatalf("stream sent = %+v", streamSent)
	}
	if streamCloseCalls != 1 {
		t.Fatalf("stream closeCalls = %d, want 1", streamCloseCalls)
	}
	if len(legacyFake.sent) != 1 || legacyFake.sent[0]["CoreDevice.featureIdentifier"] != nativeFeatureListApps || legacyFake.mainCalls != 1 {
		t.Fatalf("legacy sent=%+v mainCalls=%d", legacyFake.sent, legacyFake.mainCalls)
	}
	if invalidations != 1 || reconnects != 1 {
		t.Fatalf("invalidations=%d reconnects=%d, want 1 each", invalidations, reconnects)
	}
}

func TestNativeStreamAppsFallbackTimesOut(t *testing.T) {
	origTimeout := nativeAppListTimeout
	nativeAppListTimeout = 20 * time.Millisecond
	t.Cleanup(func() { nativeAppListTimeout = origTimeout })

	streamFake := &fakeNativeXPCConn{
		sideResponses: []fakeXPCResponse{{err: errors.New("stream closed")}},
	}
	hang := newBlockingNativeXPCConn()
	invalidations := 0
	reconnects := 0
	conn := &nativeCoreDeviceConn{
		conn:         streamFake,
		deviceID:     "device-uuid",
		open:         func() (nativeXPCConnection, error) { return hang, nil },
		onInvalidate: func() { invalidations++ },
		onReconnect:  func() { reconnects++ },
	}
	start := time.Now()
	apps, err := conn.listApps()
	if err == nil || !strings.Contains(err.Error(), "deadline exceeded") {
		t.Fatalf("listApps = %+v, %v, want deadline exceeded", apps, err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("timed out fallback returned after %v", elapsed)
	}
	if streamFake.closeCalls != 1 {
		t.Fatalf("stream closeCalls = %d, want 1", streamFake.closeCalls)
	}
	hang.mu.Lock()
	fallbackSent := append([]map[string]interface{}(nil), hang.sent...)
	fallbackCloseCalls := hang.closeCalls
	hang.mu.Unlock()
	if len(fallbackSent) != 1 || fallbackSent[0]["CoreDevice.featureIdentifier"] != nativeFeatureListApps {
		t.Fatalf("fallback sent = %+v", fallbackSent)
	}
	if fallbackCloseCalls != 1 {
		t.Fatalf("fallback closeCalls = %d, want 1", fallbackCloseCalls)
	}
	if invalidations != 2 || reconnects != 1 {
		t.Fatalf("invalidations=%d reconnects=%d, want 2 and 1", invalidations, reconnects)
	}
}

func TestNativeListAppsLegacyUsesCurrentConnection(t *testing.T) {
	current := &fakeNativeXPCConn{
		mainResponses: []fakeXPCResponse{{msg: map[string]interface{}{
			"CoreDevice.output": map[string]interface{}{
				"apps": []interface{}{
					map[string]interface{}{"bundleIdentifier": "com.example.current", "path": "/Applications/Current.app"},
				},
			},
		}}},
	}
	openCalls := 0
	conn := &nativeCoreDeviceConn{
		conn:     current,
		deviceID: "device-uuid",
		open: func() (nativeXPCConnection, error) {
			openCalls++
			return nil, errors.New("reconnect must not run")
		},
	}
	apps, err := conn.listAppsLegacy()
	if err != nil {
		t.Fatalf("listAppsLegacy: %v", err)
	}
	if len(apps) != 1 || apps[0].BundleID != "com.example.current" {
		t.Fatalf("apps = %+v", apps)
	}
	if openCalls != 0 || len(current.sent) != 1 || current.sent[0]["CoreDevice.featureIdentifier"] != nativeFeatureListApps {
		t.Fatalf("openCalls=%d sent=%+v", openCalls, current.sent)
	}
	if current.mainCalls != 1 || current.closeCalls != 0 {
		t.Fatalf("mainCalls=%d closeCalls=%d", current.mainCalls, current.closeCalls)
	}
}

func TestParseNativeAppsSharedFields(t *testing.T) {
	raw := []interface{}{
		map[string]interface{}{"bundleIdentifier": "com.example.one", "path": "/Applications/One.app"},
		map[string]interface{}{"CFBundleIdentifier": "com.example.two", "bundlePath": "/Applications/Two.app"},
	}
	for _, key := range []string{"apps", "applicationList", "applications"} {
		apps, err := parseNativeApps(map[string]interface{}{
			"CoreDevice.output": map[string]interface{}{key: raw},
		})
		if err != nil || len(apps) != 2 {
			t.Fatalf("parseNativeApps(%s) = %+v, %v", key, apps, err)
		}
		apps, err = parseNativeApps(map[string]interface{}{key: raw})
		if err != nil || len(apps) != 2 {
			t.Fatalf("parseNativeApps top-level %s = %+v, %v", key, apps, err)
		}
	}
	nested := parseNativeAppEntries([]interface{}{
		map[string]interface{}{"applicationList": raw},
	})
	if len(nested) != 2 || nested[0].BundleID != "com.example.one" || nested[1].Path != "/Applications/Two.app" {
		t.Fatalf("nested entries = %+v", nested)
	}
}
