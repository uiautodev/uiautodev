package emulator

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/uiautodev/uiautodev/webserver/utils"
)

// runCommandHook runs a short-lived tool command and returns its stdout.
// Tests replace it to simulate adb / avdmanager.
var runCommandHook = defaultRunCommand

// startProcessHook starts a detached background process and returns a wait
// function that resolves when the process exits. Tests replace it to inspect
// the emulator argv without spawning qemu.
var startProcessHook = defaultStartProcess

// isBatchScript reports whether path is a Windows batch file. cmd.exe is
// required to launch .bat/.cmd files; CreateProcess cannot execute them
// directly.
func isBatchScript(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".bat", ".cmd":
		return true
	default:
		return false
	}
}

// commandFor wraps Windows batch files in cmd.exe /C so avdmanager.bat works
// on Windows while keeping argv-based execution everywhere else.
func commandFor(name string, args []string) (string, []string) {
	if goos != "windows" || !isBatchScript(name) {
		return name, args
	}
	comspec := strings.TrimSpace(getenv("COMSPEC"))
	if comspec == "" {
		comspec = "cmd.exe"
	}
	wrapped := make([]string, 0, len(args)+3)
	wrapped = append(wrapped, "/D", "/C", name)
	wrapped = append(wrapped, args...)
	return comspec, wrapped
}

func defaultRunCommand(ctx context.Context, name string, args []string, env []string, stdin string) ([]byte, error) {
	executable, argv := commandFor(name, args)
	cmd := exec.CommandContext(ctx, executable, argv...)
	if len(env) > 0 {
		cmd.Env = env
	}
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		detail := strings.TrimSpace(stderr.String())
		if detail == "" {
			detail = strings.TrimSpace(stdout.String())
		}
		if detail != "" {
			return stdout.Bytes(), fmt.Errorf("%s %s: %w: %s", filepath.Base(name), strings.Join(args, " "), err, detail)
		}
		return stdout.Bytes(), fmt.Errorf("%s %s: %w", filepath.Base(name), strings.Join(args, " "), err)
	}
	return stdout.Bytes(), nil
}

func defaultStartProcess(cmd *exec.Cmd) (func() error, error) {
	if err := utils.StartBackgroundProcess(cmd); err != nil {
		return nil, err
	}
	return cmd.Wait, nil
}

type trackedProcess struct {
	cmd  *exec.Cmd
	done chan struct{}
}

var (
	trackedMu sync.Mutex
	tracked   = map[string]*trackedProcess{} // AVD name -> process started by this server
)

func trackProcess(avd string, cmd *exec.Cmd, wait func() error, logPath string) {
	entry := &trackedProcess{cmd: cmd, done: make(chan struct{})}
	trackedMu.Lock()
	tracked[avd] = entry
	trackedMu.Unlock()
	go func() {
		_ = wait()
		if logPath != "" {
			_ = os.Remove(logPath)
		}
		close(entry.done)
		trackedMu.Lock()
		if tracked[avd] == entry {
			delete(tracked, avd)
		}
		trackedMu.Unlock()
	}()
}

// avdOpLocks serializes start/stop/delete for one AVD so concurrent API calls
// cannot launch duplicate instances or race the process bookkeeping.
var avdOpLocks = struct {
	sync.Mutex
	locks map[string]*sync.Mutex
}{locks: map[string]*sync.Mutex{}}

func lockAVDOperation(name string) func() {
	avdOpLocks.Lock()
	mu := avdOpLocks.locks[name]
	if mu == nil {
		mu = &sync.Mutex{}
		avdOpLocks.locks[name] = mu
	}
	avdOpLocks.Unlock()
	mu.Lock()
	return mu.Unlock
}

func trackedAlive(avd string) (*trackedProcess, bool) {
	trackedMu.Lock()
	entry := tracked[avd]
	trackedMu.Unlock()
	if entry == nil {
		return nil, false
	}
	select {
	case <-entry.done:
		return nil, false
	default:
		return entry, true
	}
}

