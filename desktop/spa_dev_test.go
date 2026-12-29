//go:build !production

package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestSPAAssetHandlerSkipsFallbackWithDevServer(t *testing.T) {
	dev := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "dev-not-found", http.StatusNotFound)
	}))
	defer dev.Close()
	t.Setenv("FRONTEND_DEVSERVER_URL", dev.URL)

	h := newTestSPAHandler()
	rec := serveSPARequest(h, http.MethodGet, "/device/a-123")
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Contains(t, rec.Body.String(), "dev-not-found")
}
