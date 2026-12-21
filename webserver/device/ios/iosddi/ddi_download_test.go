package iosddi

import (
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"howett.net/plist"
)

// readAll drains an HTTP body for tests that delegate to another server.
func readAll(t *testing.T, r io.Reader) []byte {
	t.Helper()
	body, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return body
}

// filesByManifestKey maps manifest keys to the published file names.
var filesByManifestKey = map[string]string{
	"Cryptex1,GenericDmg":        "Image.dmg",
	"Cryptex1,GenericTrustCache": "Image.dmg.trustcache",
	"Cryptex1,CryptexInfoPlist":  "Image.dmg.cryptex_info",
	"Cryptex1,GenericVolume":     "Image.dmg.root_hash",
}

// digestForManifest computes the SHA-384 digests the consistent asset set
// declares, keyed by manifest key.
func digestForManifest(files map[string][]byte) map[string][]byte {
	digests := map[string][]byte{}
	for key, file := range filesByManifestKey {
		sum := sha512.Sum384(files[file])
		digests[key] = sum[:]
	}
	return digests
}

// consistentManifest renders a BuildManifest.plist whose digests match files
// exactly. The result hashes to a value tests pin into manifestSHA256.
func consistentManifest(t *testing.T, digests map[string][]byte) []byte {
	t.Helper()
	identity := map[string]interface{}{
		"Cryptex1,ChipID":                  "0xFF10",
		"Cryptex1,NonceDomain":             uint64(4),
		"Cryptex1,PreauthorizationVersion": "39.999.999.0.0,0",
		"Cryptex1,ProductClass":            "0xF2",
		"Cryptex1,SubType":                 uint64(2),
		"Cryptex1,Type":                    uint64(3),
		"Cryptex1,UseProductClass":         true,
		"Cryptex1,Version":                 "39.999.999.0.0,0",
		"Manifest":                         manifestEntries(t, digests),
	}
	// The real manifest mixes ~140 per-device identities in; include one so
	// the selector has something to skip.
	extra := map[string]interface{}{
		"ApBoardID": "0x08", "ApChipID": "0x8140",
		"Manifest": map[string]interface{}{
			"PersonalizedDMG": map[string]interface{}{"Digest": []byte{1}, "Info": map[string]interface{}{"Path": "p.dmg"}},
		},
	}
	out, err := plist.Marshal(map[string]interface{}{
		"ProductBuildVersion": pinnedBuild,
		"BuildIdentities":     []interface{}{extra, identity},
	}, plist.XMLFormat)
	if err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}
	return out
}

// manifestEntries renders the Cryptex1 payload entries of the cryptex
// identity from the digests.
func manifestEntries(t *testing.T, digests map[string][]byte) map[string]interface{} {
	t.Helper()
	entries := map[string]interface{}{}
	for key, file := range filesByManifestKey {
		entries[key] = map[string]interface{}{
			"Digest": digests[key],
			"Info": map[string]interface{}{
				"Path":        filepath.Base(file),
				"Personalize": key != "Cryptex1,GenericDmg",
			},
		}
	}
	return entries
}

// newTestServer serves a consistent asset set: a manifest whose digests match
// the payloads it serves. Tests pin the manifest's SHA-256 before using it.
func newTestServer(t *testing.T, mutateManifest func(body []byte) []byte) *httptest.Server {
	t.Helper()

	files := map[string][]byte{
		"Image.dmg":              []byte("fake-ddi-image-payload"),
		"Image.dmg.trustcache":   []byte("fake-trustcache"),
		"Image.dmg.cryptex_info": []byte("fake-cryptex-info"),
		"Image.dmg.root_hash":    []byte("fake-root-hash"),
	}
	manifest := consistentManifest(t, digestForManifest(files))
	if mutateManifest != nil {
		manifest = mutateManifest(manifest)
	}
	files["BuildManifest.plist"] = manifest

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		file := filepath.Base(r.URL.Path)
		body, ok := files[file]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Write(body)
	}))
	t.Cleanup(server.Close)
	return server
}

// useTestServer points the fetcher at a local server whose manifest is
// pinned, and the cache at a temporary directory.
func useTestServer(t *testing.T, server *httptest.Server) {
	t.Helper()
	pinManifest(t, fetchManifest(t, server))
	redirectFetcher(t, server)
}

