package emulator

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/uiautodev/uiautodev/webserver/device/ios"
)

func TestVPhoneLifecycle(t *testing.T) {
	testEnv(t)
	goos = "darwin"

	machine := ios.VPhoneMachine{
		Name:     "Persimmon",
		UDID:     "0000FE01-9F706D2A0802C953",
		CPUCount: 4,
		MemoryMB: 6144,
		RestoreInfo: ios.VPhoneFirmware{
			Device: "iPhone99,11",
			IOS:    ios.VPhoneBuild{Version: "27.2", Build: "24B119"},
		},
	}
	running := false
	var startedName, stoppedName, deletedName string

	origList := listVPhoneMachinesFn
	origRunning := vphoneRunningFn
	origStart := startVPhoneFn
	origStop := stopVPhoneFn
	origDelete := deleteVPhoneFn
	origCreate := createVPhoneFn
	origRun := runCommandHook
	runCommandHook = fakeAdbCommand(map[string]string{})
	listVPhoneMachinesFn = func(ctx context.Context) ([]ios.VPhoneMachine, error) {
		return []ios.VPhoneMachine{machine}, nil
	}
	vphoneRunningFn = func(udid string) bool { return running && udid == machine.UDID }
	startVPhoneFn = func(ctx context.Context, name string) error {
		startedName = name
		running = true
		return nil
	}
	stopVPhoneFn = func(ctx context.Context, name string) error {
		stoppedName = name
		running = false
		return nil
	}
	deleteVPhoneFn = func(ctx context.Context, name string) error {
		deletedName = name
		return nil
	}
	t.Cleanup(func() {
		listVPhoneMachinesFn = origList
		vphoneRunningFn = origRunning
		startVPhoneFn = origStart
		stopVPhoneFn = origStop
		deleteVPhoneFn = origDelete
		createVPhoneFn = origCreate
		runCommandHook = origRun
	})

	cfg := Config{IOSSimctl: filepath.Join(t.TempDir(), "no-xcrun")}
	listed, err := List(cfg)
	require.NoError(t, err)
	assert.Empty(t, listed.VPhoneError)
	var found bool
	for _, emu := range listed.Emulators {
		if emu.ID != VPhoneID(machine.UDID) {
			continue
		}
		found = true
		assert.Equal(t, PlatformVPhone, emu.Platform)
		assert.Equal(t, "Persimmon", emu.Name)
		assert.False(t, emu.Running)
		assert.Equal(t, StateStopped, emu.State)
		assert.Equal(t, "iPhone99,11", emu.Device)
		assert.Equal(t, "iOS 27.2", emu.Runtime)
		assert.Equal(t, 4, emu.CPUCores)
		assert.Equal(t, 6144, emu.MemoryMB)
	}
	require.True(t, found, "vphone machine must appear in the list")

	id := VPhoneID(machine.UDID)
	started, err := Start(cfg, id)
	require.NoError(t, err)
	assert.Equal(t, "Persimmon", startedName)
	assert.True(t, started.Running)
	assert.Equal(t, "i-"+machine.UDID, started.DeviceID)

	stopped, err := Stop(cfg, id)
	require.NoError(t, err)
	assert.Equal(t, "Persimmon", stoppedName)
	assert.False(t, stopped.Running)
	assert.Empty(t, stopped.DeviceID)

	// Deleting a running machine stops it first.
	running = true
	require.NoError(t, Delete(cfg, id))
	assert.Equal(t, "Persimmon", stoppedName)
	assert.Equal(t, "Persimmon", deletedName)
}

func TestResetVPhoneDestroysAndRecreates(t *testing.T) {
	testEnv(t)
	goos = "darwin"

	machines := []ios.VPhoneMachine{{
		Name: "Persimmon",
		UDID: "OLD-UDID",
		RestoreInfo: ios.VPhoneFirmware{
			Device: "iPhone99,11",
			IOS:    ios.VPhoneBuild{Version: "27.2"},
		},
	}}
	running := true
	var ops []string

	origList := listVPhoneMachinesFn
	origRunning := vphoneRunningFn
	origStop := stopVPhoneFn
	origDelete := deleteVPhoneFn
	origCreate := createVPhoneFn
	origDiskFree := vphoneDiskFreeFn
	origRun := runCommandHook
	runCommandHook = fakeAdbCommand(map[string]string{})
	vphoneDiskFreeFn = func(path string) (uint64, bool) { return 60 << 30, true }
	listVPhoneMachinesFn = func(ctx context.Context) ([]ios.VPhoneMachine, error) {
		return append([]ios.VPhoneMachine(nil), machines...), nil
	}
	vphoneRunningFn = func(udid string) bool { return running && udid == "OLD-UDID" }
	stopVPhoneFn = func(ctx context.Context, name string) error {
		ops = append(ops, "stop")
		running = false
		return nil
	}
	deleteVPhoneFn = func(ctx context.Context, name string) error {
		ops = append(ops, "delete")
		machines = nil
		return nil
	}
	createVPhoneFn = func(ctx context.Context, name string) error {
		ops = append(ops, "create")
		machines = []ios.VPhoneMachine{{
			Name: name,
			UDID: "NEW-UDID",
			RestoreInfo: ios.VPhoneFirmware{
				Device: "iPhone99,11",
				IOS:    ios.VPhoneBuild{Version: "27.2"},
			},
		}}
		return nil
	}
	t.Cleanup(func() {
		listVPhoneMachinesFn = origList
		vphoneRunningFn = origRunning
		stopVPhoneFn = origStop
		deleteVPhoneFn = origDelete
		createVPhoneFn = origCreate
		vphoneDiskFreeFn = origDiskFree
		runCommandHook = origRun
	})

	reset, err := Reset(Config{}, VPhoneID("OLD-UDID"))
	require.NoError(t, err)
	assert.Equal(t, []string{"stop", "delete", "create"}, ops)
	assert.Equal(t, VPhoneID("NEW-UDID"), reset.ID)
	assert.Equal(t, "Persimmon", reset.Name)
	assert.Equal(t, PlatformVPhone, reset.Platform)
	assert.False(t, reset.Running)
}

