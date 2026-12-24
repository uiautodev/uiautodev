package emulator

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// PlatformBudget is the capacity and current usage for one emulator family.
type PlatformBudget struct {
	Capacity int `json:"capacity" example:"2"`
	Usage    int `json:"usage" example:"1"`
}

// AndroidBudgets groups Android emulator budgets.
type AndroidBudgets struct {
	Emu PlatformBudget `json:"emu"`
}

// IOSBudgets groups iOS simulator and vphone budgets.
type IOSBudgets struct {
	Sim    PlatformBudget `json:"sim"`
	Vphone PlatformBudget `json:"vphone"`
}

// PlatformBudgets is the per-platform capacity view returned by the API:
// android.emu, ios.sim and ios.vphone each carry {capacity, usage}.
type PlatformBudgets struct {
	Android AndroidBudgets `json:"android"`
	IOS     IOSBudgets     `json:"ios"`
}

// PlatformLimits holds optional capacity overrides. A nil or negative value
// means dynamic capacity; 0 disallows creating that emulator family.
type PlatformLimits struct {
	Android *int `json:"android,omitempty" example:"2"`
	IOS     *int `json:"ios,omitempty" example:"1"`
	VPhone  *int `json:"vphone,omitempty" example:"1"`
}

type platformRunning struct {
	AndroidEmu int
	IOSSim     int
	IOSVPhone  int
}

// Conservative per-emulator estimates used for the default dynamic capacity.
// iOS simulators are regular host processes rather than full VMs, and vphone
// VMs are heavier full virtual machines.
const (
	androidEmulatorMemoryBytes = 2560 << 20 // 2.5 GiB: 2 GiB guest RAM + overhead
	androidEmulatorCPUCores    = 2
	androidEmulatorDiskBytes   = 2 << 30 // 2 GiB of writable/snapshot data

	iosSimulatorMemoryBytes = 1536 << 20 // 1.5 GiB
	iosSimulatorCPUCores    = 1
	iosSimulatorDiskBytes   = 1 << 30 // 1 GiB

	vphoneMemoryBytes = 6144 << 20 // 6 GiB guest RAM
	vphoneCPUCores    = 4
	vphoneDiskBytes   = 4 << 30

	maxGPUEmulators = 4 // GPU is shared and cannot be measured reliably
)

type platformProfile struct {
	memoryBytes uint64
	cpuCores    int
	diskBytes   uint64
	maxGPU      int
}

func profileFor(platform Platform) platformProfile {
	switch platform {
	case PlatformIOS:
		return platformProfile{
			memoryBytes: iosSimulatorMemoryBytes,
			cpuCores:    iosSimulatorCPUCores,
			diskBytes:   iosSimulatorDiskBytes,
			maxGPU:      maxGPUEmulators,
		}
	case PlatformVPhone:
		return platformProfile{
			memoryBytes: vphoneMemoryBytes,
			cpuCores:    vphoneCPUCores,
			diskBytes:   vphoneDiskBytes,
			maxGPU:      maxGPUEmulators,
		}
	default:
		return platformProfile{
			memoryBytes: androidEmulatorMemoryBytes,
			cpuCores:    androidEmulatorCPUCores,
			diskBytes:   androidEmulatorDiskBytes,
			maxGPU:      maxGPUEmulators,
		}
	}
}

// unknownBytes marks a host metric that could not be read. It disables only
// that resource limit instead of making the capacity zero on unknown hosts.
const unknownBytes = ^uint64(0)

type hostResources struct {
	totalMemoryBytes     uint64
	availableMemoryBytes uint64
	logicalCPU           int
	diskFreeBytes        uint64
}

// hostResourcesHook is replaced in tests to keep capacity deterministic.
var hostResourcesHook = readHostResources

// hostDiskPath is the filesystem where AVDs and simulators live.
func hostDiskPath() string {
	candidates := make([]string, 0, 3)
	if avdDir := strings.TrimSpace(getenv("ANDROID_AVD_HOME")); avdDir != "" {
		candidates = append(candidates, avdDir)
	}
	if home, err := homeDir(); err == nil && home != "" {
		candidates = append(candidates, home)
	}
	candidates = append(candidates, ".")
	for _, candidate := range candidates {
		for path := candidate; ; {
			if _, err := os.Stat(path); err == nil {
				return path
			}
			parent := filepath.Dir(path)
			if parent == path {
				break
			}
			path = parent
		}
	}
	return "."
}

