package harmony

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const defaultWirelessPort = "8710"

var (
	wirelessTargetWaitAttempts = 5
	wirelessTargetWaitDelay    = 200 * time.Millisecond
	hdcTconnTimeout            = 8 * time.Second
	hdcServerRestartCooldown   = 2 * time.Minute
)

var (
	hdcRestartMu         sync.Mutex
	hdcLastServerRestart time.Time
)

var (
	listHdcTargetsForWireless = func(ctx context.Context) ([]string, error) {
		return getHdcClient().ListTargets(ctx)
	}
	runHdcCLI = func(ctx context.Context, args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, HDCPath(), args...)
		port := getHdcClient().Options().Port
		cmd.Env = append(os.Environ(), "OHOS_HDC_SERVER_PORT="+strconv.Itoa(port))
		out, err := cmd.CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	killHdcServerProcess = func() error {
		return getHdcClient().Kill()
	}
)

var hdcVersionPattern = regexp.MustCompile(`(?i)client version:\s*(?:ver:\s*)?([^,\s]+).*server version:\s*(?:ver:\s*)?([^,\s]+)`)

// NormalizeWirelessAddress validates a HarmonyOS wireless debugging target
// and returns it as host:port. A missing port uses the hdc default (8710).
func NormalizeWirelessAddress(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", fmt.Errorf("address is required")
	}
	if strings.Contains(raw, "://") || strings.ContainsAny(raw, " \t\r\n/\\") {
		return "", fmt.Errorf("invalid address %q", raw)
	}

	host, port, err := net.SplitHostPort(raw)
	if err != nil {
		if net.ParseIP(raw) != nil || !strings.Contains(raw, ":") {
			host, port = raw, defaultWirelessPort
		} else {
			return "", fmt.Errorf("invalid address %q: expected host or host:port", raw)
		}
	}
	host = strings.TrimSpace(host)
	if host == "" {
		return "", fmt.Errorf("invalid address %q: host is required", raw)
	}
	port = strings.TrimSpace(port)
	if port == "" {
		port = defaultWirelessPort
	}
	p, err := strconv.Atoi(port)
	if err != nil || p < 1 || p > 65535 {
		return "", fmt.Errorf("invalid address %q: port must be between 1 and 65535", raw)
	}
	return net.JoinHostPort(host, strconv.Itoa(p)), nil
}

// ListTargets returns the connect keys currently reported by the hdc server.
func ListTargets(ctx context.Context) ([]string, error) {
	return listHdcTargetsForWireless(ctx)
}

// ConnectWireless connects a HarmonyOS device over TCP with hdc tconn and
// waits until the target shows up in hdc list targets.
func ConnectWireless(ctx context.Context, rawAddress string) (string, error) {
	address, err := NormalizeWirelessAddress(rawAddress)
	if err != nil {
		return "", err
	}
	targetsCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	targets, err := listHdcTargetsForWireless(targetsCtx)
	cancel()
	if err != nil {
		return address, fmt.Errorf("list hdc targets: %w", err)
	}
	if containsWirelessTarget(targets, address) {
		return address, nil
	}

	output, runErr := runHdcTconn(ctx, address)
	if waitForWirelessTarget(ctx, address) {
		return address, nil
	}
	if hdcServerUnhealthy(ctx) && reserveHdcServerRestart() {
		if restartErr := restartHdcServer(ctx); restartErr != nil {
			slog.Warn("failed to restart hdc server", "error", restartErr)
		} else {
			slog.Info("restarted hdc server after harmony wireless connect failure")
			output, runErr = runHdcTconn(ctx, address)
			if waitForWirelessTarget(ctx, address) {
				return address, nil
			}
		}
	}
	return address, formatHdcCommandError("connect", address, output, runErr)
}

// DisconnectWireless removes a HarmonyOS wireless target from the hdc server.
// A target that is not currently connected is treated as already disconnected.
func DisconnectWireless(ctx context.Context, rawAddress string) (string, error) {
	address, err := NormalizeWirelessAddress(rawAddress)
	if err != nil {
		return "", err
	}
	targetsCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	targets, listErr := listHdcTargetsForWireless(targetsCtx)
	cancel()
	if listErr == nil && !containsWirelessTarget(targets, address) {
		return address, nil
	}

	output, runErr := runHdcTconn(ctx, address, "-remove")
	if runErr != nil {
		return address, formatHdcCommandError("disconnect", address, output, runErr)
	}
	return address, nil
}