// fetchManifest downloads the served BuildManifest for pinning.
func fetchManifest(t *testing.T, server *httptest.Server) []byte {
	t.Helper()
	resp, err := http.Get(server.URL + "/BuildManifest.plist")
	if err != nil {
		t.Fatalf("fetch manifest for pinning: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("manifest fetch status %d", resp.StatusCode)
	}
	return readAll(t, resp.Body)
}

// pinManifest installs a manifest's SHA-256 as the pinned digest and points
// the cache at one fixed temporary directory. t.TempDir() allocates a fresh
// directory per call, so resolving the cache lazily through it would move
// the cache between reads.
func pinManifest(t *testing.T, manifest []byte) {
	t.Helper()
	origDir, origPin := ddiCacheDir, manifestSHA256
	dir := filepath.Join(t.TempDir(), "ios-ddi", pinnedRef)
	manifestSHA256 = fmt.Sprintf("%x", sha256.Sum256(manifest))
	ddiCacheDir = func() string { return dir }
	t.Cleanup(func() {
		ddiCacheDir = origDir
		manifestSHA256 = origPin
		resetInflight()
	})
}

// redirectFetcher points the fetcher's source list at one server, keeping
// the shape of a mirror URL rewrite.
func redirectFetcher(t *testing.T, server *httptest.Server) {
	t.Helper()
	origMirrors, origBase := mirrors, rawBaseURL
	rawBaseURL = server.URL + "/"
	mirrors = []func(string) string{
		func(u string) string { return server.URL + "/" + filepath.Base(u) },
	}
	t.Cleanup(func() {
		mirrors = origMirrors
		rawBaseURL = origBase
	})
}

func resetInflight() {
	ddiMu.Lock()
	ddiInflight = nil
	ddiMu.Unlock()
}

func TestEnsureAssetsDownloadsAndVerifies(t *testing.T) {
	useTestServer(t, newTestServer(t, nil))

	res, err := EnsureAssets(context.Background())
	if err != nil {
		t.Fatalf("EnsureAssets: %v", err)
	}
	if !res.didFetch {
		t.Fatalf("first EnsureAssets did not fetch")
	}
	for _, name := range []string{"BuildManifest.plist", "Image.dmg", "Image.dmg.trustcache", "Image.dmg.cryptex_info", "Image.dmg.root_hash"} {
		if _, err := os.Stat(filepath.Join(res.dir, name)); err != nil {
			t.Errorf("asset %s missing from cache: %v", name, err)
		}
	}

	// The staging directory must be gone once the cache is promoted.
	if _, err := os.Stat(res.dir + ".staging"); !os.IsNotExist(err) {
		t.Errorf("staging directory survived: %v", err)
	}
}

func TestEnsureAssetsUsesCacheWithoutFetch(t *testing.T) {
	useTestServer(t, newTestServer(t, nil))

	if _, err := EnsureAssets(context.Background()); err != nil {
		t.Fatalf("prime cache: %v", err)
	}

	// Replace the sources with ones that cannot serve anything: a cached hit
	// must not need the network at all.
	origMirrors := mirrors
	mirrors = []func(string) string{
		func(string) string { return "http://127.0.0.1:1/definitely-down" },
	}
	t.Cleanup(func() { mirrors = origMirrors })

	res, err := EnsureAssets(context.Background())
	if err != nil {
		t.Fatalf("EnsureAssets with warm cache: %v", err)
	}
	if res.didFetch {
		t.Fatalf("warm cache triggered a fetch")
	}
}

func TestEnsureAssetsRedownloadsCorruptedCache(t *testing.T) {
	server := newTestServer(t, nil)
	useTestServer(t, server)

	res, err := EnsureAssets(context.Background())
	if err != nil {
		t.Fatalf("prime cache: %v", err)
	}
	if err := os.WriteFile(filepath.Join(res.dir, "Image.dmg.trustcache"), []byte("corrupted"), 0o644); err != nil {
		t.Fatalf("corrupt cache: %v", err)
	}

	res, err = EnsureAssets(context.Background())
	if err != nil {
		t.Fatalf("EnsureAssets after corruption: %v", err)
	}
	body, err := os.ReadFile(filepath.Join(res.dir, "Image.dmg.trustcache"))
	if err != nil {
		t.Fatalf("read repaired asset: %v", err)
	}
	if string(body) != "fake-trustcache" {
		t.Fatalf("corrupted asset was not re-downloaded: %q", body)
	}
}

func TestEnsureAssetsRejectsTamperedPayload(t *testing.T) {
	// The manifest stays the pinned one, but the served image differs from
	// its digest: the download must fail instead of caching the payload.
	server := newTestServer(t, nil)
	useTestServer(t, server)

	// Prime a valid cache first so the fetch path is exercised from scratch.
	tampered := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if filepath.Base(r.URL.Path) == "Image.dmg" {
			w.Write([]byte("evil-payload"))
			return
		}
		// Delegate everything else to the consistent set.
		resp, err := http.Get(server.URL + r.URL.Path)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		defer resp.Body.Close()
		w.WriteHeader(resp.StatusCode)
		w.Write([]byte(readAll(t, resp.Body)))
	}))
	t.Cleanup(tampered.Close)
	useTestServer(t, tampered)

	if _, err := EnsureAssets(context.Background()); err == nil {
		t.Fatalf("EnsureAssets accepted a payload that contradicts the manifest")
	}
	if _, ok := validCache(); ok {
		t.Fatalf("tampered asset set was cached")
	}
}