// dynamicCapacityLimit derives the maximum number of concurrently running
// emulators of one platform from the host resources. Memory is the hard limit,
// CPU leaves headroom for the host and boot bursts, disk reserves space for the
// host, and GPU concurrency uses a conservative fixed cap.
func dynamicCapacityLimit(h hostResources, platform Platform) int {
	profile := profileFor(platform)
	limits := []int{profile.maxGPU}

	cpu := h.logicalCPU
	if cpu <= 0 {
		cpu = runtime.NumCPU()
	}
	if cpu > 0 {
		reserve := cpu / 4
		if reserve < 1 {
			reserve = 1
		}
		usable := cpu - reserve
		if usable < 0 {
			usable = 0
		}
		limits = append(limits, usable/profile.cpuCores)
	}

	if h.totalMemoryBytes != unknownBytes && h.availableMemoryBytes != unknownBytes {
		avail := h.availableMemoryBytes
		if avail > h.totalMemoryBytes {
			avail = h.totalMemoryBytes
		}
		reserve := h.totalMemoryBytes / 16
		if reserve < 512<<20 {
			reserve = 512 << 20
		}
		if reserve > 2<<30 {
			reserve = 2 << 30
		}
		usable := uint64(0)
		if avail > reserve {
			usable = avail - reserve
		}
		limits = append(limits, int(usable/profile.memoryBytes))
	}

	if h.diskFreeBytes != unknownBytes {
		const diskReserve = uint64(2 << 30)
		usable := uint64(0)
		if h.diskFreeBytes > diskReserve {
			usable = h.diskFreeBytes - diskReserve
		}
		limits = append(limits, int(usable/profile.diskBytes))
	}

	result := limits[0]
	for _, limit := range limits[1:] {
		if limit < result {
			result = limit
		}
	}
	if result < 0 {
		return 0
	}
	return result
}

// capacityFor computes the capacity and usage budgets for one node. Each
// override is independent: omitted or negative means dynamic capacity, 0
// disallows creating that emulator family. Usage counts running emulators.
func capacityFor(cfg Config, running platformRunning) PlatformBudgets {
	h := hostResourcesHook()
	budgets := PlatformBudgets{
		Android: AndroidBudgets{Emu: PlatformBudget{
			Capacity: dynamicCapacityLimit(h, PlatformAndroid),
			Usage:    max(running.AndroidEmu, 0),
		}},
		IOS: IOSBudgets{
			Sim: PlatformBudget{
				Capacity: dynamicCapacityLimit(h, PlatformIOS),
				Usage:    max(running.IOSSim, 0),
			},
			Vphone: PlatformBudget{
				Capacity: dynamicCapacityLimit(h, PlatformVPhone),
				Usage:    max(running.IOSVPhone, 0),
			},
		},
	}
	if cfg.MaxEmulators != nil {
		applyLimit := func(limit *int, target *PlatformBudget) {
			if limit != nil && *limit >= 0 {
				target.Capacity = *limit
			}
		}
		applyLimit(cfg.MaxEmulators.Android, &budgets.Android.Emu)
		applyLimit(cfg.MaxEmulators.IOS, &budgets.IOS.Sim)
		applyLimit(cfg.MaxEmulators.VPhone, &budgets.IOS.Vphone)
	}
	return budgets
}

// budgetFor returns the budget entry for a create target.
func budgetFor(budgets PlatformBudgets, platform Platform) PlatformBudget {
	switch platform {
	case PlatformVPhone:
		return budgets.IOS.Vphone
	case PlatformIOS:
		return budgets.IOS.Sim
	default:
		return budgets.Android.Emu
	}
}

func budgetLabel(platform Platform) string {
	switch platform {
	case PlatformVPhone:
		return "ios.vphone"
	case PlatformIOS:
		return "ios.sim"
	default:
		return "android.emu"
	}
}

// runningEmulatorCounts counts booted emulators on this node by emulator
// family, including instances started outside this server.
func runningEmulatorCounts(cfg Config) platformRunning {
	var running platformRunning
	for _, emu := range listAndroidAVDs(cfg, androidRunningMap(cfg)) {
		if emu.Running {
			running.AndroidEmu++
		}
	}
	if goos == "darwin" && isExecutable(cfg.IOSSimctl) {
		if list, err := listIOS(cfg); err == nil {
			for _, emu := range list.Emulators {
				if emu.Running {
					running.IOSSim++
				}
			}
		}
	}
	if phones, vphoneErr := listVPhones(); vphoneErr == "" {
		for _, emu := range phones {
			if emu.Running {
				running.IOSVPhone++
			}
		}
	}
	return running
}
