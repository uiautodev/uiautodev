package emulator

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/uiautodev/uiautodev/webserver/utils"
)

// testEnv isolates AVD home detection and restores the command hooks.
func testEnv(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	avdDir := filepath.Join(home, "avd")
	require.NoError(t, os.MkdirAll(avdDir, 0755))
	origGetenv, origHomeDir, origGoos := getenv, homeDir, goos
	origHostResources := hostResourcesHook
	origCreateInterval, origNextCreateAllowed := createInterval, nextCreateAllowed
	origManagedAdbPath := managedAdbPath
	managedAdbPath = func() string { return "" }
	getenv = func(key string) string {
		if key == "ANDROID_AVD_HOME" {
			return avdDir
		}
		return origGetenv(key)
	}
	homeDir = func() (string, error) { return home, nil }
	goos = "linux"
	createInterval = 0
	nextCreateAllowed = time.Time{}
	hostResourcesHook = func() hostResources {
		return hostResources{
			totalMemoryBytes:     32 << 30,
			availableMemoryBytes: 16 << 30,
			logicalCPU:           8,
			diskFreeBytes:        100 << 30,
		}
	}
	t.Cleanup(func() {
		getenv, homeDir, goos = origGetenv, origHomeDir, origGoos
		createInterval, nextCreateAllowed = origCreateInterval, origNextCreateAllowed
		hostResourcesHook = origHostResources
		managedAdbPath = origManagedAdbPath
		resetTrackedProcessesForTest()
	})
	return avdDir
}

// fakeAVD writes an AVD definition like avdmanager does.
func fakeAVD(t *testing.T, avdHome, name string, conf map[string]string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Join(avdHome, name+".avd"), 0755))
	ini := "avd.ini.encoding=UTF-8\npath=" + filepath.Join(avdHome, name+".avd") + "\n"
	require.NoError(t, os.WriteFile(filepath.Join(avdHome, name+".ini"), []byte(ini), 0644))
	var config strings.Builder
	for key, value := range conf {
		config.WriteString(key + "=" + value + "\n")
	}
	require.NoError(t, os.WriteFile(filepath.Join(avdHome, name+".avd", "config.ini"), []byte(config.String()), 0644))
}

// fakeSystemImage creates an installed system-image directory under sdk.
func fakeSystemImage(t *testing.T, sdk, image string) {
	t.Helper()
	parts := strings.Split(image, ";")
	require.Len(t, parts, 4)
	require.NoError(t, os.MkdirAll(filepath.Join(sdk, filepath.FromSlash(strings.Join(parts, "/"))), 0755))
}

// fakeAdbCommand answers `adb devices` and `adb emu avd name` from serials.
func fakeAdbCommand(serials map[string]string) func(context.Context, string, []string, []string, string) ([]byte, error) {
	return func(ctx context.Context, name string, args []string, env []string, stdin string) ([]byte, error) {
		if len(args) >= 1 && args[0] == "devices" {
			var b strings.Builder
			b.WriteString("List of devices attached\n")
			for serial := range serials {
				b.WriteString(serial + "\tdevice\n")
			}
			return []byte(b.String()), nil
		}
		if len(args) >= 5 && args[3] == "avd" && args[4] == "name" {
			avdName := serials[args[1]]
			if avdName == "" {
				return []byte{}, nil
			}
			return []byte(avdName + "\nOK\n"), nil
		}
		if len(args) >= 4 && args[2] == "emu" && args[3] == "kill" {
			delete(serials, args[1])
			return []byte("OK: killing emulator\n"), nil
		}
		return []byte{}, nil
	}
}

