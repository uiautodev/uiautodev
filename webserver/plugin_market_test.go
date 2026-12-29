package webserver

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIsLoopbackHost(t *testing.T) {
	cases := map[string]bool{
		"localhost":   true,
		"LOCALHOST":   true,
		"127.0.0.1":   true,
		"::1":         true,
		"10.0.0.1":    false,
		"example.com": false,
		"":            false,
	}
	for host, want := range cases {
		assert.Equal(t, want, isLoopbackHost(host), "host %q", host)
	}
}

func TestValidateMarketSourceURL(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		want    string
		wantErr bool
	}{
		{"empty resets default", "", "", false},
		{"default url", defaultPluginMarketURL, defaultPluginMarketURL, false},
		{"default url trailing slash", defaultPluginMarketURL + "/", defaultPluginMarketURL, false},
		{"custom https", "https://example.com", "https://example.com", false},
		{"custom https trailing slash", "https://example.com/", "https://example.com", false},
		{"custom http rejected", "http://example.com", "", true},
		{"loopback http", "http://localhost:8080", "http://localhost:8080", false},
		{"loopback ip", "http://127.0.0.1:1234", "http://127.0.0.1:1234", false},
		{"bad scheme", "ftp://example.com", "", true},
		{"missing host", "not a url", "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := validateMarketSourceURL(tt.raw)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestResolveMarketSource(t *testing.T) {
	_, _ = setupMarketTest(t)

	source, err := resolveMarketSource()
	assert.NoError(t, err)
	assert.Equal(t, defaultPluginMarketURL, source)

	require.NoError(t, setMarketSource("https://mirror.example.com"))
	source, err = resolveMarketSource()
	assert.NoError(t, err)
	assert.Equal(t, "https://mirror.example.com", source)
}

func TestPreserveMarketAuthOnRedirect(t *testing.T) {
	orig, err := http.NewRequest(http.MethodGet, "https://get.uiauto.dev/api/auth/me", nil)
	require.NoError(t, err)
	orig.Header.Set("Authorization", "Bearer uat_test")

	target, err := http.NewRequest(
		http.MethodGet, "https://download.devsleep.com/api/auth/me", nil,
	)
	require.NoError(t, err)
	require.NoError(t, preserveMarketAuth(target, []*http.Request{orig}))
	assert.Equal(t, "Bearer uat_test", target.Header.Get("Authorization"))

	// *.uiauto.dev controls its redirects, so changing the destination domain
	// later must keep working without updating the client.
	other, err := http.NewRequest(http.MethodGet, "https://next.example.com/api/auth/me", nil)
	require.NoError(t, err)
	require.NoError(t, preserveMarketAuth(other, []*http.Request{orig}))
	assert.Equal(t, "Bearer uat_test", other.Header.Get("Authorization"))

	// Redirects started from an untrusted origin never get the credential.
	customOrig, err := http.NewRequest(http.MethodGet, "https://mirror.example.com/api", nil)
	require.NoError(t, err)
	customOrig.Header.Set("Authorization", "Bearer custom")
	customTarget, err := http.NewRequest(http.MethodGet, "https://other.example.com/api", nil)
	require.NoError(t, err)
	require.NoError(t, preserveMarketAuth(customTarget, []*http.Request{customOrig}))
	assert.Empty(t, customTarget.Header.Get("Authorization"))
}

func TestIsOfficialMarketHost(t *testing.T) {
	parse := func(raw string) *url.URL {
		u, err := url.Parse(raw)
		require.NoError(t, err)
		return u
	}
	assert.True(t, isOfficialMarketHost(parse("https://uiauto.dev")))
	assert.True(t, isOfficialMarketHost(parse("https://get.uiauto.dev")))
	assert.True(t, isOfficialMarketHost(parse("https://download.uiauto.dev")))
	assert.False(t, isOfficialMarketHost(parse("http://get.uiauto.dev")))
	assert.False(t, isOfficialMarketHost(parse("https://download.devsleep.com")))
	assert.False(t, isOfficialMarketHost(parse("https://notuiauto.dev")))
}

func TestMergeMarketItems(t *testing.T) {
	_, pluginDir := setupMarketTest(t)

	id := "com.example.merge"
	require.NoError(t, os.MkdirAll(filepath.Join(pluginDir, id), 0755))
	require.NoError(t, os.WriteFile(
		filepath.Join(pluginDir, id, "plugin.json"),
		[]byte(`{"id":"`+id+`","name":"Merge","version":"1.0.0"}`),
		0644,
	))
	pm := GetPluginManager()
	pm.LoadAll(getPluginDirs())
	require.NoError(t, recordPluginInstall(id, PluginRecord{Version: "1.0.0", Source: defaultPluginMarketURL}))

	items := mergeMarketItems([]PluginSummary{{ID: id, LatestVersion: "1.2.0"}})
	require.Len(t, items, 1)
	assert.True(t, items[0].Installed)
	assert.Equal(t, "1.0.0", items[0].InstalledVersion)
	assert.True(t, items[0].UpdateAvailable)

	// Unknown plugin is not installed.
	items = mergeMarketItems([]PluginSummary{{ID: "com.example.absent", LatestVersion: "1.0.0"}})
	require.Len(t, items, 1)
	assert.False(t, items[0].Installed)
	assert.False(t, items[0].UpdateAvailable)
}

func TestIsNewerVersion(t *testing.T) {
	assert.True(t, isNewerVersion("1.2.0", "1.0.0"))
	assert.False(t, isNewerVersion("1.0.0", "1.0.0"))
	assert.False(t, isNewerVersion("1.0.0", "1.2.0"))
	assert.False(t, isNewerVersion("", "1.0.0"))
	assert.False(t, isNewerVersion("1.0.0", ""))
}

func TestMarketListHandlerAlwaysFetches(t *testing.T) {
	_, _ = setupMarketTest(t)

	reg := newFakeRegistry(t,
		[]PluginSummary{{ID: "com.example.foo", Name: "Foo", LatestVersion: "1.0.0"}},
		nil, nil,
	)
	require.NoError(t, setMarketSource(reg.URL))
	handler := marketListHandler()

	rec := callMarketHandler(t, handler, http.MethodGet, "/api/v1/market/plugins", nil)
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "com.example.foo")
	assert.Equal(t, 1, reg.listCalls)

	// No local cache: every request hits the registry.
	callMarketHandler(t, handler, http.MethodGet, "/api/v1/market/plugins", nil)
	assert.Equal(t, 2, reg.listCalls)
}

