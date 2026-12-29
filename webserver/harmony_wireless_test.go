package webserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func stubHarmonyWireless(t *testing.T, targets []string, listErr, connectErr, disconnectErr error) *[]string {
	t.Helper()
	oldList, oldConnect, oldDisconnect := harmonyListTargets, harmonyConnectWireless, harmonyDisconnectWireless
	t.Cleanup(func() {
		harmonyListTargets = oldList
		harmonyConnectWireless = oldConnect
		harmonyDisconnectWireless = oldDisconnect
	})
	calls := &[]string{}
	harmonyListTargets = func(ctx context.Context) ([]string, error) {
		return targets, listErr
	}
	harmonyConnectWireless = func(ctx context.Context, address string) (string, error) {
		*calls = append(*calls, "connect:"+address)
		return address, connectErr
	}
	harmonyDisconnectWireless = func(ctx context.Context, address string) (string, error) {
		*calls = append(*calls, "disconnect:"+address)
		return address, disconnectErr
	}
	return calls
}

func harmonyWirelessTestServer() *echo.Echo {
	e := echo.New()
	e.Use(func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			if role := c.Request().Header.Get("X-Test-Token-Role"); role != "" {
				c.Set(identityContextKey, &requestIdentity{
					Identity: Identity{ID: "token:test", Name: "Test", TokenRole: TokenRole(role)},
					Source:   AuthSourceToken,
				})
			}
			return next(c)
		}
	})
	e.GET(harmonyWirelessPath, harmonyWirelessListHandler)
	e.POST(harmonyWirelessPath, harmonyWirelessConnectHandler)
	e.DELETE(harmonyWirelessTargetPath, harmonyWirelessDisconnectHandler)
	return e
}

type harmonyWirelessListResponse struct {
	Code int `json:"code"`
	Data struct {
		Targets []HarmonyWirelessTargetState `json:"targets"`
	} `json:"data"`
}

func TestHarmonyWirelessListAndConnect(t *testing.T) {
	useTempConfig(t)
	calls := stubHarmonyWireless(t, []string{"192.168.1.100:8710"}, nil, nil, nil)
	e := harmonyWirelessTestServer()

	// Empty list returns an empty array rather than null.
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, harmonyWirelessPath, nil))
	require.Equal(t, http.StatusOK, rec.Code)
	var empty harmonyWirelessListResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &empty))
	assert.NotNil(t, empty.Data.Targets)
	assert.Empty(t, empty.Data.Targets)

	// Connect without a port uses the hdc default port and persists the address.
	rec = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, harmonyWirelessPath, strings.NewReader(`{"address":"192.168.1.100"}`))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	e.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, []string{"connect:192.168.1.100:8710"}, *calls)

	saved, err := getHarmonyWirelessTargets()
	require.NoError(t, err)
	require.Len(t, saved, 1)
	assert.Equal(t, "192.168.1.100:8710", saved[0].Address)

	// A second connect for the same normalized address does not duplicate it.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, harmonyWirelessPath, strings.NewReader(`{"address":"192.168.1.100:8710"}`))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	e.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	saved, err = getHarmonyWirelessTargets()
	require.NoError(t, err)
	assert.Len(t, saved, 1)

	// GET reports saved targets with their live hdc connection state.
	rec = httptest.NewRecorder()
	e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, harmonyWirelessPath, nil))
	require.Equal(t, http.StatusOK, rec.Code)
	var list harmonyWirelessListResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &list))
	require.Len(t, list.Data.Targets, 1)
	assert.Equal(t, "192.168.1.100:8710", list.Data.Targets[0].Address)
	assert.True(t, list.Data.Targets[0].Connected)
}

func TestHarmonyWirelessConnectValidationAndFailure(t *testing.T) {
	useTempConfig(t)
	calls := stubHarmonyWireless(t, nil, nil, nil, nil)
	e := harmonyWirelessTestServer()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, harmonyWirelessPath, strings.NewReader(`{"address":"tcp://bad"}`))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	e.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Empty(t, *calls)

	harmonyConnectWireless = func(ctx context.Context, address string) (string, error) {
		*calls = append(*calls, "connect:"+address)
		return address, errors.New("connect failed")
	}
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, harmonyWirelessPath, strings.NewReader(`{"address":"192.168.1.100:5555"}`))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	e.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.Contains(t, rec.Body.String(), "connect failed")
	saved, err := getHarmonyWirelessTargets()
	require.NoError(t, err)
	assert.Empty(t, saved)
}