// resetTrackedProcessesForTest clears started-process state between tests.
func resetTrackedProcessesForTest() {
	trackedMu.Lock()
	tracked = map[string]*trackedProcess{}
	trackedMu.Unlock()
}

// avdHome returns the directory holding AVD definitions.
func avdHome() string {
	if v := strings.TrimSpace(getenv("ANDROID_AVD_HOME")); v != "" {
		return v
	}
	if v := strings.TrimSpace(getenv("ANDROID_USER_HOME")); v != "" {
		return filepath.Join(v, "avd")
	}
	home, _ := homeDir()
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".android", "avd")
}

// toolsDirFromAvdManager resolves symlinks and returns the cmdline-tools
// directory (the parent of bin/). Homebrew installs avdmanager behind a
// symlink; the JVM tool needs its toolsdir property pointed at the real
// cmdline-tools root or it cannot find the SDK.
func toolsDirFromAvdManager(avdmanager string) string {
	if avdmanager == "" {
		return ""
	}
	resolved := avdmanager
	if real, err := filepath.EvalSymlinks(avdmanager); err == nil && real != "" {
		resolved = real
	}
	binDir := filepath.Dir(resolved)
	if filepath.Base(binDir) == "bin" {
		return filepath.Dir(binDir)
	}
	return binDir
}

// sdkRootForInfers the Android SDK root from the configured path or the
// avdmanager/cmdline-tools layout. It is used for ANDROID_HOME/ANDROID_SDK_ROOT
// so Java tools find the SDK even when Homebrew installed it outside the
// default location.
func sdkRootFor(cfg Config, toolsDir string) string {
	if sdk := strings.TrimSpace(cfg.AndroidSDK); sdk != "" {
		return sdk
	}
	if toolsDir == "" {
		return ""
	}
	parent := filepath.Dir(toolsDir)
	if filepath.Base(parent) == "cmdline-tools" {
		return filepath.Dir(parent)
	}
	if filepath.Base(toolsDir) == "cmdline-tools" {
		return parent
	}
	if filepath.Base(toolsDir) == "tools" {
		return parent
	}
	return parent
}

func setEnv(env []string, key, value string) []string {
	prefix := key + "="
	out := make([]string, 0, len(env)+1)
	for _, item := range env {
		if strings.HasPrefix(item, prefix) {
			continue
		}
		out = append(out, item)
	}
	return append(out, prefix+value)
}

func envValue(env []string, key string) string {
	prefix := key + "="
	for _, item := range env {
		if strings.HasPrefix(item, prefix) {
			return strings.TrimPrefix(item, prefix)
		}
	}
	return ""
}

// androidEnv builds the environment for Android SDK tools. It always exports
// ANDROID_HOME/ANDROID_SDK_ROOT and, when avdmanager is used, the JVM toolsdir
// property required by Homebrew-installed command-line tools.
func androidEnv(cfg Config, avdmanager string) []string {
	env := os.Environ()
	home := avdHome()
	if home != "" {
		env = setEnv(env, "ANDROID_AVD_HOME", home)
	}
	if avdmanager != "" {
		toolsDir := toolsDirFromAvdManager(avdmanager)
		if sdk := sdkRootFor(cfg, toolsDir); sdk != "" {
			env = setEnv(env, "ANDROID_HOME", sdk)
			env = setEnv(env, "ANDROID_SDK_ROOT", sdk)
		}
		if toolsDir != "" {
			opts := strings.TrimSpace(envValue(env, "AVDMANAGER_OPTS"))
			extra := "-Dcom.android.sdkmanager.toolsdir=" + toolsDir
			extra += " -Dcom.android.sdklib.toolsdir=" + toolsDir
			if opts != "" {
				extra = opts + " " + extra
			}
			env = setEnv(env, "AVDMANAGER_OPTS", extra)
		}
		return env
	}
	if sdk := strings.TrimSpace(cfg.AndroidSDK); sdk != "" {
		env = setEnv(env, "ANDROID_HOME", sdk)
		env = setEnv(env, "ANDROID_SDK_ROOT", sdk)
	}
	return env
}