func TestCreateVPhone(t *testing.T) {
	testEnv(t)
	goos = "darwin"
	machines := []ios.VPhoneMachine{{
		Name: "Existing",
		UDID: "EXISTING-UDID",
		RestoreInfo: ios.VPhoneFirmware{
			Device: "iPhone99,11",
			IOS:    ios.VPhoneBuild{Version: "27.2"},
		},
	}}
	origList := listVPhoneMachinesFn
	origRunning := vphoneRunningFn
	origCreate := createVPhoneFn
	origRun := runCommandHook
	runCommandHook = fakeAdbCommand(map[string]string{})
	listVPhoneMachinesFn = func(ctx context.Context) ([]ios.VPhoneMachine, error) {
		return machines, nil
	}
	vphoneRunningFn = func(udid string) bool { return false }
	createVPhoneFn = func(ctx context.Context, name string) error {
		machines = append(machines, ios.VPhoneMachine{
			Name:     name,
			UDID:     "NEW-UDID",
			CPUCount: 8,
			MemoryMB: 8192,
			RestoreInfo: ios.VPhoneFirmware{
				Device: "iPhone99,11",
				IOS:    ios.VPhoneBuild{Version: "27.2"},
			},
		})
		return nil
	}
	t.Cleanup(func() {
		listVPhoneMachinesFn = origList
		vphoneRunningFn = origRunning
		createVPhoneFn = origCreate
		runCommandHook = origRun
	})

	zero := 0
	cfg := Config{MaxEmulators: &PlatformLimits{Android: &zero, IOS: &zero}}
	created, err := Create(cfg, CreateRequest{Platform: "vphone", Name: "NewPhone"})
	require.NoError(t, err)
	assert.Equal(t, VPhoneID("NEW-UDID"), created.ID)
	assert.Equal(t, PlatformVPhone, created.Platform)
	assert.Equal(t, "NewPhone", created.Name)
	assert.Equal(t, 8, created.CPUCores)
	assert.Equal(t, 8192, created.MemoryMB)

	var conflictErr *ConflictError
	_, err = Create(cfg, CreateRequest{Platform: "vphone", Name: "existing"})
	assert.ErrorAs(t, err, &conflictErr)

	blockedCfg := Config{MaxEmulators: &PlatformLimits{VPhone: &zero}}
	_, err = Create(blockedCfg, CreateRequest{Platform: "vphone", Name: "BlockedPhone"})
	assert.ErrorAs(t, err, &conflictErr)
	assert.Contains(t, err.Error(), "ios.vphone: usage 0, capacity 0")
}

func TestResetVPhoneRequiresDiskSpace(t *testing.T) {
	testEnv(t)
	goos = "darwin"
	machines := []ios.VPhoneMachine{{Name: "Persimmon", UDID: "OLD-UDID"}}
	origList := listVPhoneMachinesFn
	origRunning := vphoneRunningFn
	origDiskFree := vphoneDiskFreeFn
	origDelete := deleteVPhoneFn
	listVPhoneMachinesFn = func(ctx context.Context) ([]ios.VPhoneMachine, error) {
		return machines, nil
	}
	vphoneRunningFn = func(udid string) bool { return false }
	vphoneDiskFreeFn = func(path string) (uint64, bool) { return 10 << 30, true }
	t.Cleanup(func() {
		listVPhoneMachinesFn = origList
		vphoneRunningFn = origRunning
		vphoneDiskFreeFn = origDiskFree
		deleteVPhoneFn = origDelete
	})

	_, err := Reset(Config{}, VPhoneID("OLD-UDID"))
	var validationErr *ValidationError
	require.ErrorAs(t, err, &validationErr)
	assert.Contains(t, err.Error(), "50 GiB")

	// The machine must not be deleted when the preflight fails.
	assert.Len(t, machines, 1)
}

func TestVPhoneListErrorIsNonFatal(t *testing.T) {
	testEnv(t)
	goos = "darwin"
	origList := listVPhoneMachinesFn
	origRun := runCommandHook
	runCommandHook = fakeAdbCommand(map[string]string{})
	listVPhoneMachinesFn = func(ctx context.Context) ([]ios.VPhoneMachine, error) {
		return nil, assert.AnError
	}
	t.Cleanup(func() {
		listVPhoneMachinesFn = origList
		runCommandHook = origRun
	})

	cfg := Config{IOSSimctl: filepath.Join(t.TempDir(), "no-xcrun")}
	listed, err := List(cfg)
	require.NoError(t, err)
	assert.Contains(t, listed.VPhoneError, assert.AnError.Error())
}

func TestVPhoneUnsupportedOnNonMac(t *testing.T) {
	testEnv(t) // goos is linux here
	assert.Contains(t, func() string {
		_, err := listVPhones()
		return err
	}(), "macOS")
}
