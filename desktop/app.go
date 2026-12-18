package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"github.com/uiautodev/uiautodev/internal/update"
	"github.com/uiautodev/uiautodev/version"
	"github.com/uiautodev/uiautodev/webserver"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/wailsapp/wails/v3/pkg/application"
)

// App struct
type App struct {
	app        *application.App
	echoServer *echo.Echo
	// apiToken is a per-process secret that guards cluster management routes.
	// It is only exposed through the Wails bridge, so web pages cannot mutate
	// cluster settings through the CORS-enabled local API.
	apiToken string
	// onAppInstallDrop captures drop feedback in tests; production leaves it nil
	// and events go through the Wails app.
	onAppInstallDrop func(appInstallDropEvent)
}

// NewApp creates a new App application struct
func NewApp() *App {
	apiToken, err := randomToken()
	if err != nil {
		slog.Warn("failed to generate api token", "error", err)
	}
	return &App{apiToken: apiToken}
}

func randomToken() (string, error) {
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

// GetAPIToken returns the per-process desktop API token.
func (a *App) GetAPIToken() string {
	return a.apiToken
}

// desktopBaseConfig returns the config shared by the embedded server and the
// config exposed to the frontend. The desktop app is a single-user client, so
// Android devices connected over adb TCP (ip:port) are listed by default; the
// standalone server keeps them hidden unless --allow-remote is enabled.
func desktopBaseConfig() webserver.ServerConfig {
	return webserver.ServerConfig{
		DisableDeviceListing: false,
		Audience:             webserver.AudienceDesktop,
		AllowRemote:          true,
		Version:              version.Version,
		BuildTime:            version.BuildTime,
		GitCommit:            version.GitCommit,
	}
}

// ServiceStartup is called by Wails when the application starts.
func (a *App) ServiceStartup(_ context.Context, _ application.ServiceOptions) error {
	initLogger("app.log")
	defer logPanic()
	slog.Info("app startup", "pid", os.Getpid())
	update.CleanupOldExecutables()
	// The wails frontend is served by the wails AssetServer (a different origin),
	// so CORS must be enabled; the trusted desktop environment needs no password.
	webserver.SetAudience(webserver.AudienceDesktop)
	config := desktopBaseConfig()
	config.CORS = true
	config.DisablePluginAuth = true
	config.APIToken = a.apiToken
	config.StartIOSWDAWatcher = true
	config.Quit = func() {
		if a.app != nil {
			a.app.Quit()
		}
	}
	config.OnLocaleChange = func(string) {
		if a.app != nil {
			application.InvokeSync(func() {
				a.app.Menu.Set(createMenu(a))
			})
		}
	}
	a.echoServer = webserver.CreateEchoServerWithConfig(config)
	go func() {
		slog.Info("starting HTTP API server", "addr", "localhost:44944")
		err := a.echoServer.Start("localhost:44944")
		slog.Info("HTTP API server exited", "err", err)
	}()
	return nil
}

// shutdown is called when the app is closing
func (a *App) shutdown() {
	slog.Info("app shutdown")
	if logFile != nil {
		logFile.Close()
	}
	webserver.CloseProxyLogger()
	if a.echoServer != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		defer cancel()
		a.echoServer.Shutdown(ctx)
	}
	webserver.CloseCluster()
}

func (a *App) GetServerConfig() webserver.ServerConfig {
	return desktopBaseConfig()
}

func SafeStringFunc(f func() (string, error)) string {
	s, err := f()
	if err != nil {
		return ""
	}
	return s
}

func (a *App) RefreshWindowTitle() {
	if a.app == nil {
		return
	}
	window := a.app.Window.Current()
	if window == nil {
		return
	}
	window.SetTitle(loadWindowTitle())
}

// CheckForUpdates runs an update check from the native menu and reports the
// result in a native dialog. Viewing details opens the in-app update section.
func (a *App) CheckForUpdates() {
	if a.app == nil {
		return
	}
	labels := currentNativeLabels()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	info, err := webserver.CheckForUpdate(ctx)
	if err != nil {
		a.app.Dialog.Error().
			SetTitle(labels.CheckUpdates).
			SetMessage(labels.CheckFailed + err.Error()).
			Show()
		return
	}
	if !info.Available {
		a.app.Dialog.Info().
			SetTitle(labels.CheckUpdates).
			SetMessage(fmt.Sprintf(labels.UpToDateFmt, info.Current)).
			Show()
		return
	}

	dialog := a.app.Dialog.Question().
		SetTitle(labels.UpdateTitle).
		SetMessage(fmt.Sprintf(labels.AvailableFmt, info.Latest, info.Current))

	updateButton := dialog.AddButton(labels.UpdateButton)
	updateButton.OnClick(func() {
		if err := webserver.StartUpdate(info); err != nil {
			a.app.Dialog.Error().
				SetTitle(labels.UpdateFailed).
				SetMessage(err.Error()).
				Show()
			return
		}
		a.OpenUpdateSettings()
	})
	viewButton := dialog.AddButton(labels.ViewDetails)
	viewButton.OnClick(a.OpenUpdateSettings)
	laterButton := dialog.AddButton(labels.Later)

	dialog.SetDefaultButton(updateButton)
	dialog.SetCancelButton(laterButton)
	dialog.Show()
}

