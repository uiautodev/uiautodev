package android

import (
	"bytes"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/uiautodev/uiautodev/webserver/device/internal/core"
)

func TestA11yHelperEmbedded(t *testing.T) {
	if a11yHelperVersion == "" {
		t.Fatal("a11yHelperVersion should not be empty")
	}
	if len(a11yHelperJar) < 2 {
		t.Fatalf("a11yHelperJar too small: %d bytes", len(a11yHelperJar))
	}
	// d8 produces a zip archive containing classes.dex.
	if !bytes.HasPrefix(a11yHelperJar, []byte("PK")) {
		t.Fatalf("a11yHelperJar does not look like a dex archive, got prefix %q", a11yHelperJar[:2])
	}
	if !strings.Contains(a11yHelperRemotePath, a11yHelperVersion) {
		t.Fatalf("a11yHelperRemotePath %q does not embed version %q", a11yHelperRemotePath, a11yHelperVersion)
	}
}

func TestDumpPageXMLByBackend(t *testing.T) {
	tests := []struct {
		name      string
		backend   core.UITreeBackend
		results   map[string]stubResult
		want      string
		wantCalls []string
		wantErr   bool
	}{
		{
			name:    "default prefers a11y",
			backend: "",
			results: map[string]stubResult{
				"a11y": {data: "<hierarchy a11y/>"},
			},
			want:      "<hierarchy a11y/>",
			wantCalls: []string{"a11y"},
		},
		{
			name:    "default falls back to the multi-window dump when a11y fails",
			backend: "",
			results: map[string]stubResult{
				"a11y":        {err: errors.New("helper down")},
				"uiautomator": {data: "<hierarchy uia/>"},
			},
			want:      "<hierarchy uia/>",
			wantCalls: []string{"a11y", "uiautomator"},
		},
		{
			name:    "empty a11y output falls through to yadb after uiautomator",
			backend: "",
			results: map[string]stubResult{
				"uiautomator": {err: errors.New("uiautomator down")},
				"yadb":        {data: "<hierarchy yadb/>"},
			},
			want:      "<hierarchy yadb/>",
			wantCalls: []string{"a11y", "uiautomator", "yadb"},
		},
		{
			name:    "default falls back to uiautomator2 last",
			backend: "",
			results: map[string]stubResult{
				"a11y":         {err: errors.New("helper down")},
				"uiautomator":  {err: errors.New("uiautomator down")},
				"yadb":         {err: errors.New("yadb down")},
				"uiautomator2": {data: "<hierarchy u2/>"},
			},
			want:      "<hierarchy u2/>",
			wantCalls: []string{"a11y", "uiautomator", "yadb", "uiautomator2"},
		},
		{
			name:    "explicit a11y keeps the full fallback chain",
			backend: core.UITreeBackendA11y,
			results: map[string]stubResult{
				"a11y":        {err: errors.New("helper down")},
				"uiautomator": {data: "<hierarchy uia/>"},
			},
			want:      "<hierarchy uia/>",
			wantCalls: []string{"a11y", "uiautomator"},
		},
		{
			name:    "explicit yadb skips a11y",
			backend: core.UITreeBackendYadb,
			results: map[string]stubResult{
				"yadb": {data: "<hierarchy yadb/>"},
			},
			want:      "<hierarchy yadb/>",
			wantCalls: []string{"yadb"},
		},
		{
			name:    "explicit uiautomator skips a11y and yadb",
			backend: core.UITreeBackendUiautomator,
			results: map[string]stubResult{
				"uiautomator": {data: "<hierarchy uia/>"},
			},
			want:      "<hierarchy uia/>",
			wantCalls: []string{"uiautomator"},
		},
		{
			name:    "all backends failing returns an error",
			backend: "",
			results: map[string]stubResult{
				"a11y":         {err: errors.New("helper down")},
				"uiautomator":  {err: errors.New("uiautomator down")},
				"yadb":         {err: errors.New("yadb down")},
				"uiautomator2": {err: errors.New("u2 down")},
			},
			wantCalls: []string{"a11y", "uiautomator", "yadb", "uiautomator2"},
			wantErr:   true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var calls []string
			stub := func(name string) func() ([]byte, error) {
				return func() ([]byte, error) {
					calls = append(calls, name)
					result := tt.results[name]
					if result.err != nil {
						return nil, result.err
					}
					if result.data == "" {
						return nil, nil
					}
					return []byte(result.data), nil
				}
			}

			got, err := dumpPageXMLByBackend(
				tt.backend,
				stub("a11y"),
				stub("yadb"),
				stub("uiautomator"),
				stub("uiautomator2"),
			)
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected an error")
				}
			} else if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if string(got) != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
			if !equalStringSlices(calls, tt.wantCalls) {
				t.Fatalf("calls = %v, want %v", calls, tt.wantCalls)
			}
		})
	}
}

type stubResult struct {
	data string
	err  error
}

