// Package pluginsign verifies the official signature carried by plugin
// packages. Official packages contain a root signature.json whose Ed25519
// signature covers every regular plugin file.
package pluginsign

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"golang.org/x/text/unicode/norm"
)

const (
	// SignatureFile is the reserved root-level signature filename.
	SignatureFile = "signature.json"
	// SignatureSchema is the supported signature document schema.
	SignatureSchema = 1
	// SignatureAlgorithm is the only supported signing algorithm.
	SignatureAlgorithm = "ed25519"
	// payloadPrefix domain-separates plugin signatures from other Ed25519 uses.
	payloadPrefix = "uiautodev-plugin-signature-v1"
)

// Status is the verification result for a plugin directory.
type Status string

const (
	// StatusUnsigned means the package has no signature.json and is third-party.
	StatusUnsigned Status = "unsigned"
	// StatusValid means the signature matches the package contents.
	StatusValid Status = "valid"
	// StatusInvalid means the signature exists but does not match.
	StatusInvalid Status = "invalid"
	// StatusUnknownKey means the package was signed by a key this client does
	// not trust.
	StatusUnknownKey Status = "unknown_key"
)

// Result describes a verification outcome. PluginID and PluginVersion come
// from the signed document so callers can bind the signature to the installed
// manifest identity.
type Result struct {
	Status        Status
	KeyID         string
	PluginID      string
	PluginVersion string
}

type signatureDocument struct {
	Schema        int               `json:"schema"`
	Algorithm     string            `json:"algorithm"`
	KeyID         string            `json:"key_id"`
	PluginID      string            `json:"plugin_id"`
	PluginVersion string            `json:"plugin_version"`
	SignedAt      string            `json:"signed_at"`
	Files         map[string]string `json:"files"`
	Signature     string            `json:"signature"`
}

// VerifyDir checks the signature in dir against keys. Missing signatures are
// reported as unsigned; a present but unverifiable signature never counts as
// official.
func VerifyDir(dir string, keys map[string]ed25519.PublicKey) Result {
	// resolveEntryDir keeps the symlink path as the plugin identity, but the
	// signature and contents live in the target. WalkDir does not follow a
	// symlinked root, so resolve it only for verification.
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return Result{Status: StatusUnsigned}
		}
		return Result{Status: StatusInvalid}
	}

	raw, err := os.ReadFile(filepath.Join(resolved, SignatureFile))
	if err != nil {
		if os.IsNotExist(err) {
			return Result{Status: StatusUnsigned}
		}
		return Result{Status: StatusInvalid}
	}

	var document signatureDocument
	if err := json.Unmarshal(raw, &document); err != nil {
		return Result{Status: StatusInvalid}
	}
	identity := Result{
		KeyID:         document.KeyID,
		PluginID:      document.PluginID,
		PluginVersion: document.PluginVersion,
	}
	if document.Schema != SignatureSchema || document.Algorithm != SignatureAlgorithm {
		identity.Status = StatusInvalid
		return identity
	}
	if len(document.Files) == 0 {
		identity.Status = StatusInvalid
		return identity
	}

	key, ok := keys[document.KeyID]
	if !ok {
		identity.Status = StatusUnknownKey
		return identity
	}
	signature, err := base64.StdEncoding.DecodeString(document.Signature)
	if err != nil {
		identity.Status = StatusInvalid
		return identity
	}
	payload := canonicalPayload(
		document.PluginID,
		document.PluginVersion,
		document.KeyID,
		document.SignedAt,
		document.Files,
	)
	if !ed25519.Verify(key, payload, signature) {
		identity.Status = StatusInvalid
		return identity
	}

	actual, err := fileDigests(resolved)
	if err != nil {
		identity.Status = StatusInvalid
		return identity
	}
	if !sameDigests(actual, document.Files) {
		identity.Status = StatusInvalid
		return identity
	}
	identity.Status = StatusValid
	return identity
}

// SignDir adds signature.json to dir. It exists for tests and local tooling;
// the official market server performs production signing.
func SignDir(
	dir, pluginID, pluginVersion, keyID, signedAt string,
	privateKey ed25519.PrivateKey,
) error {
	digests, err := fileDigests(dir)
	if err != nil {
		return err
	}
	payload := canonicalPayload(pluginID, pluginVersion, keyID, signedAt, digests)
	signature := ed25519.Sign(privateKey, payload)
	document := signatureDocument{
		Schema:        SignatureSchema,
		Algorithm:     SignatureAlgorithm,
		KeyID:         keyID,
		PluginID:      pluginID,
		PluginVersion: pluginVersion,
		SignedAt:      signedAt,
		Files:         digests,
		Signature:     base64.StdEncoding.EncodeToString(signature),
	}
	raw, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return os.WriteFile(filepath.Join(dir, SignatureFile), raw, 0o644)
}

func canonicalPayload(
	pluginID, pluginVersion, keyID, signedAt string,
	files map[string]string,
) []byte {
	paths := make([]string, 0, len(files))
	for path := range files {
		paths = append(paths, path)
	}
	sort.Strings(paths)

	var b strings.Builder
	b.WriteString(payloadPrefix)
	b.WriteByte('\n')
	fmt.Fprintf(&b, "id=%s\n", pluginID)
	fmt.Fprintf(&b, "version=%s\n", pluginVersion)
	fmt.Fprintf(&b, "key_id=%s\n", keyID)
	fmt.Fprintf(&b, "signed_at=%s\n", signedAt)
	b.WriteString("files:\n")
	for _, path := range paths {
		fmt.Fprintf(&b, "%s  %s\n", files[path], path)
	}
	return []byte(b.String())
}

func fileDigests(root string) (map[string]string, error) {
	digests := make(map[string]string)
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == root {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = norm.NFC.String(filepath.ToSlash(rel))
		if strings.ContainsAny(rel, "\r\n\x00") {
			return fmt.Errorf("invalid file path in plugin: %q", rel)
		}
		if entry.IsDir() {
			if ignoredDir(rel) {
				return fs.SkipDir
			}
			return nil
		}
		if ignoredFile(rel) {
			return nil
		}
		if !entry.Type().IsRegular() {
			return fmt.Errorf("non-regular file in plugin: %s", rel)
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(content)
		digests[rel] = hex.EncodeToString(sum[:])
		return nil
	})
	return digests, err
}

func ignoredDir(rel string) bool {
	for _, part := range strings.Split(rel, "/") {
		if part == "__MACOSX" {
			return true
		}
	}
	return false
}

func ignoredFile(rel string) bool {
	if rel == SignatureFile {
		return true
	}
	base := filepath.Base(rel)
	switch base {
	case ".DS_Store", "Thumbs.db", "desktop.ini":
		return true
	default:
		return false
	}
}

func sameDigests(actual, declared map[string]string) bool {
	if len(actual) != len(declared) {
		return false
	}
	for path, digest := range declared {
		if actual[path] != digest {
			return false
		}
	}
	return true
}
