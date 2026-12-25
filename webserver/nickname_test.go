package webserver

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"
)

func nicknameCookie(name string) *http.Cookie {
	return &http.Cookie{
		Name:  nicknameCookieName,
		Value: base64.RawURLEncoding.EncodeToString([]byte(name)),
	}
}

func TestAnonymousNicknameCookieIsApplied(t *testing.T) {
	useTempConfig(t)
	e := newIdentityProbe(t)
	_, identity := probe(t, e, "203.0.113.5:1234", nil, nicknameCookie("Alice"))
	if !identity.Anonymous {
		t.Fatalf("expected anonymous identity, got %+v", identity)
	}
	if identity.Name != "Alice" || identity.Nickname != "Alice" {
		t.Fatalf("nickname not applied: %+v", identity)
	}
	if identity.Source != AuthSourceAnonymous {
		t.Fatalf("unexpected source: %s", identity.Source)
	}
}

// TestNicknameCookieIgnoresInvalidValues pins that a tampered or stale cookie
// cannot leak an unbounded or invisible name into occupancy listings.
func TestNicknameCookieIgnoresInvalidValues(t *testing.T) {
	useTempConfig(t)
	e := newIdentityProbe(t)
	cases := map[string]string{
		"bad base64":          "%%%%",
		"control char":        base64.RawURLEncoding.EncodeToString([]byte("a\nb")),
		"empty":               base64.RawURLEncoding.EncodeToString([]byte("   ")),
		"too long":            base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("a", nicknameMaxRunes+1))),
		"invalid base64":      "not-base64",
		"bidi override":       base64.RawURLEncoding.EncodeToString([]byte("a\u202eb")),
		"zero width":          base64.RawURLEncoding.EncodeToString([]byte("\u200b")),
		"line separator":      base64.RawURLEncoding.EncodeToString([]byte("a\u2028b")),
		"paragraph separator": base64.RawURLEncoding.EncodeToString([]byte("a\u2029b")),
	}
	for name, value := range cases {
		t.Run(name, func(t *testing.T) {
			_, identity := probe(t, e, "203.0.113.5:1234", nil, &http.Cookie{
				Name:  nicknameCookieName,
				Value: value,
			})
			if identity.Name != "Anonymous" || identity.Nickname != "" {
				t.Fatalf("invalid nickname cookie accepted: %+v", identity)
			}
		})
	}
}

func TestNormalizeNickname(t *testing.T) {
	name, err := normalizeNickname("  Alice  ")
	if err != nil || name != "Alice" {
		t.Fatalf("normal nickname rejected: %q %v", name, err)
	}
	invalid := map[string]string{
		"empty":               "   ",
		"control char":        "a\nb",
		"bidi override":       "a\u202eb",
		"zero width":          "\u200b",
		"line separator":      "a\u2028b",
		"paragraph separator": "a\u2029b",
		"too long":            strings.Repeat("a", nicknameMaxRunes+1),
	}
	for label, raw := range invalid {
		t.Run(label, func(t *testing.T) {
			if name, err := normalizeNickname(raw); err == nil {
				t.Fatalf("expected %q to be rejected, got %q", raw, name)
			}
		})
	}
}

func newNicknameProbe(t *testing.T) *echo.Echo {
	t.Helper()
	e := echo.New()
	e.Use(identityMiddleware())
	e.GET("/api/v1/me", meHandler)
	e.PATCH("/api/v1/me", nicknamePatchHandler)
	e.PUT("/api/v1/me/nickname", nicknamePatchHandler)
	return e
}

func nicknameMe(t *testing.T, e *echo.Echo, cookies ...*http.Cookie) (*httptest.ResponseRecorder, MeResponse) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	req.RemoteAddr = "203.0.113.5:1234"
	for _, cookie := range cookies {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	var payload struct {
		Data MeResponse `json:"data"`
	}
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			t.Fatalf("decode me response: %v", err)
		}
	}
	return rec, payload.Data
}

