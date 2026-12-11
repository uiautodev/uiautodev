package webserver

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testMarketToken = "uat_test-token" // pragma: allowlist secret

func setTestMarketAccount(t *testing.T, token string, points int) {
	t.Helper()
	require.NoError(t, setMarketAccount(MarketAccount{
		Token:  token,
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
	setTestMarketAccount(t, testMarketToken, 100)

	reg := newFakeRegistry(t,
		[]PluginSummary{{ID: "com.example.paid", Name: "Paid", LatestVersion: "1.0.0"}},
		nil, nil,
	)
	reg.token = testMarketToken
	reg.pricePoints = 40
	reg.balance = 100
	require.NoError(t, setMarketSource(reg.URL))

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
	setTestMarketAccount(t, testMarketToken, 10)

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
	setTestMarketAccount(t, testMarketToken, 100)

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

	rec := callMarketHandler(t, marketInstallHandler(), http.MethodPost,
		"/api/v1/market/plugins/"+id+"/install", nil)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.Equal(t, 1, reg.purchases)
	assert.Equal(t, 1, reg.downloads)
	assert.FileExists(t, pluginDir+"/"+id+"/plugin.json")
	assert.Equal(t, "Bearer "+testMarketToken, reg.lastAuth)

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
	setTestMarketAccount(t, "uat_revoked-token", 100)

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

	rec := callMarketHandler(t, marketInstallHandler(), http.MethodPost,
		"/api/v1/market/plugins/"+id+"/install", nil)
	require.Equal(t, http.StatusPreconditionRequired, rec.Code)
	assert.Contains(t, rec.Body.String(), "login_required")
	assert.Equal(t, 0, reg.downloads)
}
