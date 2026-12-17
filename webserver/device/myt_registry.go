package device

import (
	"context"
	"fmt"
	"net/netip"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"cnb.cool/openmyt/myt-sdk-golang/api/v2"
	"cnb.cool/openmyt/myt-sdk-golang/api/v3"
	"cnb.cool/openmyt/myt-sdk-golang/common"
)

const (
	// mytAPIContainerPort is the cloud phone's mapped HTTP API port inside the
	// container. The host port is read from the container's port bindings.
	mytAPIContainerPort = 9082
	// mytRPAContainerPort is the container's RPA port.
	mytRPAContainerPort = 9083
	// mytDefaultADBContainerPort is used when a cloud phone keeps the default
	// Android ADB port in its container port binding.
	mytDefaultADBContainerPort = 5555
	// mytHostFailureRetention is how many refresh cycles a failed host keeps
	// its previous cloud phone list before the list is dropped.
	mytHostFailureRetention = 3
)

var (
	// mytRefreshInterval is the background inventory refresh period.
	mytRefreshInterval = 10 * time.Second
	// mytHostTimeout bounds one host query. Hosts are refreshed concurrently so
	// an unreachable host does not delay the others.
	mytHostTimeout = 4 * time.Second
	// mytDiscoveryTimeout is passed to common.Search which takes whole seconds.
	mytDiscoveryTimeout = 2 * time.Second

	// mytListHostFunc and mytDiscoveryFunc are test seams.
	mytListHostFunc   = fetchMYTMachines
	mytDiscoveryFunc  = discoverMYTHosts
	mytRegistryGlobal = newMYTRegistry()
)

// mytMachine is one running cloud phone on a MYT host.
type mytMachine struct {
	HostIP  string
	CloudID string
	Name    string
	Status  string
	Image   string
	APIPort int
	RPAPort int
	ADBPort int
	Width   int
	Height  int
}

func (m mytMachine) serial() string {
	return m.HostIP + ":" + m.CloudID
}

type mytHostState struct {
	machines  []mytMachine
	failCount int
}

type mytRegistry struct {
	mu           sync.RWMutex
	configured   bool
	manualHosts  []string
	autoDiscover bool
	discovered   []string
	hosts        map[string]*mytHostState
	lastRefresh  time.Time
	loopStarted  bool
	loopCancel   context.CancelFunc
	loopDone     chan struct{}
	refreshMu    sync.Mutex
}

// mytLoopDisabled prevents ConfigureMYT from starting the background refresh
// loop in tests that only exercise configuration storage.
var mytLoopDisabled bool

func newMYTRegistry() *mytRegistry {
	return &mytRegistry{hosts: make(map[string]*mytHostState)}
}

// NormalizeMYTHostIP validates a configured MYT host and returns its canonical
// IPv4 text. Hostnames and IPv6 addresses are rejected on purpose: discovery
// uses IPv4 UDP broadcast and the HTTP APIs are built around IPv4 literals.
func NormalizeMYTHostIP(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", fmt.Errorf("host ip is required")
	}
	addr, err := netip.ParseAddr(value)
	if err != nil || !addr.Is4() {
		return "", fmt.Errorf("invalid IPv4 address %q", value)
	}
	return addr.String(), nil
}

// ConfigureMYT applies a host list to the shared MYT inventory registry.
func ConfigureMYT(hosts []string, autoDiscover bool) error {
	normalized := make([]string, 0, len(hosts))
	seen := make(map[string]bool, len(hosts))
	for _, host := range hosts {
		ip, err := NormalizeMYTHostIP(host)
		if err != nil {
			return err
		}
		if seen[ip] {
			continue
		}
		seen[ip] = true
		normalized = append(normalized, ip)
	}
	reg := mytRegistryGlobal
	reg.mu.Lock()
	reg.configured = true
	reg.manualHosts = normalized
	reg.autoDiscover = autoDiscover
	// Drop states that are no longer configured. Discovered hosts are kept so
	// the next refresh can replace their list cleanly.
	discovered := make(map[string]bool, len(reg.discovered))
	for _, ip := range reg.discovered {
		discovered[ip] = true
	}
	for ip := range reg.hosts {
		if !seen[ip] && !discovered[ip] {
			delete(reg.hosts, ip)
		}
	}
	reg.lastRefresh = time.Time{}
	reg.mu.Unlock()
	if len(normalized) > 0 || autoDiscover {
		reg.ensureLoop()
	}
	return nil
}

func (r *mytRegistry) ensureLoop() {
	r.mu.Lock()
	if r.loopStarted || mytLoopDisabled {
		r.mu.Unlock()
		return
	}
	r.loopStarted = true
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	r.loopCancel = cancel
	r.loopDone = done
	r.mu.Unlock()
	go func() {
		defer close(done)
		r.Refresh(ctx)
		ticker := time.NewTicker(mytRefreshInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				r.Refresh(ctx)
			}
		}
	}()
}