func TestNicknamePatchHandlerStoresName(t *testing.T) {
	useTempConfig(t)
	e := newNicknameProbe(t)

	rec, before := nicknameMe(t, e)
	if rec.Code != http.StatusOK || before.Nickname != "" {
		t.Fatalf("expected an unnamed identity, got %d %+v", rec.Code, before)
	}
	session := findCookie(rec.Result().Cookies(), sessionCookieName)
	if session == nil {
		t.Fatalf("expected a %s cookie", sessionCookieName)
	}

	req := httptest.NewRequest(http.MethodPatch, "/api/v1/me", strings.NewReader(`{"nickname":"  Alice  "}`))
	req.RemoteAddr = "203.0.113.5:1234"
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	req.AddCookie(session)
	putRec := httptest.NewRecorder()
	e.ServeHTTP(putRec, req)
	if putRec.Code != http.StatusOK {
		t.Fatalf("nickname PATCH failed: %d %s", putRec.Code, putRec.Body.String())
	}
	var payload struct {
		Data MeResponse `json:"data"`
	}
	if err := json.Unmarshal(putRec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode nickname response: %v", err)
	}
	if payload.Data.Nickname != "Alice" || payload.Data.Name != "Alice" {
		t.Fatalf("nickname not normalized or applied: %+v", payload.Data)
	}

	nameCookie := findCookie(putRec.Result().Cookies(), nicknameCookieName)
	if nameCookie == nil {
		t.Fatalf("expected a %s cookie, got %v", nicknameCookieName, putRec.Result().Cookies())
	}
	if !nameCookie.HttpOnly {
		t.Fatalf("nickname cookie must stay HttpOnly")
	}

	_, after := nicknameMe(t, e, session, nameCookie)
	if after.Nickname != "Alice" || after.Name != "Alice" {
		t.Fatalf("nickname not persisted in the cookie: %+v", after)
	}
	if after.ID != before.ID {
		t.Fatalf("nickname must not change the session identity: %s != %s", after.ID, before.ID)
	}
}

func TestNicknamePatchThroughFullRouter(t *testing.T) {
	useTempConfig(t)
	e := CreateEchoServerWithConfig(ServerConfig{DisableDeviceListing: true})
	defer CloseCluster()

	meReq := httptest.NewRequest(http.MethodGet, mePath, nil)
	meReq.RemoteAddr = "203.0.113.5:1234"
	meRec := httptest.NewRecorder()
	e.ServeHTTP(meRec, meReq)
	if meRec.Code != http.StatusOK {
		t.Fatalf("GET %s failed: %d %s", mePath, meRec.Code, meRec.Body.String())
	}
	session := findCookie(meRec.Result().Cookies(), sessionCookieName)
	if session == nil {
		t.Fatalf("expected a %s cookie", sessionCookieName)
	}

	req := httptest.NewRequest(http.MethodPatch, mePath, strings.NewReader(`{"nickname":"Router"}`))
	req.RemoteAddr = "203.0.113.5:1234"
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	req.AddCookie(session)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH %s failed: %d %s", mePath, rec.Code, rec.Body.String())
	}
	var payload struct {
		Data MeResponse `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if payload.Data.Nickname != "Router" {
		t.Fatalf("nickname not applied: %+v", payload.Data)
	}
}

func TestLegacyNicknamePutAlias(t *testing.T) {
	useTempConfig(t)
	e := newNicknameProbe(t)
	session := &http.Cookie{Name: sessionCookieName, Value: "0123456789abcdef0123456789abcdef"}

	req := httptest.NewRequest(http.MethodPut, "/api/v1/me/nickname", strings.NewReader(`{"nickname":"Legacy"}`))
	req.RemoteAddr = "203.0.113.5:1234"
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	req.AddCookie(session)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("legacy nickname alias failed: %d %s", rec.Code, rec.Body.String())
	}
}

func TestNicknamePatchHandlerValidation(t *testing.T) {
	useTempConfig(t)
	e := newNicknameProbe(t)
	session := &http.Cookie{Name: sessionCookieName, Value: "0123456789abcdef0123456789abcdef"}
	cases := map[string]string{
		"empty":               `{"nickname":"   "}`,
		"too long":            `{"nickname":"` + strings.Repeat("a", nicknameMaxRunes+1) + `"}`,
		"control char":        `{"nickname":"a\u0007b"}`,
		"bidi override":       `{"nickname":"a\u202eb"}`,
		"zero width":          `{"nickname":"\u200b"}`,
		"line separator":      `{"nickname":"a\u2028b"}`,
		"paragraph separator": `{"nickname":"a\u2029b"}`,
		"invalid json":        `{"nickname":`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPatch, "/api/v1/me", strings.NewReader(body))
			req.RemoteAddr = "203.0.113.5:1234"
			req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
			req.AddCookie(session)
			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("expected 400, got %d: %s", rec.Code, rec.Body.String())
			}
		})
	}
}

func TestNicknamePatchHandlerRejectsAuthenticatedCallers(t *testing.T) {
	e := echo.New()
	e.Use(func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			c.Set(identityContextKey, &requestIdentity{
				Identity:  Identity{ID: "login:alice", Name: "alice"},
				SessionID: "0123456789abcdef0123456789abcdef",
				Source:    AuthSourceLogin,
			})
			return next(c)
		}
	})
	e.PATCH("/api/v1/me", nicknamePatchHandler)

	req := httptest.NewRequest(http.MethodPatch, "/api/v1/me", strings.NewReader(`{"nickname":"Alice"}`))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409, got %d: %s", rec.Code, rec.Body.String())
	}
}

func findCookie(cookies []*http.Cookie, name string) *http.Cookie {
	for _, cookie := range cookies {
		if cookie.Name == name {
			return cookie
		}
	}
	return nil
}