func TestLoadAllIgnoresDotDirs(t *testing.T) {
	dir := t.TempDir()
	writeTestPlugin(t, filepath.Join(dir, "foo"), "foo", "1.0.0")
	// Install backups are dot-prefixed and must not be loaded as plugins.
	writeTestPlugin(t, filepath.Join(dir, ".foo.bak-123"), "foo", "1.0.0")

	pm := &PluginManager{plugins: make(map[string]*PluginInfo), state: make(map[string]bool)}
	pm.LoadAll([]string{dir})

	plugins := pm.List()
	require.Len(t, plugins, 1)
	assert.Equal(t, "foo", plugins[0].ID)
}

func TestUninstallClearsPluginRecord(t *testing.T) {
	_, pluginDir := setupMarketTest(t)

	id := "com.example.gone"
	require.NoError(t, os.MkdirAll(filepath.Join(pluginDir, id), 0755))
	require.NoError(t, os.WriteFile(filepath.Join(pluginDir, id, "plugin.json"),
		[]byte(`{"id":"`+id+`","name":"Gone","version":"1.0.0"}`), 0644))
	require.NoError(t, recordPluginInstall(id, PluginRecord{Version: "1.0.0", Source: defaultPluginMarketURL}))

	rec := callMarketHandler(t, pluginUninstallHandler, http.MethodDelete, "/api/v1/plugins/"+id, nil)
	require.Equal(t, http.StatusOK, rec.Code)

	records, err := getPluginRecords()
	require.NoError(t, err)
	_, ok := records[id]
	assert.False(t, ok, "plugin record should be removed on uninstall")
}