func TestReadA11yDump(t *testing.T) {
	client, server := net.Pipe()
	defer server.Close()
	go func() {
		_, _ = io.WriteString(server, `<?xml version="1.0"?><hierarchy width="1080" height="1920"><node/></hierarchy>`)
		_ = server.Close()
	}()

	got, err := readA11yDump(client, time.Second)
	if err != nil {
		t.Fatalf("readA11yDump failed: %v", err)
	}
	if !bytes.Contains(got, []byte("<hierarchy")) {
		t.Fatalf("unexpected dump: %q", got)
	}
}

func TestReadA11yDumpTimeout(t *testing.T) {
	client, server := net.Pipe()
	// Keep the server side open without writing so the read has to time out.
	defer server.Close()

	start := time.Now()
	_, err := readA11yDump(client, 50*time.Millisecond)
	if err == nil {
		t.Fatal("expected a timeout error")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("timeout took too long: %s", elapsed)
	}
}

func TestReadA11yDumpRejectsInvalidOutput(t *testing.T) {
	client, server := net.Pipe()
	defer server.Close()
	go func() {
		_, _ = io.WriteString(server, "ERROR: accessibility unavailable")
		_ = server.Close()
	}()

	if _, err := readA11yDump(client, time.Second); err == nil {
		t.Fatal("expected an error for a non-hierarchy response")
	}
}

func TestReadA11yDumpRejectsEmptyHierarchy(t *testing.T) {
	client, server := net.Pipe()
	defer server.Close()
	go func() {
		_, _ = io.WriteString(server, `<?xml version="1.0"?><hierarchy width="1080" height="1920"></hierarchy>`)
		_ = server.Close()
	}()

	if _, err := readA11yDump(client, time.Second); err == nil {
		t.Fatal("expected an error for a hierarchy without window nodes")
	}
}

func TestGetPageXMLByA11yHonorsBackoff(t *testing.T) {
	const serial = "a11y-backoff-test"
	setA11yBackoff(serial, time.Now().Add(time.Minute))
	t.Cleanup(func() { clearA11yBackoff(serial) })
	d := &AndroidDevice{serial: serial}

	start := time.Now()
	if _, err := d.getPageXMLByA11y(); err == nil {
		t.Fatal("expected the backoff error")
	}
	if elapsed := time.Since(start); elapsed > 200*time.Millisecond {
		t.Fatalf("backoff should return immediately, took %s", elapsed)
	}
}

// sampleA11yXML mirrors the helper output: one node per window followed by the
// window's accessibility tree.
const sampleA11yXML = `<?xml version='1.0' encoding='utf-8' standalone='yes' ?>
<hierarchy rotation="0" width="1080" height="2400">
  <node index="0" window-id="1" window-type="system" window-layer="1" visible-to-user="true" bounds="[0,0][1080,80]">
    <node index="0" text="12:00" resource-id="com.android.systemui:id/clock" class="android.widget.TextView" package="com.android.systemui" content-desc="" visible-to-user="true" bounds="[20,20][120,60]"/>
  </node>
  <node index="1" window-id="2" window-type="application" window-layer="2" active="true" focused="true" visible-to-user="true" bounds="[0,80][1080,2400]">
    <node index="0" text="" resource-id="" class="android.widget.FrameLayout" package="com.example" content-desc="" visible-to-user="true" bounds="[0,80][1080,2400]">
      <node index="0" text="Hello" resource-id="com.example:id/title" class="android.widget.TextView" package="com.example" content-desc="greeting" visible-to-user="true" bounds="[40,120][400,180]"/>
    </node>
  </node>
</hierarchy>`

func TestParseA11yXML(t *testing.T) {
	root, err := core.ParseUIXML(sampleA11yXML)
	if err != nil {
		t.Fatalf("ParseUIXML failed: %v", err)
	}
	if root.Rect.Width != 1080 || root.Rect.Height != 2400 {
		t.Fatalf("unexpected root size: %dx%d", root.Rect.Width, root.Rect.Height)
	}
	if len(root.Children) != 2 {
		t.Fatalf("expected 2 merged windows, got %d", len(root.Children))
	}
	if got := root.Children[1].Props["window-type"]; got != "application" {
		t.Fatalf("unexpected window type: %q", got)
	}
	if got := root.Children[0].Props["window-layer"]; got != "1" {
		t.Fatalf("unexpected window layer: %q", got)
	}

	// Every window is reachable, including the non-focused system window.
	matched, err := core.FindNodesByXPathInTree(root, "//*[@resource-id='com.android.systemui:id/clock']")
	if err != nil {
		t.Fatalf("FindNodesByXPathInTree failed: %v", err)
	}
	if len(matched) != 1 {
		t.Fatalf("expected 1 clock node, got %d", len(matched))
	}
	if got := matched[0].Props["visible-to-user"]; got != "true" {
		t.Fatalf("visible-to-user was not preserved: %q", got)
	}
}

func equalStringSlices(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
