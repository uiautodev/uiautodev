package main

import (
	"bytes"
	"io/fs"
	"maps"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// newSPAAssetHandler serves embedded frontend assets and falls back to
// index.html for client-side routes such as /device/<id>. The Wails asset
// server only resolves exact files (or matching .html files) and returns 404
// for dynamic routes that are not prerendered.
func newSPAAssetHandler(assets fs.FS) http.Handler {
	files := application.AssetFileServerFS(assets)
	// A configured frontend dev server proxies requests itself; falling back to
	// the embedded build would hide dev server errors behind stale assets.
	if devServerURL() != "" {
		return files
	}
	indexHTML, err := fs.ReadFile(assets, "index.html")
	if err != nil {
		return files
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cleanPath := cleanURLPath(r.URL.Path)
		r = withCleanPath(r, cleanPath)
		if isHTMLRoute(r, cleanPath) {
			w.Header().Set("Cache-Control", "no-cache")
		}
		if !isSPAFallbackRequest(r, cleanPath) {
			files.ServeHTTP(w, r)
			return
		}
		savedHeaders := w.Header().Clone()
		iw := &notFoundInterceptor{ResponseWriter: w}
		files.ServeHTTP(iw, r)
		if !iw.notFound {
			return
		}
		restoreHeader(w.Header(), savedHeaders)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeContent(w, r, "index.html", time.Time{}, bytes.NewReader(indexHTML))
	})
}

func cleanURLPath(raw string) string {
	cleaned := path.Clean("/" + strings.TrimPrefix(raw, "/"))
	return cleaned
}

func withCleanPath(r *http.Request, cleanPath string) *http.Request {
	if r.URL.Path == cleanPath && r.URL.RawPath == "" {
		return r
	}
	clone := r.Clone(r.Context())
	clone.URL.Path = cleanPath
	clone.URL.RawPath = ""
	return clone
}

func isHTMLRoute(r *http.Request, cleanPath string) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	if cleanPath == "/" || cleanPath == "/index.html" || strings.HasSuffix(cleanPath, ".html") {
		return true
	}
	return isSPAFallbackRequest(r, cleanPath)
}

// isSPAFallbackRequest reports whether a missed asset request should receive
// index.html. Missing static assets keep their 404 so the browser does not
// try to execute HTML as a script or stylesheet.
func isSPAFallbackRequest(r *http.Request, cleanPath string) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	if cleanPath == "/api" || strings.HasPrefix(cleanPath, "/api/") {
		return false
	}
	if strings.HasPrefix(cleanPath, "/_app/") || cleanPath == "/_app" || cleanPath == "/favicon.ico" {
		return false
	}
	if strings.HasPrefix(cleanPath, "/device/") {
		return true
	}
	return path.Ext(cleanPath) == ""
}

// notFoundInterceptor suppresses a 404 response so the caller can serve the
// SPA fallback instead.
type notFoundInterceptor struct {
	http.ResponseWriter
	wroteHeader bool
	notFound    bool
}

func (w *notFoundInterceptor) WriteHeader(code int) {
	if w.wroteHeader || w.notFound {
		return
	}
	if code == http.StatusNotFound {
		w.notFound = true
		return
	}
	w.wroteHeader = true
	w.ResponseWriter.WriteHeader(code)
}

func (w *notFoundInterceptor) Write(p []byte) (int, error) {
	if w.notFound {
		return len(p), nil
	}
	w.wroteHeader = true
	return w.ResponseWriter.Write(p)
}

func (w *notFoundInterceptor) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

// restoreHeader resets dst to the headers captured before a fallback request
// so headers emitted for the intercepted 404 do not leak into index.html.
func restoreHeader(dst, src http.Header) {
	clear(dst)
	maps.Copy(dst, src)
}
