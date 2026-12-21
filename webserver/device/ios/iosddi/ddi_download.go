// Package iosddi downloads and verifies the pinned Cryptex1 Developer Disk
// Image used to install the DDI through cryptexd on iOS 27+ devices.
package iosddi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/adrg/xdg"
	"howett.net/plist"
)

// pinnedRef is the DeveloperDiskImage repository revision the Cryptex1 assets
// are fetched from. It names the Xcode 27.3 DDI whose build id is
// pinnedBuild; bump both together when a newer DDI ships.
const (
	pinnedRef   = "ddi-27C47"
	pinnedBuild = "27C47"
)

// manifestSHA256 pins the BuildManifest.plist served at pinnedRef. The
// manifest carries the SHA-384 digests of every payload, so pinning the
// manifest makes the whole set verifiable without trusting the download
// server. It is a variable only so tests can point it at a locally served
// manifest; production keeps the pinned value.
var manifestSHA256 = "82dfaea6380c3c4e4c9f2d367b0f8524d3ccf3669ad5ce7d4a4f84b9daed61cb"

// asset mirrors one pinned payload: the published file name of the
// DeveloperDiskImage repository and its Cryptex1 manifest key.
type asset struct {
	// file is the fixed name the repository publishes payloads under.
	file string
	// manifestKey is the BuildManifest entry declaring the payload's digest.
	manifestKey string
}

// cryptexAssets lists the five files that make up a Restore directory
// cryptexd accepts.
var cryptexAssets = []asset{
	{file: "BuildManifest.plist"},
	{file: "Image.dmg", manifestKey: "Cryptex1,GenericDmg"},
	{file: "Image.dmg.trustcache", manifestKey: "Cryptex1,GenericTrustCache"},
	{file: "Image.dmg.cryptex_info", manifestKey: "Cryptex1,CryptexInfoPlist"},
	{file: "Image.dmg.root_hash", manifestKey: "Cryptex1,GenericVolume"},
}

// cryptexIdentityKey marks the one build identity describing the cryptex
// out of the manifest's ~141 per-device identities. The key sits on the
// identity itself; the identity's Manifest then carries the four payload
// entries.
// cryptexIdentitySelector reads the identity-level key from a decoded
// manifest identity. The typed decode collapses identities to their
// Manifest map, so the selector inspects the payload keys instead: the
// cryptex identity is the one whose manifest names the Cryptex1 payloads.
func cryptexIdentitySelector(manifest map[string]manifestEntry) bool {
	for _, key := range []string{cryptexDmgManifestKey, cryptexTrustCacheManifestKey, cryptexInfoPlistManifestKey, cryptexVolumeManifestKey} {
		if _, ok := manifest[key]; ok {
			return true
		}
	}
	return false
}

// Manifest keys of the Cryptex1 payload entries.
const (
	cryptexDmgManifestKey        = "Cryptex1,GenericDmg"
	cryptexTrustCacheManifestKey = "Cryptex1,GenericTrustCache"
	cryptexInfoPlistManifestKey  = "Cryptex1,CryptexInfoPlist"
	cryptexVolumeManifestKey     = "Cryptex1,GenericVolume"
)

// mirrors prepend themselves to a raw.githubusercontent.com URL. They are
// tried before GitHub itself, which is often unreachable from mainland
// China; a mirror that serves different bytes fails the pinned checksums.
var mirrors = []func(url string) string{
	func(u string) string { return "https://gh-proxy.com/" + u },
	func(u string) string { return "https://ghfast.top/" + u },
	func(u string) string { return "https://ghproxy.net/" + u },
}

// downloadTimeout bounds one fetch of the whole asset set. The image is
// ~20 MB, so even a slow mirror finishes well inside it.
const downloadTimeout = 5 * time.Minute

// rawBaseURL is a variable so tests can point the fetcher at a local server.
var rawBaseURL = "https://raw.githubusercontent.com/doronz88/DeveloperDiskImage/" + pinnedRef + "/PersonalizedImages/Xcode_iOS_DDI_Cryptex/"

// sourceTimeout bounds one attempt against one mirror so a hanging mirror
// falls back to the next source instead of consuming the whole download
// deadline.
var sourceTimeout = 60 * time.Second

