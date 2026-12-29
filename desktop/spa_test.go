package main

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/uiautodev/uiautodev/frontend"
)

func TestMain(m *testing.M) {
	// Keep tests independent of a developer's frontend dev server environment.
	os.Unsetenv("FRONTEND_DEVSERVER_URL")
	os.Exit(m.Run())
}

func newTestSPAHandler() http.Handler {
	return newSPAAssetHandler(fstest.MapFS{
		"index.html":            {Data: []byte("<html>index</html>")},
		"_app/immutable/app.js": {Data: []byte("console.log('ok')")},
		"multi-device.html":     {Data: []byte("<html>multi</html>")},
	})
}

func serveSPARequest(h http.Handler, method, target string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestSPAAssetHandlerDoesNotServeHTMLForUnknownAPI(t *testing.T) {
	h := newTestSPAHandler()
	rec := serveSPARequest(h, http.MethodGet, "/api/v1/devices/a-1/ui/tree")
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.NotContains(t, rec.Header().Get("Content-Type"), "text/html")
}

func TestSPAAssetHandlerFallsBackForDeviceRoutes(t *testing.T) {
	h := newTestSPAHandler()
	for _, target := range []string{
		"/device/a-123",
		"/device/s-abc/embed",
		"/device/serial.with.dots",
		"/device/a-123?mode=readonly",
		"/plugins/abc",
		"/device",
	} {
		t.Run(target, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "http://wails.local"+target, nil)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			assert.Equal(t, http.StatusOK, rec.Code)
			assert.Contains(t, rec.Header().Get("Content-Type"), "text/html")
			assert.Equal(t, "no-cache", rec.Header().Get("Cache-Control"))
			assert.Equal(t, "<html>index</html>", rec.Body.String())
			assert.Equal(t, strconv.Itoa(len("<html>index</html>")), rec.Header().Get("Content-Length"))
		})
	}
}

func TestSPAAssetHandlerNormalizesDuplicateSlashes(t *testing.T) {
	h := newTestSPAHandler()
	req := httptest.NewRequest(http.MethodGet, "http://wails.local/device/a-123", nil)
	req.URL.Path = "//device/a-123"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "<html>index</html>", rec.Body.String())
}

func TestSPAAssetHandlerServesExistingAssets(t *testing.T) {
	h := newTestSPAHandler()

	root := serveSPARequest(h, http.MethodGet, "/")
	assert.Equal(t, http.StatusOK, root.Code)
	assert.Equal(t, "<html>index</html>", root.Body.String())
	assert.Equal(t, "no-cache", root.Header().Get("Cache-Control"))

	index := serveSPARequest(h, http.MethodGet, "/index.html")
	assert.Equal(t, http.StatusOK, index.Code)
	assert.Equal(t, "no-cache", index.Header().Get("Cache-Control"))

	asset := serveSPARequest(h, http.MethodGet, "/_app/immutable/app.js")
	assert.Equal(t, http.StatusOK, asset.Code)
	assert.Equal(t, "console.log('ok')", asset.Body.String())

	page := serveSPARequest(h, http.MethodGet, "/multi-device")
	assert.Equal(t, http.StatusOK, page.Code)
	assert.Equal(t, "<html>multi</html>", page.Body.String())
	assert.Equal(t, "no-cache", page.Header().Get("Cache-Control"))
}

func TestSPAAssetHandlerKeepsAsset404(t *testing.T) {
	h := newTestSPAHandler()
	for _, target := range []string{
		"/_app/immutable/missing.js",
		"/missing.js",
		"/favicon.ico",
		"/device/../_app/missing.js",
	} {
		t.Run(target, func(t *testing.T) {
			rec := serveSPARequest(h, http.MethodGet, target)
			assert.Equal(t, http.StatusNotFound, rec.Code)
			assert.NotContains(t, rec.Body.String(), "index")
		})
	}
}

func TestSPAAssetHandlerWithEmbeddedFrontend(t *testing.T) {
	assets, err := fs.Sub(frontend.Assets, "build")
	require.NoError(t, err)
	h := newSPAAssetHandler(assets)

	rec := serveSPARequest(h, http.MethodGet, "/device/a-123")
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Header().Get("Content-Type"), "text/html")
	assert.Contains(t, rec.Body.String(), "<!doctype html>")
}

func TestSPAAssetHandlerOnlyFallsBackForGetAndHead(t *testing.T) {
	h := newTestSPAHandler()

	post := serveSPARequest(h, http.MethodPost, "/device/a-123")
	assert.Equal(t, http.StatusNotFound, post.Code)
	assert.False(t, strings.Contains(post.Body.String(), "index"))

	missingAsset := serveSPARequest(h, http.MethodPost, "/_app/immutable/missing.js")
	assert.Equal(t, http.StatusNotFound, missingAsset.Code)

	head := serveSPARequest(h, http.MethodHead, "/device/a-123")
	assert.Equal(t, http.StatusOK, head.Code)
	assert.Equal(t, "", head.Body.String())
}

func TestSPAAssetHandlerWithoutIndexDoesNotFallback(t *testing.T) {
	h := newSPAAssetHandler(fstest.MapFS{})
	appRoot := serveSPARequest(h, http.MethodGet, "/_app")
	assert.NotEqual(t, http.StatusOK, appRoot.Code)
	assert.NotContains(t, appRoot.Body.String(), "<html>index</html>")
	rec := serveSPARequest(h, http.MethodGet, "/device/a-123")
	assert.NotEqual(t, http.StatusOK, rec.Code)
	assert.NotContains(t, rec.Body.String(), "<html>index</html>")
}

func TestRestoreHeaderDropsMissedAssetHeaders(t *testing.T) {
	h := http.Header{}
	h.Set("X-Keep", "1")
	saved := h.Clone()
	h.Set("Content-Length", "999")
	h.Set("Content-Type", "text/plain")
	h.Set("X-Extra", "leak")

	restoreHeader(h, saved)

	assert.Equal(t, "1", h.Get("X-Keep"))
	assert.Empty(t, h.Get("Content-Length"))
	assert.Empty(t, h.Get("Content-Type"))
	assert.Empty(t, h.Get("X-Extra"))
}

func TestNotFoundInterceptorIgnoresLateWrites(t *testing.T) {
	rec := httptest.NewRecorder()
	iw := &notFoundInterceptor{ResponseWriter: rec}
	iw.Header().Set("X-Content-Type-Options", "nosniff")
	iw.WriteHeader(http.StatusNotFound)
	_, _ = iw.Write([]byte("missing"))
	iw.WriteHeader(http.StatusOK)

	assert.True(t, iw.notFound)
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "", rec.Body.String())
	assert.Equal(t, http.ResponseWriter(rec), iw.Unwrap())
}
