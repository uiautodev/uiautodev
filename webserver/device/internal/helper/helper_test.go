package helper

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const testHelperName = "uiautodev-helper-test"

// buildHelperZip builds an archive shaped like the ones served from
// https://dl.uiauto.dev/binaries/: the executable and its libraries at the
// archive root.
func buildHelperZip(t *testing.T, entries map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for name, content := range entries {
		f, err := w.Create(name)
		require.NoError(t, err)
		_, err = f.Write([]byte(content))
		require.NoError(t, err)
	}
	require.NoError(t, w.Close())
	return buf.Bytes()
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// testHelperSpec returns a helper whose single archive is pinned to data.
func testHelperSpec(name, version, archive string, data []byte) Spec {
	return Spec{
		Name:    name,
		Version: version,
		ArchiveName: func(_, _ string) (string, error) {
			return archive, nil
		},
		SHA256: map[string]string{archive: sha256Hex(data)},
	}
}

// useHelperDataHome points the helper cache at dir for the duration of the test.
func useHelperDataHome(t *testing.T, dir string) {
	t.Helper()
	old := helperDataHome
	helperDataHome = func() string { return dir }
	t.Cleanup(func() { helperDataHome = old })
}

// serveHelperArchives starts a test CDN and returns it together with a counter
// of the requests it received.
func serveHelperArchives(t *testing.T, archive []byte, fail func() bool) (*httptest.Server, *int) {
	t.Helper()
	requests := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if fail != nil && fail() {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		w.Write(archive)
	}))
	t.Cleanup(ts.Close)

	oldBase := helperDownloadBaseURL
	helperDownloadBaseURL = ts.URL
	t.Cleanup(func() { helperDownloadBaseURL = oldBase })
	return ts, &requests
}

func TestHelperCacheDirIncludesVersion(t *testing.T) {
	useHelperDataHome(t, t.TempDir())
	dir, err := helperCacheDir("hdc", "1.2.3")
	require.NoError(t, err)
	require.Contains(t, dir, filepath.Join("uiautodev", "hdc", "1.2.3"))
}

func TestHelperPathUsesShippedBinary(t *testing.T) {
	binDir := t.TempDir()
	shipped := filepath.Join(binDir, helperExecutableName(testHelperName))
	require.NoError(t, os.WriteFile(shipped, []byte("shipped"), 0755))
	t.Setenv("PATH", binDir)
	useHelperDataHome(t, t.TempDir())

	archive := buildHelperZip(t, map[string]string{helperExecutableName(testHelperName): "downloaded"})
	_, requests := serveHelperArchives(t, archive, nil)

	got, err := helperPath(context.Background(), testHelperSpec(testHelperName, "1.0.0", "helper.zip", archive))
	require.NoError(t, err)
	require.Equal(t, shipped, got)
	require.Zero(t, *requests, "a shipped binary must not trigger a download")
}

func TestHelperPathUsesCachedDownload(t *testing.T) {
	dataHome := t.TempDir()
	useHelperDataHome(t, dataHome)

	archive := buildHelperZip(t, map[string]string{helperExecutableName(testHelperName): "downloaded"})
	_, requests := serveHelperArchives(t, archive, nil)

	cached, err := helperCacheDir(testHelperName, "1.0.0")
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(cached, 0755))
	cachedExe := filepath.Join(cached, helperExecutableName(testHelperName))
	require.NoError(t, os.WriteFile(cachedExe, []byte("cached"), 0755))

	got, err := helperPath(context.Background(), testHelperSpec(testHelperName, "1.0.0", "helper.zip", archive))
	require.NoError(t, err)
	require.Equal(t, cachedExe, got)
	require.Zero(t, *requests, "a cached helper must not trigger a download")
}

func TestHelperPathDownloadsOnce(t *testing.T) {
	useHelperDataHome(t, t.TempDir())
	t.Setenv("PATH", t.TempDir())

	archive := buildHelperZip(t, map[string]string{helperExecutableName(testHelperName): "downloaded"})
	_, requests := serveHelperArchives(t, archive, nil)
	spec := testHelperSpec(testHelperName, "1.0.0", "helper.zip", archive)

	got, err := helperPath(context.Background(), spec)
	require.NoError(t, err)
	require.Equal(t, 1, *requests)
	content, err := os.ReadFile(got)
	require.NoError(t, err)
	require.Equal(t, "downloaded", string(content))

	again, err := helperPath(context.Background(), spec)
	require.NoError(t, err)
	require.Equal(t, got, again)
	require.Equal(t, 1, *requests, "the second lookup must reuse the cache")
}

