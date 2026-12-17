package webserver

import (
	"bytes"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/labstack/echo/v4"
)

func newAvatarProbe() *echo.Echo {
	e := echo.New()
	e.Use(identityMiddleware())
	e.GET("/api/v1/me", meHandler)
	e.PUT("/api/v1/me/avatar", avatarPutHandler)
	e.DELETE("/api/v1/me/avatar", avatarDeleteHandler)
	e.GET("/avatars/:id", avatarGetHandler)
	return e
}

func testAvatarPNG(t *testing.T, width, height int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for x := 0; x < width; x++ {
		img.SetRGBA(x, 0, color.RGBA{R: 0x33, G: 0x66, B: 0xcc, A: 0xff})
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode test png: %v", err)
	}
	return buf.Bytes()
}

func avatarUploadRequest(t *testing.T, data []byte, cookies ...*http.Cookie) *http.Request {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", "avatar.png")
	if err != nil {
		t.Fatalf("create form file: %v", err)
	}
	if _, err := part.Write(data); err != nil {
		t.Fatalf("write form file: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}
	req := httptest.NewRequest(http.MethodPut, "/api/v1/me/avatar", &body)
	req.RemoteAddr = "203.0.113.5:1234"
	req.Header.Set(echo.HeaderContentType, writer.FormDataContentType())
	for _, cookie := range cookies {
		req.AddCookie(cookie)
	}
	return req
}

func avatarMe(t *testing.T, e *echo.Echo, cookies ...*http.Cookie) (*httptest.ResponseRecorder, MeResponse) {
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

func avatarSession(seed string) *http.Cookie {
	return &http.Cookie{Name: sessionCookieName, Value: strings.Repeat(seed, 32)}
}

func TestAvatarUploadServeAndDelete(t *testing.T) {
	useTempConfig(t)
	e := newAvatarProbe()
	session := avatarSession("a")

	_, before := avatarMe(t, e, session)
	if before.AvatarURL != "" {
		t.Fatalf("expected no avatar initially, got %q", before.AvatarURL)
	}

	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, avatarUploadRequest(t, testAvatarPNG(t, 3, 3), session))
	if rec.Code != http.StatusOK {
		t.Fatalf("avatar PUT failed: %d %s", rec.Code, rec.Body.String())
	}
	var uploaded struct {
		Data MeResponse `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &uploaded); err != nil {
		t.Fatalf("decode upload response: %v", err)
	}
	if !strings.HasPrefix(uploaded.Data.AvatarURL, "/avatars/") || !strings.Contains(uploaded.Data.AvatarURL, "?v=") {
		t.Fatalf("unexpected avatar url %q", uploaded.Data.AvatarURL)
	}
	if uploaded.Data.ID != before.ID {
		t.Fatalf("upload changed identity: %s != %s", uploaded.Data.ID, before.ID)
	}

	_, after := avatarMe(t, e, session)
	if after.AvatarURL != uploaded.Data.AvatarURL {
		t.Fatalf("avatar url not persisted in /me: %q != %q", after.AvatarURL, uploaded.Data.AvatarURL)
	}

	parsed, err := url.Parse(uploaded.Data.AvatarURL)
	if err != nil {
		t.Fatalf("parse avatar url: %v", err)
	}
	avatarReq := httptest.NewRequest(http.MethodGet, parsed.RequestURI(), nil)
	avatarRec := httptest.NewRecorder()
	e.ServeHTTP(avatarRec, avatarReq)
	if avatarRec.Code != http.StatusOK {
		t.Fatalf("avatar GET failed: %d %s", avatarRec.Code, avatarRec.Body.String())
	}
	if ct := avatarRec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "image/png") {
		t.Fatalf("unexpected content type %q", ct)
	}
	img, err := png.Decode(bytes.NewReader(avatarRec.Body.Bytes()))
	if err != nil {
		t.Fatalf("served avatar is not a PNG: %v", err)
	}
	if img.Bounds().Dx() != 3 || img.Bounds().Dy() != 3 {
		t.Fatalf("unexpected served avatar dimensions: %v", img.Bounds())
	}

	delReq := httptest.NewRequest(http.MethodDelete, "/api/v1/me/avatar", nil)
	delReq.RemoteAddr = "203.0.113.5:1234"
	delReq.AddCookie(session)
	delRec := httptest.NewRecorder()
	e.ServeHTTP(delRec, delReq)
	if delRec.Code != http.StatusOK {
		t.Fatalf("avatar DELETE failed: %d %s", delRec.Code, delRec.Body.String())
	}
	var deleted struct {
		Data MeResponse `json:"data"`
	}
	if err := json.Unmarshal(delRec.Body.Bytes(), &deleted); err != nil {
		t.Fatalf("decode delete response: %v", err)
	}
	if deleted.Data.AvatarURL != "" {
		t.Fatalf("avatar url must be empty after delete, got %q", deleted.Data.AvatarURL)
	}
	missing := httptest.NewRecorder()
	e.ServeHTTP(missing, httptest.NewRequest(http.MethodGet, parsed.RequestURI(), nil))
	if missing.Code != http.StatusNotFound {
		t.Fatalf("expected old avatar to be gone, got %d", missing.Code)
	}
}

func TestAvatarUploadValidation(t *testing.T) {
	useTempConfig(t)
	e := newAvatarProbe()
	session := avatarSession("b")

	cases := map[string][]byte{
		"not an image":        []byte("not an image"),
		"oversized dimension": testAvatarPNG(t, avatarMaxDimension+1, 1),
		"too large":           bytes.Repeat([]byte("x"), avatarMaxUploadBytes+1),
	}
	for name, data := range cases {
		t.Run(name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, avatarUploadRequest(t, data, session))
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("expected 400, got %d: %s", rec.Code, rec.Body.String())
			}
		})
	}

	req := httptest.NewRequest(http.MethodPut, "/api/v1/me/avatar", strings.NewReader(`{}`))
	req.RemoteAddr = "203.0.113.5:1234"
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	req.AddCookie(session)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 without a file, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestAvatarKeepsIdentitiesIsolated(t *testing.T) {
	useTempConfig(t)
	e := newAvatarProbe()
	alice := avatarSession("c")
	bob := avatarSession("d")

	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, avatarUploadRequest(t, testAvatarPNG(t, 2, 2), alice))
	if rec.Code != http.StatusOK {
		t.Fatalf("alice upload failed: %d %s", rec.Code, rec.Body.String())
	}
	_, bobMe := avatarMe(t, e, bob)
	if bobMe.AvatarURL != "" {
		t.Fatalf("bob should not see alice's avatar: %q", bobMe.AvatarURL)
	}
}

func TestAvatarUploadShowsInUserList(t *testing.T) {
	useTempConfig(t)
	cfg := defaultAccessConfig()
	cfg.Auth.TrustedProxies = []string{"127.0.0.1/32"}
	if _, err := setAccessConfig(cfg); err != nil {
		t.Fatalf("save config: %v", err)
	}
	e := newAvatarProbe()
	e.GET("/api/v1/users", usersListHandler)

	proxyReq := func(method, target string, body io.Reader, contentType string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, body)
		req.RemoteAddr = "127.0.0.1:5555"
		req.Header.Set("X-Forwarded-User", "alice")
		req.Header.Set("X-Forwarded-Preferred-Username", "Alice")
		req.Header.Set("X-Forwarded-Avatar", "https://example.com/alice.png")
		if contentType != "" {
			req.Header.Set(echo.HeaderContentType, contentType)
		}
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		return rec
	}
	listUsersViaHTTP := func() []UserRecord {
		rec := proxyReq(http.MethodGet, "/api/v1/users", nil, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("list users failed: %d %s", rec.Code, rec.Body.String())
		}
		var payload struct {
			Data []UserRecord `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			t.Fatalf("decode users: %v", err)
		}
		for _, user := range payload.Data {
			if user.ID == "proxy:alice" {
				return []UserRecord{user}
			}
		}
		t.Fatalf("proxy:alice missing from user list: %+v", payload.Data)
		return nil
	}

	// The first /me call persists the user record with the proxy avatar.
	meRec := proxyReq(http.MethodGet, "/api/v1/me", nil, "")
	if meRec.Code != http.StatusOK {
		t.Fatalf("me failed: %d %s", meRec.Code, meRec.Body.String())
	}
	before := listUsersViaHTTP()
	if before[0].AvatarURL != "https://example.com/alice.png" {
		t.Fatalf("expected proxy avatar in user list, got %q", before[0].AvatarURL)
	}

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", "avatar.png")
	if err != nil {
		t.Fatalf("create form file: %v", err)
	}
	if _, err := part.Write(testAvatarPNG(t, 4, 4)); err != nil {
		t.Fatalf("write form file: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close writer: %v", err)
	}
	uploadRec := proxyReq(http.MethodPut, "/api/v1/me/avatar", &body, writer.FormDataContentType())
	if uploadRec.Code != http.StatusOK {
		t.Fatalf("proxy avatar upload failed: %d %s", uploadRec.Code, uploadRec.Body.String())
	}
	var uploaded struct {
		Data MeResponse `json:"data"`
	}
	if err := json.Unmarshal(uploadRec.Body.Bytes(), &uploaded); err != nil {
		t.Fatalf("decode upload: %v", err)
	}
	if !strings.HasPrefix(uploaded.Data.AvatarURL, "/avatars/") {
		t.Fatalf("uploaded avatar must override proxy url, got %q", uploaded.Data.AvatarURL)
	}

	after := listUsersViaHTTP()
	if after[0].AvatarURL != uploaded.Data.AvatarURL {
		t.Fatalf("user list must show uploaded avatar %q, got %q", uploaded.Data.AvatarURL, after[0].AvatarURL)
	}

	delRec := proxyReq(http.MethodDelete, "/api/v1/me/avatar", nil, "")
	if delRec.Code != http.StatusOK {
		t.Fatalf("delete failed: %d %s", delRec.Code, delRec.Body.String())
	}
	restored := listUsersViaHTTP()
	if restored[0].AvatarURL != "https://example.com/alice.png" {
		t.Fatalf("deleted avatar must fall back to proxy url, got %q", restored[0].AvatarURL)
	}
}

func TestAvatarOverridesProxyAvatarAndOccupantShowsUploaded(t *testing.T) {
	useTempConfig(t)
	cfg := defaultAccessConfig()
	cfg.Auth.TrustedProxies = []string{"127.0.0.1/32"}
	if _, err := setAccessConfig(cfg); err != nil {
		t.Fatalf("save config: %v", err)
	}
	e := newAvatarProbe()
	proxyReq := func(method, target string, body io.Reader, contentType string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, body)
		req.RemoteAddr = "127.0.0.1:5555"
		req.Header.Set("X-Forwarded-User", "alice")
		req.Header.Set("X-Forwarded-Preferred-Username", "Alice")
		req.Header.Set("X-Forwarded-Avatar", "https://example.com/alice.png")
		if contentType != "" {
			req.Header.Set(echo.HeaderContentType, contentType)
		}
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		return rec
	}

	meRec := proxyReq(http.MethodGet, "/api/v1/me", nil, "")
	if meRec.Code != http.StatusOK {
		t.Fatalf("me failed: %d %s", meRec.Code, meRec.Body.String())
	}
	var initial struct {
		Data MeResponse `json:"data"`
	}
	if err := json.Unmarshal(meRec.Body.Bytes(), &initial); err != nil {
		t.Fatalf("decode me: %v", err)
	}
	if initial.Data.AvatarURL != "https://example.com/alice.png" {
		t.Fatalf("expected proxy avatar fallback, got %q", initial.Data.AvatarURL)
	}

	// Build a multipart body for the proxy request by hand.
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", "avatar.png")
	if err != nil {
		t.Fatalf("create form file: %v", err)
	}
	if _, err := part.Write(testAvatarPNG(t, 4, 4)); err != nil {
		t.Fatalf("write form file: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close writer: %v", err)
	}
	uploadRec := proxyReq(http.MethodPut, "/api/v1/me/avatar", &body, writer.FormDataContentType())
	if uploadRec.Code != http.StatusOK {
		t.Fatalf("proxy avatar upload failed: %d %s", uploadRec.Code, uploadRec.Body.String())
	}
	var uploaded struct {
		Data MeResponse `json:"data"`
	}
	if err := json.Unmarshal(uploadRec.Body.Bytes(), &uploaded); err != nil {
		t.Fatalf("decode upload: %v", err)
	}
	if !strings.HasPrefix(uploaded.Data.AvatarURL, "/avatars/") {
		t.Fatalf("uploaded avatar must override proxy url, got %q", uploaded.Data.AvatarURL)
	}

	occ := occupantFromSessions(Identity{ID: "proxy:alice", Name: "Alice", AvatarURL: "https://example.com/alice.png"}, 1, time.Now())
	if occ.AvatarURL != uploaded.Data.AvatarURL {
		t.Fatalf("occupant must show uploaded avatar %q, got %q", uploaded.Data.AvatarURL, occ.AvatarURL)
	}

	delRec := proxyReq(http.MethodDelete, "/api/v1/me/avatar", nil, "")
	if delRec.Code != http.StatusOK {
		t.Fatalf("delete failed: %d %s", delRec.Code, delRec.Body.String())
	}
	var deleted struct {
		Data MeResponse `json:"data"`
	}
	if err := json.Unmarshal(delRec.Body.Bytes(), &deleted); err != nil {
		t.Fatalf("decode delete: %v", err)
	}
	if deleted.Data.AvatarURL != "https://example.com/alice.png" {
		t.Fatalf("deleted avatar must fall back to proxy url, got %q", deleted.Data.AvatarURL)
	}
}

