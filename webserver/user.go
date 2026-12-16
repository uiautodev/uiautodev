package webserver

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/labstack/echo/v4"
)

const (
	// userFileName holds the per-user tokens for authenticated users.
	userFileName = "user.json"
	// userFileVersion is bumped only for breaking layout changes. Additive
	// fields stay compatible and keep the current version.
	userFileVersion = 1
)

var (
	errUserNotFound = errors.New("user not found")
	userMu          sync.Mutex
)

// UserRecord is the persisted state of one authenticated (non-anonymous)
// user, keyed by identity ID in user.json. The token is stored in plain text so
// the management UI and the user's avatar menu can show it again; user.json is
// already the trust boundary for this server's state.
type UserRecord struct {
	ID        string    `json:"id" example:"login:alice"`
	Name      string    `json:"name" example:"Alice"`
	Email     string    `json:"email,omitempty" example:"alice@example.com"`
	AvatarURL string    `json:"avatar_url,omitempty" example:"https://avatars.githubusercontent.com/u/1"`
	Role      TokenRole `json:"role"`
	Token     string    `json:"token" example:"ua-demo-token"`
	// CreatedAt and UpdatedAt are metadata only; they are omitted for records
	// created by hand.
	CreatedAt *time.Time `json:"created_at,omitempty"`
	UpdatedAt *time.Time `json:"updated_at,omitempty"`
}

// userFile is the persisted layout of user.json. The envelope version and the
// id-keyed map keep the file extensible: new top-level sections or per-user
// fields can be added without breaking older files.
type userFile struct {
	Version int                   `json:"version"`
	Users   map[string]UserRecord `json:"users"`
}

// userStorePath returns the user store path. An explicit config file override
// (tests, -config-dir isolation) keeps user.json next to config.json.
func userStorePath() string {
	configMu.Lock()
	override := configFile
	configMu.Unlock()
	if override != "" {
		return filepath.Join(filepath.Dir(override), userFileName)
	}
	return filepath.Join(GetUserConfigDir(), userFileName)
}

// loadUserFileLocked reads user.json. Caller must hold userMu.
func loadUserFileLocked() (userFile, error) {
	path := userStorePath()
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return userFile{Version: userFileVersion, Users: make(map[string]UserRecord)}, nil
		}
		return userFile{}, err
	}
	var file userFile
	if err := json.Unmarshal(data, &file); err != nil {
		return userFile{}, err
	}
	if file.Version == 0 {
		file.Version = userFileVersion
	}
	if file.Users == nil {
		file.Users = make(map[string]UserRecord)
	}
	return file, nil
}

// saveUserFileLocked writes user.json. Caller must hold userMu.
func saveUserFileLocked(file userFile) error {
	path := userStorePath()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0600)
}

// ensureUserToken returns the persistent record for an authenticated identity,
// creating a user token with the default "user" role on first use. Anonymous
// identities never get a token.
func ensureUserToken(identity Identity) (UserRecord, error) {
	if identity.Anonymous || strings.TrimSpace(identity.ID) == "" {
		return UserRecord{}, nil
	}
	userMu.Lock()
	defer userMu.Unlock()

	file, err := loadUserFileLocked()
	if err != nil {
		return UserRecord{}, err
	}
	now := time.Now()
	record, ok := file.Users[identity.ID]
	changed := false
	if !ok {
		value, err := generateAPIToken()
		if err != nil {
			return UserRecord{}, fmt.Errorf("generate user token: %w", err)
		}
		record = UserRecord{
			ID:        identity.ID,
			Name:      identity.Name,
			Email:     identity.Email,
			AvatarURL: identity.AvatarURL,
			Role:      TokenRoleUser,
			Token:     value,
			CreatedAt: &now,
			UpdatedAt: &now,
		}
		file.Users[identity.ID] = record
		if err := saveUserFileLocked(file); err != nil {
			return UserRecord{}, err
		}
		slog.Info("user token generated", "user", identity.ID)
		return record, nil
	}

	if record.ID == "" {
		record.ID = identity.ID
		changed = true
	}
	if record.Name != identity.Name && identity.Name != "" {
		record.Name = identity.Name
		changed = true
	}
	if record.Email != identity.Email {
		record.Email = identity.Email
		changed = true
	}
	if record.AvatarURL != identity.AvatarURL {
		record.AvatarURL = identity.AvatarURL
		changed = true
	}
	if !record.Role.Valid() {
		record.Role = TokenRoleUser
		changed = true
	}
	if record.Token == "" {
		value, err := generateAPIToken()
		if err != nil {
			return UserRecord{}, fmt.Errorf("generate user token: %w", err)
		}
		record.Token = value
		changed = true
	}
	if !changed {
		return record, nil
	}
	record.UpdatedAt = &now
	file.Users[identity.ID] = record
	if err := saveUserFileLocked(file); err != nil {
		return UserRecord{}, err
	}
	return record, nil
}

