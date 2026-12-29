package emulator

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

// List returns every managed Android AVD and iOS simulator.
func List(cfg Config) (ListResult, error) {
	effective, status, _ := Resolve(cfg)
	result := ListResult{
		Emulators:          []Emulator{},
		AndroidReady:       status.AndroidEmulator,
		AndroidCreateReady: status.AndroidAvdManager,
		IOSReady:           status.IOSSupported && status.IOSSimctl,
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
	if !status.AndroidEmulator {
		result.AndroidError = "Android emulator not found; configure the path in Settings > Emulators"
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
		Name:               localNodeName(),
		AndroidReady:       result.AndroidReady,
		AndroidCreateReady: result.AndroidCreateReady,
		IOSReady:           result.IOSReady,
		Options:            result.Options,
		Android:            budgets.Android,
		IOS:                budgets.IOS,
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