func useAvatarLimits(t *testing.T, files int, maxBytes int64, stale time.Duration) {
	t.Helper()
	originalFiles, originalBytes, originalAge := avatarMaxStoredFiles, avatarMaxStorageBytes, staleAvatarAge
	avatarMaxStoredFiles, avatarMaxStorageBytes, staleAvatarAge = files, maxBytes, stale
	t.Cleanup(func() {
		avatarMaxStoredFiles, avatarMaxStorageBytes, staleAvatarAge = originalFiles, originalBytes, originalAge
	})
}

func TestAvatarStorageEvictsOldestWhenFull(t *testing.T) {
	useTempConfig(t)
	useAvatarLimits(t, 2, 128<<20, time.Hour)
	data := testAvatarPNG(t, 2, 2)
	if err := saveUploadedAvatar("anon:a", data); err != nil {
		t.Fatalf("save a: %v", err)
	}
	old := time.Now().Add(-2 * time.Minute)
	if err := os.Chtimes(avatarFilePath("anon:a"), old, old); err != nil {
		t.Fatalf("age a: %v", err)
	}
	if err := saveUploadedAvatar("anon:b", data); err != nil {
		t.Fatalf("save b: %v", err)
	}
	if err := saveUploadedAvatar("anon:c", data); err != nil {
		t.Fatalf("save c: %v", err)
	}
	if uploadedAvatarURL("anon:a") != "" {
		t.Fatalf("oldest avatar should be evicted at the file cap")
	}
	if uploadedAvatarURL("anon:b") == "" || uploadedAvatarURL("anon:c") == "" {
		t.Fatalf("recent avatars should survive the file cap")
	}
}

