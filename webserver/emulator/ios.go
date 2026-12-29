package emulator

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

type simctlDeviceList struct {
	Devices map[string][]simctlDevice `json:"devices"`
}

type simctlDevice struct {
	UDID                 string `json:"udid"`
	Name                 string `json:"name"`
	State                string `json:"state"`
	IsAvailable          *bool  `json:"isAvailable"`
	DeviceTypeIdentifier string `json:"deviceTypeIdentifier"`
}

type simctlRuntimeList struct {
	Runtimes []simctlRuntime `json:"runtimes"`
}

type simctlRuntime struct {
	Identifier  string `json:"identifier"`
	Name        string `json:"name"`
	Version     string `json:"version"`
	Platform    string `json:"platform"`
	IsAvailable *bool  `json:"isAvailable"`
}

type simctlDeviceTypeList struct {
	DeviceTypes []simctlDeviceType `json:"devicetypes"`
}

type simctlDeviceType struct {
	Identifier    string `json:"identifier"`
	Name          string `json:"name"`
	ProductFamily string `json:"productFamily"`
}

// iosList holds the simulator listing plus the create-form options.
type iosList struct {
	Emulators   []Emulator
	DeviceTypes []Option
	Runtimes    []Option
}

func iosSupportedFor(cfg Config) error {
	if goos != "darwin" {
		return &ValidationError{Message: "iOS simulators are only supported on macOS"}
	}
	if !isExecutable(cfg.IOSSimctl) {
		return &ValidationError{Message: "xcrun simctl not found: " + cfg.IOSSimctl}
	}
	return nil
}

// simctlCommandArgs wraps args with "simctl" unless the configured path
// already points at the simctl binary itself.
func simctlCommandArgs(cfg Config, args ...string) []string {
	if strings.EqualFold(filepath.Base(cfg.IOSSimctl), "simctl") {
		return args
	}
	return append([]string{"simctl"}, args...)
}

func runSimctl(cfg Config, timeout time.Duration, stdin string, args ...string) ([]byte, error) {
	if err := iosSupportedFor(cfg); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return runCommandHook(ctx, cfg.IOSSimctl, simctlCommandArgs(cfg, args...), os.Environ(), stdin)
}

func runtimeName(identifier, name string) string {
	if strings.TrimSpace(name) != "" {
		return name
	}
	if index := strings.LastIndex(identifier, "iOS-"); index >= 0 {
		parts := strings.Split(identifier[index+len("iOS-"):], "-")
		for _, part := range parts {
			if part == "" {
				return identifier
			}
		}
		return "iOS " + strings.Join(parts, ".")
	}
	return identifier
}

func runtimeMajor(option Option) int {
	name := option.Name
	if i := strings.Index(name, "iOS "); i >= 0 {
		name = name[i+4:]
	}
	version := strings.SplitN(strings.TrimSpace(name), ".", 2)[0]
	n, _ := strconv.Atoi(version)
	return n
}