func TestHelperPathUnsupportedPlatform(t *testing.T) {
	useHelperDataHome(t, t.TempDir())
	spec := Spec{
		Name:    testHelperName,
		Version: "1.0.0",
		ArchiveName: func(_, _ string) (string, error) {
			return "", fmt.Errorf("no prebuilt helper")
		},
		SHA256: map[string]string{},
	}

	_, err := helperPath(context.Background(), spec)
	require.ErrorContains(t, err, "no prebuilt helper")
}

func TestHelperPathPrunesOldVersions(t *testing.T) {
	dataHome := t.TempDir()
	useHelperDataHome(t, dataHome)
	t.Setenv("PATH", t.TempDir())

	archive := buildHelperZip(t, map[string]string{helperExecutableName(testHelperName): "downloaded"})
	serveHelperArchives(t, archive, nil)

	oldDir, err := helperCacheDir(testHelperName, "0.9.0")
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(oldDir, 0755))

	_, err = helperPath(context.Background(), testHelperSpec(testHelperName, "1.0.0", "helper.zip", archive))
	require.NoError(t, err)
	require.NoDirExists(t, oldDir)
}

func TestHelperResolverRetriesAfterFailure(t *testing.T) {
	useHelperDataHome(t, t.TempDir())
	t.Setenv("PATH", t.TempDir())

	archive := buildHelperZip(t, map[string]string{helperExecutableName(testHelperName): "downloaded"})
	down := true
	_, requests := serveHelperArchives(t, archive, func() bool { return down })

	now := time.Unix(1_700_000_000, 0)
	resolver := NewResolver(testHelperSpec(testHelperName, "1.0.0", "helper.zip", archive))
	resolver.now = func() time.Time { return now }

	_, err := resolver.Resolve(context.Background())
	require.Error(t, err)
	require.Equal(t, 1, *requests)

	// A second call inside the retry window must not hit the network again.
	_, err = resolver.Resolve(context.Background())
	require.Error(t, err)
	require.Equal(t, 1, *requests)

	// Once the window expires the download is retried, so an offline start
	// recovers without restarting the process.
	down = false
	now = now.Add(helperRetryInterval + time.Second)
	got, err := resolver.Resolve(context.Background())
	require.NoError(t, err)
	require.Equal(t, 2, *requests)
	require.FileExists(t, got)

	// Successes are cached.
	_, err = resolver.Resolve(context.Background())
	require.NoError(t, err)
	require.Equal(t, 2, *requests)
}

func TestHelperResolverCachesSuccess(t *testing.T) {
	useHelperDataHome(t, t.TempDir())
	t.Setenv("PATH", t.TempDir())

	archive := buildHelperZip(t, map[string]string{helperExecutableName(testHelperName): "downloaded"})
	_, requests := serveHelperArchives(t, archive, nil)
	resolver := NewResolver(testHelperSpec(testHelperName, "1.0.0", "helper.zip", archive))

	first, err := resolver.Resolve(context.Background())
	require.NoError(t, err)
	second, err := resolver.Resolve(context.Background())
	require.NoError(t, err)
	require.Equal(t, first, second)
	require.Equal(t, 1, *requests)
}

func TestDownloadHelper(t *testing.T) {
	exeName := helperExecutableName("hdc")
	archive := buildHelperZip(t, map[string]string{
		exeName:               "fake hdc",
		"libusb_shared.dylib": "fake libusb",
	})
	var gotPath string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		w.Write(archive)
	}))
	defer ts.Close()

	oldBase := helperDownloadBaseURL
	helperDownloadBaseURL = ts.URL
	defer func() { helperDownloadBaseURL = oldBase }()

	dest := filepath.Join(t.TempDir(), "1.2.3")
	require.NoError(t, downloadHelper(context.Background(), testHelperSpec("hdc", "1.2.3", "fake.zip", archive), dest))
	require.Equal(t, "/hdc/1.2.3/fake.zip", gotPath)

	exePath := filepath.Join(dest, exeName)
	content, err := os.ReadFile(exePath)
	require.NoError(t, err)
	require.Equal(t, "fake hdc", string(content))
	info, err := os.Stat(exePath)
	require.NoError(t, err)
	if runtime.GOOS != "windows" {
		require.NotZero(t, info.Mode().Perm()&0111, "helper must be executable")
	}
	require.FileExists(t, filepath.Join(dest, "libusb_shared.dylib"))
}