// ddiCacheDir is overridable in tests; production resolves it through XDG.
var ddiCacheDir = func() string {
	return filepath.Join(xdg.DataHome, "uiautodev", "ios-ddi", pinnedRef)
}

// ddiDownloadClient fails fast on a dead mirror (connect, TLS or response
// headers) and leaves the body transfer to the overall download deadline.
var ddiDownloadClient = func() *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DialContext = (&net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	transport.TLSHandshakeTimeout = 15 * time.Second
	transport.ResponseHeaderTimeout = 30 * time.Second
	return &http.Client{Transport: transport}
}()

// buildManifest is the subset of the DDI's BuildManifest.plist the digest
// check needs.
type buildManifest struct {
	ProductBuildVersion string
	BuildIdentities     []buildIdentity
}

type buildIdentity struct {
	Manifest map[string]manifestEntry
}

type manifestEntry struct {
	Digest []byte
	Info   struct {
		Path        string
		Personalize bool
	}
}

// RestoreDir reports the cached Restore directory holding the pinned Cryptex1
// assets, downloading it when missing, incomplete or stale. The directory is
// validated on every call, so a corrupted cache never reaches the device:
// the manifest must match the pinned SHA-256 and every payload its SHA-384.
func RestoreDir(ctx context.Context) (string, error) {
	assets, err := EnsureAssets(ctx)
	if err != nil {
		return "", err
	}
	return assets.dir, nil
}

// EnsureAssets reports whether a fresh download happened, alongside the
// directory it published.
type fetchResult struct {
	dir      string
	didFetch bool
}

var (
	ddiMu       sync.Mutex
	ddiInflight *ddiCall
)

type ddiCall struct {
	done chan struct{}
	res  fetchResult
	err  error
}

// EnsureAssets downloads the pinned Cryptex1 assets into the cache directory
// when the cache does not already hold them. Concurrent callers share one
// download; the winner publishes the result and the losers reuse it.
func EnsureAssets(ctx context.Context) (fetchResult, error) {
	if dir, ok := validCache(); ok {
		return fetchResult{dir: dir}, nil
	}

	ddiMu.Lock()
	if ddiInflight != nil {
		call := ddiInflight
		ddiMu.Unlock()
		<-call.done
		return call.res, call.err
	}
	// A caller can pass the lock-free cache check above just before another
	// caller publishes the cache; re-check under the lock so it reuses the
	// published result instead of starting a second download.
	if dir, ok := validCache(); ok {
		ddiMu.Unlock()
		return fetchResult{dir: dir}, nil
	}
	call := &ddiCall{done: make(chan struct{})}
	ddiInflight = call
	ddiMu.Unlock()

	res, err := fetchAssets(ctx)
	if err != nil && res.dir == "" {
		// Nothing was published. Fail every waiter and drop the in-flight
		// slot so the next caller can start over immediately.
		call.err = err
		close(call.done)
		ddiMu.Lock()
		if ddiInflight == call {
			ddiInflight = nil
		}
		ddiMu.Unlock()
		return fetchResult{}, err
	}
	call.res, call.err = res, err
	close(call.done)
	ddiMu.Lock()
	if ddiInflight == call {
		ddiInflight = nil
	}
	ddiMu.Unlock()
	return res, err
}

// validCache returns the cache directory when it holds the pinned,
// digest-consistent asset set.
func validCache() (string, bool) {
	dir := ddiCacheDir()
	if ok, err := validateCache(dir); err == nil && ok {
		return dir, true
	}
	return "", false
}