// listUsers returns persisted users sorted by name and id, optionally filtered
// by a case-insensitive substring of id, name or email.
func listUsers(query string) ([]UserRecord, error) {
	userMu.Lock()
	file, err := loadUserFileLocked()
	userMu.Unlock()
	if err != nil {
		return nil, err
	}
	needle := strings.ToLower(strings.TrimSpace(query))
	users := make([]UserRecord, 0, len(file.Users))
	for _, record := range file.Users {
		if needle != "" {
			haystack := strings.ToLower(record.ID + "\n" + record.Name + "\n" + record.Email)
			if !strings.Contains(haystack, needle) {
				continue
			}
		}
		users = append(users, record)
	}
	sort.Slice(users, func(i, j int) bool {
		if strings.EqualFold(users[i].Name, users[j].Name) {
			return users[i].ID < users[j].ID
		}
		return strings.ToLower(users[i].Name) < strings.ToLower(users[j].Name)
	})
	return users, nil
}

// updateUserRole changes the role of a persisted user.
func updateUserRole(id string, role TokenRole) (UserRecord, error) {
	if !role.Valid() {
		return UserRecord{}, errors.New("invalid role")
	}
	userMu.Lock()
	defer userMu.Unlock()

	file, err := loadUserFileLocked()
	if err != nil {
		return UserRecord{}, err
	}
	record, ok := file.Users[id]
	if !ok {
		return UserRecord{}, errUserNotFound
	}
	now := time.Now()
	record.Role = role
	record.UpdatedAt = &now
	file.Users[id] = record
	if err := saveUserFileLocked(file); err != nil {
		return UserRecord{}, err
	}
	return record, nil
}

// resetUserToken replaces the token of a persisted user with a fresh value.
func resetUserToken(id string) (UserRecord, error) {
	userMu.Lock()
	defer userMu.Unlock()

	file, err := loadUserFileLocked()
	if err != nil {
		return UserRecord{}, err
	}
	record, ok := file.Users[id]
	if !ok {
		return UserRecord{}, errUserNotFound
	}
	value, err := generateAPIToken()
	if err != nil {
		return UserRecord{}, fmt.Errorf("generate user token: %w", err)
	}
	now := time.Now()
	record.Token = value
	record.UpdatedAt = &now
	file.Users[id] = record
	if err := saveUserFileLocked(file); err != nil {
		return UserRecord{}, err
	}
	return record, nil
}

// findUserToken returns the user record matching value, comparing every stored
// token in constant time.
func findUserToken(value string) (UserRecord, bool, error) {
	if value == "" {
		return UserRecord{}, false, nil
	}
	userMu.Lock()
	file, err := loadUserFileLocked()
	userMu.Unlock()
	if err != nil {
		return UserRecord{}, false, err
	}
	var found UserRecord
	matched := false
	for _, record := range file.Users {
		if subtle.ConstantTimeCompare([]byte(record.Token), []byte(value)) == 1 && !matched {
			found = record
			matched = true
		}
	}
	return found, matched, nil
}

// userIDParam returns the decoded :id path parameter. Identity IDs contain
// colons (for example proxy:alice), which the frontend percent-encodes.
func userIDParam(c echo.Context) string {
	raw := c.Param("id")
	if decoded, err := url.PathUnescape(raw); err == nil {
		return decoded
	}
	return raw
}

// Lists authenticated user tokens, optionally filtered by a substring query.
//
// Request: query `q`: case-insensitive match on id, name or email
// Response: APIResponse{data: []UserRecord}
func usersListHandler(c echo.Context) error {
	users, err := listUsers(c.QueryParam("q"))
	if err != nil {
		return c.JSONPretty(http.StatusInternalServerError, APIResponse{
			Code:    500,
			Message: "failed to load users: " + err.Error(),
		}, "  ")
	}
	if users == nil {
		users = []UserRecord{}
	}
	return c.JSONPretty(http.StatusOK, APIResponse{
		Code:    0,
		Message: "ok",
		Data:    users,
	}, "  ")
}

// Updates the role of an authenticated user.
//
// Request: JSON {role: `admin`|`user`|`observer`}
// Response: APIResponse<UserRecord>
func usersPatchHandler(c echo.Context) error {
	var req struct {
		Role TokenRole `json:"role" example:"observer"`
	}
	if err := c.Bind(&req); err != nil {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{
			Code:    400,
			Message: "invalid request body: " + err.Error(),
		}, "  ")
	}
	updated, err := updateUserRole(userIDParam(c), req.Role)
	switch {
	case errors.Is(err, errUserNotFound):
		return c.JSONPretty(http.StatusNotFound, APIResponse{Code: 404, Message: "user not found"}, "  ")
	case err != nil:
		return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: err.Error()}, "  ")
	}
	return c.JSONPretty(http.StatusOK, APIResponse{Code: 0, Message: "ok", Data: updated}, "  ")
}

// Resets the token of an authenticated user to a freshly generated value.
//
// Request: none
// Response: APIResponse<UserRecord>
func usersResetTokenHandler(c echo.Context) error {
	updated, err := resetUserToken(userIDParam(c))
	switch {
	case errors.Is(err, errUserNotFound):
		return c.JSONPretty(http.StatusNotFound, APIResponse{Code: 404, Message: "user not found"}, "  ")
	case err != nil:
		return c.JSONPretty(http.StatusInternalServerError, APIResponse{
			Code:    500,
			Message: "failed to reset user token: " + err.Error(),
		}, "  ")
	}
	return c.JSONPretty(http.StatusOK, APIResponse{Code: 0, Message: "ok", Data: updated}, "  ")
}