func adbBinary(cfg Config) string {
	if sdk := strings.TrimSpace(cfg.AndroidSDK); sdk != "" {
		candidate := filepath.Join(sdk, "platform-tools", exeName("adb"))
		if isExecutable(candidate) {
			return candidate
		}
	}
	return utils.FindBinary("adb")
}

// parseINI parses a simple key=value Android ini file.
func parseINI(data []byte) map[string]string {
	out := map[string]string{}
	for _, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") || strings.HasPrefix(line, "[") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		out[strings.TrimSpace(key)] = strings.TrimSpace(value)
	}
	return out
}

func readINI(path string) map[string]string {
	data, err := os.ReadFile(path)
	if err != nil {
		return map[string]string{}
	}
	return parseINI(data)
}

// systemImagePackage converts an image.sysdir.1 value such as
// "system-images/android-34/google_apis/arm64-v8a/" into the package form.
func systemImagePackage(sysdir string) string {
	s := strings.Trim(strings.TrimSpace(sysdir), "/\\")
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, "\\", "/")
	return strings.ReplaceAll(s, "/", ";")
}

// listAndroidAVDs reads AVD definitions from the AVD home without invoking
// Java, so refreshing the list stays fast.
func listAndroidAVDs(cfg Config, running map[string]string) []Emulator {
	home := avdHome()
	if home == "" {
		return []Emulator{}
	}
	entries, err := os.ReadDir(home)
	if err != nil {
		return []Emulator{}
	}
	out := make([]Emulator, 0)
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".ini") {
			continue
		}
		name := strings.TrimSuffix(entry.Name(), ".ini")
		ini := readINI(filepath.Join(home, entry.Name()))
		avdDir := ini["path"]
		if avdDir == "" {
			avdDir = filepath.Join(home, name+".avd")
		} else if !filepath.IsAbs(avdDir) {
			avdDir = filepath.Join(home, avdDir)
		}
		conf := readINI(filepath.Join(avdDir, "config.ini"))
		serial := running[name]
		_, alive := trackedAlive(name)
		isRunning := serial != "" || alive
		state := StateStopped
		deviceID := ""
		if isRunning {
			state = StateRunning
			if serial != "" {
				deviceID = "a-" + serial
			}
		}
		out = append(out, Emulator{
			ID:          AndroidID(name),
			Name:        name,
			Platform:    PlatformAndroid,
			State:       state,
			Running:     isRunning,
			Device:      conf["hw.device.name"],
			SystemImage: systemImagePackage(conf["image.sysdir.1"]),
			DeviceID:    deviceID,
		})
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out
}

// findAndroidAVD returns the AVD with the given name (case-sensitive, matching
// the ini file name).
func findAndroidAVD(cfg Config, name string) (Emulator, bool) {
	for _, emu := range listAndroidAVDs(cfg, androidRunningMap(cfg)) {
		if emu.Name == name {
			return emu, true
		}
	}
	return Emulator{}, false
}

// androidRunningMap maps AVD names to their running adb serial by asking each
// running emulator for its AVD name. Failures are ignored: a missing adb only
// means running state is unknown.
func androidRunningMap(cfg Config) map[string]string {
	out := map[string]string{}
	adb := adbBinary(cfg)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	output, err := runCommandHook(ctx, adb, []string{"devices"}, androidEnv(cfg, ""), "")
	if err != nil {
		return out
	}
	for _, line := range strings.Split(string(output), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 || fields[1] != "device" {
			continue
		}
		serial := fields[0]
		if !strings.HasPrefix(serial, "emulator-") {
			continue
		}
		cmdCtx, cmdCancel := context.WithTimeout(context.Background(), 3*time.Second)
		reply, err := runCommandHook(cmdCtx, adb, []string{"-s", serial, "emu", "avd", "name"}, androidEnv(cfg, ""), "")
		cmdCancel()
		if err != nil {
			continue
		}
		lines := strings.Split(strings.ReplaceAll(string(reply), "\r\n", "\n"), "\n")
		if len(lines) == 0 {
			continue
		}
		name := strings.TrimSpace(lines[0])
		if name == "" || name == "OK" {
			continue
		}
		out[name] = serial
	}
	return out
}