func TestListAndroidAVDsMapsRunningSerials(t *testing.T) {
	avdHome := testEnv(t)
	fakeAVD(t, avdHome, "Pixel_9_API_34", map[string]string{
		"hw.device.name": "pixel_9",
		"image.sysdir.1": "system-images/android-34/google_apis/arm64-v8a/",
	})
	fakeAVD(t, avdHome, "Stopped_API_33", map[string]string{
		"image.sysdir.1": "system-images\\android-33\\default\\x86_64",
	})
	orig := runCommandHook
	runCommandHook = fakeAdbCommand(map[string]string{"emulator-5554": "Pixel_9_API_34"})
	t.Cleanup(func() { runCommandHook = orig })

	avds := listAndroidAVDs(Config{}, androidRunningMap(Config{}))
	require.Len(t, avds, 2)
	// Sorted by name: Pixel_9_API_34 first, Stopped_API_33 second.
	pixel, stopped := avds[0], avds[1]
	assert.Equal(t, AndroidID("Pixel_9_API_34"), pixel.ID)
	assert.Equal(t, "pixel_9", pixel.Device)
	assert.Equal(t, "system-images;android-34;google_apis;arm64-v8a", pixel.SystemImage)
	assert.True(t, pixel.Running)
	assert.Equal(t, StateRunning, pixel.State)
	assert.Equal(t, "a-emulator-5554", pixel.DeviceID)

	assert.Equal(t, AndroidID("Stopped_API_33"), stopped.ID)
	assert.False(t, stopped.Running)
	assert.Equal(t, StateStopped, stopped.State)
	assert.Equal(t, "system-images;android-33;default;x86_64", stopped.SystemImage)
}

func TestCreateAndroidSerializesWithInterval(t *testing.T) {
	avdHome := testEnv(t)
	sdk := t.TempDir()
	avdmanager := filepath.Join(sdk, "cmdline-tools", "latest", "bin", "avdmanager")
	writeFileExecutable(t, avdmanager)
	cfg := Config{
		AndroidSDK:         sdk,
		AndroidAvdManager:  avdmanager,
		AndroidSystemImage: "system-images;android-34;google_apis;arm64-v8a",
	}
	fakeSystemImage(t, sdk, cfg.AndroidSystemImage)

	createInterval = 120 * time.Millisecond
	nextCreateAllowed = time.Time{}
	t.Cleanup(func() { nextCreateAllowed = time.Time{} })

	type commandSpan struct{ start, end time.Time }
	spans := make(chan commandSpan, 2)
	results := make(chan error, 2)
	var active, maxActive int32
	origRun := runCommandHook
	runCommandHook = func(ctx context.Context, tool string, args []string, env []string, stdin string) ([]byte, error) {
		if len(args) < 4 || args[0] != "create" {
			// adb probing (devices / emu avd name) reports no running emulators.
			return []byte{}, nil
		}
		cur := atomic.AddInt32(&active, 1)
		for {
			prev := atomic.LoadInt32(&maxActive)
			if cur <= prev || atomic.CompareAndSwapInt32(&maxActive, prev, cur) {
				break
			}
		}
		start := time.Now()
		name := args[3]
		fakeAVD(t, avdHome, name, map[string]string{})
		time.Sleep(20 * time.Millisecond)
		end := time.Now()
		atomic.AddInt32(&active, -1)
		spans <- commandSpan{start: start, end: end}
		return []byte{}, nil
	}
	t.Cleanup(func() { runCommandHook = origRun })

	for _, name := range []string{"First_AVD", "Second_AVD"} {
		go func(name string) {
			_, err := Create(cfg, CreateRequest{Platform: "android", Name: name})
			results <- err
		}(name)
	}
	for i := 0; i < 2; i++ {
		require.NoError(t, <-results)
	}
	close(spans)
	var got []commandSpan
	for span := range spans {
		got = append(got, span)
	}
	require.Len(t, got, 2)
	if got[1].start.Before(got[0].start) {
		got[0], got[1] = got[1], got[0]
	}
	assert.Equal(t, int32(1), atomic.LoadInt32(&maxActive), "creates must not overlap")
	gap := got[1].start.Sub(got[0].end)
	assert.GreaterOrEqual(t, gap, 100*time.Millisecond, "second create must wait for the cooldown")
}