func (r *mytRegistry) stopLoop() {
	r.mu.Lock()
	cancel := r.loopCancel
	done := r.loopDone
	r.loopStarted = false
	r.loopCancel = nil
	r.loopDone = nil
	r.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}

// SetMYTLoopDisabledForTest disables the background refresh loop so tests
// outside this package can configure hosts without real network discovery.
func SetMYTLoopDisabledForTest(disabled bool) (restore func()) {
	r := mytRegistryGlobal
	r.mu.Lock()
	previous := mytLoopDisabled
	mytLoopDisabled = disabled
	r.mu.Unlock()
	return func() {
		r.mu.Lock()
		mytLoopDisabled = previous
		r.mu.Unlock()
	}
}

// RefreshMYT refreshes every configured/discovered MYT host once. Hosts are
// queried concurrently; each successful host updates its own state as soon as
// its response arrives.
func RefreshMYT(ctx context.Context) {
	mytRegistryGlobal.Refresh(ctx)
}

// ResetMYTForTest clears the shared MYT registry state and stops the
// background refresh loop. Tests use it to keep one test's host cache and
// goroutines from leaking into another.
func ResetMYTForTest() {
	reg := mytRegistryGlobal
	reg.stopLoop()
	reg.mu.Lock()
	defer reg.mu.Unlock()
	reg.configured = false
	reg.manualHosts = nil
	reg.autoDiscover = false
	reg.discovered = nil
	reg.hosts = make(map[string]*mytHostState)
	reg.lastRefresh = time.Time{}
}

// Refresh performs one concurrent inventory refresh cycle.
func (r *mytRegistry) Refresh(ctx context.Context) {
	r.refreshMu.Lock()
	defer r.refreshMu.Unlock()
	r.refreshLocked(ctx)
}

func (r *mytRegistry) ensureLoaded() {
	r.mu.RLock()
	need := r.configured && r.lastRefresh.IsZero()
	r.mu.RUnlock()
	if !need {
		return
	}
	r.refreshMu.Lock()
	defer r.refreshMu.Unlock()
	r.mu.RLock()
	need = r.configured && r.lastRefresh.IsZero()
	r.mu.RUnlock()
	if need {
		r.refreshLocked(context.Background())
	}
}

func (r *mytRegistry) refreshLocked(ctx context.Context) {
	r.mu.RLock()
	if !r.configured {
		r.mu.RUnlock()
		return
	}
	manual := append([]string(nil), r.manualHosts...)
	autoDiscover := r.autoDiscover
	previousDiscovered := append([]string(nil), r.discovered...)
	r.mu.RUnlock()

	var discovered []string
	if autoDiscover {
		discovered = previousDiscovered
		hosts, err := mytDiscoveryFunc(ctx)
		if err == nil {
			discovered = normalizeHostList(hosts)
		}
	}

	hostSet := make(map[string]bool, len(manual)+len(discovered))
	order := make([]string, 0, len(manual)+len(discovered))
	addHost := func(ip string) {
		if ip == "" || hostSet[ip] {
			return
		}
		hostSet[ip] = true
		order = append(order, ip)
	}
	for _, ip := range manual {
		addHost(ip)
	}
	for _, ip := range discovered {
		addHost(ip)
	}

	r.mu.Lock()
	// Remove states for hosts no longer in the effective list. A host that is
	// still configured/discovered keeps its previous state and list while a
	// later query fails.
	for ip := range r.hosts {
		if !hostSet[ip] {
			delete(r.hosts, ip)
		}
	}
	for _, ip := range order {
		if r.hosts[ip] == nil {
			r.hosts[ip] = &mytHostState{}
		}
	}
	r.discovered = discovered
	r.mu.Unlock()

	var wg sync.WaitGroup
	for _, ip := range order {
		wg.Add(1)
		go func(ip string) {
			defer wg.Done()
			hostCtx, cancel := context.WithTimeout(ctx, mytHostTimeout)
			defer cancel()
			machines, err := mytListHostFunc(hostCtx, ip)
			r.recordHostResult(ip, machines, err)
		}(ip)
	}
	wg.Wait()

	r.mu.Lock()
	r.lastRefresh = time.Now()
	r.mu.Unlock()
}

func normalizeHostList(hosts []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(hosts))
	for _, host := range hosts {
		ip, err := NormalizeMYTHostIP(host)
		if err != nil {
			continue
		}
		if seen[ip] {
			continue
		}
		seen[ip] = true
		out = append(out, ip)
	}
	sort.Strings(out)
	return out
}

// recordHostResult updates one host's cached list. A failed host keeps its old
// list for at most mytHostFailureRetention refresh cycles.
func (r *mytRegistry) recordHostResult(ip string, machines []mytMachine, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	state := r.hosts[ip]
	if state == nil {
		return
	}
	if err != nil {
		state.failCount++
		if state.failCount > mytHostFailureRetention {
			state.machines = nil
		}
		return
	}
	state.failCount = 0
	state.machines = machines
}

