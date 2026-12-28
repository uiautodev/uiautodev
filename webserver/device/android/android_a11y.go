package android

import (
	"bytes"
	"context"
	_ "embed"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/pkg/errors"
	"github.com/uiautodev/uiautodev/webserver/device/internal/core"
	"github.com/uiautodev/uiautodev/webserver/utils"
)

// a11yHelperVersion is the version of the embedded accessibility dump helper.
// The helper keeps one UiAutomation connection open so repeated dumps skip the
// JVM and accessibility connection startup that `uiautomator dump` pays every
// time.
const a11yHelperVersion = "2"

//go:embed static/a11y-helper.jar
var a11yHelperJar []byte

// a11ySocketName is the abstract UNIX socket the helper listens on. adb
// exposes it as localabstract:<name> without needing a forwarded TCP port. The
// version suffix keeps a new server from talking to an old helper after a
// version bump.
var a11ySocketName = "uiautodev_a11y_" + a11yHelperVersion

const a11yHelperMainClass = "com.uiautodev.a11y.Main"

// a11yHelperLogPath keeps helper output on the device so a failed start can be
// diagnosed without re-running it by hand.
const a11yHelperLogPath = yadbDir + "/uiautodev-a11y.log"

// a11yHelperRemotePath embeds the version so bumping the helper always results
// in the new jar being pushed.
var a11yHelperRemotePath = yadbDir + "/uiautodev-a11y-" + a11yHelperVersion + ".jar"

// The tests override this to keep time-based cases fast.
var (
	// a11yDumpTimeout bounds one dump on an already running helper. A healthy
	// dump is well below this; a hung accessibility connection falls back to
	// the next backend instead of blocking the request.
	a11yDumpTimeout = 1500 * time.Millisecond
	// a11yStartTimeout is how long a background helper start is given before
	// the default backend stops retrying and backs off.
	a11yStartTimeout = 3 * time.Second
)

const (
	// a11yMaxDumpBytes bounds one helper response so a misbehaving process
	// cannot exhaust memory.
	a11yMaxDumpBytes = 32 << 20
	// a11yRetryInterval is how long a failed helper start is remembered. The
	// default backend then uses uiautomator/yadb without paying the startup
	// cost on every request, but retries later in case the device recovered.
	a11yRetryInterval = 30 * time.Second
)

// ensureA11yHelperPushed pushes the embedded helper when it is missing or its
// size differs from the embedded version.
func (d *AndroidDevice) ensureA11yHelperPushed() error {
	return d.ensureA11yHelperPushedContext(context.Background())
}

func (d *AndroidDevice) ensureA11yHelperPushedContext(ctx context.Context) error {
	if err := d.ensureFilePushedContext(ctx, a11yHelperRemotePath, a11yHelperJar, 0644); err != nil {
		return errors.Wrap(err, "failed to push a11y helper")
	}
	return nil
}

// startA11yHelper launches the helper in the background. The process exits
// immediately if another instance already owns the abstract socket, so a
// duplicate start is harmless.
func (d *AndroidDevice) startA11yHelper() error {
	return d.startA11yHelperContext(context.Background())
}

func (d *AndroidDevice) startA11yHelperContext(ctx context.Context) error {
	if err := d.ensureA11yHelperPushedContext(ctx); err != nil {
		return err
	}
	shellArgs := []string{
		"app_process",
		"-Djava.class.path=" + a11yHelperRemotePath,
		yadbDir,
		a11yHelperMainClass,
		a11ySocketName,
	}
	// nohup plus redirected stdio keeps the process alive after the adb shell
	// used to start it exits. The log makes a failed JVM start diagnosable.
	command := "nohup " + utils.ShellJoin(shellArgs) + " </dev/null >" + a11yHelperLogPath + " 2>&1 &"
	_, err := d.runShellContext(ctx, command, 5000)
	return errors.Wrap(err, "failed to start a11y helper")
}

// requestA11yDump connects to the running helper and reads one XML document.
func (d *AndroidDevice) requestA11yDump() ([]byte, error) {
	return d.requestA11yDumpContext(context.Background())
}