func TestCreateAndroidValidatesNamesAndRunsAvdManager(t *testing.T) {
	avdHome := testEnv(t)
	sdk := t.TempDir()
	avdmanager := filepath.Join(sdk, "cmdline-tools", "latest", "bin", "avdmanager")
	writeFileExecutable(t, avdmanager)
	cfg := Config{
		AndroidSDK:         sdk,
		AndroidEmulator:    filepath.Join(sdk, "emulator", "emulator"),
		AndroidAvdManager:  avdmanager,
		AndroidSystemImage: "system-images;android-34;google_apis;arm64-v8a",
	}
	fakeSystemImage(t, sdk, cfg.AndroidSystemImage)

	var capturedArgs []string
	var capturedEnv []string
	orig := runCommandHook
	runCommandHook = func(ctx context.Context, name string, args []string, env []string, stdin string) ([]byte, error) {
		if len(args) >= 3 && args[0] == "list" && args[1] == "device" {
			return []byte("pixel_9\n"), nil
		}
		if args[0] == "create" {
			capturedArgs = args
			capturedEnv = env
			fakeAVD(t, avdHome, "New_API_35", map[string]string{
				"image.sysdir.1": "system-images/android-35/google_apis/arm64-v8a/",
			})
		}
		return []byte{}, nil
	}
	t.Cleanup(func() { runCommandHook = orig })

	created, err := createAndroid(cfg, CreateRequest{
		Platform: string(PlatformAndroid),
		Name:     "New_API_35",
		Device:   "pixel_9",
	})
	require.NoError(t, err)
	assert.Equal(t, AndroidID("New_API_35"), created.ID)
	assert.Equal(t, []string{"create", "avd", "-n", "New_API_35", "-k", "system-images;android-34;google_apis;arm64-v8a", "-d", "pixel_9"}, capturedArgs)

	// Homebrew resolves avdmanager through a symlink; the JVM toolsdir must
	// point at the real cmdline-tools directory.
	toolsDir := toolsDirFromAvdManager(avdmanager)
	envText := strings.Join(capturedEnv, "\n")
	assert.Contains(t, envText, "AVDMANAGER_OPTS=-Dcom.android.sdkmanager.toolsdir="+toolsDir)
	assert.Contains(t, envText, "ANDROID_HOME="+sdk)

	var conflictErr *ConflictError
	_, err = Create(cfg, CreateRequest{Platform: string(PlatformAndroid), Name: "new_api_35"})
	assert.ErrorAs(t, err, &conflictErr)

	var validationErr *ValidationError
	_, err = Create(cfg, CreateRequest{Platform: string(PlatformAndroid), Name: "bad name"})
	assert.ErrorAs(t, err, &validationErr)

	// Unknown images, unknown devices and command metacharacters are rejected
	// before avdmanager is invoked.
	_, err = Create(cfg, CreateRequest{Platform: string(PlatformAndroid), Name: "Missing_Image", SystemImage: "system-images;android-99;google_apis;arm64-v8a"})
	assert.ErrorAs(t, err, &validationErr)
	_, err = Create(cfg, CreateRequest{Platform: string(PlatformAndroid), Name: "Missing_Device", Device: "does_not_exist"})
	assert.ErrorAs(t, err, &validationErr)
	_, err = Create(cfg, CreateRequest{Platform: string(PlatformAndroid), Name: "Injected_Device", Device: "pixel_9&calc"})
	assert.ErrorAs(t, err, &validationErr)
	_, err = Create(cfg, CreateRequest{Platform: string(PlatformAndroid), Name: "Injected_Image", SystemImage: "system-images;android-34;google_apis;arm64-v8a&calc"})
	assert.ErrorAs(t, err, &validationErr)

	// An avdmanager race that reports the AVD already exists maps to 409.
	origRun := runCommandHook
	runCommandHook = func(ctx context.Context, name string, args []string, env []string, stdin string) ([]byte, error) {
		if args[0] == "create" {
			return nil, errors.New("avdmanager create: Error: AVD already exists")
		}
		return origRun(ctx, name, args, env, stdin)
	}
	t.Cleanup(func() { runCommandHook = origRun })
	_, err = createAndroid(cfg, CreateRequest{Platform: string(PlatformAndroid), Name: "Race_AVD"})
	assert.ErrorAs(t, err, &conflictErr)
}

