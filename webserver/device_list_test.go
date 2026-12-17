package webserver

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/assert"
)

func TestDevicesHandlerInvalidPlatform(t *testing.T) {
	e := echo.New()
	e.GET("/api/v1/devices", devicesHandler)

	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/devices?platform=bogus", nil))
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), `invalid platform filter \"bogus\": valid platforms are android, ios, harmony, demo, myt`)
}
