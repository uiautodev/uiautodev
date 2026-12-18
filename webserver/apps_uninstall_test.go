package webserver

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/labstack/echo/v4"

	"github.com/uiautodev/uiautodev/webserver/device"
)

func runUninstallHandler(t *testing.T, appID string) (*httptest.ResponseRecorder, APIResponse) {
	t.Helper()
	e := echo.New()
	req := httptest.NewRequest(http.MethodDelete, "/api/v1/devices/test/apps/"+appID, nil)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	c.SetParamNames("device_id", "app_id")
	c.SetParamValues("test", appID)
	if err := appUninstallHandler(c); err != nil {
		t.Fatalf("handler: %v", err)
	}
	var response APIResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode response %q: %v", rec.Body.String(), err)
	}
	return rec, response
}

func TestAppUninstallHandler(t *testing.T) {
	controller := &fakeAppController{}
	useFakeAppController(t, controller, nil)

	rec, response := runUninstallHandler(t, "com.example.app")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if response.Code != 0 || response.Message != "ok" {
		t.Fatalf("response = %+v", response)
	}
	if controller.uninstalledAppID != "com.example.app" {
		t.Fatalf("uninstalled app = %q", controller.uninstalledAppID)
	}
	data, ok := response.Data.(map[string]any)
	if !ok || data["app_id"] != "com.example.app" {
		t.Fatalf("data = %#v", response.Data)
	}
}

func TestAppUninstallHandlerRequiresAppID(t *testing.T) {
	controller := &fakeAppController{}
	useFakeAppController(t, controller, nil)

	rec, response := runUninstallHandler(t, "")
	if rec.Code != http.StatusBadRequest || response.Message == "" {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if controller.uninstalledAppID != "" {
		t.Fatalf("uninstalled app = %q", controller.uninstalledAppID)
	}
}

func TestAppUninstallHandlerReportsControllerErrors(t *testing.T) {
	controller := &fakeAppController{uninstallErr: errors.New("uninstall refused")}
	useFakeAppController(t, controller, nil)

	rec, response := runUninstallHandler(t, "com.example.app")
	if rec.Code != http.StatusBadRequest || response.Message != "uninstall refused" {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
}

func TestAppUninstallHandlerUnsupportedPlatform(t *testing.T) {
	useFakeAppController(t, nil, device.ErrAppManagementUnsupported)

	rec, _ := runUninstallHandler(t, "com.example.app")
	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
}