func TestEnsureAssetsRejectsForeignManifest(t *testing.T) {
	server := newTestServer(t, func(body []byte) []byte {
		return []byte("not the pinned manifest")
	})
	pinManifest(t, []byte("digest of bytes that were never served"))
	redirectFetcher(t, server)

	if _, err := EnsureAssets(context.Background()); err == nil {
		t.Fatalf("EnsureAssets accepted a manifest with the wrong SHA-256")
	}
}

func TestEnsureAssetsRejectsWrongBuild(t *testing.T) {
	// A manifest whose bytes we control completely: valid structure, but a
	// ProductBuildVersion that is not the pinned one. The digest pin already
	// rejects it; the build check is defence in depth for a re-pin that
	// forgets to bump pinnedBuild.
	manifest := []byte(`<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
<key>ProductBuildVersion</key><string>00WRONG</string>
<key>BuildIdentities</key><array/></dict></plist>`)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if filepath.Base(r.URL.Path) == "BuildManifest.plist" {
			w.Write(manifest)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(server.Close)
	pinManifest(t, manifest)
	redirectFetcher(t, server)

	if _, err := EnsureAssets(context.Background()); err == nil {
		t.Fatalf("EnsureAssets accepted a manifest of the wrong build")
	}
}

func TestEnsureAssetsFallsBackPastDeadMirror(t *testing.T) {
	// The first URL (a mirror) is dead; the fetch must fall through to a
	// later working source.
	dead := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "mirror down", http.StatusBadGateway)
	}))
	t.Cleanup(dead.Close)

	server := newTestServer(t, nil)
	useTestServer(t, server)

	origMirrors := mirrors
	mirrors = []func(string) string{
		func(string) string { return dead.URL + "/prefixed" },
		func(u string) string { return server.URL + "/" + filepath.Base(u) },
	}
	t.Cleanup(func() { mirrors = origMirrors })

	res, err := EnsureAssets(context.Background())
	if err != nil {
		t.Fatalf("EnsureAssets with a dead first mirror: %v", err)
	}
	if !res.didFetch {
		t.Fatalf("expected a fetch")
	}
}

func TestEnsureAssetsFailsWhenEverySourceIsDown(t *testing.T) {
	dead := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "mirror down", http.StatusBadGateway)
	}))
	t.Cleanup(dead.Close)

	server := newTestServer(t, nil)
	useTestServer(t, server)

	origMirrors, origBase := mirrors, rawBaseURL
	mirrors = []func(string) string{
		func(string) string { return dead.URL + "/one" },
		func(string) string { return dead.URL + "/two" },
	}
	rawBaseURL = dead.URL + "/"
	t.Cleanup(func() {
		mirrors = origMirrors
		rawBaseURL = origBase
	})

	_, err := EnsureAssets(context.Background())
	if err == nil {
		t.Fatalf("EnsureAssets succeeded with every source down")
	}
	if !strings.Contains(err.Error(), "download") {
		t.Fatalf("error does not name the download: %v", err)
	}

	// A failed run must release the in-flight slot so a later call retries
	// instead of hanging on the shared channel.
	mirrors = origMirrors
	rawBaseURL = origBase
	if _, err := EnsureAssets(context.Background()); err != nil {
		t.Fatalf("EnsureAssets after a failed run: %v", err)
	}
}

