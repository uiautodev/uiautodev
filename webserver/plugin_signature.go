package webserver

import (
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/uiautodev/uiautodev/internal/pluginsign"
)

// pluginVerificationCacheEntry is a verification result plus the cheap file
// metadata fingerprint it was computed from.
type pluginVerificationCacheEntry struct {
	fingerprint string
	result      pluginsign.Result
}

// pluginVerificationCache keeps the expensive file hashes off the plugin list
// path. GET /api/v1/plugins is unauthenticated and reloads every plugin, so
// re-hashing each installed package on every request is not acceptable.
var pluginVerificationCache = struct {
	sync.Mutex
	entries map[string]pluginVerificationCacheEntry
}{entries: make(map[string]pluginVerificationCacheEntry)}

// verifyPluginSignature verifies dir and binds the signed identity to the
// manifest. A signature is only valid when the signed plugin_id/plugin_version
// match plugin.json and, when expectedID is set, the id the UI displays.
func verifyPluginSignature(dir string, manifest *PluginManifest, expectedID string) pluginsign.Result {
	fingerprint, err := pluginVerificationFingerprint(dir)
	if err != nil {
		return pluginsign.Result{Status: pluginsign.StatusInvalid}
	}

	pluginVerificationCache.Lock()
	entry, ok := pluginVerificationCache.entries[dir]
	pluginVerificationCache.Unlock()
	result := entry.result
	if !ok || entry.fingerprint != fingerprint {
		result = pluginsign.VerifyDir(dir, pluginOfficialKeys)
		pluginVerificationCache.Lock()
		pluginVerificationCache.entries[dir] = pluginVerificationCacheEntry{
			fingerprint: fingerprint,
			result:      result,
		}
		pluginVerificationCache.Unlock()
	}

	if result.Status == pluginsign.StatusValid && !signatureIdentityMatches(result, manifest, expectedID) {
		result.Status = pluginsign.StatusInvalid
	}
	return result
}

// signatureIdentityMatches reports whether a valid signature belongs to the
// manifest (and directory id) it was loaded from.
func signatureIdentityMatches(result pluginsign.Result, manifest *PluginManifest, expectedID string) bool {
	if result.Status != pluginsign.StatusValid {
		return false
	}
	if expectedID != "" && result.PluginID != expectedID {
		return false
	}
	if manifest.ID != "" && result.PluginID != manifest.ID {
		return false
	}
	return result.PluginVersion == manifest.Version
}

// invalidatePluginVerification drops a cached result after an install,
// replacement or uninstall.
func invalidatePluginVerification(dir string) {
	pluginVerificationCache.Lock()
	delete(pluginVerificationCache.entries, dir)
	pluginVerificationCache.Unlock()
}

// pluginVerificationFingerprint walks the package metadata (not its contents)
// so an in-place edit invalidates the cache without paying for a full hash.
func pluginVerificationFingerprint(dir string) (string, error) {
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", err
	}

	var b strings.Builder
	b.WriteString(resolved)
	b.WriteByte('\n')
	writePluginKeyFingerprint(&b)
	err = filepath.WalkDir(resolved, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(resolved, path)
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		fmt.Fprintf(
			&b,
			"%s|%d|%d|%s\n",
			filepath.ToSlash(rel),
			info.Size(),
			info.ModTime().UnixNano(),
			info.Mode().Type(),
		)
		return nil
	})
	if err != nil {
		return "", err
	}
	return b.String(), nil
}

// writePluginKeyFingerprint includes the trusted key set so tests and future
// key rotations never reuse a result from different keys.
func writePluginKeyFingerprint(b *strings.Builder) {
	ids := make([]string, 0, len(pluginOfficialKeys))
	for id := range pluginOfficialKeys {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		fmt.Fprintf(b, "%s=%x;", id, []byte(pluginOfficialKeys[id]))
	}
	b.WriteByte('\n')
}