func TestDownloadHelperRejectsChecksumMismatch(t *testing.T) {
	archive := buildHelperZip(t, map[string]string{helperExecutableName("hdc"): "fake hdc"})
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(archive)
	}))
	defer ts.Close()

	oldBase := helperDownloadBaseURL
	helperDownloadBaseURL = ts.URL
	defer func() { helperDownloadBaseURL = oldBase }()

	spec := testHelperSpec("hdc", "1.2.3", "fake.zip", []byte("a different archive"))
	dest := filepath.Join(t.TempDir(), "1.2.3")
	err := downloadHelper(context.Background(), spec, dest)
	require.ErrorContains(t, err, "sha256 mismatch")
	require.NoDirExists(t, dest)
}

func TestDownloadHelperRequiresPinnedChecksum(t *testing.T) {
	requests := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
	}))
	defer ts.Close()

	oldBase := helperDownloadBaseURL
	helperDownloadBaseURL = ts.URL
	defer func() { helperDownloadBaseURL = oldBase }()

	spec := Spec{
		Name:    "hdc",
		Version: "1.2.3",
		ArchiveName: func(_, _ string) (string, error) {
			return "fake.zip", nil
		},
	}
	err := downloadHelper(context.Background(), spec, filepath.Join(t.TempDir(), "1.2.3"))
	require.ErrorContains(t, err, "no pinned sha256")
	require.Zero(t, requests)
}

func TestDownloadHelperUnsupportedPlatform(t *testing.T) {
	dest := filepath.Join(t.TempDir(), "1.2.3")
	err := downloadHelper(context.Background(), Spec{
		Name:    "hdc",
		Version: "1.2.3",
		ArchiveName: func(_, _ string) (string, error) {
			return "", fmt.Errorf("no prebuilt hdc helper")
		},
	}, dest)
	require.Error(t, err)
	require.NoDirExists(t, dest)
}

func TestDownloadHelperHTTPError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "not found", http.StatusNotFound)
	}))
	defer ts.Close()

	oldBase := helperDownloadBaseURL
	helperDownloadBaseURL = ts.URL
	defer func() { helperDownloadBaseURL = oldBase }()

	dest := filepath.Join(t.TempDir(), "1.2.3")
	err := downloadHelper(context.Background(), testHelperSpec("hdc", "1.2.3", "fake.zip", []byte("x")), dest)
	require.Error(t, err)
	require.NoDirExists(t, dest)
}

func TestDownloadHelperHonoursContext(t *testing.T) {
	block := make(chan struct{})
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-block:
		case <-r.Context().Done():
		}
	}))
	defer ts.Close()
	defer close(block)

	oldBase := helperDownloadBaseURL
	helperDownloadBaseURL = ts.URL
	defer func() { helperDownloadBaseURL = oldBase }()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	dest := filepath.Join(t.TempDir(), "1.2.3")
	err := downloadHelper(ctx, testHelperSpec("hdc", "1.2.3", "fake.zip", []byte("x")), dest)
	require.ErrorIs(t, err, context.Canceled)
	require.NoDirExists(t, dest)
}

func TestUnpackHelperZipExtractsHelper(t *testing.T) {
	exeName := helperExecutableName("hdc")
	data := buildHelperZip(t, map[string]string{
		exeName:               "fake hdc",
		"libusb_shared.dylib": "fake libusb",
	})
	dest := filepath.Join(t.TempDir(), "1.2.3")

	require.NoError(t, unpackHelperZip(data, dest, exeName))

	exePath := filepath.Join(dest, exeName)
	content, err := os.ReadFile(exePath)
	require.NoError(t, err)
	require.Equal(t, "fake hdc", string(content))

	info, err := os.Stat(exePath)
	require.NoError(t, err)
	if runtime.GOOS != "windows" {
		require.NotZero(t, info.Mode().Perm()&0111, "helper must be executable")
	}

	lib, err := os.ReadFile(filepath.Join(dest, "libusb_shared.dylib"))
	require.NoError(t, err)
	require.Equal(t, "fake libusb", string(lib))

	// A second call must be a no-op and keep working.
	require.NoError(t, unpackHelperZip(data, dest, exeName))
	require.FileExists(t, exePath)
}

