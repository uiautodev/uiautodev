package device

// A vphone machine is an iOS device with the same controllers a physical iOS
// device has, so the webserver routes stay unchanged; only the transport
// differs. Capabilities that differ by device kind (the clipboard works on
// vphone but not on WDA-driven iOS devices) live on the vphoneDevice wrapper
// so the interface type assertion in the webserver stays truthful.

// vphoneDevice adds the clipboard controller to an IOSDevice that is backed by
// a vphone machine.
type vphoneDevice struct {
	*IOSDevice
}

// newVPhoneDevice wraps an IOSDevice created for a vphone UDID.
func newVPhoneDevice(udid string) *vphoneDevice {
	return &vphoneDevice{IOSDevice: NewIOSDevice(udid)}
}

// ReadClipboard reads the guest clipboard text.
func (d *vphoneDevice) ReadClipboard() (ClipboardContent, error) {
	return vphoneReadClipboard(d.udid)
}

// WriteClipboard replaces the guest clipboard text.
func (d *vphoneDevice) WriteClipboard(content ClipboardContent) error {
	return vphoneWriteClipboard(d.udid, content)
}

// ListApps lists the installed apps of the vphone machine.
func (d *IOSDevice) vphoneListApps(scope AppScope) ([]string, error) {
	apps, err := vphoneListApps(d.udid, scope)
	if err != nil {
		return nil, err
	}
	bundleIDs := make([]string, 0, len(apps))
	for _, app := range apps {
		bundleIDs = append(bundleIDs, app.BundleID)
	}
	return bundleIDs, nil
}

// StartApp launches an app by bundle id.
func (d *IOSDevice) vphoneStartApp(appID string) (CurrentApp, error) {
	if err := vphoneStartApp(d.udid, appID); err != nil {
		return CurrentApp{}, err
	}
	return CurrentApp{AppID: appID}, nil
}

// StopApp terminates an app by bundle id.
func (d *IOSDevice) vphoneStopApp(appID string) error {
	return vphoneStopApp(d.udid, appID)
}

// CurrentApp returns the frontmost app.
func (d *IOSDevice) vphoneCurrentApp() (CurrentApp, error) {
	return vphoneCurrentApp(d.udid)
}

// InstallApp uploads and installs one IPA through the machine socket.
func (d *IOSDevice) vphoneInstallApp(localPath string, onProgress func(sent, total int64)) error {
	return vphoneInstallApp(d.udid, localPath, onProgress)
}
