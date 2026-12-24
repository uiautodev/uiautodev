package emulator

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/uiautodev/uiautodev/webserver/device/ios"
	"golang.org/x/sys/unix"
)

// Hooks keep vphone management testable without a real vphone-cli install.
var (
	listVPhoneMachinesFn = ios.ListVPhoneMachines
	vphoneRunningFn      = ios.IsVPhoneRunning
	startVPhoneFn        = ios.StartVPhone
	stopVPhoneFn         = ios.StopVPhone
	deleteVPhoneFn       = ios.DeleteVPhone
	createVPhoneFn       = ios.CreateVPhone
	vphoneDiskFreeFn     = vphoneDiskFreeBytes
)

const vphoneOperationTimeout = 3 * time.Minute

// vphoneResetMinDiskBytes matches vphone-cli's CFW install requirement when a
// template has to be built from an IPSW.
const vphoneResetMinDiskBytes = 50 << 30

func detectVPhoneCLI() string {
	if goos != "darwin" {
		return ""
	}
	return ios.DetectVPhoneCLIPath()
}

func detectVPhoneLibraryRoot() string {
	if goos != "darwin" {
		return ""
	}
	return ios.DetectVPhoneLibraryRoot()
}

func detectVPhoneLaunchpadCLI() string {
	if goos != "darwin" {
		return ""
	}
	return ios.DetectVPhoneLaunchpadCLIPath()
}

// ApplyVPhoneConfig applies the raw persisted vphone path overrides to the
// ios device layer; empty values restore auto-detection.
func ApplyVPhoneConfig(cfg Config) {
	ios.SetVPhonePaths(
		strings.TrimSpace(cfg.VPhoneCLI),
		strings.TrimSpace(cfg.VPhoneLibraryRoot),
		strings.TrimSpace(cfg.VPhoneLaunchpadCLI),
	)
	ios.InvalidateVPhoneMachines()
}

func vphoneState(running bool) State {
	if running {
		return StateRunning
	}
	return StateStopped
}

func vphoneEmulator(machine ios.VPhoneMachine, running bool) Emulator {
	device := machine.RestoreInfo.Device
	if device == "" {
		device = machine.Device
	}
	runtime := ""
	if machine.RestoreInfo.IOS.Version != "" {
		runtime = "iOS " + machine.RestoreInfo.IOS.Version
	}
	deviceID := ""
	if running {
		deviceID = "i-" + machine.UDID
	}
	return Emulator{
		ID:       VPhoneID(machine.UDID),
		Name:     machine.Name,
		Platform: PlatformVPhone,
		State:    vphoneState(running),
		Running:  running,
		Device:   device,
		Runtime:  runtime,
		DeviceID: deviceID,
		CPUCores: machine.CPUCount,
		MemoryMB: machine.MemoryMB,
	}
}

// listVPhones returns vphone machines and a user-facing error string when the
// platform is unavailable. Listing failures never fail the whole emulator list.
func listVPhones() ([]Emulator, string) {
	if goos != "darwin" {
		return nil, "vphone is only supported on macOS"
	}
	machines, err := listVPhoneMachinesFn(context.Background())
	if err != nil {
		return nil, err.Error()
	}
	out := make([]Emulator, 0, len(machines))
	for _, machine := range machines {
		out = append(out, vphoneEmulator(machine, vphoneRunningFn(machine.UDID)))
	}
	return out, ""
}

func findVPhone(udid string) (ios.VPhoneMachine, bool) {
	machines, err := listVPhoneMachinesFn(context.Background())
	if err != nil {
		return ios.VPhoneMachine{}, false
	}
	for _, machine := range machines {
		if machine.UDID == udid {
			return machine, true
		}
	}
	return ios.VPhoneMachine{}, false
}