func TestMarketInstallHandler(t *testing.T) {
	_, pluginDir := setupMarketTest(t)

	id := "com.example.foo"
	zipBytes := buildZipBytes(t, map[string]string{
		"plugin.json": `{"id":"` + id + `","name":"Foo","version":"1.0.0"}`,
		"index.html":  "<html></html>",
	})
	sum := sha256.Sum256(zipBytes)

	reg := newFakeRegistry(t,
		nil,
		map[string]PluginVersion{id: {
			Version:     "1.0.0",
			Sha256:      hex.EncodeToString(sum[:]),
			DownloadURL: "/zips/" + id + ".zip",
		}},
		map[string][]byte{id: zipBytes},
	)
	require.NoError(t, setMarketSource(reg.URL))

	handler := marketInstallHandler()
	rec := callMarketHandler(t, handler, http.MethodPost, "/api/v1/market/plugins/"+id+"/install",
		strings.NewReader(`{"version":"1.0.0"}`))

	assert.Equal(t, http.StatusCreated, rec.Code)
	assert.Equal(t, "/api/v1/plugins/"+id, rec.Header().Get("Location"))
	assert.FileExists(t, filepath.Join(pluginDir, id, "plugin.json"))
	assert.FileExists(t, filepath.Join(pluginDir, id, "index.html"))

	var data map[string]any
	require.NoError(t, json.Unmarshal(envelopeData(t, rec), &data))
	assert.Equal(t, id, data["id"])
	assert.Equal(t, "Foo", data["name"])
	assert.Equal(t, "1.0.0", data["version"])
	assert.Equal(t, false, data["official"])

	records, err := getPluginRecords()
	require.NoError(t, err)
	assert.Equal(t, "1.0.0", records[id].Version)
	assert.Equal(t, reg.URL, records[id].Source)

	// Re-installing the same version is a no-op and returns 200.
	rec = callMarketHandler(t, handler, http.MethodPost, "/api/v1/market/plugins/"+id+"/install", nil)
	assert.Equal(t, http.StatusOK, rec.Code)
	require.NoError(t, json.Unmarshal(envelopeData(t, rec), &data))
	assert.Equal(t, false, data["official"])
}

func TestMarketInstallReturnsLocalOfficialStatus(t *testing.T) {
	_, pluginDir := setupMarketTest(t)
	priv := useTestSigningKey(t)

	id := "test-plugin"
	dir := writeSignedPluginFiles(t, map[string]string{
		"plugin.json": `{"id":"` + id + `","name":"Signed","version":"1.0.0"}`,
		"index.html":  "<html></html>",
	})
	signTestPlugin(t, dir, priv)

	zipPath := filepath.Join(t.TempDir(), "signed.zip")
	zipTestDir(t, dir, zipPath)
	zipBytes, err := os.ReadFile(zipPath)
	require.NoError(t, err)
	sum := sha256.Sum256(zipBytes)

	reg := newFakeRegistry(t, nil,
		map[string]PluginVersion{id: {
			Version:     "1.0.0",
			Sha256:      hex.EncodeToString(sum[:]),
			DownloadURL: "/zips/" + id + ".zip",
			Official:    true,
		}},
		map[string][]byte{id: zipBytes},
	)
	require.NoError(t, setMarketSource(reg.URL))

	rec := callMarketHandler(t, marketInstallHandler(), http.MethodPost,
		"/api/v1/market/plugins/"+id+"/install", nil)
	require.Equal(t, http.StatusCreated, rec.Code)

	var data map[string]any
	require.NoError(t, json.Unmarshal(envelopeData(t, rec), &data))
	assert.Equal(t, true, data["official"])
	assert.Equal(t, "Signed", data["name"])
	assert.FileExists(t, filepath.Join(pluginDir, id, "signature.json"))
}

