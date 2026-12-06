package webserver

import (
	"archive/zip"
	"crypto/ed25519"
	"crypto/rand"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/uiautodev/uiautodev/internal/pluginsign"
)

func useTestSigningKey(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	old := pluginOfficialKeys
	pluginOfficialKeys = map[string]ed25519.PublicKey{"test-key": pub}
	t.Cleanup(func() { pluginOfficialKeys = old })
	return priv
}

func writeSignedPluginFiles(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "test-plugin")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	for name, content := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
	}
	return dir
}

func signTestPlugin(t *testing.T, dir string, priv ed25519.PrivateKey) {
	t.Helper()
	require.NoError(t, pluginsign.SignDir(
		dir, "test-plugin", "1.0.0", "test-key", "2026-12-06T00:00:00Z", priv,
	))
}

func zipTestDir(t *testing.T, dir, zipPath string) {
	t.Helper()
	out, err := os.Create(zipPath)
	require.NoError(t, err)
	defer out.Close()
	writer := zip.NewWriter(out)
	err = filepath.WalkDir(dir, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		header, err := zip.FileInfoHeader(info)
		if err != nil {
			return err
		}
		header.Name = filepath.ToSlash(rel)
		header.Method = zip.Deflate
		dest, err := writer.CreateHeader(header)
		if err != nil {
			return err
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer in.Close()
		_, err = io.Copy(dest, in)
		return err
	})
	require.NoError(t, err)
	require.NoError(t, writer.Close())
}

func TestPluginInstallSource(t *testing.T) {
	tests := []struct {
		name     string
		plugin   PluginInfo
		record   PluginRecord
		has      bool
		expected string
	}{
		{"builtin", PluginInfo{Builtin: true}, PluginRecord{}, false, pluginSourceBuiltin},
		{"market", PluginInfo{}, PluginRecord{Source: "https://get.uiauto.dev"}, true, pluginSourceMarket},
		{"upload", PluginInfo{}, PluginRecord{Source: "upload"}, true, pluginSourceUser},
		{"copied", PluginInfo{}, PluginRecord{}, false, pluginSourceUser},
		{"empty record", PluginInfo{}, PluginRecord{}, true, pluginSourceUser},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assert.Equal(t, test.expected, pluginInstallSource(test.plugin, test.record, test.has))
		})
	}
}

func TestLoadPluginSetsSignatureStatus(t *testing.T) {
	priv := useTestSigningKey(t)
	dir := writeSignedPluginFiles(t, map[string]string{
		"plugin.json": `{"id":"test-plugin","name":"Test","version":"1.0.0"}`,
		"index.html":  "<html>ok</html>",
	})
	signTestPlugin(t, dir, priv)

	manager := &PluginManager{plugins: make(map[string]*PluginInfo)}
	_, err := manager.loadPlugin(dir)
	require.NoError(t, err)

	plugin, ok := manager.GetPlugin(filepath.Base(dir))
	require.True(t, ok)
	assert.Equal(t, string(pluginsign.StatusValid), plugin.Signature)
	assert.Equal(t, "test-key", plugin.KeyID)
}

func TestLoadPluginMarksUnsigned(t *testing.T) {
	useTestSigningKey(t)
	dir := writeSignedPluginFiles(t, map[string]string{
		"plugin.json": `{"id":"test-plugin","name":"Test","version":"1.0.0"}`,
	})

	manager := &PluginManager{plugins: make(map[string]*PluginInfo)}
	_, err := manager.loadPlugin(dir)
	require.NoError(t, err)

	plugin, ok := manager.GetPlugin(filepath.Base(dir))
	require.True(t, ok)
	assert.Equal(t, string(pluginsign.StatusUnsigned), plugin.Signature)
}

func TestVerifyInstalledPluginRejectsTamperedSignature(t *testing.T) {
	priv := useTestSigningKey(t)
	dir := writeSignedPluginFiles(t, map[string]string{
		"plugin.json": `{"id":"test-plugin","version":"1.0.0"}`,
		"index.html":  "ok",
	})
	signTestPlugin(t, dir, priv)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "index.html"), []byte("tampered"), 0o644))

	assert.Error(t, verifyInstalledPlugin(dir, "test-plugin"))
}