func TestStartStopDeleteAndroidLifecycle(t *testing.T) {
	avdHome := testEnv(t)
	name := "Pixel_9_API_34"
	fakeAVD(t, avdHome, name, map[string]string{
		"image.sysdir.1": "system-images/android-34/google_apis/arm64-v8a/",
	})
	sdk := t.TempDir()
	emu := filepath.Join(sdk, "emulator", "emulator")
	writeFileExecutable(t, emu)
	cfg := Config{AndroidSDK: sdk, AndroidEmulator: emu, AndroidAvdManager: filepath.Join(sdk, "avdmanager")}

	serials := map[string]string{}
	var startedArgs []string
	waitGate := make(chan struct{})
	origRun, origStart := runCommandHook, startProcessHook
	runCommandHook = fakeAdbCommand(serials)
	startProcessHook = func(cmd *exec.Cmd) (func() error, error) {
		startedArgs = append([]string{}, cmd.Args[1:]...)
		return func() error {
			<-waitGate
			return nil
		}, nil
	}
	t.Cleanup(func() {
		runCommandHook = origRun
		startProcessHook = origStart
		close(waitGate)
	})

	started, err := startAndroid(cfg, name)
	require.NoError(t, err)
	assert.Equal(t, []string{"-avd", name, "-snapshot", "clean", "-read-only", "-no-window", "-no-audio", "-gpu", "host"}, startedArgs)
	assert.True(t, started.Running)

	var conflictErr *ConflictError
	err = deleteAndroid(cfg, name)
	assert.ErrorAs(t, err, &conflictErr, "running emulators must not be deleted")

	// The emulator reports itself to adb; `emu kill` must stop it.
	serials["emulator-5554"] = name
	stopped, err := stopAndroid(cfg, name)
	require.NoError(t, err)
	assert.False(t, stopped.Running)
	assert.Empty(t, stopped.DeviceID)
	assert.Empty(t, serials, "emu kill should have removed the serial")

	resetTrackedProcessesForTest()
	require.NoError(t, deleteAndroid(cfg, name))
	_, iniErr := os.Stat(filepath.Join(avdHome, name+".ini"))
	require.True(t, os.IsNotExist(iniErr))

	var notFoundErr *NotFoundError
	err = deleteAndroid(cfg, name)
	assert.ErrorAs(t, err, &notFoundErr)
}

func TestResetAndroidReloadsCleanSnapshot(t *testing.T) {
	avdHome := testEnv(t)
	name := "Reset_API_34"
	fakeAVD(t, avdHome, name, map[string]string{
		"image.sysdir.1": "system-images/android-34/google_apis/arm64-v8a/",
	})
	sdk := t.TempDir()
	emu := filepath.Join(sdk, "emulator", "emulator")
	writeFileExecutable(t, emu)
	cfg := Config{AndroidSDK: sdk, AndroidEmulator: emu, AndroidAvdManager: filepath.Join(sdk, "avdmanager")}

	serials := map[string]string{}
	var startedArgs [][]string
	exitChans := []chan struct{}{}
	origRun, origStart := runCommandHook, startProcessHook
	runCommandHook = func(ctx context.Context, tool string, args []string, env []string, stdin string) ([]byte, error) {
		if len(args) >= 4 && args[2] == "emu" && args[3] == "kill" {
			delete(serials, args[1])
			if len(exitChans) > 0 {
				close(exitChans[len(exitChans)-1])
			}
			return []byte("OK: killing emulator\n"), nil
		}
		return fakeAdbCommand(serials)(ctx, tool, args, env, stdin)
	}
	startProcessHook = func(cmd *exec.Cmd) (func() error, error) {
		// Make the fake process look started so stop waits for its wait func.
		cmd.Process = &os.Process{Pid: 424242}
		startedArgs = append(startedArgs, append([]string{}, cmd.Args[1:]...))
		ch := make(chan struct{})
		exitChans = append(exitChans, ch)
		return func() error {
			<-ch
			return nil
		}, nil
	}
	t.Cleanup(func() {
		runCommandHook = origRun
		startProcessHook = origStart
		for _, ch := range exitChans {
			select {
			case <-ch:
			default:
				close(ch)
			}
		}
	})

	started, err := startAndroid(cfg, name)
	require.NoError(t, err)
	require.True(t, started.Running)
	serials["emulator-5554"] = name

	reset, err := resetAndroid(cfg, name)
	require.NoError(t, err)
	assert.True(t, reset.Running)
	require.Len(t, startedArgs, 2, "reset must stop the old process and start a fresh one")
	wantArgs := []string{"-avd", name, "-snapshot", "clean", "-read-only", "-no-window", "-no-audio", "-gpu", "host"}
	assert.Equal(t, wantArgs, startedArgs[0])
	assert.Equal(t, wantArgs, startedArgs[1])
}