func (r *mytRegistry) listSerials() []string {
	r.ensureLoaded()
	r.mu.RLock()
	defer r.mu.RUnlock()
	if !r.configured {
		return []string{}
	}
	hosts := make([]string, 0, len(r.hosts))
	for ip := range r.hosts {
		hosts = append(hosts, ip)
	}
	sort.Strings(hosts)
	serials := make([]string, 0)
	for _, ip := range hosts {
		state := r.hosts[ip]
		if state == nil {
			continue
		}
		for _, machine := range state.machines {
			serials = append(serials, machine.serial())
		}
	}
	return serials
}

func (r *mytRegistry) lookup(hostIP, cloudID string) (mytMachine, bool) {
	r.ensureLoaded()
	r.mu.RLock()
	defer r.mu.RUnlock()
	state := r.hosts[hostIP]
	if state == nil {
		return mytMachine{}, false
	}
	for _, machine := range state.machines {
		if machine.CloudID == cloudID {
			return machine, true
		}
	}
	return mytMachine{}, false
}

func discoverMYTHosts(ctx context.Context) ([]string, error) {
	timeoutSec := int(mytDiscoveryTimeout / time.Second)
	if timeoutSec < 1 {
		timeoutSec = 1
	}
	devices, err := common.Search(ctx, timeoutSec)
	if err != nil {
		return nil, err
	}
	hosts := make([]string, 0, len(devices))
	for _, dev := range devices {
		ip, err := NormalizeMYTHostIP(dev.IP)
		if err != nil {
			continue
		}
		hosts = append(hosts, ip)
	}
	return normalizeHostList(hosts), nil
}

// fetchMYTMachines lists the running cloud phones on one host. SDK device.New
// performs a UDP probe (up to three seconds for an unreachable host), so the
// host API is called directly via the V3 (port 8000) and V2 (port 81) clients.
func fetchMYTMachines(ctx context.Context, ip string) ([]mytMachine, error) {
	v3Res, v3Err := v3.New(ip).GetAndroidContainerList(ctx, &v3.GetAndroidContainerListReq{Running: true})
	if v3Err == nil {
		return convertV3Machines(ip, v3Res.List), nil
	}
	v2Res, v2Err := v2.New(ip).ListAndroid(ctx, &v2.ListAndroidReq{})
	if v2Err == nil {
		return convertV2Machines(ip, v2Res.Data), nil
	}
	return nil, fmt.Errorf("v3 api: %v; v2 api: %v", v3Err, v2Err)
}

func convertV3Machines(hostIP string, items []v3.AndroidItem) []mytMachine {
	machines := make([]mytMachine, 0, len(items))
	for _, item := range items {
		if item.Status != "" && !strings.EqualFold(item.Status, "running") {
			continue
		}
		adbContainerPort := item.AdbPort
		if adbContainerPort <= 0 {
			adbContainerPort = mytDefaultADBContainerPort
		}
		width, _ := strconv.Atoi(strings.TrimSpace(item.DoboxWidth))
		height, _ := strconv.Atoi(strings.TrimSpace(item.DoboxHeight))
		machines = append(machines, mytMachine{
			HostIP:  hostIP,
			CloudID: item.Id,
			Name:    item.Name,
			Status:  item.Status,
			Image:   item.Image,
			APIPort: v3HostPort(item.PortBindings, mytAPIContainerPort),
			RPAPort: v3HostPort(item.PortBindings, mytRPAContainerPort),
			ADBPort: v3HostPort(item.PortBindings, adbContainerPort),
			Width:   width,
			Height:  height,
		})
	}
	return machines
}

func v3HostPort(bindings map[string][]v3.PortBinding, containerPort int) int {
	key := fmt.Sprintf("%d/tcp", containerPort)
	for _, binding := range bindings[key] {
		port, err := strconv.Atoi(strings.TrimSpace(binding.HostPort))
		if err == nil && port > 0 {
			return port
		}
	}
	return 0
}

func convertV2Machines(hostIP string, items []v2.AndroidInfo) []mytMachine {
	machines := make([]mytMachine, 0, len(items))
	for _, item := range items {
		status := item.Status
		if status == "" {
			status = item.State
		}
		if status != "" && !strings.EqualFold(status, "running") {
			continue
		}
		width, _ := strconv.Atoi(strings.TrimSpace(item.Width))
		height, _ := strconv.Atoi(strings.TrimSpace(item.Height))
		machines = append(machines, mytMachine{
			HostIP:  hostIP,
			CloudID: item.ID,
			Name:    item.Name,
			Status:  status,
			Image:   item.Image,
			APIPort: item.APIPort,
			RPAPort: item.CtrPort,
			ADBPort: item.Adb,
			Width:   width,
			Height:  height,
		})
	}
	return machines
}

// MYTDeviceManager enumerates running MYT cloud phones from the cached host
// inventory. It never probes hosts synchronously during a listing after the
// first refresh has completed.
type MYTDeviceManager struct{}

func (m *MYTDeviceManager) ListSerials() ([]string, error) {
	return mytRegistryGlobal.listSerials(), nil
}
