package core

import (
	"fmt"
	"regexp"
	"strings"
)

var (
	androidAppIDPattern     = regexp.MustCompile(`^(?:android|[A-Za-z0-9_]+(?:\.[A-Za-z0-9_]+)+)$`)
	androidActivityPattern  = regexp.MustCompile(`^[A-Za-z0-9_.$]+$`)
	androidComponentPattern = regexp.MustCompile(`([A-Za-z0-9_.$]+)/([A-Za-z0-9_.$]+)`)
	androidCurrentLines     = []string{"mCurrentFocus", "mFocusedApp", "mResumedActivity", "ResumedActivity"}
)

// ValidAndroidAppID reports whether appID is a plausible Android package name.
func ValidAndroidAppID(appID string) bool {
	return androidAppIDPattern.MatchString(appID)
}

// ParseAndroidPackageList parses `pm list packages` output.
func ParseAndroidPackageList(output string) []string {
	seen := make(map[string]bool)
	apps := make([]string, 0)
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		line = strings.TrimPrefix(line, "package:")
		if line == "" || strings.ContainsAny(line, " \t") || !androidAppIDPattern.MatchString(line) {
			continue
		}
		if seen[line] {
			continue
		}
		seen[line] = true
		apps = append(apps, line)
	}
	return apps
}

// ParseAndroidResolvedActivity extracts the activity returned by
// `cmd package resolve-activity --brief` for appID.
func ParseAndroidResolvedActivity(output, appID string) string {
	for _, match := range androidComponentPattern.FindAllStringSubmatch(output, -1) {
		if match[1] == appID {
			return match[2]
		}
	}
	return ""
}

// AndroidComponent normalises an app activity reference to pkg/activity and
// returns the component and activity names.
func AndroidComponent(appID, activity string) (string, string, error) {
	if strings.Contains(activity, "/") {
		parts := strings.SplitN(activity, "/", 2)
		if parts[0] != appID || !androidActivityPattern.MatchString(parts[1]) {
			return "", "", fmt.Errorf("invalid activity %q for %s", activity, appID)
		}
		return parts[0] + "/" + parts[1], parts[1], nil
	}
	if !androidActivityPattern.MatchString(activity) {
		return "", "", fmt.Errorf("invalid activity %q", activity)
	}
	return appID + "/" + activity, activity, nil
}

// AndroidLaunchFailure returns the trimmed output when `am start` reported a
// command-level failure such as a missing activity or a security exception.
func AndroidLaunchFailure(output string) string {
	trimmed := strings.TrimSpace(output)
	switch {
	case strings.Contains(trimmed, "Error:"),
		strings.Contains(trimmed, "Error type"),
		strings.Contains(trimmed, "Exception occurred while executing"):
		return trimmed
	default:
		return ""
	}
}

// ParseAndroidUninstallOutput treats "Success" as the only success signal.
// pm uninstall can exit 0 after printing a Failure line, so the output is the
// reliable result.
func ParseAndroidUninstallOutput(output, appID string) error {
	trimmed := strings.TrimSpace(output)
	if strings.Contains(trimmed, "Success") {
		return nil
	}
	if trimmed == "" {
		return fmt.Errorf("failed to uninstall %s", appID)
	}
	return fmt.Errorf("failed to uninstall %s: %s", appID, trimmed)
}

// ParseAndroidCurrentApp extracts the foreground app from dumpsys output.
func ParseAndroidCurrentApp(output string) (CurrentApp, bool) {
	for _, line := range strings.Split(output, "\n") {
		if !androidCurrentMarker(line) {
			continue
		}
		match := androidComponentPattern.FindStringSubmatch(line)
		if len(match) == 3 {
			return CurrentApp{AppID: match[1], Activity: match[2]}, true
		}
	}
	return CurrentApp{}, false
}

func androidCurrentMarker(line string) bool {
	for _, marker := range androidCurrentLines {
		if strings.Contains(line, marker) {
			return true
		}
	}
	return false
}