func TestResetIOSErasesAndBoots(t *testing.T) {
	cfg := iosTestEnv(t)
	orig := runCommandHook
	var calls [][]string
	runCommandHook = func(ctx context.Context, name string, args []string, env []string, stdin string) ([]byte, error) {
		if len(args) >= 3 && args[0] == "simctl" && (args[1] == "shutdown" || args[1] == "erase" || args[1] == "boot") {
			calls = append(calls, append([]string{}, args[:3]...))
		}
		return orig(ctx, name, args, env, stdin)
	}
	t.Cleanup(func() { runCommandHook = orig })

	bootedUDID := "CCCCCCCC-1111-2222-3333-444444444444"
	reset, err := Reset(cfg, IOSID(bootedUDID))
	require.NoError(t, err)
	assert.True(t, reset.Running)
	assert.Equal(t, StateRunning, reset.State)
	assert.Equal(t, IOSID(bootedUDID), reset.DeviceID)
	assert.Equal(t, [][]string{
		{"simctl", "shutdown", bootedUDID},
		{"simctl", "erase", bootedUDID},
		{"simctl", "boot", bootedUDID},
	}, calls)

	// A stopped simulator is erased and booted without a preceding shutdown.
	calls = nil
	stoppedUDID := "AAAAAAAA-1111-2222-3333-444444444444"
	reset, err = Reset(cfg, IOSID(stoppedUDID))
	require.NoError(t, err)
	assert.True(t, reset.Running)
	assert.Equal(t, IOSID(stoppedUDID), reset.DeviceID)
	assert.Equal(t, [][]string{
		{"simctl", "erase", stoppedUDID},
		{"simctl", "boot", stoppedUDID},
	}, calls)
}

func TestConcurrentStartAndroidLaunchesOnce(t *testing.T) {
	avdHome := testEnv(t)
	name := "Concurrent_API_34"
	fakeAVD(t, avdHome, name, map[string]string{})
	sdk := t.TempDir()
	emu := filepath.Join(sdk, "emulator", "emulator")
	writeFileExecutable(t, emu)
	cfg := Config{AndroidSDK: sdk, AndroidEmulator: emu, AndroidAvdManager: filepath.Join(sdk, "avdmanager")}

	waitGate := make(chan struct{})
	var launches int32
	origRun, origStart := runCommandHook, startProcessHook
	runCommandHook = fakeAdbCommand(map[string]string{})
	startProcessHook = func(cmd *exec.Cmd) (func() error, error) {
		atomic.AddInt32(&launches, 1)
		return func() error {
			<-waitGate
			return nil
		}, nil
	}
	t.Cleanup(func() {
		runCommandHook = origRun
		startProcessHook = origStart
		close(waitGate)
	})

	results := make(chan Emulator, 2)
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() {
			started, err := startAndroid(cfg, name)
			results <- started
			errs <- err
		}()
	}
	for i := 0; i < 2; i++ {
		require.NoError(t, <-errs)
		assert.True(t, (<-results).Running)
	}
	assert.Equal(t, int32(1), atomic.LoadInt32(&launches), "concurrent start must launch only one emulator")
}

func TestStartAndroidRemovesLogAfterExit(t *testing.T) {
	avdHome := testEnv(t)
	name := "Log_API_34"
	fakeAVD(t, avdHome, name, map[string]string{})
	sdk := t.TempDir()
	emu := filepath.Join(sdk, "emulator", "emulator")
	writeFileExecutable(t, emu)
	cfg := Config{AndroidSDK: sdk, AndroidEmulator: emu, AndroidAvdManager: filepath.Join(sdk, "avdmanager")}

	var logPath string
	exitCh := make(chan struct{})
	origRun, origStart := runCommandHook, startProcessHook
	runCommandHook = fakeAdbCommand(map[string]string{})
	startProcessHook = func(cmd *exec.Cmd) (func() error, error) {
		if file, ok := cmd.Stdout.(*os.File); ok {
			logPath = file.Name()
		}
		return func() error {
			<-exitCh
			return nil
		}, nil
	}
	t.Cleanup(func() {
		runCommandHook = origRun
		startProcessHook = origStart
		select {
		case <-exitCh:
		default:
			close(exitCh)
		}
	})

	_, err := startAndroid(cfg, name)
	require.NoError(t, err)
	require.NotEmpty(t, logPath)
	close(exitCh)
	require.Eventually(t, func() bool {
		_, statErr := os.Stat(logPath)
		return os.IsNotExist(statErr)
	}, 2*time.Second, 10*time.Millisecond, "successful exit removes the emulator log")
}

