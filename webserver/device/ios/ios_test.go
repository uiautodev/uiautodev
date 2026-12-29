package ios

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// simulatorIntegrationEnv gates tests that install and launch the devicekit
// runner on a real booted simulator. Without it, go test ./... would download a
// runner from the internet and terminate the one a running daemon is using.
const simulatorIntegrationEnv = "UIAUTODEV_TEST_SIMULATOR"

func simulatorIntegrationEnabled() bool {
	return os.Getenv(simulatorIntegrationEnv) != ""
}

func TestIOSDeviceUsesConfiguredConfig(t *testing.T) {
	SetIOSConfigResolver(func(udid string) IOSConfig {
		if udid == "custom" {
			return IOSConfig{WDA: 8200, MJPEG: 9200, BundleID: "com.example.WDA.xctrunner"}
		}
		return IOSConfig{}
	})
	t.Cleanup(func() { SetIOSConfigResolver(nil) })

	custom := NewIOSDevice("custom")
	if custom.wdaPort != 8200 || custom.mjpegPort != 9200 {
		t.Errorf("configured ports not applied: wda=%d mjpeg=%d", custom.wdaPort, custom.mjpegPort)
	}
	if custom.wdaBundle != "com.example.WDA.xctrunner" {
		t.Errorf("configured bundle id not applied: %q", custom.wdaBundle)
	}
	if got := custom.wdaURL(); got != "http://localhost:8200" {
		t.Errorf("wdaURL() = %q, want http://localhost:8200", got)
	}

	fallback := NewIOSDevice("other")
	if fallback.wdaPort != DefaultWDAPort || fallback.mjpegPort != DefaultWDAMJPEGPort {
		t.Errorf("default ports not applied: wda=%d mjpeg=%d", fallback.wdaPort, fallback.mjpegPort)
	}
	if fallback.wdaBundle != DefaultWDABundleID {
		t.Errorf("default bundle id not applied: %q", fallback.wdaBundle)
	}
}

func resetIOSVersionCacheForTest() {
	iosOSVersionCacheMu.Lock()
	iosOSVersionCache = map[string]iosOSVersionCacheEntry{}
	iosOSVersionInflight = map[string]*iosOSVersionCall{}
	iosOSVersionCacheMu.Unlock()
	iosPhysicalInfoCacheMu.Lock()
	iosPhysicalInfoCache = map[string]iosPhysicalInfoCacheEntry{}
	iosPhysicalInfoInflight = map[string]*iosPhysicalInfoCall{}
	iosPhysicalInfoCacheMu.Unlock()
}

func TestIOSInfoIsOnline(t *testing.T) {
	orig := iosPhysicalInfoLookup
	iosPhysicalInfoLookup = func(string) iosPhysicalInfo { return iosPhysicalInfo{} }
	resetIOSVersionCacheForTest()
	t.Cleanup(func() {
		iosPhysicalInfoLookup = orig
		resetIOSVersionCacheForTest()
	})
	device := NewIOSDevice("udid-test")
	info := device.Info()
	if info.Disabled {
		t.Error("iOS devices listed by the local API should not be disabled")
	}
	if info.ID != "i-udid-test" {
		t.Errorf("Info().ID = %q, want i-udid-test", info.ID)
	}
	if info.Platform != "ios" {
		t.Errorf("Info().Platform = %q, want ios", info.Platform)
	}
}

func TestIOSInfoPhysicalOSVersion(t *testing.T) {
	orig := iosPhysicalInfoLookup
	calls := 0
	iosPhysicalInfoLookup = func(udid string) iosPhysicalInfo {
		if udid != "udid-version" {
			t.Errorf("lookup udid = %q", udid)
		}
		calls++
		return iosPhysicalInfo{productType: "iPhone14,2", version: "17.4"}
	}
	resetIOSVersionCacheForTest()
	t.Cleanup(func() {
		iosPhysicalInfoLookup = orig
		resetIOSVersionCacheForTest()
	})

	for i := 0; i < 2; i++ {
		info := NewIOSDevice("udid-version").Info()
		if got := info.Props["os_version"]; got != "17.4" {
			t.Errorf("Info().Props[os_version] = %v, want 17.4", got)
		}
		if got := info.Props["product_type"]; got != "iPhone14,2" {
			t.Errorf("Info().Props[product_type] = %v, want iPhone14,2", got)
		}
	}
	if calls != 1 {
		t.Errorf("lockdown info lookup called %d times, want 1 cached lookup", calls)
	}
}

