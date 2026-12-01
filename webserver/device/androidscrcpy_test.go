package device

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// stateSequence returns a state getter that yields the given results in order
// and keeps returning the last one.
func stateSequence(results []struct {
	state string
	err   error
}) func() (string, error) {
	index := 0
	return func() (string, error) {
		if index >= len(results) {
			index = len(results) - 1
		}
		result := results[index]
		index++
		return result.state, result.err
	}
}

func TestWaitUntilDeviceReady(t *testing.T) {
	tests := []struct {
		name    string
		results []struct {
			state string
			err   error
		}
		wantErr       string
		wantReconnect int
		wantSleeps    int
	}{
		{
			name: "ready on first check",
			results: []struct {
				state string
				err   error
			}{{state: "device"}},
			wantSleeps: 0,
		},
		{
			name: "recovers after a reconnect",
			results: []struct {
				state string
				err   error
			}{
				{state: "offline"},
				{state: "device"},
			},
			wantReconnect: 1,
			wantSleeps:    1,
		},
		{
			name: "reconnects only once",
			results: []struct {
				state string
				err   error
			}{
				{state: "offline"},
				{state: "offline"},
				{state: "offline"},
				{state: "offline"},
			},
			wantErr:       "device is offline",
			wantReconnect: 1,
			wantSleeps:    deviceReadyAttempts - 1,
		},
		{
			name: "keeps the adb error",
			results: []struct {
				state string
				err   error
			}{
				{err: errors.New("adb server FAIL: device not found")},
			},
			wantErr:       "adb server FAIL: device not found",
			wantReconnect: 1,
			wantSleeps:    deviceReadyAttempts - 1,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			reconnects := 0
			sleeps := 0
			err := waitUntilDeviceReady(
				"serial-1",
				stateSequence(test.results),
				func() error {
					reconnects++
					return nil
				},
				func(time.Duration) { sleeps++ },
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
			if sleeps != test.wantSleeps {
				t.Fatalf("sleeps = %d, want %d", sleeps, test.wantSleeps)
			}
		})
	}
}

func TestWaitUntilDeviceReadyReportsSerial(t *testing.T) {
	err := waitUntilDeviceReady(
		"abc",
		func() (string, error) { return "", errors.New("boom") },
		nil,
		func(time.Duration) {},
	)
	if err == nil || !strings.Contains(err.Error(), "abc") {
		t.Fatalf("error %v does not name the device", err)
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

func TestScrcpyCloseReasonFitsCloseFrame(t *testing.T) {
	long := errors.New(strings.Repeat("设备不可用 ", 40))
	reason := scrcpyCloseReason(long)
	if len(reason) > 120 {
		t.Fatalf("reason is %d bytes, want at most 120", len(reason))
	}
	if strings.ContainsAny(reason, "\r\n") {
		t.Fatalf("reason still contains a line break: %q", reason)
	}

	flat := scrcpyCloseReason(errors.New("line one\nline two"))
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
	if !strings.Contains(closeErr.Text, "device is offline") {
		t.Fatalf("close reason = %q, want the stream error", closeErr.Text)
	}
}