func TestEnsureAssetsFallsBackFromSlowMirror(t *testing.T) {
	// A mirror that accepts the connection but never responds must time out
	// per source and fall through to the next working source.
	var slowHits atomic.Int32
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		slowHits.Add(1)
		<-r.Context().Done()
	}))
	t.Cleanup(slow.Close)

	server := newTestServer(t, nil)
	useTestServer(t, server)

	origMirrors, origTimeout := mirrors, sourceTimeout
	sourceTimeout = 100 * time.Millisecond
	mirrors = []func(string) string{
		func(string) string { return slow.URL + "/prefixed" },
		func(u string) string { return server.URL + "/" + filepath.Base(u) },
	}
	t.Cleanup(func() {
		mirrors = origMirrors
		sourceTimeout = origTimeout
	})

	res, err := EnsureAssets(context.Background())
	if err != nil {
		t.Fatalf("EnsureAssets with a hanging first mirror: %v", err)
	}
	if !res.didFetch {
		t.Fatalf("expected a fetch")
	}
	if slowHits.Load() == 0 {
		t.Fatalf("the slow mirror was never tried")
	}
}

func TestEnsureAssetsFallsBackFromWrongContentMirror(t *testing.T) {
	// A mirror that returns HTTP 200 with wrong payload bytes must be
	// skipped in favour of the next source instead of failing the fetch.
	good := newTestServer(t, nil)
	useTestServer(t, good)

	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if filepath.Base(r.URL.Path) == "BuildManifest.plist" {
			resp, err := http.Get(good.URL + "/BuildManifest.plist")
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			defer resp.Body.Close()
			w.Write(readAll(t, resp.Body))
			return
		}
		w.Write([]byte("<html>rate limited</html>"))
	}))
	t.Cleanup(bad.Close)

	origMirrors := mirrors
	mirrors = []func(string) string{
		func(u string) string { return bad.URL + "/" + filepath.Base(u) },
		func(u string) string { return good.URL + "/" + filepath.Base(u) },
	}
	t.Cleanup(func() { mirrors = origMirrors })

	res, err := EnsureAssets(context.Background())
	if err != nil {
		t.Fatalf("EnsureAssets with a wrong-content first mirror: %v", err)
	}
	body, err := os.ReadFile(filepath.Join(res.dir, "Image.dmg"))
	if err != nil {
		t.Fatalf("read repaired Image.dmg: %v", err)
	}
	if string(body) != "fake-ddi-image-payload" {
		t.Fatalf("Image.dmg was not re-fetched from the good source: %q", body)
	}
}

func TestEnsureAssetsFallsBackFromWrongManifestMirror(t *testing.T) {
	good := newTestServer(t, nil)
	useTestServer(t, good)

	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("<html>rate limited</html>"))
	}))
	t.Cleanup(bad.Close)

	origMirrors := mirrors
	mirrors = []func(string) string{
		func(u string) string { return bad.URL + "/" + filepath.Base(u) },
		func(u string) string { return good.URL + "/" + filepath.Base(u) },
	}
	t.Cleanup(func() { mirrors = origMirrors })

	if _, err := EnsureAssets(context.Background()); err != nil {
		t.Fatalf("EnsureAssets with a wrong-content first manifest: %v", err)
	}
}