// List returns every managed Android AVD and iOS simulator.
func List(cfg Config) (ListResult, error) {
	effective, status, _ := Resolve(cfg)
	result := ListResult{
		Emulators:    []Emulator{},
		AndroidReady: status.AndroidEmulator && status.AndroidAvdManager,
		IOSReady:     status.IOSSupported && status.IOSSimctl,
		Options: Options{
			AndroidSystemImages: listSystemImages(effective.AndroidSDK),
			IOSDeviceTypes:      []Option{},
			IOSRuntimes:         []Option{},
		},
	}
	result.Emulators = append(result.Emulators, listAndroidAVDs(effective, androidRunningMap(effective))...)
	vphones, vphoneErr := listVPhones()
	result.Emulators = append(result.Emulators, vphones...)
	result.VPhoneError = vphoneErr
	if !status.AndroidEmulator || !status.AndroidAvdManager {
		result.AndroidError = "Android emulator or avdmanager not found; configure the paths in Settings > Emulators"
	}

	if status.IOSSupported {
		iosList, err := listIOS(effective)
		if err != nil {
			result.IOSError = err.Error()
		} else {
			result.Emulators = append(result.Emulators, iosList.Emulators...)
			result.Options.IOSDeviceTypes = iosList.DeviceTypes
			result.Options.IOSRuntimes = iosList.Runtimes
		}
	} else if goos == "darwin" {
		result.IOSError = "xcrun simctl not found; configure the path in Settings > Emulators"
	} else {
		result.IOSError = "iOS simulators are only supported on macOS"
	}
	sort.SliceStable(result.Emulators, func(i, j int) bool {
		if result.Emulators[i].Platform != result.Emulators[j].Platform {
			return result.Emulators[i].Platform < result.Emulators[j].Platform
		}
		return strings.ToLower(result.Emulators[i].Name) < strings.ToLower(result.Emulators[j].Name)
	})
	running := platformRunning{}
	for _, emu := range result.Emulators {
		if !emu.Running {
			continue
		}
		switch emu.Platform {
		case PlatformAndroid:
			running.AndroidEmu++
		case PlatformIOS:
			running.IOSSim++
		case PlatformVPhone:
			running.IOSVPhone++
		}
	}
	budgets := capacityFor(effective, running)
	result.Android = budgets.Android
	result.IOS = budgets.IOS
	result.Nodes = []Node{{
		Name:         localNodeName(),
		AndroidReady: result.AndroidReady,
		IOSReady:     result.IOSReady,
		Options:      result.Options,
		Android:      budgets.Android,
		IOS:          budgets.IOS,
	}}
	return result, nil
}

func localNodeName() string {
	if host, err := os.Hostname(); err == nil && strings.TrimSpace(host) != "" {
		return host
	}
	return "local"
}

// createMu serializes emulator creation on this machine so concurrent
// avdmanager/simctl calls do not saturate disk I/O. After every creation
// attempt the next one waits createInterval so disk activity has time to settle.
var (
	createMu          sync.Mutex
	createInterval    = 5 * time.Second
	nextCreateAllowed time.Time
)

func waitForCreateSlot() {
	if wait := time.Until(nextCreateAllowed); wait > 0 {
		time.Sleep(wait)
	}
}