func createVPhone(name string) (Emulator, error) {
	machines, err := listVPhoneMachinesFn(context.Background())
	if err != nil {
		return Emulator{}, err
	}
	for _, machine := range machines {
		if strings.EqualFold(machine.Name, name) {
			return Emulator{}, &ConflictError{Message: "emulator name already exists"}
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	if err := createVPhoneFn(ctx, name); err != nil {
		return Emulator{}, err
	}
	if machines, err := listVPhoneMachinesFn(context.Background()); err == nil {
		for _, machine := range machines {
			if machine.Name == name {
				return vphoneEmulator(machine, vphoneRunningFn(machine.UDID)), nil
			}
		}
	}
	return Emulator{Name: name, Platform: PlatformVPhone, State: StateStopped}, nil
}

func resetVPhone(udid string) (Emulator, error) {
	machine, ok := findVPhone(udid)
	if !ok {
		return Emulator{}, &NotFoundError{Message: "emulator not found"}
	}
	// Creating a vphone from scratch can require 50 GiB of free disk space.
	// Check before destroying the existing machine so a failed recreate does
	// not leave the user without a VM.
	root := ios.VPhoneLibraryRoot()
	free, ok := vphoneDiskFreeFn(root)
	if ok && free+dirDiskUsage(vphoneMachineDir(root, machine.Name)) < vphoneResetMinDiskBytes {
		return Emulator{}, &ValidationError{Message: fmt.Sprintf(
			"vphone reset requires at least %.0f GiB of free disk space on %s; only %.1f GiB is available (including space that would be freed by deleting this machine)",
			float64(vphoneResetMinDiskBytes)/(1024*1024*1024), root, float64(free+dirDiskUsage(vphoneMachineDir(root, machine.Name)))/(1024*1024*1024),
		)}
	}
	createMu.Lock()
	defer createMu.Unlock()
	waitForCreateSlot()
	if err := deleteVPhone(udid); err != nil {
		return Emulator{}, err
	}
	defer func() {
		nextCreateAllowed = time.Now().Add(createInterval)
	}()
	return createVPhone(machine.Name)
}

func vphoneMachineDir(root, name string) string {
	return filepath.Join(root, name)
}

func vphoneDiskFreeBytes(path string) (uint64, bool) {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return 0, false
	}
	return uint64(st.Bavail) * uint64(st.Bsize), true
}

func dirDiskUsage(path string) uint64 {
	if path == "" {
		return 0
	}
	var total uint64
	_ = filepath.WalkDir(path, func(_ string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return nil
		}
		if info, statErr := entry.Info(); statErr == nil {
			total += uint64(info.Size())
		}
		return nil
	})
	return total
}

func startVPhone(udid string) (Emulator, error) {
	machine, ok := findVPhone(udid)
	if !ok {
		return Emulator{}, &NotFoundError{Message: "emulator not found"}
	}
	if vphoneRunningFn(udid) {
		return vphoneEmulator(machine, true), nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), vphoneOperationTimeout)
	defer cancel()
	if err := startVPhoneFn(ctx, machine.Name); err != nil {
		return Emulator{}, err
	}
	return vphoneEmulator(machine, true), nil
}

func stopVPhone(udid string) (Emulator, error) {
	machine, ok := findVPhone(udid)
	if !ok {
		return Emulator{}, &NotFoundError{Message: "emulator not found"}
	}
	if !vphoneRunningFn(udid) {
		return vphoneEmulator(machine, false), nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), vphoneOperationTimeout)
	defer cancel()
	if err := stopVPhoneFn(ctx, machine.Name); err != nil {
		return Emulator{}, err
	}
	return vphoneEmulator(machine, false), nil
}

func deleteVPhone(udid string) error {
	machine, ok := findVPhone(udid)
	if !ok {
		return &NotFoundError{Message: "emulator not found"}
	}
	ctx, cancel := context.WithTimeout(context.Background(), vphoneOperationTimeout)
	defer cancel()
	if vphoneRunningFn(udid) {
		if err := stopVPhoneFn(ctx, machine.Name); err != nil {
			return err
		}
	}
	return deleteVPhoneFn(ctx, machine.Name)
}
