package android

import (
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/uiautodev/uiautodev/webserver/device/internal/core"
)

var fakeSerialSeq atomic.Int64

type fakeAndroidShell struct {
	uid    string
	su     string
	uidErr error
	suErr  error

	// explicitShellOnly mimics the AOSP su that rejects `su 2000 -c` and
	// needs `su 2000 sh -c`.
	explicitShellOnly bool
	// probeFails makes both su probes unusable.
	probeFails bool
	// optionProbeErr makes the first su probe fail like a timeout.
	optionProbeErr error

	serial   string
	handle   func(command string) (string, error)
	calls    []string
	readData []byte
}

func (f *fakeAndroidShell) newDevice() *AndroidDevice {
	if f.serial == "" {
		f.serial = fmt.Sprintf("test-%d", fakeSerialSeq.Add(1))
	}
	d := &AndroidDevice{serial: f.serial}
	d.shellRunner = func(command string, _ int64) (string, error) {
		f.calls = append(f.calls, command)
		switch command {
		case "id -u; command -v su 2>/dev/null":
			if f.uidErr != nil {
				return "", f.uidErr
			}
			if f.suErr != nil {
				return "", f.suErr
			}
			return f.uid + f.su, nil
		case `su 2000 -c 'id -u'`:
			if f.optionProbeErr != nil {
				return "", f.optionProbeErr
			}
			if f.probeFails || f.explicitShellOnly {
				return "/system/bin/sh: -c: not found\n", nil
			}
			return shellUserID + "\n", nil
		case `su 2000 sh -c 'id -u'`:
			if f.probeFails {
				return "su: failed\n", nil
			}
			return shellUserID + "\n", nil
		}
		if f.handle != nil {
			return f.handle(command)
		}
		return "", nil
	}
	d.fileSizeFn = func(string) (uint32, error) {
		return 0, errors.New("not found")
	}
	d.pushFileFn = func(string, []byte, uint32) error {
		return nil
	}
	d.readFileFn = func(string) ([]byte, error) {
		return f.readData, nil
	}
	return d
}

func (f *fakeAndroidShell) appCalls() []string {
	var calls []string
	for _, call := range f.calls {
		if strings.Contains(call, "app_process") {
			calls = append(calls, call)
		}
	}
	return calls
}

func TestClipboardShellUserStyle(t *testing.T) {
	suProbe := "id -u; command -v su 2>/dev/null"
	tests := []struct {
		name              string
		uid               string
		su                string
		uidErr            error
		suErr             error
		explicitShellOnly bool
		optionProbeErr    error
		probeFails        bool
		want              shellUserStyle
		wantCalls         []string
	}{
		{
			name:      "ordinary shell skips su probe",
			uid:       "2000\n",
			want:      shellUserDisabled,
			wantCalls: []string{suProbe},
		},
		{
			name:      "root with su option",
			uid:       "0\n",
			su:        "/system/bin/su\n",
			want:      shellUserOption,
			wantCalls: []string{suProbe, `su 2000 -c 'id -u'`},
		},
		{
			name:              "root with AOSP style su",
			uid:               "0\n",
			su:                "/system/bin/su\n",
			explicitShellOnly: true,
			want:              shellUserExplicitShell,
			wantCalls:         []string{suProbe, `su 2000 -c 'id -u'`, `su 2000 sh -c 'id -u'`},
		},
		{
			name:      "root without su falls back",
			uid:       "0\n",
			su:        "",
			want:      shellUserDisabled,
			wantCalls: []string{suProbe},
		},
		{
			name:      "root when su probe fails falls back",
			uid:       "0\n",
			su:        "/system/bin/su\n",
			suErr:     errors.New("adb timeout"),
			want:      shellUserDisabled,
			wantCalls: []string{suProbe},
		},
		{
			name:           "root with option probe timeout skips explicit shell",
			uid:            "0\n",
			su:             "/system/bin/su\n",
			optionProbeErr: errors.New("context deadline exceeded"),
			want:           shellUserDisabled,
			wantCalls:      []string{suProbe, `su 2000 -c 'id -u'`},
		},
		{
			name:       "root with unusable su falls back",
			uid:        "0\n",
			su:         "/system/bin/su\n",
			probeFails: true,
			want:       shellUserDisabled,
			wantCalls:  []string{suProbe, `su 2000 -c 'id -u'`, `su 2000 sh -c 'id -u'`},
		},
		{
			name:      "uid probe error falls back",
			uidErr:    errors.New("adb offline"),
			want:      shellUserDisabled,
			wantCalls: []string{suProbe},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &fakeAndroidShell{
				uid:               tt.uid,
				su:                tt.su,
				uidErr:            tt.uidErr,
				suErr:             tt.suErr,
				explicitShellOnly: tt.explicitShellOnly,
				optionProbeErr:    tt.optionProbeErr,
				probeFails:        tt.probeFails,
			}
			t.Cleanup(clearShellUserStyleCache)
			d := f.newDevice()

			assert.Equal(t, tt.want, d.clipboardShellUserStyle())
			assert.Equal(t, tt.wantCalls, f.calls)

			// The probe result is cached per serial across device instances.
			assert.Equal(t, tt.want, d.clipboardShellUserStyle())
			assert.Equal(t, tt.want, f.newDevice().clipboardShellUserStyle())
			assert.Equal(t, tt.wantCalls, f.calls)
		})
	}
}