func (d *AndroidDevice) requestA11yDumpContext(ctx context.Context) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, a11yDumpTimeout)
	defer cancel()
	conn, err := d.getAdbkitDevice().OpenSocketContext(ctx, "localabstract:"+a11ySocketName)
	if err != nil {
		return nil, errors.Wrap(err, "failed to connect to a11y helper")
	}
	defer conn.Close()
	return readA11yDump(conn, a11yDumpTimeout)
}

// readA11yDump reads the helper response on conn and rejects anything that is
// not a hierarchy document, so the caller can fall back on a stale or failed
// helper.
func readA11yDump(conn net.Conn, timeout time.Duration) ([]byte, error) {
	if err := conn.SetReadDeadline(time.Now().Add(timeout)); err != nil {
		return nil, errors.Wrap(err, "failed to set a11y read deadline")
	}
	data, err := io.ReadAll(io.LimitReader(conn, a11yMaxDumpBytes+1))
	if err != nil {
		return nil, errors.Wrap(err, "failed to read a11y dump")
	}
	if len(data) > a11yMaxDumpBytes {
		return nil, fmt.Errorf("a11y dump is larger than %d bytes", a11yMaxDumpBytes)
	}
	if !bytes.Contains(data, []byte("<hierarchy")) {
		return nil, fmt.Errorf("a11y helper returned no hierarchy: %s", truncateForLog(data, 200))
	}
	// An empty hierarchy means the helper connected but could not see any
	// window (for example a missing FLAG_RETRIEVE_INTERACTIVE_WINDOWS). Treat it
	// as a failure so the caller falls back instead of returning an empty tree.
	if !bytes.Contains(data, []byte("<node")) {
		return nil, fmt.Errorf("a11y helper returned no window nodes: %s", truncateForLog(data, 200))
	}
	return data, nil
}

func truncateForLog(data []byte, limit int) string {
	text := strings.TrimSpace(string(data))
	if len(text) <= limit {
		return text
	}
	return text[:limit] + "..."
}

// a11yBackoff remembers failed helper starts per serial. Handlers build a new
// AndroidDevice per request, so this state has to live outside the device value
// for the default backend not to pay the cold-start timeout every time.
var a11yBackoff = struct {
	sync.Mutex
	until map[string]time.Time
}{until: map[string]time.Time{}}

// a11yStarting remembers which serials have a helper start in flight.
var a11yStarting = struct {
	sync.Mutex
	at map[string]time.Time
}{at: map[string]time.Time{}}

// a11yBackoffRemaining reports how long the helper for serial is skipped.
func a11yBackoffRemaining(serial string, now time.Time) (time.Time, bool) {
	a11yBackoff.Lock()
	defer a11yBackoff.Unlock()
	until, ok := a11yBackoff.until[serial]
	if !ok || !now.Before(until) {
		if ok {
			delete(a11yBackoff.until, serial)
		}
		return time.Time{}, false
	}
	return until, true
}

func setA11yBackoff(serial string, until time.Time) {
	a11yBackoff.Lock()
	defer a11yBackoff.Unlock()
	a11yBackoff.until[serial] = until
}

func clearA11yBackoff(serial string) {
	a11yBackoff.Lock()
	defer a11yBackoff.Unlock()
	delete(a11yBackoff.until, serial)
}

func a11yStartAge(serial string, now time.Time) (time.Duration, bool) {
	a11yStarting.Lock()
	defer a11yStarting.Unlock()
	at, ok := a11yStarting.at[serial]
	if !ok {
		return 0, false
	}
	return now.Sub(at), true
}

func setA11yStarting(serial string, at time.Time) {
	a11yStarting.Lock()
	defer a11yStarting.Unlock()
	a11yStarting.at[serial] = at
}

func clearA11yStarting(serial string) {
	a11yStarting.Lock()
	defer a11yStarting.Unlock()
	delete(a11yStarting.at, serial)
}

// getPageXMLByA11y dumps every window through the persistent accessibility
// helper. A missing helper is launched in the background and the current
// request falls back immediately, so the first /uitree after a restart stays
// fast instead of paying the JVM startup. A failed start is remembered for
// a11yRetryInterval.
func (d *AndroidDevice) getPageXMLByA11y() ([]byte, error) {
	return d.getPageXMLByA11yContext(context.Background())
}

