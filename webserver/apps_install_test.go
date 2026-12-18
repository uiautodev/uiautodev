package webserver

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/uiautodev/uiautodev/webserver/device"

	"github.com/labstack/echo/v4"
)

// fakeAppController is an AppController that records install calls without a
// device.
type fakeAppController struct {
	extension  string
	installErr error
	onInstall  func()

	installedPath    string
	installedContent []byte

	uninstalledAppID string
	uninstallErr     error
}

func (f *fakeAppController) ListApps(device.AppScope) ([]string, error) { return nil, nil }
func (f *fakeAppController) StartApp(string, string) (device.CurrentApp, error) {
	return device.CurrentApp{}, nil
}
func (f *fakeAppController) StopApp(string) error { return nil }
func (f *fakeAppController) UninstallApp(appID string) error {
	f.uninstalledAppID = appID
	return f.uninstallErr
}
func (f *fakeAppController) CurrentApp() (device.CurrentApp, error) {
	return device.CurrentApp{}, nil
}
func (f *fakeAppController) PackageExtension() string { return f.extension }
func (f *fakeAppController) InstallApp(localPath string) error {
	if f.onInstall != nil {
		f.onInstall()
	}
	f.installedPath = localPath
	f.installedContent, _ = os.ReadFile(localPath)
	return f.installErr
}

// fakeProgressAppController adds the optional progress installer to the base
// fake so tests can observe updates mid-install.
type fakeProgressAppController struct {
	*fakeAppController
	duringInstall func()
}

func (f *fakeProgressAppController) InstallAppWithProgress(localPath string, onProgress func(sent, total int64)) error {
	if f.onInstall != nil {
		f.onInstall()
	}
	f.installedPath = localPath
	f.installedContent, _ = os.ReadFile(localPath)
	if onProgress != nil {
		onProgress(1, 4)
	}
	if f.duringInstall != nil {
		f.duringInstall()
	}
	return f.installErr
}

func useFakeAppController(t *testing.T, controller device.AppController, lookupErr error) {
	t.Helper()
	original := appControllerLookup
	t.Cleanup(func() { appControllerLookup = original })
	appControllerLookup = func(string) (*device.DeviceWrapper, device.AppController, error) {
		if lookupErr != nil {
			return nil, nil, lookupErr
		}
		return nil, controller, nil
	}
}

// useTaskManager isolates the task queue between tests.
func useTaskManager(t *testing.T) *taskManager {
	t.Helper()
	original := appTasks
	manager := newTaskManager()
	appTasks = manager
	t.Cleanup(func() { appTasks = original })
	return manager
}

func useAppPackageTempDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	original := appPackageTempDir
	t.Cleanup(func() { appPackageTempDir = original })
	appPackageTempDir = dir
	return dir
}