func TestAvatarStorageRemovesStaleAndRespectsByteCap(t *testing.T) {
	useTempConfig(t)
	useAvatarLimits(t, 10, 128<<20, time.Hour)
	data := testAvatarPNG(t, 2, 2)
	if err := saveUploadedAvatar("anon:old", data); err != nil {
		t.Fatalf("save stale: %v", err)
	}
	stale := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(avatarFilePath("anon:old"), stale, stale); err != nil {
		t.Fatalf("age stale avatar: %v", err)
	}
	if err := saveUploadedAvatar("anon:fresh", data); err != nil {
		t.Fatalf("save fresh: %v", err)
	}
	if uploadedAvatarURL("anon:old") != "" {
		t.Fatalf("stale avatar should be cleaned on upload")
	}

	info, err := os.Stat(avatarFilePath("anon:fresh"))
	if err != nil {
		t.Fatalf("stat fresh avatar: %v", err)
	}
	avatarMaxStorageBytes = info.Size() + 1
	if err := saveUploadedAvatar("anon:second", data); err != nil {
		t.Fatalf("save second: %v", err)
	}
	if uploadedAvatarURL("anon:fresh") != "" {
		t.Fatalf("oldest avatar should be evicted at the byte cap")
	}
	if uploadedAvatarURL("anon:second") == "" {
		t.Fatalf("new avatar should fit within the byte cap")
	}

	avatarMaxStorageBytes = 1
	if err := saveUploadedAvatar("anon:third", data); !errors.Is(err, errAvatarStorageFull) {
		t.Fatalf("expected storage full error, got %v", err)
	}
}