func TestClipboardShellUserStyleProbesOncePerSerial(t *testing.T) {
	t.Cleanup(clearShellUserStyleCache)
	const serial = "concurrent-probe-test"
	var calls atomic.Int64
	runner := func(command string, _ int64) (string, error) {
		calls.Add(1)
		switch command {
		case "id -u; command -v su 2>/dev/null":
			return "0\n/system/bin/su\n", nil
		case `su 2000 -c 'id -u'`:
			return "2000\n", nil
		}
		return "", nil
	}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d := &AndroidDevice{serial: serial, shellRunner: runner}
			if got := d.clipboardShellUserStyle(); got != shellUserOption {
				t.Errorf("clipboardShellUserStyle() = %v, want %v", got, shellUserOption)
			}
		}()
	}
	wg.Wait()
	assert.Equal(t, int64(2), calls.Load())
}

func TestClearShellUserStyleCache(t *testing.T) {
	t.Cleanup(clearShellUserStyleCache)
	f := &fakeAndroidShell{uid: "0\n", su: "/system/bin/su\n"}
	d := f.newDevice()
	assert.Equal(t, shellUserOption, d.clipboardShellUserStyle())
	assert.Len(t, f.calls, 2)

	clearShellUserStyleCache()
	d = f.newDevice()
	assert.Equal(t, shellUserOption, d.clipboardShellUserStyle())
	assert.Len(t, f.calls, 4)
}

func TestShellUserCommand(t *testing.T) {
	assert.Equal(t, `su 2000 -c 'echo hello'`, shellUserCommand(shellUserOption, "echo hello"))
	assert.Equal(t, `su 2000 sh -c 'echo hello'`, shellUserCommand(shellUserExplicitShell, "echo hello"))
	assert.Equal(t, "echo hello", shellUserCommand(shellUserDisabled, "echo hello"))
	assert.Equal(t, `su 2000 -c 'echo '\''a b'\'`, shellUserCommand(shellUserOption, "echo 'a b'"))
	assert.Equal(t, `su 2000 sh -c 'echo '\''a b'\'`, shellUserCommand(shellUserExplicitShell, "echo 'a b'"))
}

func TestRunShellAsShellUser(t *testing.T) {
	f := &fakeAndroidShell{uid: "0\n", su: "/system/bin/su\n"}
	d := f.newDevice()

	_, err := d.runShellAsShellUser("echo hi", 5000)
	require.NoError(t, err)
	assert.Equal(t, []string{
		"id -u; command -v su 2>/dev/null",
		`su 2000 -c 'id -u'`,
		`su 2000 -c 'echo hi'`,
	}, f.calls)

	explicit := &fakeAndroidShell{uid: "0\n", su: "/system/bin/su\n", explicitShellOnly: true}
	d = explicit.newDevice()
	_, err = d.runShellAsShellUser("echo hi", 5000)
	require.NoError(t, err)
	assert.Equal(t, `su 2000 sh -c 'echo hi'`, explicit.calls[len(explicit.calls)-1])
}

