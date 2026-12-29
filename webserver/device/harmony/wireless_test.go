package harmony

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNormalizeWirelessAddress(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		want    string
		wantErr bool
	}{
		{name: "ip and port", raw: "192.168.1.100:5555", want: "192.168.1.100:5555"},
		{name: "ip default port", raw: "192.168.1.100", want: "192.168.1.100:8710"},
		{name: "ipv6 with port", raw: "[fe80::1]:5555", want: "[fe80::1]:5555"},
		{name: "ipv6 default port", raw: "fe80::1", want: "[fe80::1]:8710"},
		{name: "trim spaces", raw: " 192.168.1.100:5555 ", want: "192.168.1.100:5555"},
		{name: "empty", raw: " ", wantErr: true},
		{name: "scheme", raw: "tcp://192.168.1.100:5555", wantErr: true},
		{name: "path", raw: "192.168.1.100:5555/x", wantErr: true},
		{name: "invalid port", raw: "192.168.1.100:abc", wantErr: true},
		{name: "port out of range", raw: "192.168.1.100:70000", wantErr: true},
		{name: "malformed host", raw: "a:b:c", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := NormalizeWirelessAddress(tt.raw)
			if tt.wantErr {
				assert.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func stubWirelessWait(t *testing.T) {
	t.Helper()
	oldAttempts, oldDelay := wirelessTargetWaitAttempts, wirelessTargetWaitDelay
	oldKill := killHdcServerProcess
	wirelessTargetWaitAttempts = 1
	wirelessTargetWaitDelay = time.Millisecond
	killHdcServerProcess = func() error { return nil }
	hdcRestartMu.Lock()
	oldLastRestart := hdcLastServerRestart
	hdcLastServerRestart = time.Time{}
	hdcRestartMu.Unlock()
	t.Cleanup(func() {
		wirelessTargetWaitAttempts = oldAttempts
		wirelessTargetWaitDelay = oldDelay
		killHdcServerProcess = oldKill
		hdcRestartMu.Lock()
		hdcLastServerRestart = oldLastRestart
		hdcRestartMu.Unlock()
	})
}

func TestConnectWirelessSuccess(t *testing.T) {
	stubWirelessWait(t)
	connected := false
	var commandArgs []string
	oldList, oldRun := listHdcTargetsForWireless, runHdcCLI
	t.Cleanup(func() {
		listHdcTargetsForWireless = oldList
		runHdcCLI = oldRun
	})
	listHdcTargetsForWireless = func(ctx context.Context) ([]string, error) {
		if connected {
			return []string{"192.168.1.100:5555"}, nil
		}
		return nil, nil
	}
	runHdcCLI = func(ctx context.Context, args ...string) (string, error) {
		commandArgs = args
		connected = true
		return "Connect OK", nil
	}

	address, err := ConnectWireless(context.Background(), "192.168.1.100:5555")
	require.NoError(t, err)
	assert.Equal(t, "192.168.1.100:5555", address)
	assert.Equal(t, []string{"tconn", "192.168.1.100:5555"}, commandArgs)
}

func TestConnectWirelessSkipsAlreadyConnected(t *testing.T) {
	stubWirelessWait(t)
	called := false
	oldList, oldRun := listHdcTargetsForWireless, runHdcCLI
	t.Cleanup(func() {
		listHdcTargetsForWireless = oldList
		runHdcCLI = oldRun
	})
	listHdcTargetsForWireless = func(ctx context.Context) ([]string, error) {
		return []string{"192.168.1.100:8710"}, nil
	}
	runHdcCLI = func(ctx context.Context, args ...string) (string, error) {
		called = true
		return "", nil
	}

	_, err := ConnectWireless(context.Background(), "192.168.1.100")
	require.NoError(t, err)
	assert.False(t, called)
}

func TestConnectWirelessFailureIncludesOutput(t *testing.T) {
	stubWirelessWait(t)
	oldList, oldRun := listHdcTargetsForWireless, runHdcCLI
	t.Cleanup(func() {
		listHdcTargetsForWireless = oldList
		runHdcCLI = oldRun
	})
	listHdcTargetsForWireless = func(ctx context.Context) ([]string, error) { return nil, nil }
	runHdcCLI = func(ctx context.Context, args ...string) (string, error) {
		return "[Fail]Connect failed", errors.New("exit status 1")
	}

	_, err := ConnectWireless(context.Background(), "192.168.1.100:5555")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "connect 192.168.1.100:5555 failed")
	assert.Contains(t, err.Error(), "Connect failed")
}

func TestConnectWirelessSelfHealsUnreachableHdcServer(t *testing.T) {
	stubWirelessWait(t)
	oldList, oldRun, oldKill := listHdcTargetsForWireless, runHdcCLI, killHdcServerProcess
	t.Cleanup(func() {
		listHdcTargetsForWireless = oldList
		runHdcCLI = oldRun
		killHdcServerProcess = oldKill
	})

	connected := false
	tconnCalls := 0
	pidKilled := 0
	var commands []string
	listHdcTargetsForWireless = func(ctx context.Context) ([]string, error) {
		if connected {
			return []string{"192.168.1.100:5555"}, nil
		}
		return nil, nil
	}
	runHdcCLI = func(ctx context.Context, args ...string) (string, error) {
		commands = append(commands, args[0])
		switch args[0] {
		case "tconn":
			tconnCalls++
			if tconnCalls == 1 {
				return "[Fail]Connect failed", nil
			}
			connected = true
			return "Connect OK", nil
		case "checkserver":
			return "", errors.New("connect server failed")
		default:
			return "", nil
		}
	}
	killHdcServerProcess = func() error {
		pidKilled++
		return nil
	}

	address, err := ConnectWireless(context.Background(), "192.168.1.100:5555")
	require.NoError(t, err)
	assert.Equal(t, "192.168.1.100:5555", address)
	assert.Equal(t, []string{"tconn", "checkserver", "kill", "start", "tconn"}, commands)
	assert.Equal(t, 0, pidKilled)
}

func TestConnectWirelessKeepsSharedServerOnVersionMismatch(t *testing.T) {
	stubWirelessWait(t)
	oldList, oldRun, oldKill := listHdcTargetsForWireless, runHdcCLI, killHdcServerProcess
	t.Cleanup(func() {
		listHdcTargetsForWireless = oldList
		runHdcCLI = oldRun
		killHdcServerProcess = oldKill
	})
	listHdcTargetsForWireless = func(ctx context.Context) ([]string, error) { return nil, nil }
	var commands []string
	runHdcCLI = func(ctx context.Context, args ...string) (string, error) {
		commands = append(commands, args[0])
		switch args[0] {
		case "tconn":
			return "[Fail]Connect failed", nil
		case "checkserver":
			return "Client version:Ver: 3.1.0b, server version:Ver: 3.2.0d", nil
		default:
			return "", nil
		}
	}
	killHdcServerProcess = func() error {
		t.Fatal("version mismatch must not kill the shared hdc server")
		return nil
	}

	_, err := ConnectWireless(context.Background(), "192.168.1.100:5555")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Connect failed")
	assert.Equal(t, []string{"tconn", "checkserver"}, commands)
}

func TestRestartHdcServerFallsBackToPIDKill(t *testing.T) {
	stubWirelessWait(t)
	oldRun, oldKill := runHdcCLI, killHdcServerProcess
	t.Cleanup(func() {
		runHdcCLI = oldRun
		killHdcServerProcess = oldKill
	})
	oldList := listHdcTargetsForWireless
	t.Cleanup(func() { listHdcTargetsForWireless = oldList })
	listHdcTargetsForWireless = func(ctx context.Context) ([]string, error) { return nil, nil }
	pidKilled := 0
	killHdcServerProcess = func() error {
		pidKilled++
		return nil
	}
	runHdcCLI = func(ctx context.Context, args ...string) (string, error) {
		if args[0] == "kill" {
			return "[Fail]Kill failed", errors.New("exit status 1")
		}
		return "", nil
	}

	require.NoError(t, restartHdcServer(context.Background()))
	assert.Equal(t, 1, pidKilled)
}

func TestConnectWirelessDoesNotRestartHealthyHdcServer(t *testing.T) {
	stubWirelessWait(t)
	oldList, oldRun, oldKill := listHdcTargetsForWireless, runHdcCLI, killHdcServerProcess
	t.Cleanup(func() {
		listHdcTargetsForWireless = oldList
		runHdcCLI = oldRun
		killHdcServerProcess = oldKill
	})
	listHdcTargetsForWireless = func(ctx context.Context) ([]string, error) { return nil, nil }
	var commands []string
	runHdcCLI = func(ctx context.Context, args ...string) (string, error) {
		commands = append(commands, args[0])
		switch args[0] {
		case "tconn":
			return "[Fail]Connect failed", nil
		case "checkserver":
			return "Client version:Ver: 3.1.0b, server version:Ver: 3.1.0b", nil
		default:
			return "", nil
		}
	}

	_, err := ConnectWireless(context.Background(), "192.168.1.100:5555")
	require.Error(t, err)
	assert.Equal(t, []string{"tconn", "checkserver"}, commands)
}

func TestConnectWirelessRateLimitsHdcRestart(t *testing.T) {
	stubWirelessWait(t)
	oldList, oldRun := listHdcTargetsForWireless, runHdcCLI
	oldCooldown := hdcServerRestartCooldown
	t.Cleanup(func() {
		listHdcTargetsForWireless = oldList
		runHdcCLI = oldRun
		hdcServerRestartCooldown = oldCooldown
	})
	hdcServerRestartCooldown = time.Hour
	listHdcTargetsForWireless = func(ctx context.Context) ([]string, error) { return nil, nil }
	restarts := 0
	runHdcCLI = func(ctx context.Context, args ...string) (string, error) {
		switch args[0] {
		case "tconn":
			return "[Fail]Connect failed", nil
		case "checkserver":
			return "", errors.New("connect server failed")
		case "start":
			restarts++
			return "", nil
		default:
			return "", nil
		}
	}

	_, err := ConnectWireless(context.Background(), "192.168.1.100:5555")
	require.Error(t, err)
	_, err = ConnectWireless(context.Background(), "192.168.1.100:5555")
	require.Error(t, err)
	assert.Equal(t, 1, restarts)
}

func TestDisconnectWireless(t *testing.T) {
	oldList, oldRun := listHdcTargetsForWireless, runHdcCLI
	t.Cleanup(func() {
		listHdcTargetsForWireless = oldList
		runHdcCLI = oldRun
	})
	listHdcTargetsForWireless = func(ctx context.Context) ([]string, error) {
		return []string{"192.168.1.100:5555"}, nil
	}
	var commandArgs []string
	runHdcCLI = func(ctx context.Context, args ...string) (string, error) {
		commandArgs = args
		return "", nil
	}

	address, err := DisconnectWireless(context.Background(), "192.168.1.100:5555")
	require.NoError(t, err)
	assert.Equal(t, "192.168.1.100:5555", address)
	assert.Equal(t, []string{"tconn", "192.168.1.100:5555", "-remove"}, commandArgs)
}

func TestDisconnectWirelessSkipsMissingTarget(t *testing.T) {
	oldList, oldRun := listHdcTargetsForWireless, runHdcCLI
	t.Cleanup(func() {
		listHdcTargetsForWireless = oldList
		runHdcCLI = oldRun
	})
	listHdcTargetsForWireless = func(ctx context.Context) ([]string, error) { return nil, nil }
	called := false
	runHdcCLI = func(ctx context.Context, args ...string) (string, error) {
		called = true
		return "", nil
	}

	_, err := DisconnectWireless(context.Background(), "192.168.1.100:5555")
	require.NoError(t, err)
	assert.False(t, called)
}