func runHdcTconn(ctx context.Context, address string, extra ...string) (string, error) {
	cmdCtx, cancel := context.WithTimeout(ctx, hdcTconnTimeout)
	defer cancel()
	args := append([]string{"tconn", address}, extra...)
	return runHdcCLI(cmdCtx, args...)
}

func containsWirelessTarget(targets []string, address string) bool {
	for _, target := range targets {
		if strings.TrimSpace(target) == address {
			return true
		}
	}
	return false
}

func waitForWirelessTarget(ctx context.Context, address string) bool {
	for attempt := 0; attempt < wirelessTargetWaitAttempts; attempt++ {
		targetsCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		targets, err := listHdcTargetsForWireless(targetsCtx)
		cancel()
		if err == nil && containsWirelessTarget(targets, address) {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(wirelessTargetWaitDelay):
		}
	}
	return false
}

func formatHdcCommandError(action, address, output string, runErr error) error {
	detail := strings.TrimSpace(output)
	if detail == "" && runErr != nil {
		detail = runErr.Error()
	}
	if detail == "" {
		detail = "device did not appear in hdc targets"
	}
	return fmt.Errorf("%s %s failed: %s", action, address, detail)
}

// hdcServerUnhealthy reports whether the running hdc server is unreachable.
// A client/server version mismatch is not treated as unhealthy: the shared hdc
// server may have been started by DevEco Studio or another tool, so killing it
// would drop every connected HarmonyOS device. Only a failed checkserver call
// justifies a restart.
func hdcServerUnhealthy(ctx context.Context) bool {
	checkCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	output, err := runHdcCLI(checkCtx, "checkserver")
	cancel()
	if err != nil {
		return true
	}
	lower := strings.ToLower(output)
	if strings.Contains(lower, "fail") || strings.Contains(lower, "cannot") {
		return true
	}
	if client, server, ok := parseHdcVersions(output); ok && client != server {
		slog.Warn("hdc client and server versions differ; keeping the shared server",
			"client", client, "server", server)
	}
	return false
}

// parseHdcVersions extracts the client and server versions from hdc
// checkserver output, e.g. "Client version:Ver: 3.2.0d, server version:Ver: 3.2.0d".
func parseHdcVersions(output string) (client, server string, ok bool) {
	match := hdcVersionPattern.FindStringSubmatch(output)
	if len(match) != 3 {
		return "", "", false
	}
	return strings.Trim(match[1], ",."), strings.Trim(match[2], ",."), true
}

func reserveHdcServerRestart() bool {
	hdcRestartMu.Lock()
	defer hdcRestartMu.Unlock()
	if time.Since(hdcLastServerRestart) < hdcServerRestartCooldown {
		return false
	}
	hdcLastServerRestart = time.Now()
	return true
}

func restartHdcServer(ctx context.Context) error {
	killCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	killOutput, killErr := runHdcCLI(killCtx, "kill")
	cancel()
	if killErr != nil || strings.Contains(strings.ToLower(killOutput), "fail") {
		if pidErr := killHdcServerProcess(); pidErr != nil {
			slog.Debug("hdc pid kill fallback failed", "cmd_error", killErr, "pid_error", pidErr)
		}
	}

	var startErr error
	for attempt := 0; attempt < 3; attempt++ {
		startCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		output, err := runHdcCLI(startCtx, "start")
		cancel()
		if err == nil {
			startErr = nil
			break
		}
		startErr = fmt.Errorf("start hdc server: %w (%s)", err, strings.TrimSpace(output))
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wirelessTargetWaitDelay):
		}
	}
	if startErr != nil {
		return startErr
	}

	for attempt := 0; attempt < wirelessTargetWaitAttempts; attempt++ {
		listCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		_, listErr := listHdcTargetsForWireless(listCtx)
		cancel()
		if listErr == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wirelessTargetWaitDelay):
		}
	}
	return fmt.Errorf("hdc server did not become ready after restart")
}
