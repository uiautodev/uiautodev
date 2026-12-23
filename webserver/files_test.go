package webserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/uiautodev/uiautodev/webserver/cluster"
	"github.com/uiautodev/uiautodev/webserver/device"
)

type fakeFileDevice struct {
	*device.DemoDevice
	files       map[string]string
	dirs        map[string]bool
	writes      []string
	deletes     []string
	mkdirs      []string
	lastSize    int64
	listErr     error
	openErr     error
	writeErr    error
	deleteErr   error
	mkdirErr    error
	listContent string
}

func newFakeFileDevice() *fakeFileDevice {
	return &fakeFileDevice{
		DemoDevice: device.NewDemoDevice("test"),
		files:      map[string]string{"/sdcard/hello world.txt": "hello file"},
		dirs:       map[string]bool{"/": true, "/sdcard": true},
	}
}

func (f *fakeFileDevice) ListDirectory(_ context.Context, p string) (*device.DeviceFileList, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	if !f.dirs[p] {
		return nil, device.ErrNotDirectory
	}
	list := &device.DeviceFileList{Path: p, Files: []device.DeviceFile{}}
	for filePath, content := range f.files {
		if path.Dir(filePath) == p {
			list.Files = append(list.Files, device.DeviceFile{
				Name: path.Base(filePath), Path: filePath, Type: device.FileTypeFile, Size: int64(len(content)),
			})
		}
	}
	for dir := range f.dirs {
		if dir != "/" && path.Dir(dir) == p {
			list.Files = append(list.Files, device.DeviceFile{
				Name: path.Base(dir), Path: dir, Type: device.FileTypeDirectory,
			})
		}
	}
	return list, nil
}

func (f *fakeFileDevice) OpenFile(_ context.Context, p string) (io.ReadCloser, error) {
	if f.openErr != nil {
		return nil, f.openErr
	}
	content, ok := f.files[p]
	if !ok {
		return nil, device.ErrPathNotFound
	}
	return io.NopCloser(strings.NewReader(content)), nil
}

func (f *fakeFileDevice) WriteFile(_ context.Context, p string, r io.Reader, size int64) error {
	if f.writeErr != nil {
		return f.writeErr
	}
	data, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	f.writes = append(f.writes, p)
	f.lastSize = size
	f.files[p] = string(data)
	return nil
}

func (f *fakeFileDevice) DeleteFile(_ context.Context, p string) error {
	if f.deleteErr != nil {
		return f.deleteErr
	}
	if _, ok := f.files[p]; !ok {
		return device.ErrPathNotFound
	}
	delete(f.files, p)
	f.deletes = append(f.deletes, p)
	return nil
}

func (f *fakeFileDevice) CreateDirectory(_ context.Context, p string) error {
	if f.mkdirErr != nil {
		return f.mkdirErr
	}
	f.dirs[p] = true
	f.mkdirs = append(f.mkdirs, p)
	return nil
}

func registerFakeFileDevice(t *testing.T, deviceID string, fake *fakeFileDevice) {
	t.Helper()
	device.RegisterRemoteDeviceResolver(func(id string) (device.Device, bool) {
		if id == deviceID {
			return fake, true
		}
		return nil, false
	})
	t.Cleanup(func() {
		device.RegisterRemoteDeviceResolver(nil)
		presenceManagerInstance.ReleaseDevice(deviceID)
		deviceManagerInstance.ReleaseDevice(deviceID)
	})
}

