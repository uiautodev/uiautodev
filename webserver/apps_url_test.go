package webserver

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/labstack/echo/v4"

	"github.com/uiautodev/uiautodev/webserver/device"
)

func runJSONInstallHandler(t *testing.T, body, contentType string) (*httptest.ResponseRecorder, installResponse) {
	t.Helper()
	e := echo.New()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/devices/test/apps", strings.NewReader(body))
	req.Header.Set(echo.HeaderContentType, contentType)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	c.SetParamNames("device_id")
	c.SetParamValues("test")
	if err := appInstallHandler(c); err != nil {
		t.Fatalf("handler: %v", err)
	}
	var response installResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode response %q: %v", rec.Body.String(), err)
	}
	return rec, response
}

func runURLInstallHandler(t *testing.T, body string) (*httptest.ResponseRecorder, installResponse) {
	t.Helper()
	return runJSONInstallHandler(t, body, echo.MIMEApplicationJSON)
}

// useTestPackageClient swaps the guarded download client for a plain one so a
// test can serve packages from its loopback httptest server.
func useTestPackageClient(t *testing.T) {
	t.Helper()
	original := appPackageHTTPClient
	appPackageHTTPClient = &http.Client{Timeout: 10 * time.Second}
	t.Cleanup(func() { appPackageHTTPClient = original })
}

func TestAppInstallURLHandlerDownloadsAndInstalls(t *testing.T) {
	dir := useAppPackageTempDir(t)
	useTestPackageClient(t)
	useTaskManager(t)
	controller := &fakeAppController{extension: device.AndroidPackageExtension}
	useFakeAppController(t, controller, nil)

	packageServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/game.apk" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte("apk-bytes"))
	}))
	defer packageServer.Close()

	rec, response := runURLInstallHandler(t, `{"url": "`+packageServer.URL+`/game.apk"}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	task := response.Data
	if task.ID == "" || task.Type != TaskTypeAppInstall || task.DeviceID != "test" {
		t.Fatalf("task = %+v", task)
	}
	if task.Input.FileName != "game.apk" {
		t.Fatalf("file name = %q", task.Input.FileName)
	}
	if task.Input.URL != packageServer.URL+"/game.apk" {
		t.Fatalf("task url = %q", task.Input.URL)
	}
	if got := rec.Header().Get("Location"); got != "/api/v1/tasks/"+task.ID {
		t.Fatalf("Location = %q", got)
	}

	final := waitForTask(t, task.ID)
	if final.Status != TaskStatusSucceeded {
		t.Fatalf("final task = %+v", final)
	}
	if string(controller.installedContent) != "apk-bytes" {
		t.Fatalf("installer got %q", controller.installedContent)
	}
	if _, err := os.Stat(controller.installedPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("temporary package was not cleaned up: %v", err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("temporary directory is not empty: %v %v", entries, err)
	}
}

func TestAppInstallURLHandlerReportsDownloadProgress(t *testing.T) {
	useAppPackageTempDir(t)
	useTestPackageClient(t)
	manager := useTaskManager(t)
	controller := &fakeAppController{extension: device.AndroidPackageExtension}
	useFakeAppController(t, controller, nil)

	release := make(chan struct{})
	started := make(chan struct{})
	packageServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "8")
		_, _ = w.Write([]byte("1234"))
		w.(http.Flusher).Flush()
		close(started)
		<-release
		_, _ = w.Write([]byte("5678"))
	}))
	defer packageServer.Close()

	rec, response := runURLInstallHandler(t, `{"url": "`+packageServer.URL+`/game.apk"}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	<-started

	deadline := time.Now().Add(2 * time.Second)
	var during Task
	var found bool
	for time.Now().Before(deadline) {
		if snapshot, ok := manager.get(response.Data.ID); ok &&
			snapshot.Status == TaskStatusRunning &&
			snapshot.Progress.Stage == TaskStageDownloading &&
			snapshot.Progress.Percent == 50 {
			during, found = snapshot, true
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !found {
		t.Fatalf("task never reported 50%% downloading: %+v", during)
	}
	if during.Input.URL != packageServer.URL+"/game.apk" {
		t.Fatalf("task url = %q", during.Input.URL)
	}

	close(release)
	final := waitForTask(t, response.Data.ID)
	if final.Status != TaskStatusSucceeded {
		t.Fatalf("final task = %+v", final)
	}
	if string(controller.installedContent) != "12345678" {
		t.Fatalf("installer got %q", controller.installedContent)
	}
}

func TestAppInstallURLHandlerAcceptsURLWithoutExtension(t *testing.T) {
	useAppPackageTempDir(t)
	useTestPackageClient(t)
	useTaskManager(t)
	controller := &fakeAppController{extension: device.AndroidPackageExtension}
	useFakeAppController(t, controller, nil)

	packageServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("download-bytes"))
	}))
	defer packageServer.Close()

	rec, response := runURLInstallHandler(t, `{"url": "`+packageServer.URL+`/artifacts/download?id=42"}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if response.Data.Input.FileName != "download" {
		t.Fatalf("file name = %q", response.Data.Input.FileName)
	}
	waitForTask(t, response.Data.ID)
	if string(controller.installedContent) != "download-bytes" {
		t.Fatalf("installer got %q", controller.installedContent)
	}
}

func TestAppInstallURLHandlerFollowsRedirect(t *testing.T) {
	useAppPackageTempDir(t)
	useTestPackageClient(t)
	useTaskManager(t)
	controller := &fakeAppController{extension: device.AndroidPackageExtension}
	useFakeAppController(t, controller, nil)

	packageServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/latest.apk" {
			http.Redirect(w, r, "/files/build.apk", http.StatusFound)
			return
		}
		_, _ = w.Write([]byte("redirected-bytes"))
	}))
	defer packageServer.Close()

	rec, response := runURLInstallHandler(t, `{"url": "`+packageServer.URL+`/latest.apk"}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	waitForTask(t, response.Data.ID)
	if string(controller.installedContent) != "redirected-bytes" {
		t.Fatalf("installer got %q", controller.installedContent)
	}
}