func TestMarketInstallChecksumMismatchKeepsOldVersion(t *testing.T) {
	_, pluginDir := setupMarketTest(t)

	id := "com.example.old"
	// Pre-existing installation that must survive a failed install.
	target := filepath.Join(pluginDir, id)
	require.NoError(t, os.MkdirAll(target, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(target, "plugin.json"),
		[]byte(`{"id":"`+id+`","name":"Old","version":"0.9.0"}`), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(target, "marker.txt"), []byte("keep"), 0644))

	zipBytes := buildZipBytes(t, map[string]string{
		"plugin.json": `{"id":"` + id + `","name":"New","version":"1.0.0"}`,
	})
	reg := newFakeRegistry(t, nil,
		map[string]PluginVersion{id: {
			Version:     "1.0.0",
			Sha256:      strings.Repeat("0", 64), // wrong checksum
			DownloadURL: "/zips/" + id + ".zip",
		}},
		map[string][]byte{id: zipBytes},
	)
	require.NoError(t, setMarketSource(reg.URL))

	handler := marketInstallHandler()
	rec := callMarketHandler(t, handler, http.MethodPost, "/api/v1/market/plugins/"+id+"/install", nil)

	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.FileExists(t, filepath.Join(target, "marker.txt"), "old version must be preserved")
	manifest, err := readPluginManifest(target)
	require.NoError(t, err)
	assert.Equal(t, "0.9.0", manifest.Version)
}

func TestMarketInstallRejectsInvalidID(t *testing.T) {
	_, _ = setupMarketTest(t)
	handler := marketInstallHandler()

	for _, id := range []string{"Bad_ID", "UPPER", ".", "..", ".hidden"} {
		rec := callMarketHandler(t, handler, http.MethodPost,
			"/api/v1/market/plugins/"+id+"/install", nil)
		assert.Equal(t, http.StatusBadRequest, rec.Code, "id %q", id)
	}
}

func TestMarketInstallRejectsIDMismatch(t *testing.T) {
	_, _ = setupMarketTest(t)

	requested := "com.example.foo"
	zipBytes := buildZipBytes(t, map[string]string{
		"plugin.json": `{"id":"com.example.other","name":"Other","version":"1.0.0"}`,
	})
	sum := sha256.Sum256(zipBytes)
	reg := newFakeRegistry(t, nil,
		map[string]PluginVersion{requested: {
			Version:     "1.0.0",
			Sha256:      hex.EncodeToString(sum[:]),
			DownloadURL: "/zips/" + requested + ".zip",
		}},
		map[string][]byte{requested: zipBytes},
	)
	require.NoError(t, setMarketSource(reg.URL))

	handler := marketInstallHandler()
	rec := callMarketHandler(t, handler, http.MethodPost, "/api/v1/market/plugins/"+requested+"/install", nil)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "id mismatch")
}

func TestCheckMinAppVersion(t *testing.T) {
	tests := []struct {
		name    string
		min     string
		current string
		reject  bool
	}{
		{name: "no minimum", min: "", current: "1.27.0", reject: false},
		{name: "older minimum", min: "1.0.0", current: "1.27.0", reject: false},
		{name: "newer minimum", min: "99.0.0", current: "1.27.0", reject: true},
		{name: "described current ignores commits after the tag", min: "1.27.0", current: "1.27.0-5-gfe513bb", reject: false},
		{name: "dirty current ignores the dirty suffix", min: "1.27.0", current: "1.27.0-dirty", reject: false},
		{name: "newer minimum with described current", min: "99.0.0", current: "1.27.0-5-gfe513bb", reject: true},
		{name: "unknown registry tag skips the check", min: "99.0.0", current: "npm-0.7.0-3-gfe513bb", reject: false},
		{name: "invalid minimum skips the check", min: "not-a-version", current: "1.27.0", reject: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := checkMinAppVersion(tc.min, tc.current)
			if tc.reject {
				require.Error(t, err)
				assert.Contains(t, err.Error(), "requires app version")
				return
			}
			assert.NoError(t, err)
		})
	}
}