// OpenSettings asks the frontend to open the settings page.
func (a *App) OpenSettings() {
	if a.app == nil {
		return
	}
	a.app.Event.Emit("open-settings")
}

// OpenUpdateSettings asks the frontend to navigate to the update section.
func (a *App) OpenUpdateSettings() {
	if a.app == nil {
		return
	}
	a.app.Event.Emit("open-update-settings")
}

const appInstallDroppedEvent = "app-install-dropped"

// appInstallStatus mirrors the webserver task status. The frontend keeps the
// same list in TASK_STATUS_LIST; keep both in sync.
type appInstallStatus = webserver.TaskStatus

const (
	appInstallStatusQueued    = webserver.TaskStatusQueued
	appInstallStatusRunning   = webserver.TaskStatusRunning
	appInstallStatusSucceeded = webserver.TaskStatusSucceeded
	appInstallStatusFailed    = webserver.TaskStatusFailed
)

// appInstallDropEvent keeps the browser and desktop drop feedback on the same
// shape: the screen listens for this event and shows the install progress and
// result.
type appInstallDropEvent struct {
	DeviceID string              `json:"deviceId"`
	FileName string              `json:"fileName,omitempty"`
	Status   appInstallStatus    `json:"status"`
	Stage    webserver.TaskStage `json:"stage,omitempty"`
	Percent  int                 `json:"percent"`
	Error    string              `json:"error,omitempty"`
}

// Drop installs go through these seams so desktop tests can exercise the flow
// without a device or the Wails runtime; production points them at the
// webserver helpers.
var (
	matchDroppedAppPackage = webserver.MatchAppPackage
	installDroppedAppPath  = webserver.InstallAppPathWithProgress
)

// installDroppedFiles installs the first dropped package that matches the
// device's format and reports progress to the frontend. It stays unexported so
// the Wails service does not register it as a binding: only a real file drop
// may install a local path. The match check runs before any progress event, so
// a non-package reports the error without flashing a spinner. The drop already
// carries absolute paths, so the package is installed in place instead of being
// copied through the upload endpoint. Like an HTTP install, it queues behind
// any task already running on the device.
func (a *App) installDroppedFiles(deviceID string, files []string) {
	if deviceID == "" || len(files) == 0 {
		return
	}
	localPath, name, err := matchDroppedAppPackage(deviceID, files)
	if err != nil {
		a.emitAppInstallDrop(appInstallDropEvent{DeviceID: deviceID, Status: appInstallStatusFailed, Error: err.Error()})
		return
	}
	go func() {
		event := appInstallDropEvent{DeviceID: deviceID, FileName: name, Status: appInstallStatusQueued}
		a.emitAppInstallDrop(event)
		err := installDroppedAppPath(deviceID, localPath, func() {
			event.Status = appInstallStatusRunning
			event.Stage = webserver.TaskStageInstalling
			a.emitAppInstallDrop(event)
		}, func(sent, total int64) {
			if total <= 0 {
				return
			}
			percent := int(sent * 100 / total)
			if percent > 100 {
				percent = 100
			}
			stage := webserver.TaskStageInstalling
			if sent >= total {
				// The bytes are on the device; the package manager still has to
				// verify and commit, and it exposes no percentage for that.
				stage = webserver.TaskStageFinalizing
			}
			if event.Status == appInstallStatusRunning && event.Stage == stage && event.Percent == percent {
				return
			}
			event.Status = appInstallStatusRunning
			event.Stage = stage
			event.Percent = percent
			a.emitAppInstallDrop(event)
		})
		if err != nil {
			event.Status = appInstallStatusFailed
			event.Error = err.Error()
		} else {
			event.Status = appInstallStatusSucceeded
			event.Percent = 100
		}
		a.emitAppInstallDrop(event)
	}()
}

func (a *App) emitAppInstallDrop(event appInstallDropEvent) {
	if a.onAppInstallDrop != nil {
		a.onAppInstallDrop(event)
		return
	}
	if a.app == nil {
		return
	}
	a.app.Event.Emit(appInstallDroppedEvent, event)
}

func (a *App) SaveFileDialog(defaultFilename string, exts []string) (string, error) {
	if a.app == nil {
		return "", fmt.Errorf("application is not ready")
	}
	dialog := a.app.Dialog.SaveFile()
	dialog.SetOptions(&application.SaveFileDialogOptions{
		Title:    "Save File",
		Filename: defaultFilename,
	})
	if len(exts) > 0 {
		dialog.AddFilter(filterDisplayName(exts), filterPattern(exts))
	}
	return dialog.PromptForSingleSelection()
}

func filterPattern(exts []string) string {
	patterns := make([]string, 0, len(exts))
	for _, ext := range exts {
		patterns = append(patterns, "*."+strings.TrimPrefix(ext, "."))
	}
	return strings.Join(patterns, ";")
}

func filterDisplayName(exts []string) string {
	labels := make([]string, 0, len(exts))
	for _, ext := range exts {
		labels = append(labels, strings.ToUpper(strings.TrimPrefix(ext, ".")))
	}
	return strings.Join(labels, ", ") + " Files"
}

func (a *App) SaveFileWithData(path string, data []byte) error {
	return os.WriteFile(path, data, 0644)
}
