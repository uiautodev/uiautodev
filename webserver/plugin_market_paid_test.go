package webserver

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testMarketToken = "uat_test-token" // pragma: allowlist secret

func setTestMarketAccount(t *testing.T, token, source string, points int) {
	t.Helper()
	require.NoError(t, setMarketAccount(MarketAccount{
		Token:  token,
		Source: source,
		UserID: 42,
		Login:  "octocat",
		Points: points,
	}))
	t.Cleanup(func() {
		_ = clearMarketAccount()
	})
}

func TestMarketListReportsPriceBalanceAndAuth(t *testing.T) {
	_, _ = setupMarketTest(t)
	reg := newFakeRegistry(t,
		[]PluginSummary{{ID: "com.example.paid", Name: "Paid", LatestVersion: "1.0.0"}},
		nil, nil,
	)
	reg.token = testMarketToken
	reg.pricePoints = 40
	reg.balance = 100
	require.NoError(t, setMarketSource(reg.URL))
	setTestMarketAccount(t, testMarketToken, reg.URL, 100)

	rec := callMarketHandler(t, marketListHandler(), http.MethodGet, "/api/v1/market/plugins", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "Bearer "+testMarketToken, reg.lastAuth)

	var data struct {
		Balance int `json:"balance"`
		Items   []struct {
			PricePoints int  `json:"price_points"`
			Owned       bool `json:"owned"`
		} `json:"items"`
	}
	require.NoError(t, json.Unmarshal(envelopeData(t, rec), &data))
	assert.Equal(t, 100, data.Balance)
	require.Len(t, data.Items, 1)
	assert.Equal(t, 40, data.Items[0].PricePoints)
	assert.False(t, data.Items[0].Owned)

	// The balance is cached locally so the account bar stays fresh.
	account, err := getMarketAccount()
	require.NoError(t, err)
	require.NotNil(t, account)
	assert.Equal(t, 100, account.Points)
}

func TestMarketInstallRequiresLoginForPaidPlugin(t *testing.T) {
	_, pluginDir := setupMarketTest(t)

	id := "com.example.paid"
	zipBytes := buildZipBytes(t, map[string]string{
		"plugin.json": `{"id":"` + id + `","name":"Paid","version":"1.0.0"}`,
	})
	sum := sha256.Sum256(zipBytes)
	reg := newFakeRegistry(t, nil, map[string]PluginVersion{id: {
		Version:     "1.0.0",
		Sha256:      hex.EncodeToString(sum[:]),
		DownloadURL: "/api/v1/market/plugins/" + id + "/versions/1.0.0/download",
	}}, map[string][]byte{id: zipBytes})
	reg.token = testMarketToken
	reg.pricePoints = 40
	reg.balance = 100
	require.NoError(t, setMarketSource(reg.URL))

	rec := callMarketHandler(t, marketInstallHandler(), http.MethodPost,
		"/api/v1/market/plugins/"+id+"/install", nil)
	require.Equal(t, http.StatusPreconditionRequired, rec.Code)
	assert.Contains(t, rec.Body.String(), "login_required")
	assert.Equal(t, 0, reg.purchases)
	assert.Equal(t, 0, reg.downloads)
	assert.NoFileExists(t, pluginDir+"/"+id+"/plugin.json")
}

func TestMarketInstallRejectsInsufficientPoints(t *testing.T) {
	_, _ = setupMarketTest(t)

	id := "com.example.paid"
	zipBytes := buildZipBytes(t, map[string]string{
		"plugin.json": `{"id":"` + id + `","name":"Paid","version":"1.0.0"}`,
	})
	sum := sha256.Sum256(zipBytes)
	reg := newFakeRegistry(t, nil, map[string]PluginVersion{id: {
		Version:     "1.0.0",
		Sha256:      hex.EncodeToString(sum[:]),
		DownloadURL: "/api/v1/market/plugins/" + id + "/versions/1.0.0/download",
	}}, map[string][]byte{id: zipBytes})
	reg.token = testMarketToken
	reg.pricePoints = 40
	reg.balance = 10
	require.NoError(t, setMarketSource(reg.URL))
	setTestMarketAccount(t, testMarketToken, reg.URL, 10)

	rec := callMarketHandler(t, marketInstallHandler(), http.MethodPost,
		"/api/v1/market/plugins/"+id+"/install", nil)
	require.Equal(t, http.StatusPaymentRequired, rec.Code)

	var data struct {
		Reason   string `json:"reason"`
		Balance  int    `json:"balance"`
		Required int    `json:"required"`
	}
	require.NoError(t, json.Unmarshal(envelopeData(t, rec), &data))
	assert.Equal(t, "insufficient_points", data.Reason)
	assert.Equal(t, 10, data.Balance)
	assert.Equal(t, 40, data.Required)
	assert.Equal(t, 0, reg.downloads)
}