// Create creates a new Android AVD or iOS simulator. Creation on one machine
// is serialized and spaced by createInterval (5 seconds) to limit disk I/O.
func Create(cfg Config, req CreateRequest) (Emulator, error) {
	effective, _, _ := Resolve(cfg)
	name := strings.TrimSpace(req.Name)
	platform := Platform(strings.ToLower(strings.TrimSpace(req.Platform)))
	if platform == PlatformIOS {
		if err := ValidateIOSName(name); err != nil {
			return Emulator{}, err
		}
	} else {
		if err := ValidateName(name); err != nil {
			return Emulator{}, err
		}
	}
	if !platform.Valid() {
		return Emulator{}, &ValidationError{Message: "platform must be android, ios or vphone"}
	}

	createMu.Lock()
	defer createMu.Unlock()
	waitForCreateSlot()

	budgets := capacityFor(effective, runningEmulatorCounts(effective))
	budget := budgetFor(budgets, platform)
	if budget.Usage >= budget.Capacity {
		return Emulator{}, &ConflictError{Message: fmt.Sprintf(
			"emulator capacity reached (%s: usage %d, capacity %d)",
			budgetLabel(platform), budget.Usage, budget.Capacity,
		)}
	}
	req.Name = name
	defer func() {
		nextCreateAllowed = time.Now().Add(createInterval)
	}()
	switch platform {
	case PlatformAndroid:
		return createAndroid(effective, req)
	case PlatformIOS:
		return createIOS(effective, req)
	case PlatformVPhone:
		return createVPhone(name)
	default:
		return Emulator{}, &ValidationError{Message: "platform must be android, ios or vphone"}
	}
}

func createAndroid(cfg Config, req CreateRequest) (Emulator, error) {
	if !isExecutable(cfg.AndroidAvdManager) {
		return Emulator{}, &ValidationError{Message: "avdmanager not found: " + cfg.AndroidAvdManager}
	}
	for _, emu := range listAndroidAVDs(cfg, androidRunningMap(cfg)) {
		if strings.EqualFold(emu.Name, req.Name) {
			return Emulator{}, &ConflictError{Message: "emulator name already exists"}
		}
	}
	image := strings.TrimSpace(req.SystemImage)
	if image == "" {
		image = strings.TrimSpace(cfg.AndroidSystemImage)
	}
	if image == "" {
		return Emulator{}, &ValidationError{Message: "no Android system image available; install one with sdkmanager or set android_system_image"}
	}
	if strings.HasPrefix(image, "-") || strings.HasPrefix(req.Device, "-") {
		return Emulator{}, &ValidationError{Message: "invalid create option"}
	}
	args := []string{"create", "avd", "-n", req.Name, "-k", image}
	if strings.TrimSpace(req.Device) != "" {
		args = append(args, "-d", strings.TrimSpace(req.Device))
	}
	args = append(args, "--force")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if _, err := runCommandHook(ctx, cfg.AndroidAvdManager, args, androidEnv(cfg, cfg.AndroidAvdManager), "no\n"); err != nil {
		return Emulator{}, err
	}
	if emu, ok := findAndroidAVD(cfg, req.Name); ok {
		return emu, nil
	}
	return Emulator{
		ID:          AndroidID(req.Name),
		Name:        req.Name,
		Platform:    PlatformAndroid,
		State:       StateStopped,
		SystemImage: image,
		Device:      req.Device,
	}, nil
}

// Start launches an Android emulator headlessly. The emulator always boots
// from the clean snapshot in read-only mode so the dashboard gets a fresh
// device and never corrupts the AVD state.
func Start(cfg Config, id string) (Emulator, error) {
	platform, raw, err := ParseID(id)
	if err != nil {
		return Emulator{}, err
	}
	effective, _, _ := Resolve(cfg)
	switch platform {
	case PlatformIOS:
		return startIOS(effective, raw)
	case PlatformVPhone:
		return startVPhone(raw)
	default:
		return startAndroid(effective, raw)
	}
}

func startAndroid(cfg Config, name string) (Emulator, error) {
	unlock := lockAVDOperation(name)
	defer unlock()
	return startAndroidLocked(cfg, name)
}

