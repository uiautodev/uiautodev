package core

// UITreeBackend selects how the UI hierarchy is dumped on Android. Devices
// that only expose a single dump method ignore this value.
type UITreeBackend string

const (
	// UITreeBackendA11y uses the persistent accessibility helper, which dumps
	// every window on the main display quickly. It falls back to yadb and
	// uiautomator when the helper cannot start or stops answering.
	UITreeBackendA11y UITreeBackend = "a11y"
	// UITreeBackendYadb uses yadb's fast layout dump (focused window only).
	UITreeBackendYadb UITreeBackend = "yadb"
	// UITreeBackendUiautomator uses `uiautomator dump` over adb, with
	// --windows on Android 12+ so every window on the main display is dumped.
	UITreeBackendUiautomator UITreeBackend = "uiautomator"
)
