package update

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBuildManifestHashesAssets(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644))
	}
	write("UiautodevDesktop-mac-1.2.3.dmg", "mac")
	write("UiautodevDesktop-windows-1.2.3.zip", "windows")
	write("release.json", "{}")
	write("SHA256SUMS", "ignored")
	write(".DS_Store", "ignored")
	write("1.2.3", "")

	manifest, err := BuildManifest(dir, "v1.2.3", "", "notes", "https://example.com/release", "2026-01-01T00:00:00Z")
	require.NoError(t, err)
	assert.Equal(t, "1.2.3", manifest.Version)
	assert.Equal(t, "1.2.3", manifest.Tag)
	assert.Equal(t, "notes", manifest.Notes)
	assert.Len(t, manifest.Assets, 2)

	byName := map[string]Asset{}
	for _, asset := range manifest.Assets {
		byName[asset.Name] = asset
	}
	mac := byName["UiautodevDesktop-mac-1.2.3.dmg"]
	sum := sha256.Sum256([]byte("mac"))
	assert.Equal(t, hex.EncodeToString(sum[:]), mac.SHA256)
	assert.Equal(t, int64(3), mac.Size)
	assert.Contains(t, byName, "UiautodevDesktop-windows-1.2.3.zip")
}

func TestBuildManifestRequiresAssets(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "release.json"), []byte("{}"), 0o644))
	_, err := BuildManifest(dir, "1.2.3", "", "", "", "")
	require.Error(t, err)
}

func TestCleanHistory(t *testing.T) {
	history := []Release{
		{Version: "v1.2.2", Notes: "previous"},
		{Version: " 1.2.3 ", Notes: "current"},
		{Version: "", Notes: "missing version"},
		{Version: "1.2.1", Notes: "   "},
	}
	cleaned := CleanHistory(history, "1.2.3")
	require.Len(t, cleaned, 1)
	assert.Equal(t, "1.2.2", cleaned[0].Version)
	assert.Equal(t, "previous", cleaned[0].Notes)
}

func TestCleanHistoryCapsEntriesNewestFirst(t *testing.T) {
	history := make([]Release, 0, maxHistoryEntries+20)
	for i := 0; i < maxHistoryEntries+20; i++ {
		history = append(history, Release{
			Version: fmt.Sprintf("1.0.%d", i),
			Notes:   fmt.Sprintf("notes %d", i),
		})
	}
	cleaned := CleanHistory(history, "")
	require.Len(t, cleaned, maxHistoryEntries)
	assert.Equal(t, fmt.Sprintf("1.0.%d", maxHistoryEntries+19), cleaned[0].Version)
	assert.Equal(t, fmt.Sprintf("1.0.%d", 20), cleaned[len(cleaned)-1].Version)
}

func TestCleanHistoryCapsSerializedBytes(t *testing.T) {
	notes := strings.Repeat("a", maxHistoryBytes/2+100)
	cleaned := CleanHistory([]Release{
		{Version: "1.0.0", Notes: notes},
		{Version: "2.0.0", Notes: notes},
	}, "")
	require.Len(t, cleaned, 1)
	assert.Equal(t, "2.0.0", cleaned[0].Version)
	encoded, err := json.Marshal(cleaned)
	require.NoError(t, err)
	assert.LessOrEqual(t, len(encoded), maxHistoryBytes)
}

func TestReadManifest(t *testing.T) {
	path := filepath.Join(t.TempDir(), "release.json")
	manifest := Manifest{Version: "1.2.3", Assets: []Asset{{Name: "app.dmg", Size: 1, SHA256: "abc"}}}
	require.NoError(t, WriteManifest(path, manifest))

	read, err := ReadManifest(path)
	require.NoError(t, err)
	assert.Equal(t, manifest, read)

	_, err = ReadManifest(filepath.Join(t.TempDir(), "missing.json"))
	require.Error(t, err)

	bad := filepath.Join(t.TempDir(), "bad.json")
	require.NoError(t, os.WriteFile(bad, []byte("{"), 0o644))
	_, err = ReadManifest(bad)
	require.Error(t, err)
}

func TestWriteManifest(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "release.json")
	manifest := Manifest{Version: "1.2.3", Assets: []Asset{{Name: "app.dmg", Size: 1, SHA256: "abc"}}}
	require.NoError(t, WriteManifest(path, manifest))

	data, err := os.ReadFile(path)
	require.NoError(t, err)
	var decoded Manifest
	require.NoError(t, json.Unmarshal(data, &decoded))
	assert.Equal(t, manifest, decoded)
}
