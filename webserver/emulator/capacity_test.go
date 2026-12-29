package emulator

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func intPtr(v int) *int { return &v }

func TestDynamicCapacityLimits(t *testing.T) {
	tests := []struct {
		name    string
		host    hostResources
		android int
		ios     int
		vphone  int
	}{
		{
			name:    "memory limited",
			host:    hostResources{totalMemoryBytes: 16 << 30, availableMemoryBytes: (65 << 30) / 10, logicalCPU: 8, diskFreeBytes: 100 << 30},
			android: 2,
			ios:     3,
			vphone:  0,
		},
		{
			name:    "cpu limited",
			host:    hostResources{totalMemoryBytes: 64 << 30, availableMemoryBytes: 50 << 30, logicalCPU: 4, diskFreeBytes: 100 << 30},
			android: 1,
			ios:     3,
			vphone:  0,
		},
		{
			name:    "disk limited",
			host:    hostResources{totalMemoryBytes: 64 << 30, availableMemoryBytes: 50 << 30, logicalCPU: 8, diskFreeBytes: 6 << 30},
			android: 2,
			ios:     4,
			vphone:  1,
		},
		{
			name:    "gpu cap",
			host:    hostResources{totalMemoryBytes: 128 << 30, availableMemoryBytes: 100 << 30, logicalCPU: 32, diskFreeBytes: 500 << 30},
			android: maxGPUEmulators,
			ios:     maxGPUEmulators,
			vphone:  maxGPUEmulators,
		},
		{
			name:    "unknown metrics skipped",
			host:    hostResources{logicalCPU: 8, totalMemoryBytes: unknownBytes, availableMemoryBytes: unknownBytes, diskFreeBytes: unknownBytes},
			android: 3,
			ios:     4,
			vphone:  1,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.android, dynamicCapacityLimit(tc.host, PlatformAndroid))
			assert.Equal(t, tc.ios, dynamicCapacityLimit(tc.host, PlatformIOS))
			assert.Equal(t, tc.vphone, dynamicCapacityLimit(tc.host, PlatformVPhone))
		})
	}
}

func TestCapacityConfiguredOverridesDynamic(t *testing.T) {
	avdHome := testEnv(t)
	fakeAVD(t, avdHome, "Running_API_34", map[string]string{})
	origRun := runCommandHook
	runCommandHook = fakeAdbCommand(map[string]string{"emulator-5554": "Running_API_34"})
	t.Cleanup(func() { runCommandHook = origRun })

	emus := listAndroidAVDs(Config{}, androidRunningMap(Config{}))
	require.Len(t, emus, 1)

	running := platformRunning{AndroidEmu: 1, IOSSim: 2, IOSVPhone: 3}
	cfg := Config{MaxEmulators: &PlatformLimits{Android: intPtr(0), IOS: intPtr(0), VPhone: intPtr(0)}}
	budgets := capacityFor(cfg, running)
	assert.Equal(t, PlatformBudget{Capacity: 0, Usage: 1}, budgets.Android.Emu)
	assert.Equal(t, PlatformBudget{Capacity: 0, Usage: 2}, budgets.IOS.Sim)
	assert.Equal(t, PlatformBudget{Capacity: 0, Usage: 3}, budgets.IOS.Vphone)

	// Each emulator family can be configured independently; omitted entries stay dynamic.
	cfg = Config{MaxEmulators: &PlatformLimits{Android: intPtr(2)}}
	budgets = capacityFor(cfg, running)
	host := hostResourcesHook()
	assert.Equal(t, PlatformBudget{Capacity: 2, Usage: 1}, budgets.Android.Emu)
	assert.Equal(t, PlatformBudget{Capacity: dynamicCapacityLimit(host, PlatformIOS), Usage: 2}, budgets.IOS.Sim)
	assert.Equal(t, PlatformBudget{Capacity: dynamicCapacityLimit(host, PlatformVPhone), Usage: 3}, budgets.IOS.Vphone)

	// Nil means the dynamic host limits are used for all families.
	cfg = Config{}
	budgets = capacityFor(cfg, platformRunning{})
	assert.Equal(t, PlatformBudget{Capacity: dynamicCapacityLimit(host, PlatformAndroid)}, budgets.Android.Emu)
	assert.Equal(t, PlatformBudget{Capacity: dynamicCapacityLimit(host, PlatformIOS)}, budgets.IOS.Sim)
	assert.Equal(t, PlatformBudget{Capacity: dynamicCapacityLimit(host, PlatformVPhone)}, budgets.IOS.Vphone)

	// Negative values are treated as the dynamic host limits as well.
	cfg = Config{MaxEmulators: &PlatformLimits{Android: intPtr(-1), IOS: intPtr(-1), VPhone: intPtr(-1)}}
	budgets = capacityFor(cfg, platformRunning{AndroidEmu: 1})
	assert.Equal(t, PlatformBudget{Capacity: dynamicCapacityLimit(host, PlatformAndroid), Usage: 1}, budgets.Android.Emu)
	assert.Equal(t, PlatformBudget{Capacity: dynamicCapacityLimit(host, PlatformIOS)}, budgets.IOS.Sim)
	assert.Equal(t, PlatformBudget{Capacity: dynamicCapacityLimit(host, PlatformVPhone)}, budgets.IOS.Vphone)
}