func TestIOSInfoPhysicalVersionTimeout(t *testing.T) {
	origLookup := iosPhysicalInfoLookup
	origTimeout := iosPhysicalInfoTimeout
	unblock := make(chan struct{})
	iosPhysicalInfoLookup = func(string) iosPhysicalInfo {
		<-unblock
		return iosPhysicalInfo{productType: "iPhone14,2", version: "17.4"}
	}
	iosPhysicalInfoTimeout = 20 * time.Millisecond
	resetIOSVersionCacheForTest()
	t.Cleanup(func() {
		close(unblock)
		iosPhysicalInfoLookup = origLookup
		iosPhysicalInfoTimeout = origTimeout
		resetIOSVersionCacheForTest()
	})

	start := time.Now()
	info := NewIOSDevice("udid-slow").Info()
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("Info() took %v, want timeout near 20ms", elapsed)
	}
	if _, ok := info.Props["os_version"]; ok {
		t.Errorf("timed out lookup set os_version = %v", info.Props["os_version"])
	}
	if _, ok := info.Props["product_type"]; ok {
		t.Errorf("timed out lookup set product_type = %v", info.Props["product_type"])
	}
}

func TestIOSEnsureWDALockSharedPerSerial(t *testing.T) {
	a := NewIOSDevice("udid-1")
	b := NewIOSDevice("udid-1")
	c := NewIOSDevice("udid-2")

	if a.ensureWDALock() != b.ensureWDALock() {
		t.Error("instances of the same serial should share one lock")
	}
	if a.ensureWDALock() == c.ensureWDALock() {
		t.Error("different serials should use different locks")
	}
}

// getTestIOSDevice returns the first available iOS device, or skips the test if none available
func getTestIOSDevice(t *testing.T) *IOSDevice {
	t.Helper()

	manager := &IOSDeviceManager{}
	serials, err := manager.ListSerials()
	if err != nil {
		t.Skipf("No iOS devices available (or failed to list devices): %v", err)
		return nil
	}

	if len(serials) == 0 {
		t.Skip("No iOS devices connected")
		return nil
	}

	// Prefer a physical device: a simulator needs the devicekit runner and its
	// first-use download, which would slow down the general test suite.
	udid := serials[0]
	physical := ""
	for _, serial := range serials {
		if !isSimulatorUDID(serial) {
			physical = serial
			break
		}
	}
	if physical != "" {
		udid = physical
	} else if !simulatorIntegrationEnabled() {
		t.Skipf("only iOS simulators are available; set %s=1 to run simulator tests", simulatorIntegrationEnv)
	}
	device := NewIOSDevice(udid)
	if device.vphone && !vphoneCheckAlive(udid) {
		t.Skipf("vphone machine %s is not running", udid)
	}
	t.Logf("Using device: %s", udid)
	return device
}

func TestListIosDeviceSerials(t *testing.T) {
	serials, err := (&IOSDeviceManager{}).ListSerials()
	if err != nil {
		t.Skipf("Skipping TestListIosDeviceSerials: failed to list iOS devices: %v", err)
		return
	}
	t.Logf("iOS device serials: %v", serials)

	// Basic sanity check: we should get a list (even if it's empty)
	if serials == nil {
		t.Errorf("ListIosDeviceSerials returned nil slice")
	}
}

func TestIOSScreenshot(t *testing.T) {
	device := getTestIOSDevice(t)
	if device == nil {
		return
	}
	if device.simulator {
		if err := device.EnsureWDA(); err != nil {
			t.Skipf("devicekit runner unavailable: %v", err)
		}
	}

	img, err := device.Screenshot()
	if err != nil {
		if strings.Contains(err.Error(), "native control is unavailable") || strings.Contains(err.Error(), "did not expose device") {
			t.Skipf("iOS device is not ready for screenshots: %v", err)
		}
		t.Errorf("Screenshot failed: %v", err)
		return
	}

	if img == nil {
		t.Error("Screenshot returned nil image")
		return
	}

	bounds := img.Bounds()
	t.Logf("Screenshot successful: size=%dx%d", bounds.Dx(), bounds.Dy())

	if bounds.Dx() == 0 || bounds.Dy() == 0 {
		t.Error("Screenshot has invalid dimensions")
	}
}

// newTestDevicekitBackend serves the devicekit health check and a small echo
// endpoint that reports the request path and a probe header.
func newTestDevicekitBackend(t *testing.T) int {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			_, _ = w.Write([]byte("OK"))
			return
		}
		w.Header().Set("X-Backend", "devicekit")
		_, _ = fmt.Fprintf(w, "%s %s %s", r.Method, r.URL.Path, r.Header.Get("X-Probe"))
	}))
	t.Cleanup(srv.Close)
	_, portStr, err := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	if err != nil {
		t.Fatalf("parse backend address: %v", err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatalf("parse backend port: %v", err)
	}
	return port
}

