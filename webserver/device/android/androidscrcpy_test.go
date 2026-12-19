package android

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

type stateResult struct {
	state string
	err   error
}

// stateSequence returns a state getter that yields the given results in order
// and keeps returning the last one.
func stateSequence(results []stateResult) func(context.Context) (string, error) {
	index := 0
	return func(context.Context) (string, error) {
		if index >= len(results) {
			index = len(results) - 1
		}
		result := results[index]
		index++
		return result.state, result.err
	}
}

// noWait fakes the pause between checks so the table stays fast.
func noWait(context.Context, time.Duration) error { return nil }

func TestWaitUntilDeviceReady(t *testing.T) {
	always := func(result stateResult, n int) []stateResult {
		results := make([]stateResult, n)
		for i := range results {
			results[i] = result
		}
		return results
	}
	tests := []struct {
		name          string
		results       []stateResult
		wantErr       string
		wantReconnect int
		wantChecks    int
	}{
		{
			name:       "ready on first check",
			results:    []stateResult{{state: "device"}},
			wantChecks: 1,
		},
		{
			name: "recovers after a reconnect",
			results: []stateResult{
				{state: "offline"},
				{state: "device"},
			},
			wantReconnect: 1,
			wantChecks:    2,
		},
		{
			// Four checks were not enough for a USB transport that is still
			// re-enumerating; the check now keeps polling until the budget ends.
			name:          "polls past the old four attempt window",
			results:       append(always(stateResult{state: "offline"}, 10), stateResult{state: "device"}),
			wantReconnect: 1,
			wantChecks:    11,
		},
		{
			name:          "reconnects only once",
			results:       always(stateResult{state: "offline"}, 6),
			wantErr:       "device is offline",
			wantReconnect: 1,
			wantChecks:    6,
		},
		{
			name:          "keeps the adb error",
			results:       always(stateResult{err: errors.New("adb server FAIL: device busy")}, 6),
			wantErr:       "adb server FAIL: device busy",
			wantReconnect: 1,
			wantChecks:    6,
		},
		{
			name:          "a timed out state check does not reconnect",
			results:       always(stateResult{err: fmt.Errorf("adb host query: %w", context.DeadlineExceeded)}, 6),
			wantErr:       "adb host query",
			wantReconnect: 0,
			wantChecks:    6,
		},
		{
			name:          "an unplugged device does not reconnect",
			results:       always(stateResult{err: errors.New("adb server FAIL: device 'abc' not found")}, 6),
			wantErr:       "not found",
			wantReconnect: 0,
			wantChecks:    6,
		},
		{
			name:          "unauthorized still reconnects",
			results:       always(stateResult{state: "unauthorized"}, 6),
			wantErr:       "device is unauthorized",
			wantReconnect: 1,
			wantChecks:    6,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			reconnects := 0
			checks := 0
			state := stateSequence(test.results)
			// End the loop after the expected number of checks, exactly like the
			// real timer would once the recovery budget is out.
			wait := func(context.Context, time.Duration) error {
				if checks >= test.wantChecks {
					return context.DeadlineExceeded
				}
				return nil
			}
			err := waitUntilDeviceReady(
				context.Background(),
				"serial-1",
				func(ctx context.Context) (string, error) {
					checks++
					return state(ctx)
				},
				func(context.Context) error {
					reconnects++
					return nil
				},
				wait,
			)
			if test.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
			} else if err == nil || !strings.Contains(err.Error(), test.wantErr) {
				t.Fatalf("error %v does not contain %q", err, test.wantErr)
			}
			if reconnects != test.wantReconnect {
				t.Fatalf("reconnects = %d, want %d", reconnects, test.wantReconnect)
			}
			if checks != test.wantChecks {
				t.Fatalf("checks = %d, want %d", checks, test.wantChecks)
			}
		})
	}
}

func TestWaitUntilDeviceReadyReportsSerial(t *testing.T) {
	err := waitUntilDeviceReady(
		context.Background(),
		"abc",
		func(context.Context) (string, error) { return "", errors.New("boom") },
		nil,
		func(context.Context, time.Duration) error { return context.DeadlineExceeded },
	)
	if err == nil || !strings.Contains(err.Error(), "abc") {
		t.Fatalf("error %v does not name the device", err)
	}
}

// A reconnect that itself fails must be visible: it used to be logged at debug
// level only, so the final error said nothing about the recovery attempt.
func TestWaitUntilDeviceReadyReportsReconnectError(t *testing.T) {
	err := waitUntilDeviceReady(
		context.Background(),
		"serial-1",
		func(context.Context) (string, error) { return "offline", nil },
		func(context.Context) error { return errors.New("adb server is busy") },
		func(context.Context, time.Duration) error { return context.DeadlineExceeded },
	)
	if err == nil {
		t.Fatal("expected an error")
	}
	if !strings.Contains(err.Error(), "offline") || !strings.Contains(err.Error(), "adb server is busy") {
		t.Fatalf("error %v does not explain both the state and the failed reconnect", err)
	}
}

// Closing the tab cancels the request context; the pending recovery must stop
// instead of finishing a reconnect nobody is waiting for.
func TestWaitUntilDeviceReadyStopsWhenContextIsCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	reconnects := 0
	checks := 0
	err := waitUntilDeviceReady(
		ctx,
		"serial-1",
		func(context.Context) (string, error) {
			checks++
			cancel()
			return "offline", nil
		},
		func(context.Context) error {
			reconnects++
			return nil
		},
		noWait,
	)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
	if checks != 1 {
		t.Fatalf("checks = %d, want 1", checks)
	}
	if reconnects != 0 {
		t.Fatalf("reconnects = %d, want 0", reconnects)
	}
}

func TestWaitForRetryHonoursContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := waitForRetry(ctx, time.Minute); !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
	if err := waitForRetry(context.Background(), time.Millisecond); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestDeviceStateNeedsReconnect(t *testing.T) {
	tests := []struct {
		name  string
		state string
		err   error
		want  bool
	}{
		{name: "offline", state: "offline", want: true},
		{name: "unauthorized", state: "unauthorized", want: true},
		{name: "already usable", state: "device", want: false},
		{name: "unknown state", state: "booting", want: false},
		{name: "unknown adb failure", err: errors.New("adb server FAIL: transport error"), want: true},
		{name: "deadline", err: context.DeadlineExceeded, want: false},
		{name: "wrapped deadline", err: fmt.Errorf("query: %w", context.DeadlineExceeded), want: false},
		{name: "not found", err: errors.New("adb server FAIL: device 'x' not found"), want: false},
		{name: "no permissions", err: errors.New("adb server FAIL: no permissions"), want: false},
		{name: "still connecting", err: errors.New("adb server FAIL: device still connecting"), want: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := deviceStateNeedsReconnect(test.state, test.err); got != test.want {
				t.Fatalf("deviceStateNeedsReconnect(%q, %v) = %v, want %v", test.state, test.err, got, test.want)
			}
		})
	}
}

func TestDeviceStateUsable(t *testing.T) {
	usable := map[string]bool{
		"device":       true,
		"online":       true,
		"offline":      false,
		"unauthorized": false,
		"":             false,
	}
	for state, want := range usable {
		if got := deviceStateUsable(state); got != want {
			t.Errorf("deviceStateUsable(%q) = %v, want %v", state, got, want)
		}
	}
}

func TestScrcpyCloseReason(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want string
	}{
		{name: "offline is translated by the client", err: errors.New("device is not ready: device is offline"), want: closeReasonDeviceOffline},
		{name: "unauthorized is translated by the client", err: errors.New("device is unauthorized"), want: closeReasonDeviceUnauthorized},
		{name: "a missing device is translated by the client", err: errors.New("adb server FAIL: device 'x' not found"), want: closeReasonDeviceMissing},
		{name: "other errors stay readable", err: errors.New("failed to open scrcpy server jar"), want: "failed to open scrcpy server jar"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := scrcpyCloseReason(test.err); got != test.want {
				t.Fatalf("scrcpyCloseReason(%v) = %q, want %q", test.err, got, test.want)
			}
		})
	}
}

func TestFlattenCloseReasonFitsCloseFrame(t *testing.T) {
	long := strings.Repeat("设备不可用 ", 40)
	reason := flattenCloseReason(long, 120)
	if len(reason) > 120 {
		t.Fatalf("reason is %d bytes, want at most 120", len(reason))
	}
	if strings.ContainsAny(reason, "\r\n") {
		t.Fatalf("reason still contains a line break: %q", reason)
	}

	flat := flattenCloseReason("line one\nline two", 120)
	if flat != "line one line two" {
		t.Fatalf("flattened reason = %q", flat)
	}
}

// The reconnect loop is opaque when the server only closes the socket, so a
// failed stream start must carry its reason in the close frame.
func TestCloseWithReasonReachesClient(t *testing.T) {
	upgrader := websocket.Upgrader{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		closeWithReason(conn, errors.New("device is offline"))
		conn.Close()
	}))
	defer server.Close()

	url := "ws" + strings.TrimPrefix(server.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(url, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()

	_, _, err = conn.ReadMessage()
	if !websocket.IsCloseError(err, websocket.CloseTryAgainLater) {
		t.Fatalf("read error = %v, want close code %d", err, websocket.CloseTryAgainLater)
	}
	var closeErr *websocket.CloseError
	if !errors.As(err, &closeErr) {
		t.Fatalf("error %v is not a close error", err)
	}
	if closeErr.Text != closeReasonDeviceOffline {
		t.Fatalf("close reason = %q, want %q", closeErr.Text, closeReasonDeviceOffline)
	}
}

// A stream that ends normally must not look like a failure, otherwise the UI
// shows "reconnect failed" before the first retry even starts.
func TestCloseNormalCarriesNoReason(t *testing.T) {
	upgrader := websocket.Upgrader{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		closeNormal(conn)
		conn.Close()
	}))
	defer server.Close()

	url := "ws" + strings.TrimPrefix(server.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(url, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()

	_, _, err = conn.ReadMessage()
	if !websocket.IsCloseError(err, websocket.CloseNormalClosure) {
		t.Fatalf("read error = %v, want close code %d", err, websocket.CloseNormalClosure)
	}
	var closeErr *websocket.CloseError
	if !errors.As(err, &closeErr) {
		t.Fatalf("error %v is not a close error", err)
	}
	if closeErr.Text != "" {
		t.Fatalf("close reason = %q, want none", closeErr.Text)
	}
}

func TestClientClosed(t *testing.T) {
	if !clientClosed(&websocket.CloseError{Code: websocket.CloseNormalClosure}) {
		t.Fatal("a normal close must not be reported as a failure")
	}
	if !clientClosed(fmt.Errorf("pipeControl: %w", &websocket.CloseError{Code: websocket.CloseGoingAway})) {
		t.Fatal("a wrapped going-away close must not be reported as a failure")
	}
	if clientClosed(errors.New("pipeVideo: broken pipe")) {
		t.Fatal("a broken pipe is a real failure")
	}
	if clientClosed(nil) {
		t.Fatal("nil is handled by the caller, not here")
	}
}