func TestAppInstallURLHandlerRejectsBadRequests(t *testing.T) {
	useAppPackageTempDir(t)
	manager := useTaskManager(t)
	controller := &fakeAppController{extension: device.AndroidPackageExtension}
	useFakeAppController(t, controller, nil)

	cases := []struct {
		name    string
		body    string
		message string
	}{
		{"missing url", `{}`, "url is required"},
		{"invalid json", `not json`, "invalid request body"},
		{"unsupported scheme", `{"url": "file:///tmp/game.apk"}`, "unsupported url scheme"},
		{"missing host", `{"url": "https:///game.apk"}`, "url must include a host"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec, response := runURLInstallHandler(t, tc.body)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
			}
			if !strings.Contains(response.Message, tc.message) {
				t.Fatalf("message %q does not contain %q", response.Message, tc.message)
			}
			if controller.installedPath != "" {
				t.Fatalf("installer should not run, got %q", controller.installedPath)
			}
		})
	}
	if pending := manager.pending(); pending != 0 {
		t.Fatalf("rejected requests leaked a pending slot: %d", pending)
	}
}

func TestAppInstallHandlerDetectsJSONInstallWithCharset(t *testing.T) {
	useAppPackageTempDir(t)
	useTaskManager(t)
	controller := &fakeAppController{extension: device.AndroidPackageExtension}
	useFakeAppController(t, controller, nil)

	rec, response := runJSONInstallHandler(t, `{"url": "ftp://example.com/app.apk"}`, echo.MIMEApplicationJSON+"; charset=utf-8")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(response.Message, "unsupported url scheme") {
		t.Fatalf("message %q should come from the URL branch", response.Message)
	}
}