func TestMarketInstallPurchasesThenDownloads(t *testing.T) {
	_, pluginDir := setupMarketTest(t)

	id := "com.example.paid"
	zipBytes := buildZipBytes(t, map[string]string{
		"plugin.json": `{"id":"` + id + `","name":"Paid","version":"1.0.0"}`,
		"index.html":  "<html></html>",
	})
	sum := sha256.Sum256(zipBytes)
	reg := newFakeRegistry(t, nil, map[string]PluginVersion{id: {
		Version:     "1.0.0",
		Sha256:      hex.EncodeToString(sum[:]),
		DownloadURL: "/api/v1/market/plugins/" + id + "/versions/1.0.0/download",
	}}, map[string][]byte{id: zipBytes})
	reg.token = testMarketToken
	reg.pricePoints = 40
	reg.balance = 100
	require.NoError(t, setMarketSource(reg.URL))
	setTestMarketAccount(t, testMarketToken, reg.URL, 100)

	rec := callMarketHandler(t, marketInstallHandler(), http.MethodPost,
		"/api/v1/market/plugins/"+id+"/install", nil)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.Equal(t, 1, reg.purchases)
	assert.Equal(t, 1, reg.downloads)
	assert.FileExists(t, pluginDir+"/"+id+"/plugin.json")
	assert.Equal(t, "Bearer "+testMarketToken, reg.lastAuth)
	assert.Equal(t, "Bearer "+testMarketToken, reg.downloadAuth)

	// Purchase deducted points and the refreshed balance was cached.
	account, err := getMarketAccount()
	require.NoError(t, err)
	require.NotNil(t, account)
	assert.Equal(t, 60, account.Points)

	// Re-installing the same version is a no-op, not a second purchase.
	rec = callMarketHandler(t, marketInstallHandler(), http.MethodPost,
		"/api/v1/market/plugins/"+id+"/install", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, 1, reg.purchases)
}

func TestMarketInstallMapsRevokedCredentialToLoginRequired(t *testing.T) {
	_, _ = setupMarketTest(t)

	id := "com.example.paid"
	zipBytes := buildZipBytes(t, map[string]string{
		"plugin.json": `{"id":"` + id + `","name":"Paid","version":"1.0.0"}`,
	})
	sum := sha256.Sum256(zipBytes)
	reg := newFakeRegistry(t, nil, map[string]PluginVersion{id: {
		Version:     "1.0.0",
		Sha256:      hex.EncodeToString(sum[:]),
		DownloadURL: "/api/v1/market/plugins/" + id + "/versions/1.0.0/download",
	}}, map[string][]byte{id: zipBytes})
	reg.token = testMarketToken // the stored credential no longer matches
	reg.pricePoints = 40
	reg.balance = 100
	require.NoError(t, setMarketSource(reg.URL))
	setTestMarketAccount(t, "uat_revoked-token", reg.URL, 100)

	rec := callMarketHandler(t, marketInstallHandler(), http.MethodPost,
		"/api/v1/market/plugins/"+id+"/install", nil)
	require.Equal(t, http.StatusPreconditionRequired, rec.Code)
	assert.Contains(t, rec.Body.String(), "login_required")
	assert.Equal(t, 0, reg.downloads)

	// The registry rejected the credential: drop it so the UI stops claiming
	// a login and free features fall back to anonymous requests.
	account, err := getMarketAccount()
	require.NoError(t, err)
	assert.Nil(t, account)
}

func TestMarketOmitsCredentialForAnotherSource(t *testing.T) {
	_, _ = setupMarketTest(t)
	reg := newFakeRegistry(t,
		[]PluginSummary{{ID: "com.example.paid", Name: "Paid", LatestVersion: "1.0.0"}},
		nil, nil,
	)
	reg.token = testMarketToken
	reg.pricePoints = 40
	reg.balance = 100
	require.NoError(t, setMarketSource(reg.URL))
	// The credential was issued by another market; it must not be sent here.
	setTestMarketAccount(t, testMarketToken, "https://other.example.com", 100)

	rec := callMarketHandler(t, marketListHandler(), http.MethodGet, "/api/v1/market/plugins", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "", reg.lastAuth)

	var data struct {
		Balance *int `json:"balance"`
		Items   []struct {
			Owned bool `json:"owned"`
		} `json:"items"`
	}
	require.NoError(t, json.Unmarshal(envelopeData(t, rec), &data))
	assert.Nil(t, data.Balance)
	require.Len(t, data.Items, 1)
	assert.False(t, data.Items[0].Owned)
}