func TestClipboardRootShellUsesShellUser(t *testing.T) {
	f := &fakeAndroidShell{uid: "0\n", su: "/system/bin/su\n"}
	f.handle = func(command string) (string, error) {
		switch {
		case strings.Contains(command, "-readClipboard"):
			return "hello\n", nil
		case strings.Contains(command, "-writeClipboard"):
			return "", nil
		case strings.Contains(command, "-keyboard"):
			return "Copy text:true\n", nil
		}
		return "", nil
	}
	d := f.newDevice()

	content, err := d.ReadClipboard()
	require.NoError(t, err)
	assert.Equal(t, core.ClipboardKindText, content.Kind)
	assert.Equal(t, "hello", content.Text)

	require.NoError(t, d.WriteClipboard(core.ClipboardContent{Kind: core.ClipboardKindText, Text: "你好"}))
	require.NoError(t, d.InputText("你好 世界"))

	probeCalls := 0
	for _, call := range f.calls {
		if call == "id -u; command -v su 2>/dev/null" {
			probeCalls++
		}
	}
	assert.Equal(t, 1, probeCalls)

	appCalls := f.appCalls()
	require.Len(t, appCalls, 3)
	for _, call := range appCalls {
		assert.True(t, strings.HasPrefix(call, "su 2000 -c "), call)
	}
	assert.Contains(t, appCalls[0], "-readClipboard")
	assert.Contains(t, appCalls[1], "-writeClipboard")
	assert.Contains(t, appCalls[2], "-keyboard")
	assert.Contains(t, appCalls[2], "你好")
}

func TestClipboardOrdinaryDeviceKeepsOriginalCommand(t *testing.T) {
	f := &fakeAndroidShell{uid: "2000\n"}
	f.handle = func(command string) (string, error) {
		switch {
		case strings.Contains(command, "-readClipboard"):
			return "hello\n", nil
		case strings.Contains(command, "-keyboard"):
			return "Copy text:true\n", nil
		}
		return "", nil
	}
	d := f.newDevice()

	content, err := d.ReadClipboard()
	require.NoError(t, err)
	assert.Equal(t, "hello", content.Text)
	require.NoError(t, d.WriteClipboard(core.ClipboardContent{Kind: core.ClipboardKindText, Text: "hi"}))
	require.NoError(t, d.InputText("你好"))

	for _, call := range f.calls {
		assert.NotContains(t, call, "su 2000", call)
	}
	appCalls := f.appCalls()
	require.Len(t, appCalls, 3)
	for _, call := range appCalls {
		assert.True(t, strings.HasPrefix(call, "app_process "), call)
	}
	assert.Equal(t, []string{"id -u; command -v su 2>/dev/null"}, f.calls[:1])
}

func TestClipboardRootShellWithoutSuFallsBack(t *testing.T) {
	f := &fakeAndroidShell{uid: "0\n", su: ""}
	f.handle = func(command string) (string, error) {
		if strings.Contains(command, "-readClipboard") {
			return "hello\n", nil
		}
		return "", nil
	}
	d := f.newDevice()

	content, err := d.ReadClipboard()
	require.NoError(t, err)
	assert.Equal(t, "hello", content.Text)

	appCalls := f.appCalls()
	require.Len(t, appCalls, 1)
	assert.True(t, strings.HasPrefix(appCalls[0], "app_process "), appCalls[0])
	assert.NotContains(t, appCalls[0], "su 2000")
	assert.Equal(t, []string{"id -u; command -v su 2>/dev/null"}, f.calls[:1])
}

