package pluginsign

import (
	"crypto/ed25519"
	"crypto/rand"
	"os"
	"path/filepath"
	"testing"
)

func newKey(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	return pub, priv
}

func writePlugin(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	return dir
}

func signPlugin(t *testing.T, dir string, priv ed25519.PrivateKey) {
	t.Helper()
	if err := SignDir(dir, "com.example.foo", "1.0.0", "test-key", "2026-12-06T00:00:00Z", priv); err != nil {
		t.Fatalf("sign: %v", err)
	}
}

func TestVerifyUnsigned(t *testing.T) {
	dir := writePlugin(t, map[string]string{"plugin.json": `{"id":"com.example.foo"}`})
	got := VerifyDir(dir, nil)
	if got.Status != StatusUnsigned {
		t.Fatalf("status = %s, want %s", got.Status, StatusUnsigned)
	}
}

func TestVerifyValid(t *testing.T) {
	pub, priv := newKey(t)
	dir := writePlugin(t, map[string]string{
		"plugin.json":   `{"id":"com.example.foo","version":"1.0.0"}`,
		"index.html":    "<html>ok</html>",
		"assets/app.js": "console.log('ok')",
	})
	signPlugin(t, dir, priv)

	got := VerifyDir(dir, map[string]ed25519.PublicKey{"test-key": pub})
	if got.Status != StatusValid {
		t.Fatalf("status = %s, want %s", got.Status, StatusValid)
	}
	if got.KeyID != "test-key" {
		t.Fatalf("key id = %s", got.KeyID)
	}
}

func TestVerifyInvalidAfterTamper(t *testing.T) {
	pub, priv := newKey(t)
	dir := writePlugin(t, map[string]string{"plugin.json": `{}`, "index.html": "ok"})
	signPlugin(t, dir, priv)

	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("tampered"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := VerifyDir(dir, map[string]ed25519.PublicKey{"test-key": pub})
	if got.Status != StatusInvalid {
		t.Fatalf("status = %s, want %s", got.Status, StatusInvalid)
	}
}

func TestVerifyRejectsExtraFile(t *testing.T) {
	pub, priv := newKey(t)
	dir := writePlugin(t, map[string]string{"plugin.json": `{}`})
	signPlugin(t, dir, priv)

	if err := os.WriteFile(filepath.Join(dir, "evil.js"), []byte("alert(1)"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := VerifyDir(dir, map[string]ed25519.PublicKey{"test-key": pub})
	if got.Status != StatusInvalid {
		t.Fatalf("status = %s, want %s", got.Status, StatusInvalid)
	}
}

func TestVerifyRejectsMissingFile(t *testing.T) {
	pub, priv := newKey(t)
	dir := writePlugin(t, map[string]string{"plugin.json": `{}`, "index.html": "ok"})
	signPlugin(t, dir, priv)

	if err := os.Remove(filepath.Join(dir, "index.html")); err != nil {
		t.Fatal(err)
	}
	got := VerifyDir(dir, map[string]ed25519.PublicKey{"test-key": pub})
	if got.Status != StatusInvalid {
		t.Fatalf("status = %s, want %s", got.Status, StatusInvalid)
	}
}

func TestVerifyUnknownKey(t *testing.T) {
	_, priv := newKey(t)
	dir := writePlugin(t, map[string]string{"plugin.json": `{}`})
	signPlugin(t, dir, priv)

	got := VerifyDir(dir, map[string]ed25519.PublicKey{})
	if got.Status != StatusUnknownKey {
		t.Fatalf("status = %s, want %s", got.Status, StatusUnknownKey)
	}
}

func TestVerifyWrongKey(t *testing.T) {
	pub, priv := newKey(t)
	dir := writePlugin(t, map[string]string{"plugin.json": `{}`})
	signPlugin(t, dir, priv)

	other, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	got := VerifyDir(dir, map[string]ed25519.PublicKey{"test-key": other})
	if got.Status != StatusInvalid {
		t.Fatalf("status = %s, want %s (pub %x)", got.Status, StatusInvalid, pub)
	}
}

func TestVerifySymlinkDir(t *testing.T) {
	pub, priv := newKey(t)
	root := t.TempDir()
	dir := filepath.Join(root, "real-plugin")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "plugin.json"), []byte(`{"id":"com.example.foo","version":"1.0.0"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	signPlugin(t, dir, priv)

	link := filepath.Join(root, "linked-plugin")
	if err := os.Symlink(dir, link); err != nil {
		t.Skipf("symlink not supported on this platform/filesystem: %v", err)
	}

	got := VerifyDir(link, map[string]ed25519.PublicKey{"test-key": pub})
	if got.Status != StatusValid {
		t.Fatalf("status = %s, want %s", got.Status, StatusValid)
	}
	if got.PluginID != "com.example.foo" || got.PluginVersion != "1.0.0" {
		t.Fatalf("identity = %s %s", got.PluginID, got.PluginVersion)
	}
}

func TestVerifyIgnoresOSMetadata(t *testing.T) {
	pub, priv := newKey(t)
	dir := writePlugin(t, map[string]string{
		"plugin.json":       `{}`,
		"index.html":        "ok",
		".DS_Store":         "junk",
		"__MACOSX/._x.html": "junk",
	})
	signPlugin(t, dir, priv)

	got := VerifyDir(dir, map[string]ed25519.PublicKey{"test-key": pub})
	if got.Status != StatusValid {
		t.Fatalf("status = %s, want %s", got.Status, StatusValid)
	}
}