func newInstallUpload(t *testing.T, fileName string, content []byte) (*bytes.Buffer, string) {
	t.Helper()
	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	part, err := writer.CreateFormFile("file", fileName)
	if err != nil {
		t.Fatalf("create form file: %v", err)
	}
	if _, err := part.Write(content); err != nil {
		t.Fatalf("write package: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}
	return body, writer.FormDataContentType()
}

type installResponse struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    Task   `json:"data"`
}

func runInstallHandler(t *testing.T, body io.Reader, contentType string) (*httptest.ResponseRecorder, installResponse) {
	t.Helper()
	e := echo.New()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/devices/test/apps", body)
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

func waitForTask(t *testing.T, id string) Task {
	t.Helper()
	task, ok := appTasks.wait(id)
	if !ok {
		t.Fatalf("task %q disappeared", id)
	}
	return task
}

func TestAppInstallHandlerCreatesInstallTask(t *testing.T) {
	dir := useAppPackageTempDir(t)
	useTaskManager(t)
	controller := &fakeAppController{extension: device.AndroidPackageExtension}
	useFakeAppController(t, controller, nil)

	body, contentType := newInstallUpload(t, "game.apk", []byte("apk-bytes"))
	rec, response := runInstallHandler(t, body, contentType)

	if rec.Code != http.StatusAccepted {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if response.Message != "accepted" {
		t.Fatalf("message %q", response.Message)
	}
	task := response.Data
	if task.ID == "" || task.Type != TaskTypeAppInstall || task.DeviceID != "test" {
		t.Fatalf("task = %+v", task)
	}
	if task.Input.FileName != "game.apk" {
		t.Fatalf("file name = %q", task.Input.FileName)
	}
	if task.Status != TaskStatusQueued && task.Status != TaskStatusRunning && task.Status != TaskStatusSucceeded {
		t.Fatalf("initial status = %q", task.Status)
	}
	if got := rec.Header().Get("Location"); got != "/api/v1/tasks/"+task.ID {
		t.Fatalf("Location = %q", got)
	}

	final := waitForTask(t, task.ID)
	if final.Status != TaskStatusSucceeded || final.Progress.Percent != 100 {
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

func TestAppInstallHandlerReportsProgress(t *testing.T) {
	useAppPackageTempDir(t)
	manager := useTaskManager(t)
	base := &fakeAppController{extension: device.AndroidPackageExtension}
	controller := &fakeProgressAppController{fakeAppController: base}
	var during Task
	var duringOK bool
	controller.duringInstall = func() {
		tasks := manager.list("test")
		if len(tasks) == 1 {
			during, duringOK = tasks[0], true
		}
	}
	useFakeAppController(t, controller, nil)

	body, contentType := newInstallUpload(t, "game.apk", []byte("apk-bytes"))
	rec, response := runInstallHandler(t, body, contentType)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	waitForTask(t, response.Data.ID)

	if !duringOK {
		t.Fatal("install was not observed while running")
	}
	if during.Status != TaskStatusRunning || during.Progress.Percent != 25 || during.Progress.Stage != TaskStageInstalling {
		t.Fatalf("progress = %+v, want running installing 25%%", during)
	}
}

func TestAppInstallHandlerQueuesSecondInstallOnSameDevice(t *testing.T) {
	useAppPackageTempDir(t)
	manager := useTaskManager(t)

	release := make(chan struct{})
	started := make(chan struct{})
	var calls int32
	controller := &fakeAppController{extension: device.AndroidPackageExtension}
	controller.onInstall = func() {
		if atomic.AddInt32(&calls, 1) == 1 {
			close(started)
			<-release
		}
	}
	useFakeAppController(t, controller, nil)

	body, contentType := newInstallUpload(t, "first.apk", []byte("first"))
	rec, first := runInstallHandler(t, body, contentType)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("first status %d: %s", rec.Code, rec.Body.String())
	}
	<-started

	body, contentType = newInstallUpload(t, "second.apk", []byte("second"))
	rec, second := runInstallHandler(t, body, contentType)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("second status %d: %s", rec.Code, rec.Body.String())
	}
	queued, ok := manager.get(second.Data.ID)
	if !ok || queued.Status != TaskStatusQueued {
		t.Fatalf("second task = %+v, want queued", queued)
	}

	close(release)
	if final := waitForTask(t, first.Data.ID); final.Status != TaskStatusSucceeded {
		t.Fatalf("first task = %+v", final)
	}
	if final := waitForTask(t, second.Data.ID); final.Status != TaskStatusSucceeded {
		t.Fatalf("second task = %+v", final)
	}
	if calls != 2 {
		t.Fatalf("install calls = %d, want 2", calls)
	}
}

func TestAppInstallHandlerReportsDeviceFailureAsynchronously(t *testing.T) {
	useAppPackageTempDir(t)
	useTaskManager(t)
	controller := &fakeAppController{
		extension:  device.AndroidPackageExtension,
		installErr: errors.New("INSTALL_FAILED_INVALID_APK"),
	}
	useFakeAppController(t, controller, nil)

	body, contentType := newInstallUpload(t, "game.apk", []byte("apk-bytes"))
	rec, response := runInstallHandler(t, body, contentType)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	final := waitForTask(t, response.Data.ID)
	if final.Status != TaskStatusFailed || !strings.Contains(final.Error, "INSTALL_FAILED_INVALID_APK") {
		t.Fatalf("task = %+v, want a failed install", final)
	}
	if _, err := os.Stat(controller.installedPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("temporary package was not cleaned up: %v", err)
	}
}

func TestAppInstallHandlerRejectsWrongExtension(t *testing.T) {
	useAppPackageTempDir(t)
	manager := useTaskManager(t)
	controller := &fakeAppController{extension: device.IOSPackageExtension}
	useFakeAppController(t, controller, nil)

	body, contentType := newInstallUpload(t, "game.apk", []byte("apk-bytes"))
	rec, response := runInstallHandler(t, body, contentType)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(response.Message, device.IOSPackageExtension) {
		t.Fatalf("message should name the expected extension: %q", response.Message)
	}
	if controller.installedPath != "" {
		t.Fatalf("installer should not run, got %q", controller.installedPath)
	}
	if pending := manager.pending(); pending != 0 {
		t.Fatalf("upload slot leaked after a rejected upload: %d", pending)
	}
}

func TestAppInstallHandlerRejectsTooLargePackage(t *testing.T) {
	dir := useAppPackageTempDir(t)
	useTaskManager(t)
	originalLimit := maxAppPackageBytes
	t.Cleanup(func() { maxAppPackageBytes = originalLimit })
	maxAppPackageBytes = 4

	controller := &fakeAppController{extension: device.HarmonyPackageExtension}
	useFakeAppController(t, controller, nil)

	body, contentType := newInstallUpload(t, "game.hap", []byte("larger than four bytes"))
	rec, response := runInstallHandler(t, body, contentType)

	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if response.Message != errAppPackageTooLarge.Error() {
		t.Fatalf("message %q", response.Message)
	}
	if controller.installedPath != "" {
		t.Fatalf("installer should not run, got %q", controller.installedPath)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("temporary directory is not empty: %v %v", entries, err)
	}
}

func TestAppInstallHandlerUnsupportedDevice(t *testing.T) {
	useTaskManager(t)
	controller := &fakeAppController{extension: device.AndroidPackageExtension}
	useFakeAppController(t, controller, device.ErrAppManagementUnsupported)

	body, contentType := newInstallUpload(t, "game.apk", []byte("apk-bytes"))
	rec, response := runInstallHandler(t, body, contentType)

	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if response.Message != device.ErrAppManagementUnsupported.Error() {
		t.Fatalf("message %q", response.Message)
	}
}

// trackingReader records whether the handler touched the request body at all.
type trackingReader struct{ reads int }

func (r *trackingReader) Read([]byte) (int, error) {
	r.reads++
	return 0, io.EOF
}

func TestAppInstallHandlerRejectsWhenTooManyTasksArePending(t *testing.T) {
	dir := useAppPackageTempDir(t)
	useTaskManager(t)
	originalLimit := maxPendingTasks
	t.Cleanup(func() { maxPendingTasks = originalLimit })
	maxPendingTasks = 0

	controller := &fakeAppController{extension: device.AndroidPackageExtension}
	useFakeAppController(t, controller, nil)

	body, contentType := newInstallUpload(t, "game.apk", []byte("apk-bytes"))
	rec, response := runInstallHandler(t, body, contentType)

	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if response.Message != errTooManyPending.Error() {
		t.Fatalf("message %q", response.Message)
	}
	if controller.installedPath != "" {
		t.Fatalf("installer should not run, got %q", controller.installedPath)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("temporary directory is not empty: %v %v", entries, err)
	}
}

// TestAppInstallHandlerRejectsReservedSlotBeforeReading proves the pending
// limit is claimed before receiveAppPackage streams the body. Without the
// reservation every concurrent upload would pass the check and fill the temp
// disk before any task exists.
func TestAppInstallHandlerRejectsReservedSlotBeforeReading(t *testing.T) {
	dir := useAppPackageTempDir(t)
	manager := useTaskManager(t)
	originalLimit := maxPendingTasks
	t.Cleanup(func() { maxPendingTasks = originalLimit })
	maxPendingTasks = 1

	if !manager.reservePending(maxPendingTasks) {
		t.Fatal("first reservation should succeed")
	}
	controller := &fakeAppController{extension: device.AndroidPackageExtension}
	useFakeAppController(t, controller, nil)

	body := &trackingReader{}
	e := echo.New()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/devices/test/apps", body)
	req.ContentLength = 0
	req.Header.Set(echo.HeaderContentType, "multipart/form-data; boundary=test")
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	c.SetParamNames("device_id")
	c.SetParamValues("test")
	if err := appInstallHandler(c); err != nil {
		t.Fatalf("handler: %v", err)
	}

	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if body.reads != 0 {
		t.Fatalf("handler read the request body despite a full queue: %d reads", body.reads)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("temporary directory is not empty: %v %v", entries, err)
	}

	manager.releasePending()
	if pending := manager.pending(); pending != 0 {
		t.Fatalf("released reservation still counts: %d", pending)
	}
}

func TestAppInstallHandlerRejectsOversizedContentLengthBeforeReading(t *testing.T) {
	dir := useAppPackageTempDir(t)
	useTaskManager(t)
	originalLimit := maxAppPackageBytes
	originalSlack := appPackageRequestSlack
	t.Cleanup(func() {
		maxAppPackageBytes = originalLimit
		appPackageRequestSlack = originalSlack
	})
	maxAppPackageBytes = 4
	appPackageRequestSlack = 0

	controller := &fakeAppController{extension: device.AndroidPackageExtension}
	useFakeAppController(t, controller, nil)

	body := &trackingReader{}
	e := echo.New()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/devices/test/apps", body)
	req.ContentLength = 5
	req.Header.Set(echo.HeaderContentType, "multipart/form-data; boundary=test")
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	c.SetParamNames("device_id")
	c.SetParamValues("test")
	if err := appInstallHandler(c); err != nil {
		t.Fatalf("handler: %v", err)
	}

	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if body.reads != 0 {
		t.Fatalf("handler read the oversized body %d times", body.reads)
	}
	if controller.installedPath != "" {
		t.Fatalf("installer should not run, got %q", controller.installedPath)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("temporary directory is not empty: %v %v", entries, err)
	}
}

func TestAppInstallHandlerRejectsOversizedFormField(t *testing.T) {
	useAppPackageTempDir(t)
	useTaskManager(t)
	originalLimit := maxAppPackageFormFieldBytes
	t.Cleanup(func() { maxAppPackageFormFieldBytes = originalLimit })
	maxAppPackageFormFieldBytes = 4

	controller := &fakeAppController{extension: device.AndroidPackageExtension}
	useFakeAppController(t, controller, nil)

	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	if err := writer.WriteField("note", "too long for the form"); err != nil {
		t.Fatalf("write field: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}
	rec, response := runInstallHandler(t, body, writer.FormDataContentType())

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(response.Message, `unexpected form field "note"`) {
		t.Fatalf("message %q", response.Message)
	}
	if controller.installedPath != "" {
		t.Fatalf("installer should not run, got %q", controller.installedPath)
	}
}

func TestTasksListHandlerIncludesFinishedTask(t *testing.T) {
	useAppPackageTempDir(t)
	useTaskManager(t)
	controller := &fakeAppController{extension: device.AndroidPackageExtension}
	useFakeAppController(t, controller, nil)

	body, contentType := newInstallUpload(t, "game.apk", []byte("apk-bytes"))
	_, created := runInstallHandler(t, body, contentType)
	waitForTask(t, created.Data.ID)

	e := echo.New()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/tasks", nil)
	rec := httptest.NewRecorder()
	if err := tasksListHandler(e.NewContext(req, rec)); err != nil {
		t.Fatalf("handler: %v", err)
	}
	var response struct {
		Data struct {
			Tasks []Task `json:"tasks"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode response %q: %v", rec.Body.String(), err)
	}
	if len(response.Data.Tasks) != 1 || response.Data.Tasks[0].ID != created.Data.ID {
		t.Fatalf("tasks = %+v", response.Data.Tasks)
	}
}

func TestTaskGetHandlerReturnsTask(t *testing.T) {
	useAppPackageTempDir(t)
	useTaskManager(t)
	controller := &fakeAppController{extension: device.AndroidPackageExtension}
	useFakeAppController(t, controller, nil)

	body, contentType := newInstallUpload(t, "game.apk", []byte("apk-bytes"))
	_, created := runInstallHandler(t, body, contentType)
	waitForTask(t, created.Data.ID)

	e := echo.New()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/tasks/"+created.Data.ID, nil)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	c.SetParamNames("task_id")
	c.SetParamValues(created.Data.ID)
	if err := taskGetHandler(c); err != nil {
		t.Fatalf("handler: %v", err)
	}
	var response installResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode response %q: %v", rec.Body.String(), err)
	}
	if response.Data.ID != created.Data.ID || response.Data.Status != TaskStatusSucceeded {
		t.Fatalf("task = %+v", response.Data)
	}
}

func TestTaskGetHandlerNotFound(t *testing.T) {
	useTaskManager(t)
	e := echo.New()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/tasks/missing", nil)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	c.SetParamNames("task_id")
	c.SetParamValues("missing")
	if err := taskGetHandler(c); err != nil {
		t.Fatalf("handler: %v", err)
	}
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
}

func TestDeviceTasksListHandlerFiltersDevice(t *testing.T) {
	useAppPackageTempDir(t)
	useTaskManager(t)
	controller := &fakeAppController{extension: device.AndroidPackageExtension}
	useFakeAppController(t, controller, nil)

	body, contentType := newInstallUpload(t, "game.apk", []byte("apk-bytes"))
	_, created := runInstallHandler(t, body, contentType)
	waitForTask(t, created.Data.ID)

	e := echo.New()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/devices/test/tasks", nil)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	c.SetParamNames("device_id")
	c.SetParamValues("test")
	if err := deviceTasksListHandler(c); err != nil {
		t.Fatalf("handler: %v", err)
	}
	var response struct {
		Data struct {
			Tasks []Task `json:"tasks"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode response %q: %v", rec.Body.String(), err)
	}
	if len(response.Data.Tasks) != 1 || response.Data.Tasks[0].DeviceID != "test" {
		t.Fatalf("tasks = %+v", response.Data.Tasks)
	}
}

func TestTaskHandlersHideFilteredDevices(t *testing.T) {
	useAppPackageTempDir(t)
	useTaskManager(t)
	controller := &fakeAppController{extension: device.AndroidPackageExtension}
	useFakeAppController(t, controller, nil)

	body, contentType := newInstallUpload(t, "game.apk", []byte("apk-bytes"))
	_, created := runInstallHandler(t, body, contentType)
	waitForTask(t, created.Data.ID)

	filter := newDeviceAccessFilter([]string{"a-other"}, nil)
	e := echo.New()

	listReq := httptest.NewRequest(http.MethodGet, "/api/v1/tasks", nil)
	listRec := httptest.NewRecorder()
	listCtx := e.NewContext(listReq, listRec)
	listCtx.Set(deviceAccessContextKey, filter)
	if err := tasksListHandler(listCtx); err != nil {
		t.Fatalf("list handler: %v", err)
	}
	var list struct {
		Data struct {
			Tasks []Task `json:"tasks"`
		} `json:"data"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode list %q: %v", listRec.Body.String(), err)
	}
	if len(list.Data.Tasks) != 0 {
		t.Fatalf("tasks = %+v, want the hidden device filtered out", list.Data.Tasks)
	}

	getReq := httptest.NewRequest(http.MethodGet, "/api/v1/tasks/"+created.Data.ID, nil)
	getRec := httptest.NewRecorder()
	getCtx := e.NewContext(getReq, getRec)
	getCtx.SetParamNames("task_id")
	getCtx.SetParamValues(created.Data.ID)
	getCtx.Set(deviceAccessContextKey, filter)
	if err := taskGetHandler(getCtx); err != nil {
		t.Fatalf("get handler: %v", err)
	}
	if getRec.Code != http.StatusNotFound {
		t.Fatalf("status %d: %s", getRec.Code, getRec.Body.String())
	}
}

func TestWaitJobReturnsFinalSnapshotAfterPrune(t *testing.T) {
	manager := useTaskManager(t)
	finished := time.Now().UTC()
	job := &taskJob{
		task: Task{
			ID:         "tsk_pruned",
			Status:     TaskStatusSucceeded,
			FinishedAt: &finished,
		},
		done: make(chan struct{}),
	}
	close(job.done)
	// The job is already gone from the map, as drain's prune would leave it.
	final := manager.waitJob(job)
	if final.Status != TaskStatusSucceeded || final.ID != job.task.ID {
		t.Fatalf("waitJob = %+v, want the succeeded snapshot", final)
	}
}

func TestTaskPanicInOnStartDoesNotWedgeQueue(t *testing.T) {
	manager := useTaskManager(t)
	dir := t.TempDir()
	first := filepath.Join(dir, "first.apk")
	second := filepath.Join(dir, "second.apk")
	for _, path := range []string{first, second} {
		if err := os.WriteFile(path, []byte("apk-bytes"), 0o644); err != nil {
			t.Fatalf("write package: %v", err)
		}
	}
	var installs int32
	controller := &fakeAppController{
		extension: device.AndroidPackageExtension,
		onInstall: func() {
			atomic.AddInt32(&installs, 1)
		},
	}
	useFakeAppController(t, controller, nil)

	firstTask, err := manager.enqueue(taskRequest{
		DeviceID:  "test",
		Type:      TaskTypeAppInstall,
		FileName:  "first.apk",
		LocalPath: first,
		Temporary: true,
		OnStart:   func() { panic("desktop callback failed") },
	})
	if err != nil {
		t.Fatalf("enqueue first: %v", err)
	}
	secondTask, err := manager.enqueue(taskRequest{
		DeviceID:  "test",
		Type:      TaskTypeAppInstall,
		FileName:  "second.apk",
		LocalPath: second,
		Temporary: true,
	})
	if err != nil {
		t.Fatalf("enqueue second: %v", err)
	}

	finalFirst := awaitTask(t, manager, firstTask.ID)
	if finalFirst.Status != TaskStatusFailed || !strings.Contains(finalFirst.Error, "panicked") {
		t.Fatalf("first task = %+v, want a recovered panic", finalFirst)
	}
	finalSecond := awaitTask(t, manager, secondTask.ID)
	if finalSecond.Status != TaskStatusSucceeded {
		t.Fatalf("second task = %+v, want the queue to keep running", finalSecond)
	}
	if installs != 1 {
		t.Fatalf("installs = %d, want only the second task to reach the device", installs)
	}
	for _, path := range []string{first, second} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("temporary package %q was not cleaned up: %v", path, err)
		}
	}
}

func awaitTask(t *testing.T, manager *taskManager, id string) Task {
	t.Helper()
	type result struct {
		task Task
		ok   bool
	}
	ch := make(chan result, 1)
	go func() {
		task, ok := manager.wait(id)
		ch <- result{task: task, ok: ok}
	}()
	select {
	case got := <-ch:
		if !got.ok {
			t.Fatalf("task %q disappeared while waiting", id)
		}
		return got.task
	case <-time.After(2 * time.Second):
		t.Fatalf("waiting for task %q blocked after a callback panic", id)
		return Task{}
	}
}

func TestCleanupStaleAppPackagesRemovesOldUploads(t *testing.T) {
	dir := useAppPackageTempDir(t)
	oldPath := filepath.Join(dir, "uiautodev-app-old.apk")
	freshPath := filepath.Join(dir, "uiautodev-app-fresh.apk")
	for _, path := range []string{oldPath, freshPath} {
		if err := os.WriteFile(path, []byte("apk-bytes"), 0o644); err != nil {
			t.Fatalf("write package: %v", err)
		}
	}
	oldTime := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(oldPath, oldTime, oldTime); err != nil {
		t.Fatalf("age package: %v", err)
	}

	cleanupStaleAppPackages()

	if _, err := os.Stat(oldPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale package was not removed: %v", err)
	}
	if _, err := os.Stat(freshPath); err != nil {
		t.Fatalf("fresh package should survive startup cleanup: %v", err)
	}
}

func TestMatchAppPackageSelectsFirstMatchingPackage(t *testing.T) {
	dir := t.TempDir()
	notes := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(notes, []byte("not a package"), 0o644); err != nil {
		t.Fatalf("write notes: %v", err)
	}
	pkg := filepath.Join(dir, "game.apk")
	if err := os.WriteFile(pkg, []byte("apk-bytes"), 0o644); err != nil {
		t.Fatalf("write package: %v", err)
	}
	controller := &fakeAppController{extension: device.AndroidPackageExtension}
	useFakeAppController(t, controller, nil)

	path, name, err := MatchAppPackage("test", []string{notes, pkg})
	if err != nil {
		t.Fatalf("match: %v", err)
	}
	if name != "game.apk" || path != pkg {
		t.Fatalf("match got %q %q, want %q %q", name, path, "game.apk", pkg)
	}
	// Matching must not install: the desktop reports progress only after this
	// returned a real package, then calls InstallAppPath.
	if controller.installedPath != "" {
		t.Fatalf("installer should not run, got %q", controller.installedPath)
	}
}

func TestInstallAppPathRespectsPendingLimit(t *testing.T) {
	useTaskManager(t)
	originalLimit := maxPendingTasks
	t.Cleanup(func() { maxPendingTasks = originalLimit })
	maxPendingTasks = 0

	dir := t.TempDir()
	pkg := filepath.Join(dir, "game.apk")
	if err := os.WriteFile(pkg, []byte("apk-bytes"), 0o644); err != nil {
		t.Fatalf("write package: %v", err)
	}
	controller := &fakeAppController{extension: device.AndroidPackageExtension}
	useFakeAppController(t, controller, nil)

	if err := InstallAppPath("test", pkg, nil); !errors.Is(err, errTooManyPending) {
		t.Fatalf("InstallAppPath error = %v, want %v", err, errTooManyPending)
	}
	if controller.installedPath != "" {
		t.Fatalf("installer should not run, got %q", controller.installedPath)
	}
}

func TestInstallAppPathInstallsValidatedPackage(t *testing.T) {
	useTaskManager(t)
	dir := t.TempDir()
	pkg := filepath.Join(dir, "game.apk")
	if err := os.WriteFile(pkg, []byte("apk-bytes"), 0o644); err != nil {
		t.Fatalf("write package: %v", err)
	}
	controller := &fakeAppController{extension: device.AndroidPackageExtension}
	useFakeAppController(t, controller, nil)

	path, _, err := MatchAppPackage("test", []string{pkg})
	if err != nil {
		t.Fatalf("match: %v", err)
	}
	started := 0
	if err := InstallAppPath("test", path, func() { started++ }); err != nil {
		t.Fatalf("install: %v", err)
	}
	if started != 1 {
		t.Fatalf("onStart calls = %d, want 1", started)
	}
	if controller.installedPath != pkg {
		t.Fatalf("installer got %q, want %q", controller.installedPath, pkg)
	}
	if string(controller.installedContent) != "apk-bytes" {
		t.Fatalf("installer got %q", controller.installedContent)
	}
	// A dropped local path belongs to the user and must survive the install.
	if _, err := os.Stat(pkg); err != nil {
		t.Fatalf("dropped package was removed: %v", err)
	}
}

func TestMatchAppPackageRejectsWrongExtension(t *testing.T) {
	dir := t.TempDir()
	pkg := filepath.Join(dir, "game.apk")
	if err := os.WriteFile(pkg, []byte("apk-bytes"), 0o644); err != nil {
		t.Fatalf("write package: %v", err)
	}
	controller := &fakeAppController{extension: device.IOSPackageExtension}
	useFakeAppController(t, controller, nil)

	if _, _, err := MatchAppPackage("test", []string{pkg}); err == nil {
		t.Fatal("expected an extension error")
	} else if !strings.Contains(err.Error(), device.IOSPackageExtension) {
		t.Fatalf("message should name the expected extension: %q", err)
	}
	if controller.installedPath != "" {
		t.Fatalf("installer should not run, got %q", controller.installedPath)
	}
}

func TestMatchAppPackageRejectsEmptyAndDirectoryPackages(t *testing.T) {
	dir := t.TempDir()
	empty := filepath.Join(dir, "empty.apk")
	if err := os.WriteFile(empty, nil, 0o644); err != nil {
		t.Fatalf("write empty package: %v", err)
	}
	folder := filepath.Join(dir, "folder.apk")
	if err := os.Mkdir(folder, 0o755); err != nil {
		t.Fatalf("create package directory: %v", err)
	}
	controller := &fakeAppController{extension: device.AndroidPackageExtension}
	useFakeAppController(t, controller, nil)

	if _, _, err := MatchAppPackage("test", []string{empty}); err == nil {
		t.Fatal("expected an empty package error")
	}
	if _, _, err := MatchAppPackage("test", []string{folder}); err == nil {
		t.Fatal("expected a directory package error")
	} else if !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("directory package should hit the regular-file check: %q", err)
	}
	if controller.installedPath != "" {
		t.Fatalf("installer should not run, got %q", controller.installedPath)
	}
}

func TestWriteAppErrorStatusCodes(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want int
	}{
		{"too large", errAppPackageTooLarge, http.StatusRequestEntityTooLarge},
		{"slots exhausted", errTooManyPending, http.StatusTooManyRequests},
		{"unsupported", device.ErrAppManagementUnsupported, http.StatusNotImplemented},
		{"other", errors.New("boom"), http.StatusBadRequest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := echo.New()
			rec := httptest.NewRecorder()
			c := e.NewContext(httptest.NewRequest(http.MethodPost, "/api/v1/devices/test/apps", nil), rec)
			if err := writeAppError(c, tc.err); err != nil {
				t.Fatalf("writeAppError: %v", err)
			}
			if rec.Code != tc.want {
				t.Fatalf("status %d, want %d", rec.Code, tc.want)
			}
		})
	}
}