func TestClipboardReadImageRootShellKeepsContentUID(t *testing.T) {
	f := &fakeAndroidShell{uid: "0\n", su: "/system/bin/su\n", readData: []byte("pngdata")}
	f.handle = func(command string) (string, error) {
		switch {
		case strings.Contains(command, "-readClipboard"):
			return "null\n", nil
		case strings.Contains(command, "clipboard.Main -getClip"):
			return "uri:content://media/external/images/media/42\nmime:image/png\n", nil
		}
		return "", nil
	}
	d := f.newDevice()

	content, err := d.ReadClipboard()
	require.NoError(t, err)
	assert.Equal(t, core.ClipboardKindImage, content.Kind)
	require.NotNil(t, content.Image)
	assert.Equal(t, "image/png", content.Image.Mime)
	assert.Equal(t, base64.StdEncoding.EncodeToString([]byte("pngdata")), content.Image.Data)

	var helperCalls, contentReadCalls, yadbCalls []string
	for _, call := range f.calls {
		switch {
		case strings.Contains(call, "clipboard.Main -getClip"):
			helperCalls = append(helperCalls, call)
		case strings.HasPrefix(call, "content read "):
			contentReadCalls = append(contentReadCalls, call)
		case strings.Contains(call, "-readClipboard"):
			yadbCalls = append(yadbCalls, call)
		}
	}
	require.Len(t, helperCalls, 1)
	assert.True(t, strings.HasPrefix(helperCalls[0], "su 2000 -c "), helperCalls[0])
	require.Len(t, yadbCalls, 1)
	assert.True(t, strings.HasPrefix(yadbCalls[0], "su 2000 -c "), yadbCalls[0])
	require.Len(t, contentReadCalls, 1)
	assert.False(t, strings.HasPrefix(contentReadCalls[0], "su "), contentReadCalls[0])
	assert.True(t, strings.HasPrefix(contentReadCalls[0], "content read --uri content://media/external/images/media/42 > "), contentReadCalls[0])
}

func TestClipboardWriteImageRootShellKeepsContentUID(t *testing.T) {
	f := &fakeAndroidShell{uid: "0\n", su: "/system/bin/su\n"}
	f.handle = func(command string) (string, error) {
		switch {
		case command == "getprop ro.build.version.sdk":
			return "34\n", nil
		case strings.Contains(command, "content query "):
			return "Row: 0 _id=42, _display_name=clip.png\n", nil
		case strings.Contains(command, "clipboard.Main -setClipUri"):
			return "setClipUri success\n", nil
		}
		return "", nil
	}
	d := f.newDevice()

	content := core.ClipboardContent{
		Kind: core.ClipboardKindImage,
		Image: &core.ClipboardImage{
			Mime: "image/png",
			Data: base64.StdEncoding.EncodeToString([]byte("pngdata")),
		},
	}
	require.NoError(t, d.WriteClipboard(content))

	var helperCalls, contentCalls []string
	for _, call := range f.calls {
		switch {
		case strings.Contains(call, "clipboard.Main -setClipUri"):
			helperCalls = append(helperCalls, call)
		case strings.HasPrefix(call, "content "):
			contentCalls = append(contentCalls, call)
		}
	}
	require.Len(t, helperCalls, 1)
	assert.True(t, strings.HasPrefix(helperCalls[0], "su 2000 -c "), helperCalls[0])
	assert.Contains(t, helperCalls[0], "-setClipUri content://media/external/images/media/42 image/png")

	require.NotEmpty(t, contentCalls)
	for _, call := range contentCalls {
		assert.False(t, strings.HasPrefix(call, "su "), call)
	}
	joined := strings.Join(contentCalls, "\n")
	assert.Contains(t, joined, "content delete ")
	assert.Contains(t, joined, "content insert ")
	assert.Contains(t, joined, "content query ")
	assert.Contains(t, joined, "content write --uri content://media/external/images/media/42 < ")

	assert.Contains(t, f.calls, "getprop ro.build.version.sdk")
}

func TestNonClipboardYadbKeepsOriginalUID(t *testing.T) {
	f := &fakeAndroidShell{uid: "0\n", su: "/system/bin/su\n"}
	d := f.newDevice()

	_, err := d.runYadb([]string{"-layout", "/data/local/tmp/layout.xml"}, 5000)
	require.NoError(t, err)
	require.NoError(t, d.clearTextByYadb())

	appCalls := f.appCalls()
	require.Len(t, appCalls, 2)
	for _, call := range appCalls {
		assert.True(t, strings.HasPrefix(call, "app_process "), call)
		assert.NotContains(t, call, "su 2000")
	}
	assert.Contains(t, appCalls[0], "-layout")
	assert.Contains(t, appCalls[1], "-keyboardClear")
}
