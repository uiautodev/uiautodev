package webserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const issuedAccountToken = "uat_issued-token" // pragma: allowlist secret

// fakeAccountRegistry implements just the device login endpoints.
type fakeAccountRegistry struct {
	*httptest.Server
	approved bool
	points   int
	polls    int
	meCalls  int
	revoked  int
	token    string
	// pollStarted/pollRelease let a test hold one device-token poll open.
	pollStarted chan struct{}
	pollRelease chan struct{}
}

func newFakeAccountRegistry(t *testing.T) *fakeAccountRegistry {
	t.Helper()
	fr := &fakeAccountRegistry{points: 50, token: issuedAccountToken}
	mux := http.NewServeMux()

	mux.HandleFunc("/api/auth/device/code", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{
			"device_code":               "device-code-1",
			"user_code":                 "ABCD-1234",
			"verification_uri":          fr.URL + "/device",
			"verification_uri_complete": fr.URL + "/device?user_code=ABCD1234",
			"expires_in":                600,
			"interval":                  1,
		})
	})

	mux.HandleFunc("/api/auth/device/token", func(w http.ResponseWriter, r *http.Request) {
		fr.polls++
		if fr.pollStarted != nil {
			fr.pollStarted <- struct{}{}
		}
		if fr.pollRelease != nil {
			<-fr.pollRelease
		}
		if !fr.approved {
			writeJSON(w, map[string]any{"status": "pending"})
			return
		}
		writeJSON(w, map[string]any{
			"status":   "approved",
			"token":    fr.token,
			"token_id": "token-1",
			"user": map[string]any{
				"id": 42, "login": "octocat", "name": "Octo Cat",
				"avatar_url": "https://avatars.example/u/42",
			},
			"points": fr.points,
		})
	})

	mux.HandleFunc("/api/auth/me", func(w http.ResponseWriter, r *http.Request) {
		fr.meCalls++
		if r.Header.Get("Authorization") != "Bearer "+fr.token {
			w.WriteHeader(http.StatusUnauthorized)
			writeJSON(w, map[string]any{"detail": "not authenticated"})
			return
		}
		writeJSON(w, map[string]any{
			"id": 42, "login": "octocat", "name": "Octo Cat",
			"avatar_url": "https://avatars.example/u/42", "points": fr.points,
		})
	})

	mux.HandleFunc("/api/auth/client-tokens/current", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+fr.token {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		fr.revoked++
		writeJSON(w, map[string]any{"ok": true})
	})

	fr.Server = httptest.NewServer(mux)
	t.Cleanup(func() {
		fr.Close()
		accountLoginMu.Lock()
		accountLoginState = nil
		accountLoginMu.Unlock()
	})
	return fr
}

func writeJSON(w http.ResponseWriter, payload any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(payload)
}

// allowImmediatePoll resets the throttle so a test can poll twice quickly.
func allowImmediatePoll() {
	accountLoginMu.Lock()
	if accountLoginState != nil {
		accountLoginState.lastPoll = time.Time{}
	}
	accountLoginMu.Unlock()
}