func TestMarketDownloadDoesNotForwardCredentialToAnotherOrigin(t *testing.T) {
	_, pluginDir := setupMarketTest(t)

	id := "com.example.cdn"
	zipBytes := buildZipBytes(t, map[string]string{
		"plugin.json": `{"id":"` + id + `","name":"CDN","version":"1.0.0"}`,
		"index.html":  "<html></html>",
	})
	sum := sha256.Sum256(zipBytes)

	var cdnAuth string
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cdnAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/zip")
		_, _ = w.Write(zipBytes)
	}))
	defer cdn.Close()

	reg := newFakeRegistry(t, nil, map[string]PluginVersion{id: {
		Version:     "1.0.0",
		Sha256:      hex.EncodeToString(sum[:]),
		DownloadURL: cdn.URL + "/file.zip",
	}}, nil)
	reg.token = testMarketToken
	reg.balance = 100
	require.NoError(t, setMarketSource(reg.URL))
	setTestMarketAccount(t, testMarketToken, reg.URL, 100)

	rec := callMarketHandler(t, marketInstallHandler(), http.MethodPost,
		"/api/v1/market/plugins/"+id+"/install", nil)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.Equal(t, "", cdnAuth, "a CDN must never receive the market credential")
	assert.FileExists(t, pluginDir+"/"+id+"/plugin.json")
}

func TestMarketListFallsBackToAnonymousWhenCredentialRevoked(t *testing.T) {
	_, _ = setupMarketTest(t)
	reg := newFakeRegistry(t,
		[]PluginSummary{{ID: "com.example.free", Name: "Free", LatestVersion: "1.0.0"}},
		nil, nil,
	)
	reg.token = testMarketToken
	reg.strictAuth = true
	require.NoError(t, setMarketSource(reg.URL))
	setTestMarketAccount(t, "uat_revoked-token", reg.URL, 100)

	rec := callMarketHandler(t, marketListHandler(), http.MethodGet, "/api/v1/market/plugins", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, 2, reg.listCalls, "the anonymous retry must run once")
	assert.Equal(t, "", reg.lastAuth)

	account, err := getMarketAccount()
	require.NoError(t, err)
	assert.Nil(t, account)
}

func TestMarketFreeInstallFallsBackToAnonymousWhenCredentialRevoked(t *testing.T) {
	_, pluginDir := setupMarketTest(t)

	id := "com.example.free"
	zipBytes := buildZipBytes(t, map[string]string{
		"plugin.json": `{"id":"` + id + `","name":"Free","version":"1.0.0"}`,
		"index.html":  "<html></html>",
	})
	sum := sha256.Sum256(zipBytes)
	reg := newFakeRegistry(t, nil, map[string]PluginVersion{id: {
		Version:     "1.0.0",
		Sha256:      hex.EncodeToString(sum[:]),
		DownloadURL: "/api/v1/market/plugins/" + id + "/versions/1.0.0/download",
	}}, map[string][]byte{id: zipBytes})
	reg.token = testMarketToken
	reg.strictAuth = true
	require.NoError(t, setMarketSource(reg.URL))
	setTestMarketAccount(t, "uat_revoked-token", reg.URL, 100)

	rec := callMarketHandler(t, marketInstallHandler(), http.MethodPost,
		"/api/v1/market/plugins/"+id+"/install", nil)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.FileExists(t, pluginDir+"/"+id+"/plugin.json")
	assert.Equal(t, "", reg.downloadAuth, "the retry must be anonymous")

	account, err := getMarketAccount()
	require.NoError(t, err)
	assert.Nil(t, account)
}

func TestUpdateMarketPointsSkipsUnchangedConfig(t *testing.T) {
	configDir, _ := setupMarketTest(t)
	setTestMarketAccount(t, testMarketToken, "https://market.example.com", 100)

	path := filepath.Join(configDir, configFileName)
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	// The extra newline is valid JSON whitespace but is dropped by a rewrite.
	padded := append(append([]byte{}, data...), '\n')
	require.NoError(t, os.WriteFile(path, padded, 0600))

	require.NoError(t, updateMarketPoints(100))
	after, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, padded, after, "an unchanged balance must not rewrite config.json")

	require.NoError(t, updateMarketPoints(60))
	after, err = os.ReadFile(path)
	require.NoError(t, err)
	assert.NotEqual(t, padded, after)
	account, err := getMarketAccount()
	require.NoError(t, err)
	require.NotNil(t, account)
	assert.Equal(t, 60, account.Points)
}