func TestUnpackHelperZipKeepsSubdirectories(t *testing.T) {
	exeName := helperExecutableName("hdc")
	data := buildHelperZip(t, map[string]string{
		exeName:              "fake hdc",
		"lib/libfoo.dylib":   "first lib",
		"other/libfoo.dylib": "second lib",
	})
	dest := filepath.Join(t.TempDir(), "1.2.3")

	require.NoError(t, unpackHelperZip(data, dest, exeName))

	first, err := os.ReadFile(filepath.Join(dest, "lib", "libfoo.dylib"))
	require.NoError(t, err)
	require.Equal(t, "first lib", string(first))
	second, err := os.ReadFile(filepath.Join(dest, "other", "libfoo.dylib"))
	require.NoError(t, err)
	require.Equal(t, "second lib", string(second))
}

func TestUnpackHelperZipRejectsDuplicateEntries(t *testing.T) {
	exeName := helperExecutableName("hdc")
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for range 2 {
		f, err := w.Create(exeName)
		require.NoError(t, err)
		_, err = f.Write([]byte("duplicate"))
		require.NoError(t, err)
	}
	require.NoError(t, w.Close())

	err := unpackHelperZip(buf.Bytes(), filepath.Join(t.TempDir(), "1.2.3"), exeName)
	require.ErrorContains(t, err, "duplicate path")
}

func TestUnpackHelperZipRepairsBrokenCache(t *testing.T) {
	exeName := helperExecutableName("hdc")
	data := buildHelperZip(t, map[string]string{exeName: "fake hdc"})
	dest := filepath.Join(t.TempDir(), "1.2.3")

	require.NoError(t, unpackHelperZip(data, dest, exeName))
	require.NoError(t, os.RemoveAll(filepath.Join(dest, exeName)))

	require.NoError(t, unpackHelperZip(data, dest, exeName))
	require.FileExists(t, filepath.Join(dest, exeName))
}

func TestUnpackHelperZipRequiresExecutable(t *testing.T) {
	data := buildHelperZip(t, map[string]string{"libusb_shared.dylib": "fake libusb"})
	err := unpackHelperZip(data, filepath.Join(t.TempDir(), "1.2.3"), helperExecutableName("hdc"))
	require.ErrorContains(t, err, "missing")
}

func TestUnpackHelperZipRejectsPathTraversal(t *testing.T) {
	exeName := helperExecutableName("hdc")
	data := buildHelperZip(t, map[string]string{
		exeName:        "fake hdc",
		"../../escape": "escaped",
	})
	root := t.TempDir()
	dest := filepath.Join(root, "1.2.3")

	err := unpackHelperZip(data, dest, exeName)
	require.ErrorContains(t, err, "unsafe path")
	require.NoFileExists(t, filepath.Join(filepath.Dir(root), "escape"))
	require.NoDirExists(t, dest)
}

func TestUnpackHelperZipRejectsAbsolutePath(t *testing.T) {
	exeName := helperExecutableName("hdc")
	data := buildHelperZip(t, map[string]string{
		exeName:          "fake hdc",
		"/tmp/evil-file": "evil",
	})
	dest := filepath.Join(t.TempDir(), "1.2.3")

	err := unpackHelperZip(data, dest, exeName)
	require.ErrorContains(t, err, "unsafe path")
	require.NoFileExists(t, "/tmp/evil-file")
}

func TestUnpackHelperZipRejectsOversizedEntry(t *testing.T) {
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	f, err := w.Create("huge")
	require.NoError(t, err)

	_, err = io.Copy(f, io.LimitReader(zeroReader{}, maxHelperFileSize+1))
	require.NoError(t, err)
	require.NoError(t, w.Close())

	err = unpackHelperZip(buf.Bytes(), filepath.Join(t.TempDir(), "1.2.3"), helperExecutableName("hdc"))
	require.ErrorContains(t, err, "larger than")
}

// zeroReader yields an endless stream of zero bytes without allocating.
type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 0
	}
	return len(p), nil
}