func TestMarketInstallRejectsHighMinAppVersion(t *testing.T) {
	_, _ = setupMarketTest(t)

	id := "com.example.future"
	zipBytes := buildZipBytes(t, map[string]string{
		"plugin.json": `{"id":"` + id + `","name":"Future","version":"1.0.0"}`,
	})
	sum := sha256.Sum256(zipBytes)
	reg := newFakeRegistry(t, nil,
		map[string]PluginVersion{id: {
			Version:       "1.0.0",
			Sha256:        hex.EncodeToString(sum[:]),
			MinAppVersion: "999.0.0",
			DownloadURL:   "/zips/" + id + ".zip",
		}},
		map[string][]byte{id: zipBytes},
	)
	require.NoError(t, setMarketSource(reg.URL))

	handler := marketInstallHandler()
	rec := callMarketHandler(t, handler, http.MethodPost, "/api/v1/market/plugins/"+id+"/install", nil)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "requires app version")
}

func TestMarketSourceHandlers(t *testing.T) {
	_, _ = setupMarketTest(t)

	// GET returns the default source.
	rec := callMarketHandler(t, marketSourceGetHandler(), http.MethodGet, "/api/v1/settings/market", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	var info MarketSourceInfo
	require.NoError(t, json.Unmarshal(envelopeData(t, rec), &info))
	assert.Equal(t, defaultPluginMarketURL, info.URL)
	assert.Equal(t, defaultPluginMarketURL, info.DefaultURL)
	assert.False(t, info.IsCustom)

	// PUT a custom https source.
	rec = callMarketHandler(t, marketSourcePutHandler(), http.MethodPut, "/api/v1/settings/market",
		strings.NewReader(`{"url":"https://mirror.example.com"}`))
	require.Equal(t, http.StatusOK, rec.Code)
	require.NoError(t, json.Unmarshal(envelopeData(t, rec), &info))
	assert.Equal(t, "https://mirror.example.com", info.URL)
	assert.True(t, info.IsCustom)

	// PUT a loopback source.
	rec = callMarketHandler(t, marketSourcePutHandler(), http.MethodPut, "/api/v1/settings/market",
		strings.NewReader(`{"url":"http://127.0.0.1:8080"}`))
	require.Equal(t, http.StatusOK, rec.Code)
	require.NoError(t, json.Unmarshal(envelopeData(t, rec), &info))
	assert.Equal(t, "http://127.0.0.1:8080", info.URL)

	// PUT the official source is always allowed.
	rec = callMarketHandler(t, marketSourcePutHandler(), http.MethodPut, "/api/v1/settings/market",
		strings.NewReader(`{"url":"`+defaultPluginMarketURL+`"}`))
	require.Equal(t, http.StatusOK, rec.Code)
	require.NoError(t, json.Unmarshal(envelopeData(t, rec), &info))
	assert.Equal(t, defaultPluginMarketURL, info.URL)
	assert.False(t, info.IsCustom)

	// Empty url resets to the default.
	rec = callMarketHandler(t, marketSourcePutHandler(), http.MethodPut, "/api/v1/settings/market",
		strings.NewReader(`{"url":""}`))
	require.Equal(t, http.StatusOK, rec.Code)
	require.NoError(t, json.Unmarshal(envelopeData(t, rec), &info))
	assert.Equal(t, defaultPluginMarketURL, info.URL)
	assert.False(t, info.IsCustom)
}

// --- test helpers ---

// setupMarketTest isolates config and plugin state for market tests.
func setupMarketTest(t *testing.T) (configDir, pluginDir string) {
	t.Helper()
	dir := t.TempDir()
	configDir = filepath.Join(dir, "config")
	pluginDir = filepath.Join(dir, "plugins")
	require.NoError(t, os.MkdirAll(configDir, 0755))

	SetConfigFile(filepath.Join(configDir, configFileName))
	SetUserPluginDir(pluginDir)

	t.Cleanup(func() {
		SetConfigFile("")
		SetUserPluginDir("")
	})
	return configDir, pluginDir
}

// callMarketHandler invokes an echo handler directly with optional path params.
func callMarketHandler(t *testing.T, h echo.HandlerFunc, method, target string, body io.Reader) *httptest.ResponseRecorder {
	t.Helper()
	e := echo.New()
	req := httptest.NewRequest(method, target, body)
	if body != nil {
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	}
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	// Derive path params from the target: last segment is not enough, so callers
	// pass ids via the path and we set the conventional ":plugin_id" param.
	if id := marketIDFromPath(target); id != "" {
		c.SetParamNames("plugin_id")
		c.SetParamValues(id)
	}
	require.NoError(t, h(c))
	return rec
}

func marketIDFromPath(target string) string {
	parts := strings.Split(strings.Trim(target, "/"), "/")
	for i, p := range parts {
		if p == "plugins" && i+1 < len(parts) {
			return parts[i+1]
		}
	}
	return ""
}

// envelopeData extracts the "data" field from an APIResponse envelope body.
func envelopeData(t *testing.T, rec *httptest.ResponseRecorder) json.RawMessage {
	t.Helper()
	var env struct {
		Data json.RawMessage `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &env))
	return env.Data
}

// buildZipBytes builds an in-memory zip archive from a file map.
func buildZipBytes(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for name, content := range files {
		entry, err := w.Create(name)
		require.NoError(t, err)
		_, err = entry.Write([]byte(content))
		require.NoError(t, err)
	}
	require.NoError(t, w.Close())
	return buf.Bytes()
}

// fakeRegistry is a minimal in-process stand-in for the plugin registry.
type fakeRegistry struct {
	*httptest.Server
	summaries    []PluginSummary
	versions     map[string]PluginVersion
	zips         map[string][]byte
	listCalls    int
	pricePoints  int
	token        string // required bearer credential; empty disables auth
	strictAuth   bool   // reject invalid bearers on public read endpoints
	balance      int
	owned        bool
	purchases    int
	downloads    int
	meCalls      int
	lastAuth     string
	downloadAuth string
}

func newFakeRegistry(t *testing.T, summaries []PluginSummary, versions map[string]PluginVersion, zips map[string][]byte) *fakeRegistry {
	t.Helper()
	fr := &fakeRegistry{summaries: summaries, versions: versions, zips: zips}
	mux := http.NewServeMux()

	mux.HandleFunc("/api/v1/market/plugins", func(w http.ResponseWriter, r *http.Request) {
		fr.listCalls++
		fr.lastAuth = r.Header.Get("Authorization")
		if fr.strictAuth && fr.lastAuth != "" && !fr.authOK(r) {
			writeMarketError(w, http.StatusUnauthorized, "invalid credential")
			return
		}
		items := make([]map[string]any, 0, len(fr.summaries))
		for _, summary := range fr.summaries {
			payload, _ := json.Marshal(summary)
			var item map[string]any
			_ = json.Unmarshal(payload, &item)
			item["price_points"] = fr.pricePoints
			if fr.authOK(r) {
				item["owned"] = fr.owned
			}
			items = append(items, item)
		}
		data := map[string]any{
			"total":     len(fr.summaries),
			"page":      1,
			"page_size": 20,
			"items":     items,
		}
		if fr.authOK(r) {
			data["balance"] = fr.balance
		}
		writeMarketEnvelope(w, data)
	})

	mux.HandleFunc("/api/v1/market/plugins/", func(w http.ResponseWriter, r *http.Request) {
		rest := strings.TrimPrefix(r.URL.Path, "/api/v1/market/plugins/")
		parts := strings.Split(rest, "/")
		fr.lastAuth = r.Header.Get("Authorization")
		if fr.strictAuth && fr.lastAuth != "" && !fr.authOK(r) {
			writeMarketError(w, http.StatusUnauthorized, "invalid credential")
			return
		}

		if len(parts) == 2 && parts[1] == "purchases" {
			fr.handlePurchase(w, r, parts[0])
			return
		}
		if len(parts) == 4 && parts[1] == "versions" && parts[3] == "download" {
			fr.handleDownload(w, r, parts[0])
			return
		}
		if len(parts) != 3 || parts[1] != "versions" {
			http.NotFound(w, r)
			return
		}
		pv, ok := fr.versions[parts[0]]
		if !ok {
			writeMarketError(w, http.StatusNotFound, "plugin not found")
			return
		}
		pv.PricePoints = fr.pricePoints
		pv.Owned = fr.authOK(r) && fr.owned
		if fr.authOK(r) {
			balance := fr.balance
			pv.Balance = &balance
		}
		writeMarketEnvelope(w, pv)
	})

	mux.HandleFunc("/api/auth/me", func(w http.ResponseWriter, r *http.Request) {
		fr.meCalls++
		fr.lastAuth = r.Header.Get("Authorization")
		if !fr.authOK(r) {
			writeMarketError(w, http.StatusUnauthorized, "not authenticated")
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": 42, "login": "octocat", "name": "Octo Cat", "points": fr.balance,
		})
	})

	mux.HandleFunc("/zips/", func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/zips/"), ".zip")
		data, ok := fr.zips[id]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/zip")
		_, _ = w.Write(data)
	})

	fr.Server = httptest.NewServer(mux)
	t.Cleanup(fr.Close)
	return fr
}

func (fr *fakeRegistry) authOK(r *http.Request) bool {
	if fr.token == "" {
		return false
	}
	return r.Header.Get("Authorization") == "Bearer "+fr.token
}

func (fr *fakeRegistry) handlePurchase(w http.ResponseWriter, r *http.Request, pluginID string) {
	if fr.token != "" && !fr.authOK(r) {
		writeMarketError(w, http.StatusUnauthorized, "not authenticated")
		return
	}
	fr.purchases++
	if fr.owned || fr.pricePoints == 0 {
		data := map[string]any{
			"plugin_id": pluginID, "owned": true,
			"price_points": fr.pricePoints, "balance": fr.balance,
		}
		writeMarketEnvelope(w, data)
		return
	}
	if fr.balance < fr.pricePoints {
		writeMarketErrorData(w, http.StatusPaymentRequired, "insufficient points", map[string]any{
			"balance": fr.balance, "price_points": fr.pricePoints,
		})
		return
	}
	fr.balance -= fr.pricePoints
	fr.owned = true
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"code": 0, "message": "ok", "data": map[string]any{
			"plugin_id": pluginID, "owned": true,
			"price_points": fr.pricePoints, "balance": fr.balance,
		},
	})
}

func (fr *fakeRegistry) handleDownload(w http.ResponseWriter, r *http.Request, pluginID string) {
	fr.downloads++
	fr.downloadAuth = r.Header.Get("Authorization")
	// Free plugins are downloadable anonymously; paid downloads need the
	// credential that proved ownership.
	if fr.pricePoints > 0 && fr.token != "" && !fr.authOK(r) {
		writeMarketError(w, http.StatusUnauthorized, "login required")
		return
	}
	if fr.pricePoints > 0 && !fr.owned {
		writeMarketErrorData(w, http.StatusPaymentRequired, "purchase required", map[string]any{
			"balance": fr.balance, "price_points": fr.pricePoints,
		})
		return
	}
	data, ok := fr.zips[pluginID]
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("X-Points-Balance", strconv.Itoa(fr.balance))
	_, _ = w.Write(data)
}

func writeMarketError(w http.ResponseWriter, status int, message string) {
	writeMarketErrorData(w, status, message, nil)
}

func writeMarketErrorData(w http.ResponseWriter, status int, message string, data map[string]any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	payload := map[string]any{"code": status, "message": message}
	if data != nil {
		payload["data"] = data
	}
	_ = json.NewEncoder(w).Encode(payload)
}

func writeMarketEnvelope(w http.ResponseWriter, data any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "message": "ok", "data": data})
}