func TestAppInstallURLHandlerReportsDownloadFailure(t *testing.T) {
	useAppPackageTempDir(t)
	useTestPackageClient(t)
	useTaskManager(t)
	controller := &fakeAppController{extension: device.HarmonyPackageExtension}
	useFakeAppController(t, controller, nil)

	packageServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer packageServer.Close()

	rec, response := runURLInstallHandler(t, `{"url": "`+packageServer.URL+`/game.hap"}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	final := waitForTask(t, response.Data.ID)
	if final.Status != TaskStatusFailed || !strings.Contains(final.Error, "HTTP 404") {
		t.Fatalf("task = %+v, want a failed download naming the upstream status", final)
	}
	if controller.installedPath != "" {
		t.Fatalf("installer should not run, got %q", controller.installedPath)
	}
}

func TestAppInstallURLHandlerReportsUnreachableHost(t *testing.T) {
	useAppPackageTempDir(t)
	useTestPackageClient(t)
	useTaskManager(t)
	controller := &fakeAppController{extension: device.AndroidPackageExtension}
	useFakeAppController(t, controller, nil)

	packageServer := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	url := packageServer.URL + "/game.apk"
	packageServer.Close()

	rec, response := runURLInstallHandler(t, `{"url": "`+url+`"}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	final := waitForTask(t, response.Data.ID)
	if final.Status != TaskStatusFailed || !strings.Contains(final.Error, errAppPackageDownload.Error()) {
		t.Fatalf("task = %+v, want a failed download", final)
	}
}

func TestAppInstallURLHandlerRejectsTooLargePackage(t *testing.T) {
	dir := useAppPackageTempDir(t)
	useTestPackageClient(t)
	useTaskManager(t)
	originalLimit := maxAppPackageBytes
	t.Cleanup(func() { maxAppPackageBytes = originalLimit })
	maxAppPackageBytes = 4

	controller := &fakeAppController{extension: device.AndroidPackageExtension}
	useFakeAppController(t, controller, nil)

	packageServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// A 5-byte body: one byte over the configured limit.
		_, _ = io.WriteString(w, "apk!!")
	}))
	defer packageServer.Close()

	rec, response := runURLInstallHandler(t, `{"url": "`+packageServer.URL+`/game.apk"}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	final := waitForTask(t, response.Data.ID)
	if final.Status != TaskStatusFailed || !strings.Contains(final.Error, errAppPackageTooLarge.Error()) {
		t.Fatalf("task = %+v, want an oversized package failure", final)
	}
	if controller.installedPath != "" {
		t.Fatalf("installer should not run, got %q", controller.installedPath)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("temporary directory is not empty: %v %v", entries, err)
	}
}

func TestAppInstallURLHandlerRespectsPendingLimit(t *testing.T) {
	useAppPackageTempDir(t)
	useTaskManager(t)
	originalLimit := maxPendingTasks
	t.Cleanup(func() { maxPendingTasks = originalLimit })
	maxPendingTasks = 0

	controller := &fakeAppController{extension: device.AndroidPackageExtension}
	useFakeAppController(t, controller, nil)

	rec, response := runURLInstallHandler(t, `{"url": "https://example.com/game.apk"}`)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if response.Message != errTooManyPending.Error() {
		t.Fatalf("message %q", response.Message)
	}
}

func TestAppInstallURLHandlerRejectsNonPublicAddress(t *testing.T) {
	useAppPackageTempDir(t)
	useTaskManager(t)
	controller := &fakeAppController{extension: device.AndroidPackageExtension}
	useFakeAppController(t, controller, nil)

	// Use the guarded production client: URLs resolving to loopback, private or
	// link-local addresses must be rejected before any connection is made.
	original := appPackageHTTPClient
	appPackageHTTPClient = newAppPackageHTTPClient()
	t.Cleanup(func() { appPackageHTTPClient = original })

	var hits int32
	packageServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		_, _ = w.Write([]byte("apk-bytes"))
	}))
	defer packageServer.Close()

	rec, response := runURLInstallHandler(t, `{"url": "`+packageServer.URL+`/game.apk"}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	final := waitForTask(t, response.Data.ID)
	if final.Status != TaskStatusFailed || !strings.Contains(final.Error, errAppPackagePrivateAddress.Error()) {
		t.Fatalf("task = %+v, want a non-public address failure", final)
	}
	if atomic.LoadInt32(&hits) != 0 {
		t.Fatalf("the package server was contacted %d times", hits)
	}
	if controller.installedPath != "" {
		t.Fatalf("installer should not run, got %q", controller.installedPath)
	}
}

func TestIsPublicIP(t *testing.T) {
	for _, tc := range []struct {
		addr string
		want bool
	}{
		{"8.8.8.8", true},
		{"1.1.1.1", true},
		{"2606:4700:4700::1111", true},
		{"10.0.0.1", false},
		{"172.16.0.1", false},
		{"192.168.1.1", false},
		{"127.0.0.1", false},
		{"169.254.169.254", false},
		{"0.0.0.0", false},
		{"::1", false},
		{"fd00::1", false},
		{"fe80::1", false},
		{"224.0.0.1", false},
	} {
		t.Run(tc.addr, func(t *testing.T) {
			if got := isPublicIP(net.ParseIP(tc.addr)); got != tc.want {
				t.Fatalf("isPublicIP(%s) = %v, want %v", tc.addr, got, tc.want)
			}
		})
	}
	if isPublicIP(nil) {
		t.Fatal("nil ip must not be public")
	}
}

func TestParseAppPackageURL(t *testing.T) {
	for _, tc := range []struct {
		url   string
		name  string
		error string
	}{
		{"https://example.com/build/game.apk", "game.apk", ""},
		{"http://example.com:8080/GAME.APK?token=1", "GAME.APK", ""},
		{"https://example.com/files/download?id=42", "download", ""},
		{"https://example.com", "download.apk", ""},
		{"", "", "url is required"},
		{"ftp://example.com/game.apk", "", "unsupported url scheme"},
		{"https:///game.apk", "", "url must include a host"},
	} {
		t.Run(tc.url, func(t *testing.T) {
			_, name, err := parseAppPackageURL(tc.url, device.AndroidPackageExtension)
			if tc.error == "" {
				if err != nil || name != tc.name {
					t.Fatalf("got name %q err %v, want %q", name, err, tc.name)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.error) {
				t.Fatalf("error = %v, want %q", err, tc.error)
			}
		})
	}
}
