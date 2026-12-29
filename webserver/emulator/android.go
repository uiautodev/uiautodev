package emulator

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

var (
	androidSystemImagePattern   = regexp.MustCompile(`^system-images;android-[A-Za-z0-9._-]+;[A-Za-z0-9._-]+;[A-Za-z0-9._-]+$`)
	androidDeviceProfilePattern = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
)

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

func createAndroid(cfg Config, req CreateRequest) (Emulator, error) {
	if !isExecutable(cfg.AndroidAvdManager) {
		return Emulator{}, &ValidationError{Message: "avdmanager not found: " + cfg.AndroidAvdManager}
	}
	unlock := lockAVDOperation(req.Name)
	defer unlock()
	for _, emu := range listAndroidAVDs(cfg, androidRunningMap(cfg)) {
		if strings.EqualFold(emu.Name, req.Name) {
			return Emulator{}, &ConflictError{Message: "emulator name already exists"}
		}
	}
	image, err := resolveAndroidSystemImage(cfg, req.SystemImage)
	if err != nil {
		return Emulator{}, err
	}
	device, err := resolveAndroidDevice(cfg, req.Device)
	if err != nil {
		return Emulator{}, err
	}
	args := []string{"create", "avd", "-n", req.Name, "-k", image}
	if device != "" {
		args = append(args, "-d", device)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if _, err := runCommandHook(ctx, cfg.AndroidAvdManager, args, androidEnv(cfg, cfg.AndroidAvdManager), "no\n"); err != nil {
		if isAVDAlreadyExistsError(err) {
			return Emulator{}, &ConflictError{Message: "emulator name already exists"}
		}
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
		Device:      device,
	}, nil
}

func resolveAndroidSystemImage(cfg Config, requested string) (string, error) {
	image := strings.TrimSpace(requested)
	if image == "" {
		image = strings.TrimSpace(cfg.AndroidSystemImage)
	}
	if image == "" {
		return "", &ValidationError{Message: "no Android system image available; install one with sdkmanager or set android_system_image"}
	}
	if !androidSystemImagePattern.MatchString(image) {
		return "", &ValidationError{Message: "invalid Android system image: " + image}
	}
	sdk := strings.TrimSpace(cfg.AndroidSDK)
	if sdk == "" {
		sdk = sdkRootFor(cfg, toolsDirFromAvdManager(cfg.AndroidAvdManager))
	}
	for _, installed := range listSystemImages(sdk) {
		if installed == image {
			return image, nil
		}
	}
	return "", &ValidationError{Message: "Android system image is not installed: " + image}
}

func resolveAndroidDevice(cfg Config, requested string) (string, error) {
	device := strings.TrimSpace(requested)
	if device == "" {
		return "", nil
	}
	if !androidDeviceProfilePattern.MatchString(device) {
		return "", &ValidationError{Message: "invalid Android device profile: " + device}
	}
	profiles, err := listAndroidDeviceProfiles(cfg)
	if err != nil {
		return "", &ValidationError{Message: "failed to list Android device profiles: " + err.Error()}
	}
	if !profiles[device] {
		return "", &ValidationError{Message: "unknown Android device profile: " + device}
	}
	return device, nil
}

func listAndroidDeviceProfiles(cfg Config) (map[string]bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	output, err := runCommandHook(ctx, cfg.AndroidAvdManager, []string{"list", "device", "-c"}, androidEnv(cfg, cfg.AndroidAvdManager), "")
	if err != nil {
		return nil, err
	}
	profiles := map[string]bool{}
	for _, raw := range strings.Split(strings.ReplaceAll(string(output), "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if end := strings.LastIndex(line, `"`); end > 0 {
			if start := strings.LastIndex(line[:end], `"`); start >= 0 {
				line = line[start+1 : end]
			}
		}
		if line != "" {
			profiles[line] = true
		}
	}
	return profiles, nil
}

func isAVDAlreadyExistsError(err error) bool {
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "already exists") || strings.Contains(message, "already exist")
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
	entry := trackProcess(name, cmd, wait, logPath)
	if waitTrackedExit(entry, androidStartProbeTimeout) {
		message := fmt.Sprintf("emulator %s exited immediately after start", name)
		if entry.exitErr != nil {
			message += ": " + entry.exitErr.Error()
		}
		if entry.logTail != "" {
			message += ": " + entry.logTail
		}
		return Emulator{}, fmt.Errorf("%s", message)
	}
	emu.Running = true
	emu.State = StateRunning
	return emu, nil
}

const androidStartProbeTimeout = 500 * time.Millisecond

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
