package ios

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/uiautodev/uiautodev/webserver/device/internal/core"
)

// TestVPhoneRealMachine drives the local vphone machine end to end. It is
// skipped unless VPHONE_TEST_UDID names a running machine, so CI and other
// developers' laptops are unaffected.
func TestVPhoneRealMachine(t *testing.T) {
	udid := lookupVPhoneTestUDID(t)

	t.Run("DeviceInfo", func(t *testing.T) {
		require.True(t, IsVPhoneDevice(udid))
		device := NewVPhoneDevice(udid)
		info := device.Info()
		require.Equal(t, "ios", info.Platform)
		require.Equal(t, "i-"+udid, info.ID)
		require.Equal(t, true, info.Props["vphone"])
		require.NotEmpty(t, info.Props["name"])
		t.Logf("props: %v", info.Props)
	})

	t.Run("ScreenSize", func(t *testing.T) {
		device := NewVPhoneDevice(udid)
		w, h, err := device.GetScreenSize()
		require.NoError(t, err)
		require.Greater(t, w, 0)
		require.Greater(t, h, 0)
		t.Logf("screen: %dx%d", w, h)
	})

	t.Run("Screenshot", func(t *testing.T) {
		device := NewVPhoneDevice(udid)
		img, err := device.Screenshot()
		require.NoError(t, err)
		require.Greater(t, img.Bounds().Dx(), 0)
		t.Logf("screenshot: %s", img.Bounds())
	})

	t.Run("Tap", func(t *testing.T) {
		device := NewVPhoneDevice(udid)
		require.NoError(t, device.Tap(200, 200))
	})

	t.Run("Swipe", func(t *testing.T) {
		device := NewVPhoneDevice(udid)
		require.NoError(t, device.Swipe(200, 600, 200, 200, 300))
	})

	t.Run("PressKey", func(t *testing.T) {
		device := NewVPhoneDevice(udid)
		require.NoError(t, device.PressKey(core.KeyHome, core.MetaNone))
		time.Sleep(time.Second)
		current, err := device.CurrentApp()
		require.NoError(t, err)
		t.Logf("foreground after home: %s", current.AppID)
	})

	t.Run("VolumeKeys", func(t *testing.T) {
		device := NewVPhoneDevice(udid)
		client, err := NewVPhoneClient(udid)
		require.NoError(t, err)
		volume := func() float64 {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			var info struct {
				Volume float64 `json:"volume"`
			}
			require.NoError(t, client.rpc(ctx, "device.info", map[string]any{}, &info))
			return info.Volume
		}
		before := volume()
		require.NoError(t, device.PressKey(core.KeyVolumeUp, core.MetaNone))
		time.Sleep(300 * time.Millisecond)
		raised := volume()
		require.Greater(t, raised, before, "volume-up must raise the guest volume")
		// Restore the original volume.
		require.NoError(t, device.PressKey(core.KeyVolumeDown, core.MetaNone))
		time.Sleep(300 * time.Millisecond)
		require.InDelta(t, before, volume(), 1e-6)
	})

	t.Run("InputText", func(t *testing.T) {
		device := NewVPhoneDevice(udid)
		require.NoError(t, device.InputText("uiautodev"))
	})

	t.Run("Clipboard", func(t *testing.T) {
		device := NewVPhoneDevice(udid)
		content := core.ClipboardContent{Kind: core.ClipboardKindText, Text: "hello from uiautodev"}
		require.NoError(t, device.WriteClipboard(content))
		read, err := device.ReadClipboard()
		require.NoError(t, err)
		require.Equal(t, core.ClipboardKindText, read.Kind)
		require.Equal(t, "hello from uiautodev", read.Text)
	})

	t.Run("UITree", func(t *testing.T) {
		device := NewVPhoneDevice(udid)
		// vphoned cannot verify the foreground app on the Home Screen (its
		// known SpringBoard limitation), so bring an app up first. The swipe
		// from the previous subtest may have paged to the Home Screen.
		if _, err := device.StartApp("com.apple.Preferences", ""); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Second)
		root, err := device.GetUITree()
		require.NoError(t, err)
		require.NotEmpty(t, root.Children)
		elements := core.CollectScreenElements(root, core.Rect{Width: 400, Height: 900})
		require.NotEmpty(t, elements)
		t.Logf("elements: %d", len(elements))
	})

	t.Run("Apps", func(t *testing.T) {
		device := NewVPhoneDevice(udid)
		apps, err := device.ListApps(core.AppScopeAll)
		require.NoError(t, err)
		require.NotEmpty(t, apps)
		t.Logf("apps: %d", len(apps))

		current, err := device.CurrentApp()
		require.NoError(t, err)
		require.NotEmpty(t, current.AppID)
		t.Logf("foreground: %s", current.AppID)

		_, err = device.StartApp("com.apple.Preferences", "")
		require.NoError(t, err)
		time.Sleep(2 * time.Second)
		current, err = device.CurrentApp()
		require.NoError(t, err)
		require.Equal(t, "com.apple.Preferences", current.AppID)
	})

	t.Run("InstallAppRejectsNonIPA", func(t *testing.T) {
		device := NewVPhoneDevice(udid)
		require.Error(t, device.InstallApp("/tmp/not-an-apk.apk"))
	})
}

func lookupVPhoneTestUDID(t *testing.T) string {
	t.Helper()
	udid := os.Getenv("VPHONE_TEST_UDID")
	if udid == "" {
		t.Skip("VPHONE_TEST_UDID is not set; skipping the real vphone machine test")
	}
	return udid
}

// TestVPhoneAutoDetect finds the local vphone machine without configuration,
// for the one-off real-machine verification.
func TestVPhoneAutoDetect(t *testing.T) {
	machines, err := listVPhoneMachines(context.Background())
	if err != nil {
		t.Skipf("vphone-launchpad is not installed: %v", err)
	}
	if len(machines) == 0 {
		t.Skip("no vphone machines")
	}
	for _, machine := range machines {
		t.Logf("machine: %s udid=%s device=%s ios=%s", machine.Name, machine.UDID, machine.RestoreInfo.Device, machine.RestoreInfo.IOS.Version)
	}
}
