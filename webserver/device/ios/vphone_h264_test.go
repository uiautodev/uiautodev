package ios

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/uiautodev/uiautodev/webserver/device/internal/core"
)

func encodeVPhoneHostScreenMessage(t *testing.T, header any, payload []byte) []byte {
	t.Helper()
	encoded, err := json.Marshal(header)
	require.NoError(t, err)
	message := make([]byte, 4+len(encoded)+len(payload))
	binary.LittleEndian.PutUint32(message[:4], uint32(len(encoded)))
	copy(message[4:], encoded)
	copy(message[4+len(encoded):], payload)
	return message
}

func TestParseVPhoneHostScreenResponse(t *testing.T) {
	t.Run("short message", func(t *testing.T) {
		for _, message := range [][]byte{nil, {1}, {1, 2}, {1, 2, 3}} {
			_, _, err := parseVPhoneHostScreenResponse(message)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "short")
		}
	})

	t.Run("header length beyond message", func(t *testing.T) {
		message := []byte{10, 0, 0, 0, '{'}
		_, _, err := parseVPhoneHostScreenResponse(message)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid vphone host screen header length")
	})

	t.Run("header length equals remaining bytes", func(t *testing.T) {
		header := vphoneHostScreenHeader{ID: 7, Status: "frame", Key: true, Width: 393, Height: 852, Record: "rec"}
		message := encodeVPhoneHostScreenMessage(t, header, nil)
		got, payload, err := parseVPhoneHostScreenResponse(message)
		require.NoError(t, err)
		assert.Equal(t, header, got)
		assert.Empty(t, payload)
	})

	t.Run("payload preserved", func(t *testing.T) {
		header := vphoneHostScreenHeader{ID: 3, Status: "frame"}
		payload := []byte{0, 0, 0, 1, 0x65}
		message := encodeVPhoneHostScreenMessage(t, header, payload)
		got, gotPayload, err := parseVPhoneHostScreenResponse(message)
		require.NoError(t, err)
		assert.Equal(t, uint64(3), got.ID)
		assert.Equal(t, payload, gotPayload)
	})

	t.Run("invalid json", func(t *testing.T) {
		message := []byte{1, 0, 0, 0, '{'}
		_, _, err := parseVPhoneHostScreenResponse(message)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "decode vphone host screen header")
	})

	t.Run("header error", func(t *testing.T) {
		header := vphoneHostScreenHeader{
			ID:    1,
			Error: &vphoneHostScreenError{Code: "bad_codec", Message: "unsupported"},
		}
		message := encodeVPhoneHostScreenMessage(t, header, nil)
		_, _, err := parseVPhoneHostScreenResponse(message)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "bad_codec")
		assert.Contains(t, err.Error(), "unsupported")
	})
}