func TestAvatarUploadRejectsWhenStorageFull(t *testing.T) {
	useTempConfig(t)
	useAvatarLimits(t, 10, 1, time.Hour)
	e := newAvatarProbe()
	req := avatarUploadRequest(t, testAvatarPNG(t, 2, 2), avatarSession("e"))
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	if rec.Code != http.StatusInsufficientStorage {
		t.Fatalf("expected 507 when storage is full, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestAvatarRequiresIdentityWhenConfigured(t *testing.T) {
	useTempConfig(t)
	cfg := defaultAccessConfig()
	cfg.Auth.RequireIdentity = true
	cfg.Auth.TrustedProxies = []string{"127.0.0.1/32"}
	if _, err := setAccessConfig(cfg); err != nil {
		t.Fatalf("save config: %v", err)
	}
	if err := saveUploadedAvatar("proxy:alice", testAvatarPNG(t, 2, 2)); err != nil {
		t.Fatalf("save avatar: %v", err)
	}
	e := newAvatarProbe()
	avatarPath := "/avatars/" + url.PathEscape("proxy:alice")

	anonReq := httptest.NewRequest(http.MethodGet, avatarPath, nil)
	anonReq.RemoteAddr = "203.0.113.5:1234"
	anonRec := httptest.NewRecorder()
	e.ServeHTTP(anonRec, anonReq)
	if anonRec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous avatar GET must be rejected when identity is required, got %d", anonRec.Code)
	}

	uploadRec := httptest.NewRecorder()
	e.ServeHTTP(uploadRec, avatarUploadRequest(t, testAvatarPNG(t, 2, 2), avatarSession("f")))
	if uploadRec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous avatar PUT must be rejected when identity is required, got %d", uploadRec.Code)
	}

	authReq := httptest.NewRequest(http.MethodGet, avatarPath, nil)
	authReq.RemoteAddr = "127.0.0.1:5555"
	authReq.Header.Set("X-Forwarded-User", "alice")
	authReq.Header.Set("X-Forwarded-Preferred-Username", "Alice")
	authRec := httptest.NewRecorder()
	e.ServeHTTP(authRec, authReq)
	if authRec.Code != http.StatusOK {
		t.Fatalf("authenticated avatar GET failed: %d %s", authRec.Code, authRec.Body.String())
	}
	if ct := authRec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "image/png") {
		t.Fatalf("unexpected content type %q", ct)
	}
}
