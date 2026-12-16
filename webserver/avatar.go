package webserver

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/labstack/echo/v4"
)

const (
	// avatarMaxUploadBytes bounds the multipart upload so a single request
	// cannot exhaust memory or disk.
	avatarMaxUploadBytes = 2 << 20
	// avatarMaxDimension rejects decompression bombs before decoding pixels.
	avatarMaxDimension = 1024
	// avatarUploadBodySlack leaves room for the multipart headers and boundary.
	avatarUploadBodySlack = 1 << 20
)

var (
	// avatarMaxStoredFiles bounds how many avatars stay on disk. The oldest
	// files are evicted when an upload would exceed the cap; it is a variable
	// so tests can shrink it.
	avatarMaxStoredFiles = 1024
	// avatarMaxStorageBytes bounds the total size of stored avatars for the
	// same reason.
	avatarMaxStorageBytes int64 = 128 << 20
	// staleAvatarAge removes avatars abandoned by expired anonymous sessions.
	// It is a variable so tests can shorten it.
	staleAvatarAge = 180 * 24 * time.Hour
)

var (
	errInvalidAvatar     = errors.New("invalid avatar image")
	errAvatarStorageFull = errors.New("avatar storage limit reached; try again after old avatars expire")
	avatarMu             sync.Mutex
)

// avatarStorageDir keeps uploaded avatars next to the active config file so
// -config-dir isolation and per-test config overrides apply to them too.
func avatarStorageDir() string {
	configMu.Lock()
	override := configFile
	configMu.Unlock()
	if override != "" {
		return filepath.Join(filepath.Dir(override), "avatars")
	}
	return filepath.Join(GetUserConfigDir(), "avatars")
}

// avatarFilePath hashes the identity id so arbitrary proxy user ids can never
// escape the avatar directory.
func avatarFilePath(identityID string) string {
	sum := sha256.Sum256([]byte(identityID))
	return filepath.Join(avatarStorageDir(), hex.EncodeToString(sum[:])+".png")
}

// uploadedAvatarURL returns the cache-busted public URL of an uploaded avatar,
// or an empty string when the identity has none.
func uploadedAvatarURL(identityID string) string {
	if strings.TrimSpace(identityID) == "" {
		return ""
	}
	info, err := os.Stat(avatarFilePath(identityID))
	if err != nil || !info.Mode().IsRegular() {
		return ""
	}
	version := strconv.FormatInt(info.ModTime().UnixNano(), 36) + "-" + strconv.FormatInt(info.Size(), 36)
	return "/avatars/" + url.PathEscape(identityID) + "?v=" + version
}

// resolveAvatarURL prefers a locally uploaded avatar over the identity-provided
// avatar_url (for example X-Forwarded-Avatar).
func resolveAvatarURL(identityID, fallback string) string {
	if uploaded := uploadedAvatarURL(identityID); uploaded != "" {
		return uploaded
	}
	return fallback
}

// cleanupStaleAvatarsLocked removes avatars older than staleAvatarAge.
// Caller must hold avatarMu.
func cleanupStaleAvatarsLocked(dir string, now time.Time) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	cutoff := now.Add(-staleAvatarAge)
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasSuffix(name, ".png") && !strings.HasPrefix(name, ".avatar-") {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() || !info.ModTime().Before(cutoff) {
			continue
		}
		os.Remove(filepath.Join(dir, name))
	}
}