func TestStartAndroidImmediateExitReturnsLogTail(t *testing.T) {
	avdHome := testEnv(t)
	name := "Crash_API_34"
	fakeAVD(t, avdHome, name, map[string]string{})
	sdk := t.TempDir()
	emu := filepath.Join(sdk, "emulator", "emulator")
	writeFileExecutable(t, emu)
	cfg := Config{AndroidSDK: sdk, AndroidEmulator: emu, AndroidAvdManager: filepath.Join(sdk, "avdmanager")}

	var logPath string
	origRun, origStart := runCommandHook, startProcessHook
	runCommandHook = fakeAdbCommand(map[string]string{})
	startProcessHook = func(cmd *exec.Cmd) (func() error, error) {
		if file, ok := cmd.Stdout.(*os.File); ok {
			logPath = file.Name()
			_, _ = file.WriteString("emulator: ERROR missing clean snapshot")
		}
		return func() error {
			return errors.New("missing clean snapshot")
		}, nil
	}
	t.Cleanup(func() {
		runCommandHook = origRun
		startProcessHook = origStart
	})

	_, err := startAndroid(cfg, name)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "exited immediately")
	assert.Contains(t, err.Error(), "missing clean snapshot")
	require.NotEmpty(t, logPath)
	_, statErr := os.Stat(logPath)
	assert.NoError(t, statErr, "failed emulator start keeps its log for debugging")
	_ = os.Remove(logPath)
}

func TestStopAndroidFallsBackToProcessTreeKill(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("process-group test is Unix only")
	}
	avdHome := testEnv(t)
	name := "Orphan_API_34"
	fakeAVD(t, avdHome, name, map[string]string{})
	cfg := Config{}

	cmd := exec.Command("sleep", "30")
	require.NoError(t, utils.StartBackgroundProcess(cmd))
	t.Cleanup(func() {
		if cmd.Process != nil {
			_ = killProcessTree(cmd.Process)
		}
	})
	trackProcess(name, cmd, cmd.Wait, "")

	origRun := runCommandHook
	runCommandHook = fakeAdbCommand(map[string]string{})
	t.Cleanup(func() { runCommandHook = origRun })

	stopped, err := stopAndroid(cfg, name)
	require.NoError(t, err)
	assert.False(t, stopped.Running)
	_, alive := trackedAlive(name)
	assert.False(t, alive)
}

func TestToolsDirFromAvdManagerResolvesSymlinks(t *testing.T) {
	root := t.TempDir()
	real := filepath.Join(root, "cmdline-tools", "latest", "bin", "avdmanager")
	writeFileExecutable(t, real)
	link := filepath.Join(t.TempDir(), "bin", "avdmanager")
	require.NoError(t, os.MkdirAll(filepath.Dir(link), 0755))
	require.NoError(t, os.Symlink(real, link))
	resolvedRoot, err := filepath.EvalSymlinks(root)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(resolvedRoot, "cmdline-tools", "latest"), toolsDirFromAvdManager(link))
}

func TestSDKRootFor(t *testing.T) {
	toolsDir := filepath.Join("/opt/homebrew/share/android-commandlinetools/cmdline-tools/latest")
	assert.Equal(t, "/opt/homebrew/share/android-commandlinetools", sdkRootFor(Config{}, toolsDir))
	assert.Equal(t, "/custom/sdk", sdkRootFor(Config{AndroidSDK: "/custom/sdk"}, toolsDir))
}

func TestParseINI(t *testing.T) {
	ini := parseINI([]byte("# comment\nkey=value\n path = /tmp/avd\nempty=\n[invalid]\n"))
	assert.Equal(t, "value", ini["key"])
	assert.Equal(t, "/tmp/avd", ini["path"])
	assert.Empty(t, ini["[invalid]"])
}

func TestCommandForWindowsBatch(t *testing.T) {
	origGoos, origGetenv := goos, getenv
	goos = "windows"
	getenv = func(key string) string {
		if key == "COMSPEC" {
			return `C:\Windows\System32\cmd.exe`
		}
		return origGetenv(key)
	}
	t.Cleanup(func() { goos, getenv = origGoos, origGetenv })

	bat := `C:\Android\sdk\cmdline-tools\latest\bin\avdmanager.bat`
	exe, argv := commandFor(bat, []string{"create", "avd", "-n", "Pixel_9"})
	assert.Equal(t, `C:\Windows\System32\cmd.exe`, exe)
	assert.Equal(t, []string{"/D", "/C", bat, "create", "avd", "-n", "Pixel_9"}, argv)

	// Non-batch executables stay argv-based.
	exe, argv = commandFor(`C:\Android\sdk\emulator\emulator.exe`, []string{"-avd", "Pixel_9"})
	assert.Equal(t, `C:\Android\sdk\emulator\emulator.exe`, exe)
	assert.Equal(t, []string{"-avd", "Pixel_9"}, argv)
}