// fetchAssets performs the actual download into a staging directory that is
// promoted into place only after every digest checked out.
func fetchAssets(ctx context.Context) (fetchResult, error) {
	dir := ddiCacheDir()
	staging := dir + ".staging"
	if err := os.RemoveAll(staging); err != nil {
		return fetchResult{}, fmt.Errorf("clear staging directory: %w", err)
	}
	if err := os.MkdirAll(staging, 0o755); err != nil {
		return fetchResult{}, fmt.Errorf("create staging directory: %w", err)
	}
	defer os.RemoveAll(staging)

	if _, err := downloadAll(ctx, staging); err != nil {
		return fetchResult{}, err
	}
	if ok, err := validateCache(staging); err != nil {
		return fetchResult{}, fmt.Errorf("verify downloaded DDI assets: %w", err)
	} else if !ok {
		return fetchResult{}, errors.New("downloaded DDI assets failed verification")
	}
	if err := os.RemoveAll(dir); err != nil {
		return fetchResult{}, fmt.Errorf("replace cache directory: %w", err)
	}
	if err := os.Rename(staging, dir); err != nil {
		return fetchResult{}, fmt.Errorf("install cache directory: %w", err)
	}
	slog.Info("Cryptex1 DDI assets cached", "build", pinnedBuild, "dir", dir)
	return fetchResult{dir: dir, didFetch: true}, nil
}

// validateCache reports whether the cached directory holds the pinned,
// digest-consistent asset set.
func validateCache(dir string) (bool, error) {
	sum, err := fileSHA256(filepath.Join(dir, "BuildManifest.plist"))
	if err != nil {
		return false, err
	}
	if !strings.EqualFold(sum, manifestSHA256) {
		return false, fmt.Errorf("cached BuildManifest SHA-256 is %s, want %s", sum, manifestSHA256)
	}
	digests, err := readManifestDigests(filepath.Join(dir, "BuildManifest.plist"))
	if err != nil {
		return false, err
	}
	for _, a := range cryptexAssets {
		if a.manifestKey == "" {
			continue
		}
		want, ok := digests[a.manifestKey]
		if !ok {
			return false, fmt.Errorf("manifest has no digest for %s", a.file)
		}
		if err := checkFileSHA384(filepath.Join(dir, a.file), want); err != nil {
			return false, err
		}
	}
	return true, nil
}

// downloadAll fetches the pinned manifest and then every payload, verifying
// each source's response against the pinned hashes so a mirror serving wrong
// content is skipped in favour of the next source.
func downloadAll(ctx context.Context, destDir string) (map[string][]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, downloadTimeout)
	defer cancel()

	manifestPath := filepath.Join(destDir, "BuildManifest.plist")
	if err := downloadManifest(ctx, manifestPath); err != nil {
		return nil, err
	}
	digests, err := readManifestDigests(manifestPath)
	if err != nil {
		return nil, err
	}
	for _, a := range cryptexAssets {
		if a.manifestKey == "" {
			continue
		}
		want, ok := digests[a.manifestKey]
		if !ok {
			return nil, fmt.Errorf("manifest has no digest for %s", a.file)
		}
		if err := downloadOne(ctx, a.file, filepath.Join(destDir, a.file), want); err != nil {
			return nil, err
		}
	}
	return digests, nil
}

// sourceURLs returns the mirror rewrites of the pinned URL followed by the
// direct raw URL as the final fallback.
func sourceURLs(file string) []string {
	urls := make([]string, 0, len(mirrors)+1)
	remote := rawBaseURL + file
	for _, mirror := range mirrors {
		urls = append(urls, mirror(remote))
	}
	if len(urls) == 0 || urls[len(urls)-1] != remote {
		urls = append(urls, remote)
	}
	return urls
}

// downloadFromSources fetches file into destPath, running verify after each
// source and moving to the next source when verification fails.
func downloadFromSources(ctx context.Context, file, destPath string, verify func(string) error) error {
	var failures []string
	for _, source := range sourceURLs(file) {
		slog.Info("downloading Cryptex1 DDI asset", "file", file, "url", source)
		sourceCtx, cancel := context.WithTimeout(ctx, sourceTimeout)
		err := fetchToFile(sourceCtx, source, destPath)
		cancel()
		if err == nil {
			err = verify(destPath)
		}
		if err == nil {
			return nil
		}
		slog.Warn("Cryptex1 DDI asset download failed, trying next source", "url", source, "error", err)
		failures = append(failures, fmt.Sprintf("%s: %v", source, err))
	}
	return fmt.Errorf("download %s: %s", file, strings.Join(failures, "; "))
}