func TestVPhoneHostScreenWSURL(t *testing.T) {
	cases := []struct {
		name     string
		endpoint string
		want     string
		wantErr  bool
	}{
		{name: "host port defaults to http", endpoint: "127.0.0.1:41873", want: "ws://127.0.0.1:41873/v1/host/screen"},
		{name: "http", endpoint: "http://127.0.0.1:41873", want: "ws://127.0.0.1:41873/v1/host/screen"},
		{name: "https", endpoint: "https://example.com:8443", want: "wss://example.com:8443/v1/host/screen"},
		{name: "ws path trailing slash", endpoint: "ws://127.0.0.1:41873/", want: "ws://127.0.0.1:41873/v1/host/screen"},
		{name: "wss existing path", endpoint: "wss://example.com/v1/host/screen", want: "wss://example.com/v1/host/screen"},
		{name: "strips query and fragment", endpoint: "ws://127.0.0.1:41873/v1/host/screen?token=bad#frag", want: "ws://127.0.0.1:41873/v1/host/screen"},
		{name: "unsupported scheme", endpoint: "ftp://127.0.0.1:41873", wantErr: true},
		{name: "missing host", endpoint: "http:///path", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := vphoneHostScreenWSURL(tc.endpoint)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestVPhoneHostScreenBox(t *testing.T) {
	assert.Equal(t, [2]int{2556, 2556}, vphoneHostScreenBox(vphoneScreen{Width: 393, Height: 852, Scale: 3}))
	assert.Equal(t, [2]int{2556, 2556}, vphoneHostScreenBox(vphoneScreen{Width: 852, Height: 393, Scale: 3}))
	assert.Equal(t, [2]int{240, 240}, vphoneHostScreenBox(vphoneScreen{}))
	assert.Equal(t, [2]int{240, 240}, vphoneHostScreenBox(vphoneScreen{Width: 100, Height: 200}))
	assert.Equal(t, [2]int{240, 240}, vphoneHostScreenBox(vphoneScreen{Width: 100, Height: 0, Scale: 3}))
	assert.Equal(t, [2]int{8192, 8192}, vphoneHostScreenBox(vphoneScreen{Width: 5000, Height: 100, Scale: 3}))
}

func withVPhoneConfigDir(t *testing.T, dir string) {
	t.Helper()
	vphoneConfigDirMu.RLock()
	original := vphoneConfigDirOverride
	vphoneConfigDirMu.RUnlock()
	SetVPhoneConfigDir(dir)
	t.Cleanup(func() { SetVPhoneConfigDir(original) })
}

func resetVPhoneAutoLockSessions(t *testing.T) {
	t.Helper()
	vphoneAutoLockSessionsMu.Lock()
	vphoneAutoLockSessions = map[string]*vphoneAutoLockSession{}
	vphoneAutoLockSessionsMu.Unlock()
	t.Cleanup(func() {
		vphoneAutoLockSessionsMu.Lock()
		vphoneAutoLockSessions = map[string]*vphoneAutoLockSession{}
		vphoneAutoLockSessionsMu.Unlock()
	})
}

func TestVPhoneEndpointRegistry(t *testing.T) {
	t.Run("missing file loads empty", func(t *testing.T) {
		withVPhoneConfigDir(t, t.TempDir())
		registry, err := loadVPhoneEndpointRegistry()
		require.NoError(t, err)
		require.NotNil(t, registry.Machines)
		assert.Empty(t, registry.Machines)
	})

	t.Run("save and load round trip", func(t *testing.T) {
		dir := t.TempDir()
		withVPhoneConfigDir(t, dir)
		registry := &vphoneEndpointRegistry{Machines: map[string]vphoneManagedEndpoint{
			"alpha": {Port: 41873},
			"beta":  {Port: 41874},
		}}
		require.NoError(t, saveVPhoneEndpointRegistry(registry))
		loaded, err := loadVPhoneEndpointRegistry()
		require.NoError(t, err)
		assert.Equal(t, registry.Machines, loaded.Machines)
		info, err := os.Stat(vphoneRegistryPath())
		require.NoError(t, err)
		assert.Equal(t, filepath.Join(dir, "vphone-api.json"), vphoneRegistryPath())
		assert.Equal(t, os.FileMode(0600), info.Mode().Perm())
	})

	t.Run("corrupt file is an error", func(t *testing.T) {
		dir := t.TempDir()
		withVPhoneConfigDir(t, dir)
		require.NoError(t, os.WriteFile(filepath.Join(dir, "vphone-api.json"), []byte("{bad"), 0600))
		_, err := loadVPhoneEndpointRegistry()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "parse vphone API registry")
	})

	t.Run("allocate skips registered ports", func(t *testing.T) {
		registry := &vphoneEndpointRegistry{Machines: map[string]vphoneManagedEndpoint{
			"a": {Port: vphoneManagedPortStart},
			"b": {Port: vphoneManagedPortStart + 1},
		}}
		port, err := allocateVPhoneAPIPort(registry)
		require.NoError(t, err)
		assert.NotEqual(t, vphoneManagedPortStart, port)
		assert.NotEqual(t, vphoneManagedPortStart+1, port)
		assert.GreaterOrEqual(t, port, vphoneManagedPortStart+2)
		assert.Less(t, port, vphoneManagedPortStart+vphoneManagedPortSearch)
	})

	t.Run("managed endpoint persists and is distinct per machine", func(t *testing.T) {
		withVPhoneConfigDir(t, t.TempDir())
		first, err := vphoneManagedEndpointFor("alpha")
		require.NoError(t, err)
		require.Greater(t, first.Port, 0)
		again, err := vphoneManagedEndpointFor("alpha")
		require.NoError(t, err)
		assert.Equal(t, first, again)
		second, err := vphoneManagedEndpointFor("beta")
		require.NoError(t, err)
		assert.NotEqual(t, first.Port, second.Port)

		registry, err := loadVPhoneEndpointRegistry()
		require.NoError(t, err)
		assert.Equal(t, first, registry.Machines["alpha"])
		assert.Equal(t, second, registry.Machines["beta"])
	})
}

type vphoneCLICall struct {
	cli  string
	env  []string
	args []string
}

func withVPhoneRestartStubs(
	t *testing.T,
	reachable func(context.Context, string, string) bool,
	alive func(string) bool,
	cli string,
	root string,
	run func(context.Context, string, []string, ...string) (string, error),
	now func() time.Time,
) {
	t.Helper()
	origReachable := vphoneHostScreenReachableFn
	origAlive := vphoneSocketAliveFn
	origCLI := vphoneCLIPathFn
	origRoot := vphoneLibraryRootFn
	origRun := vphoneRunCLIFn
	origNow := vphoneNow
	t.Cleanup(func() {
		vphoneHostScreenReachableFn = origReachable
		vphoneSocketAliveFn = origAlive
		vphoneCLIPathFn = origCLI
		vphoneLibraryRootFn = origRoot
		vphoneRunCLIFn = origRun
		vphoneNow = origNow
	})
	vphoneHostScreenReachableFn = reachable
	vphoneSocketAliveFn = alive
	vphoneCLIPathFn = func() string { return cli }
	vphoneLibraryRootFn = func() string { return root }
	vphoneRunCLIFn = run
	vphoneNow = now
}

func clearVPhoneRestartState(t *testing.T, machine string) {
	t.Helper()
	vphoneRestartMu.Lock()
	delete(vphoneRestartStates, machine)
	vphoneRestartMu.Unlock()
	t.Cleanup(func() {
		vphoneRestartMu.Lock()
		delete(vphoneRestartStates, machine)
		vphoneRestartMu.Unlock()
	})
}

func TestVPhoneRestartSkipsWhenReachable(t *testing.T) {
	machine := "reachable-machine"
	clearVPhoneRestartState(t, machine)
	withVPhoneRestartStubs(t,
		func(context.Context, string, string) bool { return true },
		func(string) bool { return true },
		"/fake/vphone-cli", "",
		func(context.Context, string, []string, ...string) (string, error) {
			t.Fatal("CLI must not run when the host screen API already answers")
			return "", nil
		},
		time.Now,
	)
	endpoint := vphoneManagedEndpoint{Port: 41873}
	require.NoError(t, vphoneRestartWithAPI(context.Background(), "udid", machine, endpoint))
}

func TestVPhoneRestartRefusesStoppedMachine(t *testing.T) {
	machine := "stopped-machine"
	clearVPhoneRestartState(t, machine)
	withVPhoneRestartStubs(t,
		func(context.Context, string, string) bool { return false },
		func(string) bool { return false },
		"/fake/vphone-cli", "",
		func(context.Context, string, []string, ...string) (string, error) {
			t.Fatal("CLI must not run for a stopped machine")
			return "", nil
		},
		time.Now,
	)
	err := vphoneRestartWithAPI(context.Background(), "udid", machine, vphoneManagedEndpoint{Port: 41873})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not running")
}

func TestVPhoneRestartStopFailureAndCooldown(t *testing.T) {
	machine := "stop-fails"
	clearVPhoneRestartState(t, machine)
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	var calls []vphoneCLICall
	withVPhoneRestartStubs(t,
		func(context.Context, string, string) bool { return false },
		func(string) bool { return true },
		"/fake/vphone-cli", "/library",
		func(_ context.Context, cli string, env []string, args ...string) (string, error) {
			calls = append(calls, vphoneCLICall{cli: cli, env: env, args: args})
			return "stop refused", errors.New("exit status 1")
		},
		func() time.Time { return now },
	)
	endpoint := vphoneManagedEndpoint{Port: 41873}
	err := vphoneRestartWithAPI(context.Background(), "udid", machine, endpoint)
	require.Error(t, err)
	assert.ErrorIs(t, err, errVPhoneStopFailed)
	assert.Contains(t, err.Error(), "stop refused")
	require.Len(t, calls, 1)
	assert.Equal(t, "/fake/vphone-cli", calls[0].cli)
	assert.Equal(t, []string{"vm", "stop", machine, "--timeout", "10", "--library-root", "/library"}, calls[0].args)
	assert.Nil(t, calls[0].env)

	state := vphoneRestartStateFor(machine)
	state.mu.Lock()
	assert.False(t, state.needsLaunch)
	assert.Equal(t, now, state.lastAttempt)
	state.mu.Unlock()

	now = now.Add(vphoneRestartCooldown - time.Second)
	err = vphoneRestartWithAPI(context.Background(), "udid", machine, endpoint)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cooling down")
	assert.Contains(t, err.Error(), "stop refused")
	assert.Len(t, calls, 1)
}

func TestVPhoneRestartSuccessLaunchesWithAPI(t *testing.T) {
	machine := "restart-ok"
	clearVPhoneRestartState(t, machine)
	var calls []vphoneCLICall
	withVPhoneRestartStubs(t,
		func(context.Context, string, string) bool { return false },
		func(string) bool { return true },
		"/fake/vphone-cli", "/library",
		func(_ context.Context, cli string, env []string, args ...string) (string, error) {
			calls = append(calls, vphoneCLICall{cli: cli, env: env, args: args})
			return "", nil
		},
		time.Now,
	)
	endpoint := vphoneManagedEndpoint{Port: 41873}
	require.NoError(t, vphoneRestartWithAPI(context.Background(), "udid", machine, endpoint))
	require.Len(t, calls, 2)
	assert.Equal(t, []string{"vm", "stop", machine, "--timeout", "10", "--library-root", "/library"}, calls[0].args)
	assert.Nil(t, calls[0].env)
	assert.Equal(t, []string{
		"vm", "launch", machine, "--detach", "--library-root", "/library", "--api-listen", "127.0.0.1:41873",
	}, calls[1].args)
	assert.Contains(t, calls[1].env, "VPHONE_API_TOKEN="+vphoneManagedAPIToken)

	state := vphoneRestartStateFor(machine)
	state.mu.Lock()
	assert.False(t, state.needsLaunch)
	assert.Empty(t, state.lastErr)
	state.mu.Unlock()
}

func TestVPhoneRestartLaunchFailureRollsBack(t *testing.T) {
	machine := "launch-fails"
	clearVPhoneRestartState(t, machine)
	var calls []vphoneCLICall
	withVPhoneRestartStubs(t,
		func(context.Context, string, string) bool { return false },
		func(string) bool { return true },
		"/fake/vphone-cli", "",
		func(_ context.Context, cli string, env []string, args ...string) (string, error) {
			calls = append(calls, vphoneCLICall{cli: cli, env: env, args: args})
			if len(args) > 1 && args[1] == "launch" && strings.Contains(strings.Join(args, " "), "--api-listen") {
				return "api launch exploded", errors.New("exit status 1")
			}
			return "", nil
		},
		time.Now,
	)
	err := vphoneRestartWithAPI(context.Background(), "udid", machine, vphoneManagedEndpoint{Port: 41873})
	require.Error(t, err)
	assert.ErrorIs(t, err, errVPhoneLaunchWithAPIFailed)
	assert.NotErrorIs(t, err, errVPhoneRollbackFailed)
	assert.Contains(t, err.Error(), "restored machine with plain launch")
	require.Len(t, calls, 3)
	assert.Equal(t, []string{"vm", "stop", machine, "--timeout", "10"}, calls[0].args)
	assert.Contains(t, calls[1].args, "--api-listen")
	assert.Equal(t, []string{"vm", "launch", machine, "--detach"}, calls[2].args)
	assert.Nil(t, calls[2].env)

	state := vphoneRestartStateFor(machine)
	state.mu.Lock()
	assert.False(t, state.needsLaunch)
	assert.Contains(t, state.lastErr, "api launch exploded")
	state.mu.Unlock()
}

func TestVPhoneRestartFailedRollbackRemainsRecoverable(t *testing.T) {
	machine := "rollback-fails"
	clearVPhoneRestartState(t, machine)
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	alive := true
	apiLaunchWorks := false
	var calls []vphoneCLICall
	withVPhoneRestartStubs(t,
		func(context.Context, string, string) bool { return false },
		func(string) bool { return alive },
		"/fake/vphone-cli", "",
		func(_ context.Context, cli string, env []string, args ...string) (string, error) {
			calls = append(calls, vphoneCLICall{cli: cli, env: env, args: args})
			if len(args) > 1 && args[1] == "launch" {
				if strings.Contains(strings.Join(args, " "), "--api-listen") {
					if apiLaunchWorks {
						return "", nil
					}
					return "api launch failed", errors.New("exit status 1")
				}
				return "rollback failed", errors.New("exit status 1")
			}
			return "", nil
		},
		func() time.Time { return now },
	)
	endpoint := vphoneManagedEndpoint{Port: 41873}
	err := vphoneRestartWithAPI(context.Background(), "udid", machine, endpoint)
	require.Error(t, err)
	assert.ErrorIs(t, err, errVPhoneLaunchWithAPIFailed)
	assert.ErrorIs(t, err, errVPhoneRollbackFailed)
	require.Len(t, calls, 3)

	state := vphoneRestartStateFor(machine)
	state.mu.Lock()
	assert.True(t, state.needsLaunch, "a stopped machine must remain retryable")
	state.mu.Unlock()

	// The VM is now stopped, so the next attempt must skip `stop` and launch
	// directly instead of giving up with "not running".
	alive = false
	apiLaunchWorks = true
	now = now.Add(vphoneRestartCooldown)
	calls = nil
	require.NoError(t, vphoneRestartWithAPI(context.Background(), "udid", machine, endpoint))
	require.Len(t, calls, 1)
	assert.Equal(t, []string{"vm", "launch", machine, "--detach", "--api-listen", "127.0.0.1:41873"}, calls[0].args)
	assert.Contains(t, calls[0].env, "VPHONE_API_TOKEN="+vphoneManagedAPIToken)

	state.mu.Lock()
	assert.False(t, state.needsLaunch)
	assert.Empty(t, state.lastErr)
	state.mu.Unlock()
}

func TestVPhoneAPIRestartEnabled(t *testing.T) {
	cases := map[string]bool{
		"":      false,
		"0":     false,
		"false": false,
		"off":   false,
		"1":     true,
		"true":  true,
		"YES":   true,
		" on ":  true,
	}
	for value, want := range cases {
		t.Run("value="+value, func(t *testing.T) {
			t.Setenv("VPHONE_API_AUTO_RESTART", value)
			assert.Equal(t, want, vphoneAPIRestartEnabled())
		})
	}
}

func TestVPhoneDialNotListening(t *testing.T) {
	assert.False(t, vphoneDialNotListening(nil))
	assert.False(t, vphoneDialNotListening(errors.New("dial tcp 127.0.0.1:41873: i/o timeout")))
	assert.True(t, vphoneDialNotListening(errors.New("dial tcp 127.0.0.1:41873: connect: connection refused")))
	assert.True(t, vphoneDialNotListening(errors.New("dial tcp 127.0.0.1:41873: No connection could be made because the target machine actively refused it.")))
}

func TestVPhoneH264DialRefusedIsAPINotListening(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := listener.Addr().String()
	require.NoError(t, listener.Close())

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err = vphoneH264Stream(ctx, "udid", nil, "ws://"+addr+"/v1/host/screen", vphoneManagedAPIToken)
	require.Error(t, err)
	assert.ErrorIs(t, err, errVPhoneH264APINotListening)
	assert.ErrorIs(t, err, errVPhoneH264NotStarted)
}

func TestVPhoneDisableAndRestoreAutoLock(t *testing.T) {
	var sets []int
	server := newVPhoneTestServer(t, func(t *testing.T, req map[string]any) string {
		switch req["method"] {
		case "display.auto_lock":
			return `{"ok":true,"result":{"never":false,"seconds":120}}` + "\n"
		case "display.auto_lock.set":
			seconds := int(req["params"].(map[string]any)["seconds"].(float64))
			sets = append(sets, seconds)
			return `{"ok":true}` + "\n"
		}
		t.Errorf("unexpected method %v", req["method"])
		return `{"ok":false,"error":"unexpected"}` + "\n"
	})
	vphoneStubCLI(t, "0000FE01-9F706D2A0802C953", server.socketPath)
	client, err := NewVPhoneClient("0000FE01-9F706D2A0802C953")
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	lease, err := client.DisableAutoLock(ctx)
	require.NoError(t, err)
	assert.True(t, lease.changed)
	assert.Equal(t, 120, lease.seconds)
	require.NoError(t, client.RestoreAutoLock(ctx, lease))
	assert.Equal(t, []int{0, 120}, sets)
}

func TestVPhoneAutoLockLeaseRefCountsStreams(t *testing.T) {
	resetVPhoneAutoLockSessions(t)
	var sets []int
	server := newVPhoneTestServer(t, func(t *testing.T, req map[string]any) string {
		switch req["method"] {
		case "display.auto_lock":
			return `{"ok":true,"result":{"never":false,"seconds":60}}` + "\n"
		case "display.auto_lock.set":
			seconds := int(req["params"].(map[string]any)["seconds"].(float64))
			sets = append(sets, seconds)
			return `{"ok":true}` + "\n"
		}
		t.Errorf("unexpected method %v", req["method"])
		return `{"ok":false,"error":"unexpected"}` + "\n"
	})
	vphoneStubCLI(t, "0000FE01-9F706D2A0802C953", server.socketPath)
	client, err := NewVPhoneClient("0000FE01-9F706D2A0802C953")
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	disabled1, release1 := vphoneHoldAutoLockNever(ctx, "0000FE01-9F706D2A0802C953", client)
	require.True(t, disabled1)
	disabled2, release2 := vphoneHoldAutoLockNever(ctx, "0000FE01-9F706D2A0802C953", client)
	require.True(t, disabled2)
	assert.Equal(t, []int{0}, sets)

	release1()
	assert.Equal(t, []int{0}, sets, "the last stream has not ended yet")
	release2()
	assert.Equal(t, []int{0, 60}, sets, "the previous timeout must be restored")
}

func TestVPhoneAutoLockAlreadyNeverIsLeftAlone(t *testing.T) {
	resetVPhoneAutoLockSessions(t)
	var setCalls int
	server := newVPhoneTestServer(t, func(t *testing.T, req map[string]any) string {
		switch req["method"] {
		case "display.auto_lock":
			return `{"ok":true,"result":{"never":true}}` + "\n"
		case "display.auto_lock.set":
			setCalls++
			return `{"ok":true}` + "\n"
		}
		t.Errorf("unexpected method %v", req["method"])
		return `{"ok":false,"error":"unexpected"}` + "\n"
	})
	vphoneStubCLI(t, "0000FE01-9F706D2A0802C953", server.socketPath)
	client, err := NewVPhoneClient("0000FE01-9F706D2A0802C953")
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	disabled, release := vphoneHoldAutoLockNever(ctx, "0000FE01-9F706D2A0802C953", client)
	require.True(t, disabled)
	release()
	assert.Zero(t, setCalls, "a user-configured Never must not be reset when the stream ends")
}

func TestVPhoneH264ProtocolErrorIsNotAPINotListening(t *testing.T) {
	server := newVPhoneTestServer(t, func(t *testing.T, req map[string]any) string {
		switch req["method"] {
		case "display.auto_lock":
			return `{"ok":true,"result":{"never":true}}` + "\n"
		case "device.screen":
			return `{"ok":true,"result":{"width":393,"height":852,"scale":3,"locked":false,"screen_off":false}}` + "\n"
		}
		t.Errorf("unexpected request %v", req)
		return `{"ok":false,"error":"unexpected"}` + "\n"
	})
	vphoneStubCLI(t, "0000FE01-9F706D2A0802C953", server.socketPath)

	upgrader := websocket.Upgrader{}
	ws := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		_, data, err := conn.ReadMessage()
		if err != nil {
			return
		}
		var request vphoneHostScreenRequest
		if json.Unmarshal(data, &request) != nil {
			return
		}
		// A non-key first frame is a protocol failure after connecting: it must
		// not be classified as an absent host API listener.
		reply := encodeVPhoneHostScreenMessage(t, vphoneHostScreenHeader{
			ID:     request.ID,
			Status: "frame",
			Key:    false,
		}, []byte{0, 0, 0, 1, 0x41})
		_ = conn.WriteMessage(websocket.BinaryMessage, reply)
	}))
	defer ws.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	wsURL := "ws" + strings.TrimPrefix(ws.URL, "http")
	err := vphoneH264Stream(ctx, "0000FE01-9F706D2A0802C953", nil, wsURL, vphoneManagedAPIToken)
	require.Error(t, err)
	assert.ErrorIs(t, err, errVPhoneH264NotStarted)
	assert.NotErrorIs(t, err, errVPhoneH264APINotListening)
	assert.Contains(t, err.Error(), "first frame is not a configured key frame")
}

func TestVPhoneH264StreamBitrate(t *testing.T) {
	cases := []struct {
		name  string
		input uint64
		want  int
	}{
		{name: "default", input: 0, want: vphoneH264Bitrate},
		{name: "in range", input: 4_000_000, want: 4_000_000},
		{name: "below minimum", input: 1, want: vphoneH264BitrateMin},
		{name: "above maximum", input: 50_000_000, want: vphoneH264BitrateMax},
		{name: "overflows int", input: ^uint64(0), want: vphoneH264BitrateMax},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := core.WithScreenStreamBitrate(context.Background(), tc.input)
			require.Equal(t, tc.want, vphoneH264StreamBitrate(ctx))
		})
	}
}