func startAndroidLocked(cfg Config, name string) (Emulator, error) {
	emu, ok := findAndroidAVD(cfg, name)
	if !ok {
		return Emulator{}, &NotFoundError{Message: "emulator not found"}
	}
	if !isExecutable(cfg.AndroidEmulator) {
		return Emulator{}, &ValidationError{Message: "Android emulator binary not found: " + cfg.AndroidEmulator}
	}
	if emu.Running {
		return emu, nil
	}
	args := []string{
		"-avd", name,
		"-snapshot", "clean",
		"-read-only",
		"-no-window",
		"-no-audio",
		"-gpu", "host",
	}
	cmd := exec.Command(cfg.AndroidEmulator, args...)
	cmd.Env = androidEnv(cfg, "")
	logPath := ""
	logFile, logErr := os.CreateTemp("", "uiautodev-emulator-"+sanitizeFileName(name)+"-*.log")
	if logErr == nil {
		logPath = logFile.Name()
		cmd.Stdout = logFile
		cmd.Stderr = logFile
	}
	wait, err := startProcessHook(cmd)
	if logFile != nil {
		_ = logFile.Close()
	}
	if err != nil {
		if logPath != "" {
			_ = os.Remove(logPath)
		}
		return Emulator{}, fmt.Errorf("start emulator %s: %w", name, err)
	}
	trackProcess(name, cmd, wait, logPath)
	emu.Running = true
	emu.State = StateRunning
	return emu, nil
}

func sanitizeFileName(name string) string {
	var b strings.Builder
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' || r == '.' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "avd"
	}
	return b.String()
}

// Stop shuts down an Android emulator or iOS simulator.
func Stop(cfg Config, id string) (Emulator, error) {
	platform, raw, err := ParseID(id)
	if err != nil {
		return Emulator{}, err
	}
	effective, _, _ := Resolve(cfg)
	switch platform {
	case PlatformIOS:
		return stopIOS(effective, raw)
	case PlatformVPhone:
		return stopVPhone(raw)
	default:
		return stopAndroid(effective, raw)
	}
}

// Reset restores an emulator to a clean state. Android emulators restart
// from the clean snapshot; iOS simulators have no snapshots, so their data is
// erased with simctl erase and they boot fresh.
func Reset(cfg Config, id string) (Emulator, error) {
	platform, raw, err := ParseID(id)
	if err != nil {
		return Emulator{}, err
	}
	effective, _, _ := Resolve(cfg)
	switch platform {
	case PlatformIOS:
		return resetIOS(effective, raw)
	case PlatformVPhone:
		return resetVPhone(raw)
	default:
		return resetAndroid(effective, raw)
	}
}

func resetAndroid(cfg Config, name string) (Emulator, error) {
	unlock := lockAVDOperation(name)
	defer unlock()

	emu, ok := findAndroidAVD(cfg, name)
	if !ok {
		return Emulator{}, &NotFoundError{Message: "emulator not found"}
	}
	if !isExecutable(cfg.AndroidEmulator) {
		return Emulator{}, &ValidationError{Message: "Android emulator binary not found: " + cfg.AndroidEmulator}
	}
	if _, alive := trackedAlive(name); emu.Running || alive {
		if _, err := stopAndroidLocked(cfg, name); err != nil {
			return Emulator{}, err
		}
	}
	return startAndroidLocked(cfg, name)
}

func stopAndroid(cfg Config, name string) (Emulator, error) {
	unlock := lockAVDOperation(name)
	defer unlock()
	return stopAndroidLocked(cfg, name)
}

