package main

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/uiautodev/uiautodev/webserver"
)

// dropEventRecorder captures the events installDroppedFiles emits so the test
// can assert the status mapping without a Wails runtime.
type dropEventRecorder struct {
	mu     sync.Mutex
	events []appInstallDropEvent
	ch     chan appInstallDropEvent
}

func newDropEventRecorder() *dropEventRecorder {
	return &dropEventRecorder{ch: make(chan appInstallDropEvent, 8)}
}

func (r *dropEventRecorder) record(event appInstallDropEvent) {
	r.mu.Lock()
	r.events = append(r.events, event)
	r.mu.Unlock()
	r.ch <- event
}

func (r *dropEventRecorder) snapshot() []appInstallDropEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]appInstallDropEvent(nil), r.events...)
}

// waitForTerminal reads events until a success or error arrives, which is the
// last event of every install drop.
func (r *dropEventRecorder) waitForTerminal(t *testing.T) []appInstallDropEvent {
	t.Helper()
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	for {
		select {
		case event := <-r.ch:
			if event.Status == appInstallStatusSucceeded || event.Status == appInstallStatusFailed {
				return r.snapshot()
			}
		case <-timer.C:
			t.Fatal("timed out waiting for the drop result")
			return nil
		}
	}
}

// stubDropSeams replaces the webserver seams for one test and restores them
// afterwards; the caller must wait for a terminal event first.
func stubDropSeams(
	t *testing.T,
	match func(deviceID string, localPaths []string) (localPath, name string, err error),
	install func(deviceID, localPath string, onStart func(), onProgress func(sent, total int64)) error,
) {
	t.Helper()
	previousMatch := matchDroppedAppPackage
	previousInstall := installDroppedAppPath
	t.Cleanup(func() {
		matchDroppedAppPackage = previousMatch
		installDroppedAppPath = previousInstall
	})
	matchDroppedAppPackage = match
	installDroppedAppPath = install
}

func TestInstallDroppedFilesReportsProgress(t *testing.T) {
	recorder := newDropEventRecorder()
	stubDropSeams(t,
		func(string, []string) (string, string, error) {
			return "/tmp/game.apk", "game.apk", nil
		},
		func(_ string, _ string, onStart func(), onProgress func(int64, int64)) error {
			onStart()
			onProgress(0, 100)
			onProgress(50, 100)
			onProgress(100, 100)
			return nil
		},
	)
	app := &App{onAppInstallDrop: recorder.record}

	app.installDroppedFiles("device", []string{"/tmp/game.apk"})
	events := recorder.waitForTerminal(t)

	type wantEvent struct {
		status  appInstallStatus
		stage   webserver.TaskStage
		percent int
	}
	want := []wantEvent{
		{status: appInstallStatusQueued, percent: 0},
		{status: appInstallStatusRunning, stage: webserver.TaskStageInstalling, percent: 0},
		{status: appInstallStatusRunning, stage: webserver.TaskStageInstalling, percent: 50},
		{status: appInstallStatusRunning, stage: webserver.TaskStageFinalizing, percent: 100},
		{status: appInstallStatusSucceeded, stage: webserver.TaskStageFinalizing, percent: 100},
	}
	if len(events) != len(want) {
		t.Fatalf("events = %#v, want %d", events, len(want))
	}
	for i, expected := range want {
		got := events[i]
		if got.Status != expected.status || got.Stage != expected.stage || got.Percent != expected.percent {
			t.Fatalf("event %d = {%q %q %d}, want {%q %q %d}",
				i, got.Status, got.Stage, got.Percent,
				expected.status, expected.stage, expected.percent)
		}
	}
}

func TestAppInstallStatusValid(t *testing.T) {
	for _, status := range []appInstallStatus{
		appInstallStatusQueued,
		appInstallStatusRunning,
		appInstallStatusSucceeded,
		appInstallStatusFailed,
	} {
		if !status.Valid() {
			t.Fatalf("%q should be valid", status)
		}
	}
	if appInstallStatus("unknown").Valid() {
		t.Fatal("unknown status should not be valid")
	}
}