func TestDecodeDeviceFilePath(t *testing.T) {
	cases := []struct {
		raw  string
		want string
		err  bool
	}{
		{"", "/", false},
		{"sdcard/hello%20world.txt", "/sdcard/hello world.txt", false},
		{"%2Fsdcard%2Fupload", "/sdcard/upload", false},
		{"/sdcard//foo/../bar", "/sdcard/bar", false},
		{"bad%zz", "", true},
		{"sdcard/%00", "", true},
	}
	for _, tc := range cases {
		e := echo.New()
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		rec := httptest.NewRecorder()
		c := e.NewContext(req, rec)
		c.SetParamNames("*")
		c.SetParamValues(tc.raw)
		got, err := decodeDeviceFilePath(c)
		if tc.err {
			if err == nil {
				t.Errorf("decode %q should fail", tc.raw)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("decode %q = %q, %v; want %q", tc.raw, got, err, tc.want)
		}
	}
}

func TestDeviceFilesHandlers(t *testing.T) {
	useTempConfig(t)
	useSyntheticDevices(t)
	const deviceID = "m-192.0.2.1:cloudhash"
	fake := newFakeFileDevice()
	e := CreateEchoServerWithConfig(ServerConfig{DisableDeviceListing: true})
	registerFakeFileDevice(t, deviceID, fake)

	probe := httptest.NewRequest(http.MethodGet, "/", nil)
	probe.Header.Set("Authorization", "Bearer token-files")
	probe.AddCookie(nicknameCookie("files-tester"))
	filesSession := testAcquireSessionForRequest(t, e, deviceID, probe, "control")

	do := func(method, target, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, target, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer token-files")
		req.URL.Path = strings.Replace(req.URL.Path, "/api/v1/devices/"+deviceID+"/", "/api/v1/devices/"+filesSession+"/", 1)
		req.AddCookie(nicknameCookie("files-tester"))
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		return rec
	}

	// Directory listing returns JSON {path, files}.
	rec := do(http.MethodGet, "/api/v1/devices/"+deviceID+"/files/sdcard", "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var listed struct {
		Code int                   `json:"code"`
		Data device.DeviceFileList `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &listed))
	assert.Equal(t, "/sdcard", listed.Data.Path)
	require.Len(t, listed.Data.Files, 1)
	assert.Equal(t, "/sdcard/hello world.txt", listed.Data.Files[0].Path)
	assert.Equal(t, device.FileTypeFile, listed.Data.Files[0].Type)

	// File path returns the raw file stream, with percent-encoded wildcard
	// path decoded before reaching the device.
	rec = do(http.MethodGet, "/api/v1/devices/"+deviceID+"/files/sdcard/hello%20world.txt", "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "hello file", rec.Body.String())
	assert.Equal(t, "application/octet-stream", rec.Header().Get("Content-Type"))

	// Missing file is 404.
	rec = do(http.MethodGet, "/api/v1/devices/"+deviceID+"/files/sdcard/missing", "")
	assert.Equal(t, http.StatusNotFound, rec.Code)

	// PUT file streams into the device path.
	rec = do(http.MethodPut, "/api/v1/devices/"+deviceID+"/files/sdcard/uploaded%20file.txt", "new content")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, []string{"/sdcard/uploaded file.txt"}, fake.writes)
	assert.Equal(t, "new content", fake.files["/sdcard/uploaded file.txt"])

	// PUT directories creates a directory.
	rec = do(http.MethodPut, "/api/v1/devices/"+deviceID+"/directories/sdcard/new%20dir", "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, []string{"/sdcard/new dir"}, fake.mkdirs)

	// DELETE removes the file.
	rec = do(http.MethodDelete, "/api/v1/devices/"+deviceID+"/files/sdcard/uploaded%20file.txt", "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, []string{"/sdcard/uploaded file.txt"}, fake.deletes)

	// Unsupported platform returns 400.
	const demoID = "d-no-files"
	device.RegisterRemoteDeviceResolver(func(id string) (device.Device, bool) {
		if id == demoID {
			return device.NewDemoDevice("no-files"), true
		}
		if id == deviceID {
			return fake, true
		}
		return nil, false
	})
	t.Cleanup(func() {
		presenceManagerInstance.ReleaseDevice(demoID)
		deviceManagerInstance.ReleaseDevice(demoID)
	})
	demoReq := httptest.NewRequest(http.MethodGet, "/api/v1/devices/"+demoID+"/files/sdcard", nil)
	demoReq.Header.Set("Authorization", "Bearer token-files")
	demoReq.AddCookie(nicknameCookie("files-tester"))
	attachTestSession(t, e, demoID, demoReq, "control")
	rec = httptest.NewRecorder()
	e.ServeHTTP(rec, demoReq)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestDeviceFilesReadOnlyRejectsWrites(t *testing.T) {
	e := echo.New()
	called := false
	handler := func(c echo.Context) error {
		called = true
		return c.NoContent(http.StatusOK)
	}
	body := "x"
	req := httptest.NewRequest(http.MethodPut, "/api/v1/devices/m-x:y/files/sdcard/a.txt", strings.NewReader(body))
	req = req.WithContext(cluster.WithPresenceReadOnly(req.Context(), true))
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	c.SetParamNames("device_id", "*")
	c.SetParamValues("m-x:y", "sdcard/a.txt")
	// The read-only check runs before device lookup.
	_ = deviceFilesPutHandler(c)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("read-only file write status = %d, want 403: %s", rec.Code, rec.Body.String())
	}
	assert.False(t, called)
	_ = handler

	req = httptest.NewRequest(http.MethodPut, "/api/v1/devices/m-x:y/directories/sdcard/dir", nil)
	req = req.WithContext(cluster.WithPresenceReadOnly(req.Context(), true))
	rec = httptest.NewRecorder()
	c = e.NewContext(req, rec)
	c.SetParamNames("device_id", "*")
	c.SetParamValues("m-x:y", "sdcard/dir")
	_ = deviceDirectoriesPutHandler(c)
	assert.Equal(t, http.StatusForbidden, rec.Code)

	req = httptest.NewRequest(http.MethodDelete, "/api/v1/devices/m-x:y/files/sdcard/a.txt", nil)
	req = req.WithContext(cluster.WithPresenceReadOnly(req.Context(), true))
	rec = httptest.NewRecorder()
	c = e.NewContext(req, rec)
	c.SetParamNames("device_id", "*")
	c.SetParamValues("m-x:y", "sdcard/a.txt")
	_ = deviceFilesDeleteHandler(c)
	assert.Equal(t, http.StatusForbidden, rec.Code)
}

func TestDeviceFilesDeviceErrorMapping(t *testing.T) {
	useTempConfig(t)
	useSyntheticDevices(t)
	const deviceID = "m-192.0.2.1:errhash"
	fake := newFakeFileDevice()
	fake.listErr = device.ErrPathNotFound
	e := CreateEchoServerWithConfig(ServerConfig{DisableDeviceListing: true})
	registerFakeFileDevice(t, deviceID, fake)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/devices/"+deviceID+"/files/sdcard/missing", nil)
	req.Header.Set("Authorization", "Bearer token-files-err")
	req.AddCookie(nicknameCookie("files-tester"))
	attachTestSession(t, e, deviceID, req, "control")
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusNotFound, rec.Code)
	_ = errors.Is
}
