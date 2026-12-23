package core

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// ErrOpenURLUnsupported is returned by platforms that cannot open a URL.
var ErrOpenURLUnsupported = errors.New("open_url is only supported on Android, MYT, iOS simulators and vphone devices")

// ValidateOpenURL reports whether rawURL is a non-empty http or https URL with
// a host. Platforms pass the result to a shell, so only schemes that browsers
// handle are accepted.
func ValidateOpenURL(rawURL string) error {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return errors.New("url is required")
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("invalid url: %w", err)
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("invalid url scheme %q: only http and https are supported", parsed.Scheme)
	}
	if parsed.Hostname() == "" {
		return errors.New("invalid url: missing host")
	}
	return nil
}

// AndroidOpenURLFailure returns the trimmed output when an `am start` VIEW
// intent reported a failure. A successful `am start` echoes the intent,
// including the URL, on a "Starting: Intent" line; that line is ignored so a
// URL containing text such as "Error:" is not mistaken for a failure.
func AndroidOpenURLFailure(output string) string {
	lines := strings.Split(output, "\n")
	remaining := make([]string, 0, len(lines))
	for _, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "Starting: Intent") {
			continue
		}
		remaining = append(remaining, line)
	}
	return AndroidLaunchFailure(strings.Join(remaining, "\n"))
}