func TestInstallDroppedFilesIgnoresEmptyInput(t *testing.T) {
	recorder := newDropEventRecorder()
	matchCalled := false
	stubDropSeams(t,
		func(string, []string) (string, string, error) {
			matchCalled = true
			return "", "", nil
		},
		nil,
	)
	app := &App{onAppInstallDrop: recorder.record}

	app.installDroppedFiles("", []string{"game.apk"})
	app.installDroppedFiles("device", nil)

	if matchCalled {
		t.Fatal("match should not run for empty input")
	}
	if events := recorder.snapshot(); len(events) != 0 {
		t.Fatalf("events = %#v, want none", events)
	}
}

func TestInstallDroppedFilesReportsMatchError(t *testing.T) {
	recorder := newDropEventRecorder()
	installCalled := false
	stubDropSeams(t,
		func(string, []string) (string, string, error) {
			return "", "", errors.New("drop a .apk package")
		},
		func(string, string, func(), func(int64, int64)) error {
			installCalled = true
			return nil
		},
	)
	app := &App{onAppInstallDrop: recorder.record}

	app.installDroppedFiles("device", []string{"notes.txt"})

	if installCalled {
		t.Fatal("installer should not run when no package matches")
	}
	events := recorder.snapshot()
	if len(events) != 1 {
		t.Fatalf("events = %#v, want one error", events)
	}
	if events[0].Status != appInstallStatusFailed {
		t.Fatalf("status = %q, want %q", events[0].Status, appInstallStatusFailed)
	}
	if !strings.Contains(events[0].Error, "apk") {
		t.Fatalf("error = %q, want the match error", events[0].Error)
	}
}

func TestInstallDroppedFilesReportsInstallResult(t *testing.T) {
	cases := []struct {
		name       string
		installErr error
		// start mirrors InstallAppPath: the slot is taken and onStart runs only
		// when the install is not rejected as busy.
		start       bool
		wantStatus  []appInstallStatus
		wantErrText string
	}{
		{
			name:       "success",
			start:      true,
			wantStatus: []appInstallStatus{appInstallStatusQueued, appInstallStatusRunning, appInstallStatusSucceeded},
		},
		{
			name:        "install error",
			installErr:  errors.New("device gone"),
			start:       true,
			wantStatus:  []appInstallStatus{appInstallStatusQueued, appInstallStatusRunning, appInstallStatusFailed},
			wantErrText: "device gone",
		},
		{
			// A failed task never starts, so it reports queued then failed.
			name:        "installation failed before start",
			installErr:  errors.New("an app install is already running for this device"),
			start:       false,
			wantStatus:  []appInstallStatus{appInstallStatusQueued, appInstallStatusFailed},
			wantErrText: "already running",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			recorder := newDropEventRecorder()
			started := 0
			stubDropSeams(t,
				func(deviceID string, localPaths []string) (string, string, error) {
					if deviceID != "device" || len(localPaths) != 1 {
						t.Fatalf("unexpected match input %q %q", deviceID, localPaths)
					}
					return localPaths[0], "game.apk", nil
				},
				func(deviceID, localPath string, onStart func(), _ func(int64, int64)) error {
					if deviceID != "device" || localPath != "/tmp/game.apk" {
						t.Fatalf("unexpected install input %q %q", deviceID, localPath)
					}
					if tc.start && onStart != nil {
						started++
						onStart()
					}
					return tc.installErr
				},
			)
			app := &App{onAppInstallDrop: recorder.record}

			app.installDroppedFiles("device", []string{"/tmp/game.apk"})
			events := recorder.waitForTerminal(t)

			if len(events) != len(tc.wantStatus) {
				t.Fatalf("events = %#v, want statuses %v", events, tc.wantStatus)
			}
			for i, want := range tc.wantStatus {
				if events[i].Status != want {
					t.Fatalf("event %d status = %q, want %q", i, events[i].Status, want)
				}
			}
			wantStarted := 0
			if tc.start {
				wantStarted = 1
			}
			if started != wantStarted {
				t.Fatalf("onStart calls = %d, want %d", started, wantStarted)
			}
			if tc.wantErrText != "" && !strings.Contains(events[len(events)-1].Error, tc.wantErrText) {
				t.Fatalf("error = %q, want it to contain %q", events[len(events)-1].Error, tc.wantErrText)
			}
			if tc.wantErrText == "" && events[len(events)-1].Error != "" {
				t.Fatalf("unexpected error %q", events[len(events)-1].Error)
			}
		})
	}
}