func TestIOSAcquireConnectForwardsToDevicekit(t *testing.T) {
	backendPort := newTestDevicekitBackend(t)
	const udid = "sim-connect-forward"
	simulatorRunnerConfirmations.Store(udid, backendPort)
	t.Cleanup(func() { simulatorRunnerConfirmations.Delete(udid) })
	dev := &IOSDevice{udid: udid, simulator: true, wdaPort: backendPort, mjpegPort: backendPort}

	info, err := dev.AcquireDeviceConnect()
	if err != nil {
		t.Fatalf("AcquireDeviceConnect failed: %v", err)
	}
	if info.Type != "tcp" || info.Transport != "devicekit" {
		t.Fatalf("unexpected connect info: %+v", info)
	}
	if !strings.HasPrefix(info.Endpoint, "localhost:") {
		t.Fatalf("endpoint = %q, want localhost:<port>", info.Endpoint)
	}
	if info.Endpoint == fmt.Sprintf("localhost:%d", backendPort) {
		t.Fatalf("endpoint must expose a forwarding port, got backend port %d", backendPort)
	}

	again, err := dev.AcquireDeviceConnect()
	if err != nil {
		t.Fatalf("second AcquireDeviceConnect failed: %v", err)
	}
	if again.Endpoint != info.Endpoint || again.Transport != info.Transport {
		t.Fatalf("second acquire changed endpoint: %+v vs %+v", again, info)
	}

	// A plain HTTP request goes through the forwarding endpoint to devicekit.
	client := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	req, err := http.NewRequest(http.MethodGet, "http://"+info.Endpoint+"/probe", nil)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	req.Header.Set("X-Probe", "http")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("request through endpoint failed: %v", err)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	if resp.Header.Get("X-Backend") != "devicekit" || string(body) != "GET /probe http" {
		t.Fatalf("unexpected backend response: header=%q body=%q", resp.Header.Get("X-Backend"), body)
	}

	// Two requests over one client connection verify keep-alive forwarding.
	conn, err := net.DialTimeout("tcp", info.Endpoint, 2*time.Second)
	if err != nil {
		t.Fatalf("dial endpoint: %v", err)
	}
	reader := bufio.NewReader(conn)
	for i, path := range []string{"/one", "/two"} {
		connection := "keep-alive"
		if i == 1 {
			connection = "close"
		}
		if _, err := fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nHost: test\r\nX-Probe: %d\r\nConnection: %s\r\n\r\n", path, i, connection); err != nil {
			t.Fatalf("write request %d: %v", i, err)
		}
		resp, err := http.ReadResponse(reader, nil)
		if err != nil {
			t.Fatalf("read response %d: %v", i, err)
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			t.Fatalf("read body %d: %v", i, err)
		}
		if want := fmt.Sprintf("GET %s %d", path, i); string(body) != want {
			t.Fatalf("response %d = %q, want %q", i, body, want)
		}
	}
	conn.Close()

	// Keep one idle client open so release must close established connections
	// as well as the listener.
	held, err := net.DialTimeout("tcp", info.Endpoint, 2*time.Second)
	if err != nil {
		t.Fatalf("hold endpoint connection: %v", err)
	}
	released, err := dev.ReleaseDeviceConnect()
	if err != nil || !released {
		t.Fatalf("ReleaseDeviceConnect = %v, %v; want true, nil", released, err)
	}
	if released, err := dev.ReleaseDeviceConnect(); err != nil || released {
		t.Fatalf("second ReleaseDeviceConnect = %v, %v; want false, nil", released, err)
	}

	held.SetReadDeadline(time.Now().Add(time.Second))
	buf := make([]byte, 1)
	if _, err := held.Read(buf); err == nil {
		t.Fatal("held connection should be closed by release")
	} else if netErr, ok := err.(net.Error); ok && netErr.Timeout() {
		t.Fatal("held connection was not closed by release")
	}
	held.Close()

	if conn, err := net.DialTimeout("tcp", info.Endpoint, 200*time.Millisecond); err == nil {
		conn.Close()
		t.Fatalf("endpoint %s should be closed after release", info.Endpoint)
	}
}

func TestIOSConnectTransport(t *testing.T) {
	if got := (&IOSDevice{}).connectTransport(); got != "wda" {
		t.Fatalf("physical device transport = %q, want wda", got)
	}
	if got := (&IOSDevice{simulator: true}).connectTransport(); got != "devicekit" {
		t.Fatalf("simulator transport = %q, want devicekit", got)
	}
}

func TestIOSAcquireConnectRejectsVPhone(t *testing.T) {
	dev := &IOSDevice{udid: "vphone-connect", vphone: true}
	if _, err := dev.AcquireDeviceConnect(); err == nil || !strings.Contains(err.Error(), "vphone") {
		t.Fatalf("AcquireDeviceConnect for vphone = %v, want explicit vphone error", err)
	}
	if released, err := dev.ReleaseDeviceConnect(); err != nil || released {
		t.Fatalf("ReleaseDeviceConnect for vphone = %v, %v; want false, nil", released, err)
	}
}