func listIOS(cfg Config) (iosList, error) {
	out := iosList{Emulators: []Emulator{}, DeviceTypes: []Option{}, Runtimes: []Option{}}
	if err := iosSupportedFor(cfg); err != nil {
		return out, err
	}
	output, err := runSimctl(cfg, 30*time.Second, "", "list", "devices", "-j")
	if err != nil {
		return out, err
	}
	var devices simctlDeviceList
	if err := json.Unmarshal(output, &devices); err != nil {
		return out, fmt.Errorf("parse simctl device list: %w", err)
	}

	runtimeNames := map[string]string{}
	iosRuntimeIDs := map[string]bool{}
	runtimesLoaded := false
	if runtimeOutput, err := runSimctl(cfg, 30*time.Second, "", "list", "runtimes", "-j"); err == nil {
		var runtimes simctlRuntimeList
		if json.Unmarshal(runtimeOutput, &runtimes) == nil {
			runtimesLoaded = true
			for _, rt := range runtimes.Runtimes {
				isIOS := strings.Contains(strings.ToLower(rt.Identifier), "ios") || strings.EqualFold(rt.Platform, "ios")
				if isIOS {
					iosRuntimeIDs[rt.Identifier] = true
				}
				if rt.IsAvailable != nil && !*rt.IsAvailable {
					continue
				}
				if !isIOS {
					continue
				}
				display := runtimeName(rt.Identifier, rt.Name)
				runtimeNames[rt.Identifier] = display
				out.Runtimes = append(out.Runtimes, Option{Identifier: rt.Identifier, Name: display})
			}
		}
	}
	sort.SliceStable(out.Runtimes, func(i, j int) bool {
		mi, mj := runtimeMajor(out.Runtimes[i]), runtimeMajor(out.Runtimes[j])
		if mi != mj {
			return mi > mj
		}
		return out.Runtimes[i].Name > out.Runtimes[j].Name
	})

	if typeOutput, err := runSimctl(cfg, 30*time.Second, "", "list", "devicetypes", "-j"); err == nil {
		var types simctlDeviceTypeList
		if json.Unmarshal(typeOutput, &types) == nil {
			for _, dt := range types.DeviceTypes {
				if !isIOSDeviceType(dt) {
					continue
				}
				out.DeviceTypes = append(out.DeviceTypes, Option{Identifier: dt.Identifier, Name: dt.Name})
			}
			sort.SliceStable(out.DeviceTypes, func(i, j int) bool {
				fi := strings.HasPrefix(out.DeviceTypes[i].Name, "iPhone")
				fj := strings.HasPrefix(out.DeviceTypes[j].Name, "iPhone")
				if fi != fj {
					return fi
				}
				return out.DeviceTypes[i].Name < out.DeviceTypes[j].Name
			})
		}
	}
	typeNames := map[string]string{}
	for _, dt := range out.DeviceTypes {
		typeNames[dt.Identifier] = dt.Name
	}

	for runtimeID, entries := range devices.Devices {
		isIOSRuntime := iosRuntimeIDs[runtimeID]
		if !runtimesLoaded {
			// Fall back to the runtime identifier when simctl list runtimes fails.
			isIOSRuntime = strings.Contains(strings.ToLower(runtimeID), "ios")
		}
		if !isIOSRuntime {
			continue
		}
		for _, entry := range entries {
			if entry.IsAvailable != nil && !*entry.IsAvailable {
				continue
			}
			if entry.UDID == "" {
				continue
			}
			running := strings.EqualFold(entry.State, "Booted") || strings.EqualFold(entry.State, "Booting")
			state := StateStopped
			deviceID := ""
			if running {
				state = StateRunning
				deviceID = IOSID(entry.UDID)
			}
			deviceName := typeNames[entry.DeviceTypeIdentifier]
			if deviceName == "" {
				deviceName = entry.DeviceTypeIdentifier
			}
			runtimeDisplay := runtimeNames[runtimeID]
			if runtimeDisplay == "" {
				runtimeDisplay = runtimeName(runtimeID, "")
			}
			out.Emulators = append(out.Emulators, Emulator{
				ID:       IOSID(entry.UDID),
				Name:     entry.Name,
				Platform: PlatformIOS,
				State:    state,
				Running:  running,
				Device:   deviceName,
				Runtime:  runtimeDisplay,
				DeviceID: deviceID,
			})
		}
	}
	sort.Slice(out.Emulators, func(i, j int) bool {
		if out.Emulators[i].Name != out.Emulators[j].Name {
			return strings.ToLower(out.Emulators[i].Name) < strings.ToLower(out.Emulators[j].Name)
		}
		return out.Emulators[i].ID < out.Emulators[j].ID
	})
	return out, nil
}

func isIOSDeviceType(dt simctlDeviceType) bool {
	family := strings.ToLower(strings.TrimSpace(dt.ProductFamily))
	switch family {
	case "iphone", "ipad", "ipod touch":
		return true
	case "":
		name := strings.TrimSpace(dt.Name)
		return strings.HasPrefix(name, "iPhone") || strings.HasPrefix(name, "iPad") || strings.HasPrefix(name, "iPod")
	default:
		return false
	}
}

