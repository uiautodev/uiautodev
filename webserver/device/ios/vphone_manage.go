package ios

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/pkg/errors"
	"github.com/uiautodev/uiautodev/webserver/device/internal/executil"
)

// CreateVPhone creates a new machine through Launchpad, which drives the full
// create pipeline (template clone/build and the privileged CFW helper).
func CreateVPhone(ctx context.Context, name string) error {
	cli := VPhoneLaunchpadCLIPath()
	if cli == "" {
		return errors.New("vphone-launchpad-cli is not installed; set its path in Settings > Emulators")
	}
	ctx, cancel := ensureVPhoneDeadline(ctx, 30*time.Minute)
	defer cancel()
	args := []string{"vm", "create", name}
	if root := VPhoneLibraryRoot(); root != "" {
		args = append(args, "--root", root)
	}
	cmd := executil.NewCommandContext(ctx, cli, args...)
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		detail := strings.TrimSpace(stderr.String())
		if detail == "" {
			detail = strings.TrimSpace(stdout.String())
		}
		if detail == "" {
			detail = err.Error()
		}
		return fmt.Errorf("create vphone %s: %s", name, tailVPhoneDetail(detail))
	}
	InvalidateVPhoneMachines()
	return nil
}

// tailVPhoneDetail keeps only the end of long create/CFW logs. Launchpad can
// emit megabytes of guest serial output; the actionable error is at the end.
func tailVPhoneDetail(detail string) string {
	const max = 4000
	if len(detail) <= max {
		return detail
	}
	return "... " + detail[len(detail)-max:]
}

// ListVPhoneMachines returns the machine library, using the short-lived cache
// shared with device listing. Mutating helpers invalidate the cache.
func ListVPhoneMachines(ctx context.Context) ([]VPhoneMachine, error) {
	return listVPhoneMachinesCached(ctx)
}

// InvalidateVPhoneMachines drops cached machine metadata after a mutation.
func InvalidateVPhoneMachines() {
	vphoneMachineListMu.Lock()
	vphoneMachineListCache = nil
	vphoneMachineListMu.Unlock()
	vphoneUDIDCache.Range(func(key, _ any) bool {
		vphoneUDIDCache.Delete(key)
		return true
	})
}

// IsVPhoneRunning reports whether the machine's control socket answers.
func IsVPhoneRunning(udid string) bool {
	return vphoneSocketAlive(udid)
}

func vphoneRootArgs(args []string) []string {
	if root := VPhoneLibraryRoot(); root != "" {
		args = append(args, "--library-root", root)
	}
	return args
}

func ensureVPhoneDeadline(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if _, ok := ctx.Deadline(); ok {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, timeout)
}

// StartVPhone launches a machine detached from the terminal. It listens on the
// machine's managed host API port so live screen streaming can use H.264.
func StartVPhone(ctx context.Context, name string) error {
	cli := VPhoneCLIPath()
	if cli == "" {
		return errors.New("vphone-launchpad is not installed")
	}
	endpoint, err := vphoneManagedEndpointFor(name)
	if err != nil {
		return err
	}
	ctx, cancel := ensureVPhoneDeadline(ctx, 3*time.Minute)
	defer cancel()

	args := vphoneRootArgs([]string{"vm", "launch", name, "--detach"})
	args = append(args, "--api-listen", endpoint.listenAddr())
	if msg, err := defaultVPhoneRunCLI(ctx, cli, []string{"VPHONE_API_TOKEN=" + vphoneManagedAPIToken}, args...); err != nil {
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("launch vphone %s: %s", name, msg)
	}
	InvalidateVPhoneMachines()
	return nil
}

// StopVPhone stops a running machine and waits for its processes to exit.
func StopVPhone(ctx context.Context, name string) error {
	cli := VPhoneCLIPath()
	if cli == "" {
		return errors.New("vphone-launchpad is not installed")
	}
	ctx, cancel := ensureVPhoneDeadline(ctx, time.Minute)
	defer cancel()

	args := vphoneRootArgs([]string{"vm", "stop", name, "--timeout", "10"})
	if msg, err := defaultVPhoneRunCLI(ctx, cli, nil, args...); err != nil {
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("stop vphone %s: %s", name, msg)
	}
	InvalidateVPhoneMachines()
	return nil
}

// DeleteVPhone removes a stopped machine bundle after answering the CLI's
// confirmation prompt. Callers must stop a running machine first.
func DeleteVPhone(ctx context.Context, name string) error {
	cli := VPhoneCLIPath()
	if cli == "" {
		return errors.New("vphone-launchpad is not installed")
	}
	ctx, cancel := ensureVPhoneDeadline(ctx, time.Minute)
	defer cancel()

	args := vphoneRootArgs([]string{"vm", "delete", name})
	cmd := executil.NewCommandContext(ctx, cli, args...)
	cmd.Stdin = strings.NewReader("y\n")
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("delete vphone %s: %s", name, msg)
	}
	InvalidateVPhoneMachines()
	return nil
}