func TestDeleteAndroidRejectsOutsidePath(t *testing.T) {
	avdHome := testEnv(t)
	outside := t.TempDir()
	sentinel := filepath.Join(outside, "keep.txt")
	require.NoError(t, os.WriteFile(sentinel, []byte("keep"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(outside, "config.ini"), []byte("hw.device.name=pixel\n"), 0644))

	writeINI := func(name, target string) {
		ini := "avd.ini.encoding=UTF-8\npath=" + target + "\n"
		require.NoError(t, os.WriteFile(filepath.Join(avdHome, name+".ini"), []byte(ini), 0644))
	}
	writeINI("Outside", outside)
	traversal := filepath.Join(avdHome, "..", filepath.Base(outside))
	writeINI("Traversal", traversal)

	// A symlink inside the AVD home that points outside must also be rejected.
	link := filepath.Join(avdHome, "Linked.avd")
	require.NoError(t, os.Symlink(outside, link))
	writeINI("Linked", link)

	orig := runCommandHook
	runCommandHook = fakeAdbCommand(map[string]string{})
	t.Cleanup(func() { runCommandHook = orig })

	for _, name := range []string{"Outside", "Traversal", "Linked"} {
		var validationErr *ValidationError
		err := deleteAndroid(Config{}, name)
		assert.ErrorAs(t, err, &validationErr, name)
		_, statErr := os.Stat(sentinel)
		assert.NoError(t, statErr, "outside directory must stay intact for %s", name)
		_, iniErr := os.Stat(filepath.Join(avdHome, name+".ini"))
		assert.NoError(t, iniErr, "rejected delete must keep the ini for %s", name)
	}
}

func TestAndroidEnvSetsToolsDir(t *testing.T) {
	sdk := t.TempDir()
	avdmanager := filepath.Join(sdk, "cmdline-tools", "latest", "bin", "avdmanager")
	writeFileExecutable(t, avdmanager)
	env := androidEnv(Config{AndroidSDK: sdk}, avdmanager)
	text := strings.Join(env, "\n")
	assert.Contains(t, text, "ANDROID_HOME="+sdk)
	assert.Contains(t, text, "ANDROID_SDK_ROOT="+sdk)
	assert.Contains(t, text, "AVDMANAGER_OPTS=-Dcom.android.sdkmanager.toolsdir="+toolsDirFromAvdManager(avdmanager))
}

func TestListReadinessSeparatesEmulatorAndAvdManager(t *testing.T) {
	testEnv(t)
	sdk := t.TempDir()
	emulatorPath := filepath.Join(sdk, "emulator", "emulator")
	writeFileExecutable(t, emulatorPath)
	avdManagerPath := filepath.Join(t.TempDir(), "avdmanager")
	writeFileExecutable(t, avdManagerPath)
	missing := filepath.Join(t.TempDir(), "missing")

	origRun := runCommandHook
	runCommandHook = fakeAdbCommand(map[string]string{})
	t.Cleanup(func() { runCommandHook = origRun })

	// Only emulator installed: existing AVDs can start, but creation needs avdmanager.
	result, err := List(Config{
		AndroidSDK:        sdk,
		AndroidEmulator:   emulatorPath,
		AndroidAvdManager: missing,
	})
	require.NoError(t, err)
	assert.True(t, result.AndroidReady)
	assert.False(t, result.AndroidCreateReady)
	assert.Empty(t, result.AndroidError)
	require.NotEmpty(t, result.Nodes)
	assert.True(t, result.Nodes[0].AndroidReady)
	assert.False(t, result.Nodes[0].AndroidCreateReady)

	// Only avdmanager installed: creation stays available, starting does not.
	result, err = List(Config{
		AndroidSDK:        sdk,
		AndroidEmulator:   missing,
		AndroidAvdManager: avdManagerPath,
	})
	require.NoError(t, err)
	assert.False(t, result.AndroidReady)
	assert.True(t, result.AndroidCreateReady)
	assert.NotEmpty(t, result.AndroidError)
}

func TestAdbBinaryFallsBackToManagedAdb(t *testing.T) {
	orig := managedAdbPath
	managedAdbPath = func() string { return "/managed/cache/adb" }
	t.Cleanup(func() { managedAdbPath = orig })
	assert.Equal(t, "/managed/cache/adb", adbBinary(Config{}))
}