func TestEnsureAssetsConcurrentCallersShareOneRun(t *testing.T) {
	var fetches atomic.Int32
	inner := newTestServer(t, nil)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fetches.Add(1)
		resp, err := http.Get(inner.URL + r.URL.Path)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		defer resp.Body.Close()
		w.Write(readAll(t, resp.Body))
	}))
	t.Cleanup(server.Close)
	useTestServer(t, server)
	fetches.Store(0)

	const callers = 8
	results := make(chan error, callers)
	for i := 0; i < callers; i++ {
		go func() {
			_, err := EnsureAssets(context.Background())
			results <- err
		}()
	}
	for i := 0; i < callers; i++ {
		if err := <-results; err != nil {
			t.Fatalf("concurrent EnsureAssets: %v", err)
		}
	}
	if n := fetches.Load(); n == 0 {
		t.Fatalf("no fetch happened")
	} else if want := int32(len(cryptexAssets)); n != want {
		t.Fatalf("concurrent callers fetched %d assets, want one run of %d", n, want)
	}
	// After the shared run completed, a warm cache serves without the
	// network, proving the losers reused the published result.
	origMirrors, origBase := mirrors, rawBaseURL
	mirrors = []func(string) string{
		func(string) string { return "http://127.0.0.1:1/definitely-down" },
	}
	rawBaseURL = "http://127.0.0.1:1/definitely-down/"
	t.Cleanup(func() {
		mirrors = origMirrors
		rawBaseURL = origBase
	})
	res, err := EnsureAssets(context.Background())
	if err != nil {
		t.Fatalf("EnsureAssets after the shared run: %v", err)
	}
	if res.didFetch {
		t.Fatalf("post-run call fetched again")
	}
}

func TestRestoreDirReturnsCachePath(t *testing.T) {
	useTestServer(t, newTestServer(t, nil))
	dir, err := RestoreDir(context.Background())
	if err != nil {
		t.Fatalf("RestoreDir: %v", err)
	}
	if filepath.Base(filepath.Dir(dir)) != "ios-ddi" || filepath.Base(dir) != pinnedRef {
		t.Fatalf("RestoreDir = %q, want .../ios-ddi/%s", dir, pinnedRef)
	}
}

func TestEnsureStateReportsCache(t *testing.T) {
	server := newTestServer(t, nil)
	pinManifest(t, fetchManifest(t, server))
	redirectFetcher(t, server)

	// Pin the cache directory before the first EnsureState call so both
	// diagnostics reads resolve to the same directory.
	dir := filepath.Join(t.TempDir(), "ios-ddi", pinnedRef)
	origDir := ddiCacheDir
	ddiCacheDir = func() string { return dir }
	t.Cleanup(func() { ddiCacheDir = origDir })

	state := EnsureState()
	if state["cached"] != false || state["build"] != pinnedBuild {
		t.Fatalf("EnsureState on an empty cache = %v", state)
	}
	if _, err := EnsureAssets(context.Background()); err != nil {
		t.Fatalf("EnsureAssets: %v", err)
	}
	state = EnsureState()
	if state["cached"] != true {
		t.Fatalf("EnsureState on a warm cache = %v", state)
	}
}

func TestManifestDigestsFromRealShape(t *testing.T) {
	// readManifestDigests must pick the Cryptex1 identity out of a manifest
	// that also carries per-device identities, and refuse one without it.
	files := map[string][]byte{"Image.dmg": []byte("p"), "Image.dmg.trustcache": []byte("t"), "Image.dmg.cryptex_info": []byte("i"), "Image.dmg.root_hash": []byte("r")}
	digests := digestForManifest(files)
	manifest := consistentManifest(t, digests)
	path := filepath.Join(t.TempDir(), "BuildManifest.plist")
	if err := os.WriteFile(path, manifest, 0o644); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	got, err := readManifestDigests(path)
	if err != nil {
		t.Fatalf("readManifestDigests: %v", err)
	}
	for key, file := range filesByManifestKey {
		sum := sha512.Sum384(files[file])
		if hex.EncodeToString(got[key]) != hex.EncodeToString(sum[:]) {
			t.Errorf("digest for %s does not match", file)
		}
	}

	noCryptex := []byte(`<?xml version="1.0"?><plist version="1.0"><dict>
<key>ProductBuildVersion</key><string>27C47</string>
<key>BuildIdentities</key><array><dict><key>Manifest</key><dict/></dict></array>
</dict></plist>`)
	if err := os.WriteFile(path, noCryptex, 0o644); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	if _, err := readManifestDigests(path); err == nil {
		t.Fatalf("readManifestDigests accepted a manifest without a Cryptex1 identity")
	}
}