func createIOS(cfg Config, req CreateRequest) (Emulator, error) {
	if err := iosSupportedFor(cfg); err != nil {
		return Emulator{}, err
	}
	list, err := listIOS(cfg)
	if err != nil {
		return Emulator{}, err
	}
	for _, emu := range list.Emulators {
		if strings.EqualFold(emu.Name, req.Name) {
			return Emulator{}, &ConflictError{Message: "emulator name already exists"}
		}
	}
	deviceType := strings.TrimSpace(req.Device)
	deviceTypeName := deviceType
	if deviceType == "" {
		for _, dt := range list.DeviceTypes {
			if strings.HasPrefix(dt.Name, "iPhone") {
				deviceType, deviceTypeName = dt.Identifier, dt.Name
				break
			}
		}
		if deviceType == "" && len(list.DeviceTypes) > 0 {
			deviceType, deviceTypeName = list.DeviceTypes[0].Identifier, list.DeviceTypes[0].Name
		}
	} else {
		matched := false
		for _, dt := range list.DeviceTypes {
			if dt.Identifier == deviceType || dt.Name == deviceType {
				deviceType, deviceTypeName = dt.Identifier, dt.Name
				matched = true
				break
			}
		}
		if !matched {
			return Emulator{}, &ValidationError{Message: "unknown iOS simulator device type: " + deviceType}
		}
	}
	if deviceType == "" {
		return Emulator{}, &ValidationError{Message: "no iOS simulator device type available"}
	}
	runtime := strings.TrimSpace(req.Runtime)
	runtimeDisplay := runtime
	if runtime == "" {
		if len(list.Runtimes) > 0 {
			runtime = list.Runtimes[0].Identifier
			runtimeDisplay = list.Runtimes[0].Name
		}
	} else {
		matched := false
		for _, rt := range list.Runtimes {
			if rt.Identifier == runtime || rt.Name == runtime {
				runtime, runtimeDisplay = rt.Identifier, rt.Name
				matched = true
				break
			}
		}
		if !matched {
			return Emulator{}, &ValidationError{Message: "unknown iOS simulator runtime: " + runtime}
		}
	}
	if runtime == "" {
		return Emulator{}, &ValidationError{Message: "no iOS simulator runtime available"}
	}
	if strings.HasPrefix(deviceType, "-") || strings.HasPrefix(runtime, "-") {
		return Emulator{}, &ValidationError{Message: "invalid create option"}
	}
	output, err := runSimctl(cfg, time.Minute, "", "create", req.Name, deviceType, runtime)
	if err != nil {
		return Emulator{}, err
	}
	udid := strings.TrimSpace(string(output))
	if udid == "" {
		return Emulator{}, fmt.Errorf("simctl create returned an empty UDID")
	}
	return Emulator{
		ID:       IOSID(udid),
		Name:     req.Name,
		Platform: PlatformIOS,
		State:    StateStopped,
		Device:   deviceTypeName,
		Runtime:  runtimeDisplay,
	}, nil
}

func findIOS(cfg Config, udid string) (Emulator, error) {
	list, err := listIOS(cfg)
	if err != nil {
		return Emulator{}, err
	}
	for _, emu := range list.Emulators {
		if emu.ID == IOSID(udid) {
			return emu, nil
		}
	}
	return Emulator{}, &NotFoundError{Message: "emulator not found"}
}

func startIOS(cfg Config, udid string) (Emulator, error) {
	emu, err := findIOS(cfg, udid)
	if err != nil {
		return Emulator{}, err
	}
	if emu.Running {
		return emu, nil
	}
	if _, err := runSimctl(cfg, 2*time.Minute, "", "boot", udid); err != nil {
		return Emulator{}, err
	}
	emu.Running = true
	emu.State = StateRunning
	emu.DeviceID = IOSID(udid)
	return emu, nil
}

func stopIOS(cfg Config, udid string) (Emulator, error) {
	emu, err := findIOS(cfg, udid)
	if err != nil {
		return Emulator{}, err
	}
	if !emu.Running {
		return emu, nil
	}
	if _, err := runSimctl(cfg, time.Minute, "", "shutdown", udid); err != nil {
		return Emulator{}, err
	}
	emu.Running = false
	emu.State = StateStopped
	emu.DeviceID = ""
	return emu, nil
}

// resetIOS erases all simulator content and boots it fresh. Erasing keeps the
// existing UDID (unlike delete + create) so the device identity stays stable.
func resetIOS(cfg Config, udid string) (Emulator, error) {
	emu, err := findIOS(cfg, udid)
	if err != nil {
		return Emulator{}, err
	}
	if emu.Running {
		if _, err := runSimctl(cfg, time.Minute, "", "shutdown", udid); err != nil {
			return Emulator{}, err
		}
	}
	if _, err := runSimctl(cfg, 2*time.Minute, "", "erase", udid); err != nil {
		return Emulator{}, err
	}
	if _, err := runSimctl(cfg, 2*time.Minute, "", "boot", udid); err != nil {
		return Emulator{}, err
	}
	emu.Running = true
	emu.State = StateRunning
	emu.DeviceID = IOSID(udid)
	return emu, nil
}

func deleteIOS(cfg Config, udid string) error {
	emu, err := findIOS(cfg, udid)
	if err != nil {
		return err
	}
	if emu.Running {
		if _, err := runSimctl(cfg, time.Minute, "", "shutdown", udid); err != nil {
			return err
		}
	}
	if _, err := runSimctl(cfg, time.Minute, "", "delete", udid); err != nil {
		return err
	}
	return nil
}