func TestAccountDeviceLoginFlow(t *testing.T) {
	_, _ = setupMarketTest(t)
	reg := newFakeAccountRegistry(t)
	require.NoError(t, setMarketSource(reg.URL))

	rec := callMarketHandler(t, accountLoginStartHandler(AudienceDesktop), http.MethodPost,
		"/api/v1/account/login", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	var started MarketLoginStatus
	require.NoError(t, json.Unmarshal(envelopeData(t, rec), &started))
	assert.Equal(t, MarketLoginPending, started.Status)
	assert.Equal(t, "ABCD-1234", started.UserCode)
	assert.Contains(t, started.VerificationURIComplete, "user_code=ABCD1234")
	assert.NotNil(t, started.ExpiresAt)

	// Pending until the user approves in the browser.
	allowImmediatePoll()
	rec = callMarketHandler(t, accountLoginStatusHandler(), http.MethodGet, "/api/v1/account/login", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	var pending MarketLoginStatus
	require.NoError(t, json.Unmarshal(envelopeData(t, rec), &pending))
	assert.Equal(t, MarketLoginPending, pending.Status)

	reg.approved = true
	allowImmediatePoll()
	rec = callMarketHandler(t, accountLoginStatusHandler(), http.MethodGet, "/api/v1/account/login", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	var approved MarketLoginStatus
	require.NoError(t, json.Unmarshal(envelopeData(t, rec), &approved))
	assert.Equal(t, MarketLoginApproved, approved.Status)
	require.NotNil(t, approved.Account)
	assert.True(t, approved.Account.LoggedIn)
	assert.Equal(t, "octocat", approved.Account.Login)
	assert.Equal(t, 50, approved.Account.Points)

	// The credential is stored locally but never exposed to the frontend.
	assert.NotContains(t, rec.Body.String(), issuedAccountToken)
	account, err := getMarketAccount()
	require.NoError(t, err)
	require.NotNil(t, account)
	assert.Equal(t, issuedAccountToken, account.Token)

	// GET /api/v1/account reads the local copy.
	rec = callMarketHandler(t, accountGetHandler(), http.MethodGet, "/api/v1/account", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	var info MarketAccountInfo
	require.NoError(t, json.Unmarshal(envelopeData(t, rec), &info))
	assert.True(t, info.LoggedIn)
	assert.Equal(t, 50, info.Points)
	assert.NotContains(t, rec.Body.String(), "token", "the credential must not leak")

	// refresh=1 pulls the latest points from the registry.
	reg.points = 75
	rec = callMarketHandler(t, accountGetHandler(), http.MethodGet, "/api/v1/account?refresh=1", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	require.NoError(t, json.Unmarshal(envelopeData(t, rec), &info))
	assert.Equal(t, 75, info.Points)
	account, err = getMarketAccount()
	require.NoError(t, err)
	assert.Equal(t, 75, account.Points)
}

func TestAccountRefreshClearsRevokedCredential(t *testing.T) {
	_, _ = setupMarketTest(t)
	reg := newFakeAccountRegistry(t)
	require.NoError(t, setMarketSource(reg.URL))
	require.NoError(t, setMarketAccount(MarketAccount{
		Token:  "uat_revoked-token",
		Source: reg.URL,
		UserID: 42,
		Login:  "octocat",
		Points: 10,
	}))
	t.Cleanup(func() { _ = clearMarketAccount() })

	rec := callMarketHandler(t, accountGetHandler(), http.MethodGet, "/api/v1/account?refresh=1", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	var info MarketAccountInfo
	require.NoError(t, json.Unmarshal(envelopeData(t, rec), &info))
	assert.False(t, info.LoggedIn)

	account, err := getMarketAccount()
	require.NoError(t, err)
	assert.Nil(t, account)
}

func TestAccountLogoutRevokesAndClears(t *testing.T) {
	_, _ = setupMarketTest(t)
	reg := newFakeAccountRegistry(t)
	require.NoError(t, setMarketSource(reg.URL))
	require.NoError(t, setMarketAccount(MarketAccount{
		Token:  issuedAccountToken,
		Source: reg.URL,
		UserID: 42,
		Login:  "octocat",
		Points: 50,
	}))
	t.Cleanup(func() { _ = clearMarketAccount() })

	rec := callMarketHandler(t, accountLogoutHandler(), http.MethodPost, "/api/v1/account/logout", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, 1, reg.revoked)

	var info MarketAccountInfo
	require.NoError(t, json.Unmarshal(envelopeData(t, rec), &info))
	assert.False(t, info.LoggedIn)

	account, err := getMarketAccount()
	require.NoError(t, err)
	assert.Nil(t, account)
}

func TestAccountLoginCancel(t *testing.T) {
	_, _ = setupMarketTest(t)
	reg := newFakeAccountRegistry(t)
	require.NoError(t, setMarketSource(reg.URL))

	callMarketHandler(t, accountLoginStartHandler(AudienceServer), http.MethodPost,
		"/api/v1/account/login", nil)
	rec := callMarketHandler(t, accountLoginCancelHandler(), http.MethodDelete,
		"/api/v1/account/login", nil)
	require.Equal(t, http.StatusOK, rec.Code)

	var status MarketLoginStatus
	require.NoError(t, json.Unmarshal(envelopeData(t, rec), &status))
	assert.Equal(t, MarketLoginIdle, status.Status)

	// A later status call is idle rather than resurrecting the old session.
	accountLoginMu.Lock()
	accountLoginState = nil
	accountLoginMu.Unlock()
	rec = callMarketHandler(t, accountLoginStatusHandler(), http.MethodGet, "/api/v1/account/login", nil)
	require.NoError(t, json.Unmarshal(envelopeData(t, rec), &status))
	assert.Equal(t, MarketLoginIdle, status.Status)
}

func TestAccountLoginStartReportsRegistryFailure(t *testing.T) {
	_, _ = setupMarketTest(t)
	reg := newFakeAccountRegistry(t)
	require.NoError(t, setMarketSource(reg.URL+"/missing"))

	rec := callMarketHandler(t, accountLoginStartHandler(AudienceDesktop), http.MethodPost,
		"/api/v1/account/login", nil)
	assert.Equal(t, http.StatusBadGateway, rec.Code)
	assert.True(t, strings.Contains(rec.Body.String(), "device login start failed"))
}

func TestAccountBoundToAnotherSourceIsSignedOut(t *testing.T) {
	_, _ = setupMarketTest(t)
	reg := newFakeAccountRegistry(t)
	require.NoError(t, setMarketSource(reg.URL))
	require.NoError(t, setMarketAccount(MarketAccount{
		Token:  issuedAccountToken,
		Source: "https://other.example.com",
		UserID: 42,
		Login:  "octocat",
		Points: 50,
	}))
	t.Cleanup(func() { _ = clearMarketAccount() })

	// The credential belongs to a different market: report signed out and do
	// not send it to the currently configured source.
	rec := callMarketHandler(t, accountGetHandler(), http.MethodGet, "/api/v1/account?refresh=1", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	var info MarketAccountInfo
	require.NoError(t, json.Unmarshal(envelopeData(t, rec), &info))
	assert.False(t, info.LoggedIn)
	assert.Equal(t, 0, reg.meCalls)

	// The credential is kept: switching back to the original source restores it.
	account, err := getMarketAccount()
	require.NoError(t, err)
	require.NotNil(t, account)
	assert.Equal(t, issuedAccountToken, account.Token)
}

func TestAccountLogoutRevokesAgainstTheIssuingSource(t *testing.T) {
	_, _ = setupMarketTest(t)
	reg := newFakeAccountRegistry(t)
	require.NoError(t, setMarketSource("https://other.example.com"))
	require.NoError(t, setMarketAccount(MarketAccount{
		Token:  issuedAccountToken,
		Source: reg.URL,
		UserID: 42,
		Login:  "octocat",
	}))
	t.Cleanup(func() { _ = clearMarketAccount() })

	rec := callMarketHandler(t, accountLogoutHandler(), http.MethodPost, "/api/v1/account/logout", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, 1, reg.revoked, "revocation must go to the issuing source, not the current one")
}

func TestMarketLoginPhaseValid(t *testing.T) {
	for _, phase := range []MarketLoginPhase{
		MarketLoginIdle,
		MarketLoginPending,
		MarketLoginApproved,
		MarketLoginExpired,
		MarketLoginError,
	} {
		assert.True(t, phase.Valid())
	}
	assert.False(t, MarketLoginPhase("bogus").Valid())
}

func TestAccountLoginPollIgnoresRequestCancellation(t *testing.T) {
	_, _ = setupMarketTest(t)
	reg := newFakeAccountRegistry(t)
	reg.approved = true
	require.NoError(t, setMarketSource(reg.URL))

	rec := callMarketHandler(t, accountLoginStartHandler(AudienceDesktop), http.MethodPost,
		"/api/v1/account/login", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	allowImmediatePoll()

	// The browser aborted the polling request. The registry request must keep
	// its own lifetime so the login is not stuck in an error state.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/account/login", nil).WithContext(ctx)
	rec = httptest.NewRecorder()
	c := echo.New().NewContext(req, rec)
	require.NoError(t, accountLoginStatusHandler()(c))

	var status MarketLoginStatus
	require.NoError(t, json.Unmarshal(envelopeData(t, rec), &status))
	assert.Equal(t, MarketLoginApproved, status.Status)
	require.NotNil(t, status.Account)
	assert.Equal(t, 50, status.Account.Points)
}

func TestAccountLoginCancelDoesNotWaitForInFlightPoll(t *testing.T) {
	_, _ = setupMarketTest(t)
	reg := newFakeAccountRegistry(t)
	reg.approved = true
	reg.pollStarted = make(chan struct{}, 1)
	reg.pollRelease = make(chan struct{})
	require.NoError(t, setMarketSource(reg.URL))

	rec := callMarketHandler(t, accountLoginStartHandler(AudienceDesktop), http.MethodPost,
		"/api/v1/account/login", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	allowImmediatePoll()

	pollDone := make(chan error, 1)
	go func() {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/account/login", nil)
		pollDone <- accountLoginStatusHandler()(echo.New().NewContext(req, httptest.NewRecorder()))
	}()
	select {
	case <-reg.pollStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("status handler never reached the registry")
	}

	cancelDone := make(chan error, 1)
	go func() {
		req := httptest.NewRequest(http.MethodDelete, "/api/v1/account/login", nil)
		cancelDone <- accountLoginCancelHandler()(echo.New().NewContext(req, httptest.NewRecorder()))
	}()
	select {
	case err := <-cancelDone:
		require.NoError(t, err)
	case <-time.After(2 * time.Second):
		t.Fatal("cancel was blocked by the in-flight poll")
	}

	close(reg.pollRelease)
	require.NoError(t, <-pollDone)

	accountLoginMu.Lock()
	assert.Nil(t, accountLoginState)
	accountLoginMu.Unlock()
}