// saveUploadedAvatar validates and normalizes the uploaded image to PNG, then
// atomically replaces the identity's stored avatar. It also enforces the
// directory-wide count/size caps so expired anonymous sessions cannot grow the
// avatar directory without bound.
func saveUploadedAvatar(identityID string, data []byte) error {
	if strings.TrimSpace(identityID) == "" {
		return errors.New("identity unavailable")
	}
	if len(data) == 0 {
		return fmt.Errorf("%w: file is empty", errInvalidAvatar)
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("%w: upload a PNG, JPEG or GIF image", errInvalidAvatar)
	}
	if config.Width <= 0 || config.Height <= 0 || config.Width > avatarMaxDimension || config.Height > avatarMaxDimension {
		return fmt.Errorf("%w: dimensions must be between 1 and %d pixels", errInvalidAvatar, avatarMaxDimension)
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("%w: cannot decode image", errInvalidAvatar)
	}

	var encoded bytes.Buffer
	if err := png.Encode(&encoded, img); err != nil {
		return fmt.Errorf("encode avatar: %w", err)
	}

	path := avatarFilePath(identityID)
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create avatar directory: %w", err)
	}

	avatarMu.Lock()
	defer avatarMu.Unlock()

	now := time.Now()
	cleanupStaleAvatarsLocked(dir, now)
	if avatarMaxStoredFiles < 1 || int64(encoded.Len()) > avatarMaxStorageBytes {
		return errAvatarStorageFull
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("read avatar directory: %w", err)
	}
	others := make([]avatarDirEntry, 0, len(entries))
	count := 1 // the avatar being written
	total := int64(encoded.Len())
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasSuffix(name, ".png") {
			continue
		}
		entryPath := filepath.Join(dir, name)
		if entryPath == path {
			// The existing file is replaced, so it does not count toward the cap.
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		others = append(others, avatarDirEntry{path: entryPath, size: info.Size(), modTime: info.ModTime()})
		count++
		total += info.Size()
	}
	sort.Slice(others, func(i, j int) bool {
		if others[i].modTime.Equal(others[j].modTime) {
			return others[i].path < others[j].path
		}
		return others[i].modTime.Before(others[j].modTime)
	})
	for _, oldest := range others {
		if count <= avatarMaxStoredFiles && total <= avatarMaxStorageBytes {
			break
		}
		if err := os.Remove(oldest.path); err != nil && !os.IsNotExist(err) {
			continue
		}
		count--
		total -= oldest.size
	}
	if count > avatarMaxStoredFiles || total > avatarMaxStorageBytes {
		return errAvatarStorageFull
	}

	tmp, err := os.CreateTemp(dir, ".avatar-*.tmp")
	if err != nil {
		return fmt.Errorf("create avatar file: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(encoded.Bytes()); err != nil {
		tmp.Close()
		return fmt.Errorf("write avatar: %w", err)
	}
	if err := tmp.Chmod(0o644); err != nil {
		tmp.Close()
		return fmt.Errorf("chmod avatar: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close avatar: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("replace avatar: %w", err)
	}
	cleanup = false
	return nil
}

// avatarDirEntry is one stored avatar considered for quota eviction.
type avatarDirEntry struct {
	path    string
	size    int64
	modTime time.Time
}

// deleteUploadedAvatar removes the identity's custom avatar. Missing files are
// already in the desired state.
func deleteUploadedAvatar(identityID string) error {
	if strings.TrimSpace(identityID) == "" {
		return nil
	}
	avatarMu.Lock()
	defer avatarMu.Unlock()
	if err := os.Remove(avatarFilePath(identityID)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// Uploads or replaces the caller's avatar image.
//
// Request: multipart/form-data with the avatar image in the `file` field (PNG, JPEG or GIF, up to 2 MB, max 1024 pixels per side)
// Response: APIResponse<MeResponse>
func avatarPutHandler(c echo.Context) error {
	identity, ok := identityFrom(c)
	if !ok {
		return c.JSONPretty(http.StatusInternalServerError, APIResponse{
			Code:    500,
			Message: "identity unavailable",
		}, "  ")
	}
	if strings.TrimSpace(identity.ID) == "" {
		return c.JSONPretty(http.StatusInternalServerError, APIResponse{
			Code:    500,
			Message: "identity unavailable",
		}, "  ")
	}
	c.Request().Body = http.MaxBytesReader(c.Response().Writer, c.Request().Body, avatarMaxUploadBytes+avatarUploadBodySlack)
	fileHeader, err := c.FormFile("file")
	if err != nil {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{
			Code:    400,
			Message: "missing file field: " + err.Error(),
		}, "  ")
	}
	if fileHeader.Size > avatarMaxUploadBytes {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{
			Code:    400,
			Message: "avatar image is too large (max 2 MB)",
		}, "  ")
	}
	src, err := fileHeader.Open()
	if err != nil {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{
			Code:    400,
			Message: "failed to open upload: " + err.Error(),
		}, "  ")
	}
	defer src.Close()
	data, err := io.ReadAll(io.LimitReader(src, avatarMaxUploadBytes+1))
	if err != nil {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{
			Code:    400,
			Message: "failed to read upload: " + err.Error(),
		}, "  ")
	}
	if len(data) > avatarMaxUploadBytes {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{
			Code:    400,
			Message: "avatar image is too large (max 2 MB)",
		}, "  ")
	}
	if err := saveUploadedAvatar(identity.ID, data); err != nil {
		status := http.StatusInternalServerError
		switch {
		case errors.Is(err, errInvalidAvatar):
			status = http.StatusBadRequest
		case errors.Is(err, errAvatarStorageFull):
			status = http.StatusInsufficientStorage
		}
		return c.JSONPretty(status, APIResponse{Code: status, Message: err.Error()}, "  ")
	}
	return meHandler(c)
}

// Removes the caller's uploaded avatar, restoring the default or proxy avatar.
//
// Request: none
// Response: APIResponse<MeResponse>
func avatarDeleteHandler(c echo.Context) error {
	identity, ok := identityFrom(c)
	if !ok {
		return c.JSONPretty(http.StatusInternalServerError, APIResponse{
			Code:    500,
			Message: "identity unavailable",
		}, "  ")
	}
	if err := deleteUploadedAvatar(identity.ID); err != nil {
		return c.JSONPretty(http.StatusInternalServerError, APIResponse{
			Code:    500,
			Message: "failed to delete avatar: " + err.Error(),
		}, "  ")
	}
	return meHandler(c)
}

// Returns an identity's uploaded avatar image.
//
// Request: none
// Response: PNG image bytes
func avatarGetHandler(c echo.Context) error {
	raw := c.Param("id")
	identityID, err := url.PathUnescape(raw)
	if err != nil {
		identityID = raw
	}
	data, err := os.ReadFile(avatarFilePath(identityID))
	if err != nil {
		if os.IsNotExist(err) {
			return c.JSONPretty(http.StatusNotFound, APIResponse{
				Code:    404,
				Message: "avatar not found",
			}, "  ")
		}
		return c.JSONPretty(http.StatusInternalServerError, APIResponse{
			Code:    500,
			Message: "failed to read avatar: " + err.Error(),
		}, "  ")
	}
	c.Response().Header().Set("X-Content-Type-Options", "nosniff")
	c.Response().Header().Set("Content-Security-Policy", "default-src 'none'")
	c.Response().Header().Set("Cache-Control", "public, max-age=3600")
	return c.Blob(http.StatusOK, "image/png", data)
}