func (d *AndroidDevice) getPageXMLByA11yContext(ctx context.Context) ([]byte, error) {
	now := time.Now()
	if until, blocked := a11yBackoffRemaining(d.serial, now); blocked {
		return nil, fmt.Errorf("a11y helper is backing off until %s", until.Format(time.RFC3339))
	}

	data, err := d.requestA11yDumpContext(ctx)
	if err == nil {
		clearA11yBackoff(d.serial)
		clearA11yStarting(d.serial)
		return data, nil
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, ctxErr
	}

	if age, started := a11yStartAge(d.serial, now); started {
		if age < a11yStartTimeout {
			return nil, fmt.Errorf("a11y helper is still starting: %w", err)
		}
		clearA11yStarting(d.serial)
		setA11yBackoff(d.serial, now.Add(a11yRetryInterval))
		return nil, fmt.Errorf("a11y helper did not answer within %s: %w", a11yStartTimeout, err)
	}

	slog.Debug("a11y helper not reachable, starting it in the background", "serial", d.serial, "error", err)
	if startErr := d.startA11yHelperContext(ctx); startErr != nil {
		setA11yBackoff(d.serial, now.Add(a11yRetryInterval))
		return nil, fmt.Errorf("a11y dump failed: %v; %w", err, startErr)
	}
	setA11yStarting(d.serial, now)
	return nil, fmt.Errorf("a11y helper started in the background: %w", err)
}

// uiTreeDumper is one step of a UI tree backend chain.
type uiTreeDumper struct {
	name string
	dump func(context.Context) ([]byte, error)
}

// dumpPageXMLByBackend tries the requested backend and falls back through the
// remaining Android dumpers, with uiautomator2 always last. nil and empty
// results count as failures so a backend that silently produced nothing does
// not hide the next one.
func dumpPageXMLByBackend(
	backend core.UITreeBackend,
	a11y, yadb, uiautomator, u2 func() ([]byte, error),
) ([]byte, error) {
	withoutContext := func(fn func() ([]byte, error)) func(context.Context) ([]byte, error) {
		return func(context.Context) ([]byte, error) { return fn() }
	}
	return dumpPageXMLByBackendContext(
		context.Background(),
		backend,
		withoutContext(a11y),
		withoutContext(yadb),
		withoutContext(uiautomator),
		withoutContext(u2),
	)
}

func dumpPageXMLByBackendContext(
	ctx context.Context,
	backend core.UITreeBackend,
	a11y, yadb, uiautomator, u2 func(context.Context) ([]byte, error),
) ([]byte, error) {
	var chain []uiTreeDumper
	switch backend {
	case core.UITreeBackendA11y:
		chain = []uiTreeDumper{
			{"a11y", a11y},
			{"uiautomator", uiautomator},
			{"yadb", yadb},
		}
	case core.UITreeBackendYadb:
		chain = []uiTreeDumper{
			{"yadb", yadb},
			{"uiautomator", uiautomator},
		}
	case core.UITreeBackendUiautomator:
		chain = []uiTreeDumper{
			{"uiautomator", uiautomator},
		}
	default:
		// Keep the multi-window uiautomator dump ahead of yadb so an
		// unavailable a11y helper does not silently reduce the default
		// /uitree to the focused window.
		chain = []uiTreeDumper{
			{"a11y", a11y},
			{"uiautomator", uiautomator},
			{"yadb", yadb},
		}
	}
	chain = append(chain, uiTreeDumper{"uiautomator2", u2})

	var lastErr error
	for _, step := range chain {
		if ctxErr := ctx.Err(); ctxErr != nil {
			if lastErr == nil {
				lastErr = ctxErr
			}
			break
		}
		data, err := step.dump(ctx)
		if err == nil && len(data) > 0 {
			return data, nil
		}
		if err != nil {
			slog.Warn("UI tree dump failed, trying next backend", "backend", step.name, "error", err)
			lastErr = err
		}
	}
	if lastErr == nil {
		lastErr = errors.New("all UI tree dump backends returned empty output")
	}
	return nil, lastErr
}