func TestHarmonyWirelessDisconnect(t *testing.T) {
	useTempConfig(t)
	calls := stubHarmonyWireless(t, nil, nil, nil, errors.New("hdc unavailable"))
	require.NoError(t, addHarmonyWirelessTarget("192.168.1.100:5555"))
	e := harmonyWirelessTestServer()

	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, harmonyWirelessPath+"/192.168.1.100%3A5555", nil))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, []string{"disconnect:192.168.1.100:5555"}, *calls)
	saved, err := getHarmonyWirelessTargets()
	require.NoError(t, err)
	assert.Empty(t, saved)
}

func TestReconnectHarmonyWirelessTargets(t *testing.T) {
	useTempConfig(t)
	calls := stubHarmonyWireless(t, []string{"192.168.1.100:5555"}, nil, nil, nil)
	require.NoError(t, addHarmonyWirelessTarget("192.168.1.100:5555"))
	require.NoError(t, addHarmonyWirelessTarget("192.168.1.200:5555"))

	reconnectHarmonyWirelessTargets(context.Background())
	assert.Equal(t, []string{"connect:192.168.1.200:5555"}, *calls)
}

func TestHarmonyWirelessListIgnoresListError(t *testing.T) {
	useTempConfig(t)
	stubHarmonyWireless(t, nil, errors.New("hdc missing"), nil, nil)
	require.NoError(t, addHarmonyWirelessTarget("192.168.1.100:5555"))
	e := harmonyWirelessTestServer()

	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, harmonyWirelessPath, nil))
	require.Equal(t, http.StatusOK, rec.Code)
	var list harmonyWirelessListResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &list))
	require.Len(t, list.Data.Targets, 1)
	assert.False(t, list.Data.Targets[0].Connected)
}

func TestHarmonyWirelessWritesRejectObserverToken(t *testing.T) {
	useTempConfig(t)
	calls := stubHarmonyWireless(t, nil, nil, nil, nil)
	require.NoError(t, addHarmonyWirelessTarget("192.168.1.100:5555"))
	e := harmonyWirelessTestServer()

	post := func() *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, harmonyWirelessPath, strings.NewReader(`{"address":"192.168.1.200:5555"}`))
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		req.Header.Set("X-Test-Token-Role", string(TokenRoleObserver))
		e.ServeHTTP(rec, req)
		return rec
	}
	rec := post()
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "observer")
	assert.Empty(t, *calls, "observer must not trigger hdc tconn")

	deleteRec := httptest.NewRecorder()
	deleteReq := httptest.NewRequest(http.MethodDelete, harmonyWirelessPath+"/192.168.1.100%3A5555", nil)
	deleteReq.Header.Set("X-Test-Token-Role", string(TokenRoleObserver))
	e.ServeHTTP(deleteRec, deleteReq)
	assert.Equal(t, http.StatusForbidden, deleteRec.Code, deleteRec.Body.String())
	assert.Empty(t, *calls, "observer must not disconnect shared hdc targets")

	saved, err := getHarmonyWirelessTargets()
	require.NoError(t, err)
	require.Len(t, saved, 1, "rejected writes must not change the saved config")
	assert.Equal(t, "192.168.1.100:5555", saved[0].Address)
}

func TestHarmonyWirelessWritesAllowNonObserverToken(t *testing.T) {
	useTempConfig(t)
	calls := stubHarmonyWireless(t, nil, nil, nil, nil)
	e := harmonyWirelessTestServer()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, harmonyWirelessPath, strings.NewReader(`{"address":"192.168.1.200:5555"}`))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	req.Header.Set("X-Test-Token-Role", string(TokenRoleUser))
	e.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, []string{"connect:192.168.1.200:5555"}, *calls)
}

func TestHarmonyWirelessWritesRequireIdentityWhenConfigured(t *testing.T) {
	useTempConfig(t)
	cfg := defaultAccessConfig()
	cfg.Auth.RequireIdentity = true
	_, err := setAccessConfig(cfg)
	require.NoError(t, err)
	calls := stubHarmonyWireless(t, nil, nil, nil, nil)
	require.NoError(t, addHarmonyWirelessTarget("192.168.1.100:5555"))
	e := harmonyWirelessTestServer()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, harmonyWirelessPath, strings.NewReader(`{"address":"192.168.1.200:5555"}`))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	e.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusUnauthorized, rec.Code, rec.Body.String())

	deleteRec := httptest.NewRecorder()
	e.ServeHTTP(deleteRec, httptest.NewRequest(http.MethodDelete, harmonyWirelessPath+"/192.168.1.100%3A5555", nil))
	assert.Equal(t, http.StatusUnauthorized, deleteRec.Code, deleteRec.Body.String())
	assert.Empty(t, *calls)
}
