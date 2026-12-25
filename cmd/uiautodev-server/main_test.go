package main

import (
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"

	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStaticSPAReturnsJSON404ForUnknownAPIPath(t *testing.T) {
	e := echo.New()
	require.NoError(t, handleStaticSPA(e, fstest.MapFS{
		"index.html": {Data: []byte("<html>index</html>")},
	}, ""))

	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/devices/a-1/ui/tree", nil))

	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.NotContains(t, rec.Header().Get("Content-Type"), "text/html")
	assert.Contains(t, rec.Body.String(), `"code":404`)
}

// TestDefaultAddrListensOnAllInterfaces guards the default -addr: an empty
// host binds every interface, so phones on the LAN can reach the dashboard.
func TestDefaultAddrListensOnAllInterfaces(t *testing.T) {
	host, port, err := net.SplitHostPort(defaultAddr)
	require.NoError(t, err)
	assert.Empty(t, host, "default -addr must not restrict the host")
	assert.Equal(t, "33299", port)
}