func TestIOSAcquireConnectUsesUpdatedBackendPort(t *testing.T) {
	oldPort := newTestDevicekitBackend(t)
	moved := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			_, _ = w.Write([]byte("OK"))
			return
		}
		_, _ = w.Write([]byte("moved-backend"))
	}))
	t.Cleanup(moved.Close)
	_, portStr, err := net.SplitHostPort(strings.TrimPrefix(moved.URL, "http://"))
	if err != nil {
		t.Fatalf("parse moved backend address: %v", err)
	}
	movedPort, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatalf("parse moved backend port: %v", err)
	}

	const udid = "sim-connect-port-change"
	simulatorRunnerConfirmations.Store(udid, oldPort)
	t.Cleanup(func() { simulatorRunnerConfirmations.Delete(udid) })
	dev := &IOSDevice{udid: udid, simulator: true, wdaPort: oldPort, mjpegPort: oldPort}
	t.Cleanup(func() { _, _ = dev.ReleaseDeviceConnect() })

	info, err := dev.AcquireDeviceConnect()
	if err != nil {
		t.Fatalf("AcquireDeviceConnect failed: %v", err)
	}

	// Simulate a devicekit runner restart on another port; the existing bridge
	// must keep the same public endpoint but dial the new backend port.
	dev.wdaPort = movedPort
	dev.mjpegPort = movedPort
	simulatorRunnerConfirmations.Store(udid, movedPort)
	again, err := dev.AcquireDeviceConnect()
	if err != nil {
		t.Fatalf("second AcquireDeviceConnect failed: %v", err)
	}
	if again.Endpoint != info.Endpoint {
		t.Fatalf("endpoint changed after backend port move: %q vs %q", again.Endpoint, info.Endpoint)
	}

	client := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	resp, err := client.Get("http://" + info.Endpoint + "/probe")
	if err != nil {
		t.Fatalf("request through stable endpoint failed: %v", err)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	if string(body) != "moved-backend" {
		t.Fatalf("response = %q, want moved-backend", body)
	}
}

// newTestHalfCloseBackend answers the devicekit health probe over HTTP and,
// for any other connection, waits for the peer EOF before replying.
func newTestHalfCloseBackend(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen half-close backend: %v", err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				reader := bufio.NewReader(conn)
				first, err := reader.Peek(1)
				if err != nil {
					return
				}
				if len(first) == 1 && first[0] == 'G' {
					for {
						line, err := reader.ReadString('\n')
						if err != nil {
							return
						}
						if line == "\r\n" || line == "\n" {
							break
						}
					}
					_, _ = conn.Write([]byte("HTTP/1.1 200 OK\r\nContent-Length: 2\r\nConnection: close\r\n\r\nOK"))
					return
				}
				_, _ = io.Copy(io.Discard, reader)
				_, _ = conn.Write([]byte("late-response"))
			}(conn)
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

func TestIOSConnectForwardHalfCloseResponse(t *testing.T) {
	backendPort := newTestHalfCloseBackend(t)
	const udid = "sim-connect-half-close"
	simulatorRunnerConfirmations.Store(udid, backendPort)
	t.Cleanup(func() { simulatorRunnerConfirmations.Delete(udid) })
	dev := &IOSDevice{udid: udid, simulator: true, wdaPort: backendPort, mjpegPort: backendPort}
	t.Cleanup(func() { _, _ = dev.ReleaseDeviceConnect() })

	info, err := dev.AcquireDeviceConnect()
	if err != nil {
		t.Fatalf("AcquireDeviceConnect failed: %v", err)
	}
	conn, err := net.DialTimeout("tcp", info.Endpoint, 2*time.Second)
	if err != nil {
		t.Fatalf("dial endpoint: %v", err)
	}
	defer conn.Close()
	tcpConn, ok := conn.(*net.TCPConn)
	if !ok {
		t.Fatalf("endpoint connection type = %T, want *net.TCPConn", conn)
	}
	if _, err := tcpConn.Write([]byte("ping")); err != nil {
		t.Fatalf("write request: %v", err)
	}
	if err := tcpConn.CloseWrite(); err != nil {
		t.Fatalf("half-close write side: %v", err)
	}
	if err := tcpConn.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatalf("set read deadline: %v", err)
	}
	body, err := io.ReadAll(tcpConn)
	if err != nil {
		t.Fatalf("read half-close response: %v", err)
	}
	if string(body) != "late-response" {
		t.Fatalf("half-close response = %q, want late-response", body)
	}
}