func stopAndroidLocked(cfg Config, name string) (Emulator, error) {
	emu, ok := findAndroidAVD(cfg, name)
	if !ok {
		return Emulator{}, &NotFoundError{Message: "emulator not found"}
	}
	entry, alive := trackedAlive(name)
	if !emu.Running && !alive {
		return emu, nil
	}
	serial := androidRunningMap(cfg)[name]
	stopped := false
	if serial != "" {
		adb := adbBinary(cfg)
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		_, err := runCommandHook(ctx, adb, []string{"-s", serial, "emu", "kill"}, androidEnv(cfg, ""), "")
		cancel()
		if err == nil {
			stopped = true
			if alive && entry != nil && entry.cmd != nil && entry.cmd.Process != nil {
				stopped = waitTrackedExit(entry, 10*time.Second)
			}
		}
	}
	if !stopped && alive && entry != nil && entry.cmd != nil && entry.cmd.Process != nil {
		if err := killProcessTree(entry.cmd.Process); err == nil {
			stopped = waitTrackedExit(entry, 5*time.Second)
		}
	}
	if !stopped {
		return Emulator{}, fmt.Errorf("failed to stop emulator %s", name)
	}
	if serial != "" && !waitAndroidStopped(cfg, name, 5*time.Second) {
		return Emulator{}, fmt.Errorf("emulator %s is still stopping", name)
	}
	emu.Running = false
	emu.State = StateStopped
	emu.DeviceID = ""
	return emu, nil
}

func waitTrackedExit(entry *trackedProcess, timeout time.Duration) bool {
	if entry == nil {
		return true
	}
	select {
	case <-entry.done:
		return true
	case <-time.After(timeout):
		return false
	}
}

func waitAndroidStopped(cfg Config, name string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		if androidRunningMap(cfg)[name] == "" {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// Delete removes an Android AVD or iOS simulator. Running emulators must be
// stopped first so a delete never leaves a qemu process without its AVD.
func Delete(cfg Config, id string) error {
	platform, raw, err := ParseID(id)
	if err != nil {
		return err
	}
	effective, _, _ := Resolve(cfg)
	switch platform {
	case PlatformIOS:
		return deleteIOS(effective, raw)
	case PlatformVPhone:
		return deleteVPhone(raw)
	default:
		return deleteAndroid(effective, raw)
	}
}

// cleanRealPath returns an absolute, symlink-resolved path. When the path
// itself does not exist yet it resolves the deepest existing parent so a
// symlinked parent directory is still compared by its real location.
func cleanRealPath(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return filepath.Clean(path)
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		return real
	}
	parent := filepath.Dir(abs)
	if realParent, err := filepath.EvalSymlinks(parent); err == nil {
		return filepath.Join(realParent, filepath.Base(abs))
	}
	return filepath.Clean(abs)
}

// isWithinDir reports whether target is strictly inside base after resolving
// symlinks and ".." segments. It is used before recursive deletes so a
// malformed or imported AVD .ini cannot make Delete remove unrelated files.
func isWithinDir(base, target string) bool {
	if strings.TrimSpace(base) == "" || strings.TrimSpace(target) == "" {
		return false
	}
	baseReal := cleanRealPath(base)
	targetReal := cleanRealPath(target)
	if targetReal == baseReal {
		return false
	}
	rel, err := filepath.Rel(baseReal, targetReal)
	if err != nil || rel == "." || rel == "" || filepath.IsAbs(rel) {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func deleteAndroid(cfg Config, name string) error {
	unlock := lockAVDOperation(name)
	defer unlock()

	emu, ok := findAndroidAVD(cfg, name)
	if !ok {
		return &NotFoundError{Message: "emulator not found"}
	}
	if emu.Running {
		return &ConflictError{Message: "stop the emulator before deleting it"}
	}
	home := avdHome()
	iniPath := filepath.Join(home, name+".ini")
	ini := readINI(iniPath)
	avdDir := ini["path"]
	if avdDir == "" {
		avdDir = filepath.Join(home, name+".avd")
	} else if !filepath.IsAbs(avdDir) {
		avdDir = filepath.Join(home, avdDir)
	}
	if !isWithinDir(home, avdDir) {
		return &ValidationError{Message: "refusing to delete AVD directory outside AVD home: " + avdDir}
	}
	if err := os.RemoveAll(avdDir); err != nil {
		return fmt.Errorf("remove AVD directory: %w", err)
	}
	if err := os.Remove(iniPath); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove AVD definition: %w", err)
	}
	return nil
}