// downloadManifest fetches BuildManifest.plist and accepts only the pinned
// bytes, so a mirror returning an HTML error page is skipped.
func downloadManifest(ctx context.Context, destPath string) error {
	return downloadFromSources(ctx, "BuildManifest.plist", destPath, func(path string) error {
		sum, err := fileSHA256(path)
		if err != nil {
			return fmt.Errorf("hash download: %w", err)
		}
		if !strings.EqualFold(sum, manifestSHA256) {
			return fmt.Errorf("BuildManifest SHA-256 is %s, want the pinned %s", sum, manifestSHA256)
		}
		return nil
	})
}

// downloadOne fetches one payload through the mirror chain and verifies it
// against the digest declared in the pinned manifest.
func downloadOne(ctx context.Context, file, destPath string, want []byte) error {
	return downloadFromSources(ctx, file, destPath, func(path string) error {
		return checkFileSHA384(path, want)
	})
}

// fetchToFile streams one URL to destPath without size or content checks;
// the caller verifies digests against the pinned manifest afterwards.
func fetchToFile(ctx context.Context, url, destPath string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := ddiDownloadClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("returned %s", resp.Status)
	}

	file, err := os.Create(destPath)
	if err != nil {
		return fmt.Errorf("create download: %w", err)
	}
	// Cap the accepted size at a generous multiple of the known image size so
	// a runaway response cannot fill the disk before the digest check.
	const maxSize = 256 << 20
	written, err := io.Copy(file, io.LimitReader(resp.Body, maxSize+1))
	if err == nil && written > maxSize {
		err = fmt.Errorf("response exceeds %d bytes", maxSize)
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		os.Remove(destPath)
		return fmt.Errorf("write download: %w", err)
	}
	return nil
}

// readManifestDigests parses the pinned manifest and returns the SHA-384
// digest of every Cryptex1 payload, keyed by its manifest entry.
func readManifestDigests(manifestPath string) (map[string][]byte, error) {
	f, err := os.Open(manifestPath)
	if err != nil {
		return nil, fmt.Errorf("open BuildManifest: %w", err)
	}
	defer f.Close()
	var m buildManifest
	if err := plist.NewDecoder(f).Decode(&m); err != nil {
		return nil, fmt.Errorf("decode BuildManifest: %w", err)
	}
	if m.ProductBuildVersion != pinnedBuild {
		return nil, fmt.Errorf("BuildManifest ProductBuildVersion is %q, want %q", m.ProductBuildVersion, pinnedBuild)
	}
	for _, identity := range m.BuildIdentities {
		if !cryptexIdentitySelector(identity.Manifest) {
			continue
		}
		out := make(map[string][]byte, len(cryptexAssets))
		for _, a := range cryptexAssets {
			if a.manifestKey == "" {
				continue
			}
			entry, ok := identity.Manifest[a.manifestKey]
			if !ok || len(entry.Digest) == 0 {
				return nil, fmt.Errorf("cryptex identity has no digest for %s", a.manifestKey)
			}
			out[a.manifestKey] = entry.Digest
		}
		return out, nil
	}
	return nil, errors.New("BuildManifest has no Cryptex1 build identity")
}

// checkFileSHA384 compares the SHA-384 of path against want.
func checkFileSHA384(path string, want []byte) error {
	got, err := fileSHA384(path)
	if err != nil {
		return err
	}
	if !bytes.Equal(want, got) {
		return fmt.Errorf("SHA-384 of %s does not match the build manifest", filepath.Base(path))
	}
	return nil
}

func fileSHA256(path string) (string, error) {
	sum, err := fileHash(path, sha256.New())
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(sum), nil
}

func fileSHA384(path string) ([]byte, error) {
	return fileHash(path, sha512.New384())
}

func fileHash(path string, h hash.Hash) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", filepath.Base(path), err)
	}
	defer f.Close()
	if _, err := io.Copy(h, f); err != nil {
		return nil, fmt.Errorf("hash %s: %w", filepath.Base(path), err)
	}
	return h.Sum(nil), nil
}

// EnsureState reports diagnostics for the pinned revision and whether the
// cache currently holds it.
func EnsureState() map[string]interface{} {
	state := map[string]interface{}{
		"ref":   pinnedRef,
		"build": pinnedBuild,
	}
	if dir := ddiCacheDir(); dir != "" {
		state["dir"] = dir
		_, cached := validCache()
		state["cached"] = cached
	}
	return state
}
