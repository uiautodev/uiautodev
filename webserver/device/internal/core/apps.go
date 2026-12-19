package core

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

const (
	// AndroidPackageExtension is the installable Android package format.
	AndroidPackageExtension = ".apk"
	// IOSPackageExtension is the installable iOS package format.
	IOSPackageExtension = ".ipa"
	// HarmonyPackageExtension is the installable HarmonyOS package format.
	HarmonyPackageExtension = ".hap"
)

// AppInstallTimeout bounds a single install on the device. Installs stream the
// whole package, so a game-sized bundle can legitimately take minutes.
const AppInstallTimeout = 10 * time.Minute

// AppScope selects which installed apps a listing should include.
type AppScope string

const (
	AppScopeUser   AppScope = "user"
	AppScopeSystem AppScope = "system"
	AppScopeAll    AppScope = "all"
)

func (s AppScope) Valid() bool {
	switch s {
	case AppScopeUser, AppScopeSystem, AppScopeAll:
		return true
	default:
		return false
	}
}

// ParseAppScope parses an optional scope value, defaulting to user.
func ParseAppScope(value string) (AppScope, error) {
	if value == "" {
		return AppScopeUser, nil
	}
	scope := AppScope(value)
	if !scope.Valid() {
		return "", fmt.Errorf("invalid app scope %q: expected user, system or all", value)
	}
	return scope, nil
}

// CurrentApp describes the foreground app.
type CurrentApp struct {
	AppID    string `json:"app_id" example:"com.android.settings"`
	Activity string `json:"activity,omitempty" example:".Settings"`
}

// ErrAppManagementUnsupported is returned for platforms without app APIs.
var ErrAppManagementUnsupported = errors.New("app management is not supported on this device")

// ValidatePackageExtension rejects packages that are not of the platform's
// installable format. The extension check mirrors what the platform installers
// enforce, so the HTTP layer can answer before streaming a large upload.
func ValidatePackageExtension(localPath, ext string) error {
	if strings.TrimSpace(localPath) == "" {
		return errors.New("package path is required")
	}
	if !strings.EqualFold(filepath.Ext(localPath), ext) {
		return fmt.Errorf("expected a %s package, got %q", ext, filepath.Base(localPath))
	}
	return nil
}