func TestCreateRefusesWhenCapacityReached(t *testing.T) {
	t.Run("configured zero blocks every create", func(t *testing.T) {
		testEnv(t)
		_, err := Create(Config{MaxEmulators: &PlatformLimits{Android: intPtr(0)}}, CreateRequest{Platform: "android", Name: "Fresh_AVD"})
		var conflictErr *ConflictError
		assert.ErrorAs(t, err, &conflictErr)
		assert.Contains(t, err.Error(), "capacity")
	})

	t.Run("running emulators count against the cap", func(t *testing.T) {
		avdHome := testEnv(t)
		fakeAVD(t, avdHome, "Busy_AVD", map[string]string{})
		origRun := runCommandHook
		runCommandHook = fakeAdbCommand(map[string]string{"emulator-5554": "Busy_AVD"})
		t.Cleanup(func() { runCommandHook = origRun })

		_, err := Create(Config{MaxEmulators: &PlatformLimits{Android: intPtr(1)}}, CreateRequest{Platform: "android", Name: "Another_AVD"})
		var conflictErr *ConflictError
		assert.ErrorAs(t, err, &conflictErr)
		assert.Contains(t, err.Error(), "android.emu: usage 1, capacity 1")
	})

	t.Run("zero available memory blocks create", func(t *testing.T) {
		testEnv(t)
		hostResourcesHook = func() hostResources {
			return hostResources{totalMemoryBytes: 8 << 30, availableMemoryBytes: 512 << 20, logicalCPU: 8, diskFreeBytes: 100 << 30}
		}
		_, err := Create(Config{}, CreateRequest{Platform: "android", Name: "Fresh_AVD"})
		var conflictErr *ConflictError
		assert.ErrorAs(t, err, &conflictErr)
		assert.Contains(t, err.Error(), "android.emu: usage 0, capacity 0")
	})
}

func TestCreateIOSRefusesWhenCapacityReached(t *testing.T) {
	cfg := iosTestEnv(t)
	_, err := Create(cfg, CreateRequest{Platform: "ios", Name: "Fresh iPhone"})
	require.NoError(t, err, "sanity check: capacity is available in the test host")

	// A configured zero cap is enforced before platform-specific work; the
	// Android-specific limit does not affect iOS.
	cfg.MaxEmulators = &PlatformLimits{Android: intPtr(0)}
	_, err = Create(cfg, CreateRequest{Platform: "ios", Name: "Another iPhone"})
	require.NoError(t, err)
	cfg.MaxEmulators = &PlatformLimits{IOS: intPtr(0)}
	_, err = Create(cfg, CreateRequest{Platform: "ios", Name: "Third iPhone"})
	var conflictErr *ConflictError
	assert.ErrorAs(t, err, &conflictErr)
}