func TestVerifyInstalledPluginRejectsIdentityMismatch(t *testing.T) {
	priv := useTestSigningKey(t)
	dir := writeSignedPluginFiles(t, map[string]string{
		"plugin.json": `{"id":"other-plugin","version":"1.0.0"}`,
		"index.html":  "ok",
	})
	signTestPlugin(t, dir, priv)

	assert.Error(t, verifyInstalledPlugin(dir, "other-plugin"))
}

func TestLoadPluginRejectsRenamedOfficialPlugin(t *testing.T) {
	priv := useTestSigningKey(t)
	dir := writeSignedPluginFiles(t, map[string]string{
		"plugin.json": `{"id":"test-plugin","name":"Test","version":"1.0.0"}`,
		"index.html":  "ok",
	})
	signTestPlugin(t, dir, priv)

	renamed := filepath.Join(filepath.Dir(dir), "renamed-plugin")
	require.NoError(t, os.Rename(dir, renamed))

	manager := &PluginManager{plugins: make(map[string]*PluginInfo)}
	_, err := manager.loadPlugin(renamed)
	require.NoError(t, err)

	plugin, ok := manager.GetPlugin("renamed-plugin")
	require.True(t, ok)
	assert.Equal(t, string(pluginsign.StatusInvalid), plugin.Signature)
}

func TestLoadPluginRejectsVersionMismatch(t *testing.T) {
	priv := useTestSigningKey(t)
	dir := writeSignedPluginFiles(t, map[string]string{
		"plugin.json": `{"id":"test-plugin","name":"Test","version":"2.0.0"}`,
		"index.html":  "ok",
	})
	signTestPlugin(t, dir, priv)

	manager := &PluginManager{plugins: make(map[string]*PluginInfo)}
	_, err := manager.loadPlugin(dir)
	require.NoError(t, err)

	plugin, ok := manager.GetPlugin("test-plugin")
	require.True(t, ok)
	assert.Equal(t, string(pluginsign.StatusInvalid), plugin.Signature)
}

func TestLoadPluginAcceptsSymlinkedOfficialDir(t *testing.T) {
	priv := useTestSigningKey(t)
	dir := writeSignedPluginFiles(t, map[string]string{
		"plugin.json": `{"id":"test-plugin","name":"Test","version":"1.0.0"}`,
		"index.html":  "ok",
	})
	signTestPlugin(t, dir, priv)

	pluginsDir := t.TempDir()
	link := filepath.Join(pluginsDir, "test-plugin")
	if err := os.Symlink(dir, link); err != nil {
		t.Skipf("symlink not supported on this platform/filesystem: %v", err)
	}

	manager := &PluginManager{plugins: make(map[string]*PluginInfo)}
	_, err := manager.loadPlugin(link)
	require.NoError(t, err)

	plugin, ok := manager.GetPlugin("test-plugin")
	require.True(t, ok)
	assert.Equal(t, string(pluginsign.StatusValid), plugin.Signature)
	assert.Equal(t, link, plugin.Dir, "the symlink path stays the plugin identity")
}

func TestExtractPluginZipRejectsInvalidSignature(t *testing.T) {
	priv := useTestSigningKey(t)
	dir := writeSignedPluginFiles(t, map[string]string{
		"plugin.json": `{"id":"test-plugin","name":"Test","version":"1.0.0"}`,
		"index.html":  "ok",
	})
	signTestPlugin(t, dir, priv)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "index.html"), []byte("tampered"), 0o644))

	zipPath := filepath.Join(t.TempDir(), "plugin.zip")
	zipTestDir(t, dir, zipPath)
	userDir := t.TempDir()

	_, _, err := extractPluginZip(zipPath, userDir)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid plugin signature")
	assert.NoDirExists(t, filepath.Join(userDir, "test-plugin"))
}
