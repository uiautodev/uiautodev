package webserver

import (
	"fmt"
	"time"
)

// maxLeaseTTL bounds an explicit ttl lease. Without a cap an identity allowed
// to control a device (anonymous included) could pin it forever when takeover
// is disabled, and a crashed CI process would never lose the device to the
// idle sweeper. A day is long enough for real jobs; longer needs a manual
// release or a new acquire after the lease ends.
const defaultLeaseTTL = 12 * time.Hour

func defaultLeaseFor(identity *requestIdentity, mode DeviceAccessMode) time.Duration {
	if identity == nil || mode != AccessModeControl {
		return 0
	}
	switch identity.Source {
	case AuthSourceToken, AuthSourceMCP:
		return defaultLeaseTTL
	default:
		return 0
	}
}

const maxLeaseTTL = 24 * time.Hour

// parseLeaseTTL validates the ttl field of a presence request: empty means
// "keep the current lease", any other value must parse as a positive Go
// duration no longer than maxLeaseTTL.
func parseLeaseTTL(raw string) (time.Duration, error) {
	if raw == "" {
		return 0, nil
	}
	ttl, err := time.ParseDuration(raw)
	if err != nil {
		return 0, err
	}
	if ttl <= 0 {
		return 0, fmt.Errorf("ttl must be a positive duration")
	}
	if ttl > maxLeaseTTL {
		return 0, fmt.Errorf("ttl must not exceed %s", maxLeaseTTL)
	}
	return ttl, nil
}
