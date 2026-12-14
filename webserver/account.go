package webserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/labstack/echo/v4"

	"github.com/uiautodev/uiautodev/version"
)

// The app signs in to the plugin registry through a device authorization flow:
// it asks for a code, opens the verification URL in the user's browser, and
// polls until the signed-in user approves the request. The issued token is a
// long-lived client credential stored in config.json and only ever sent to the
// registry API by this backend, never to the web frontend.

const (
	accountPollDefaultInterval = 2 * time.Second
	accountPollMaxInterval     = 10 * time.Second
	accountHTTPTimeout         = 15 * time.Second
)

// MarketLoginPhase is the lifecycle state of a device login session.
type MarketLoginPhase string

const (
	MarketLoginIdle     MarketLoginPhase = "idle"
	MarketLoginPending  MarketLoginPhase = "pending"
	MarketLoginApproved MarketLoginPhase = "approved"
	MarketLoginExpired  MarketLoginPhase = "expired"
	MarketLoginError    MarketLoginPhase = "error"
)

// Valid reports whether the phase is one of the supported values.
func (p MarketLoginPhase) Valid() bool {
	switch p {
	case MarketLoginIdle, MarketLoginPending, MarketLoginApproved, MarketLoginExpired, MarketLoginError:
		return true
	default:
		return false
	}
}

// MarketAccountInfo is the account state returned to the frontend (the token
// itself is never included).
type MarketAccountInfo struct {
	LoggedIn  bool       `json:"logged_in"`
	UserID    int64      `json:"user_id,omitempty"`
	Login     string     `json:"login,omitempty" example:"codeskyblue"`
	Name      string     `json:"name,omitempty" example:"codeskyblue"`
	AvatarURL string     `json:"avatar_url,omitempty" example:"https://avatars.githubusercontent.com/u/1"`
	Points    int        `json:"points"`
	UpdatedAt *time.Time `json:"updated_at,omitempty"`
}

// MarketLoginStatus is the polling response for an in-flight device login.
type MarketLoginStatus struct {
	Status                  MarketLoginPhase   `json:"status"`
	UserCode                string             `json:"user_code,omitempty" example:"WDJB-MJHT"`
	VerificationURI         string             `json:"verification_uri,omitempty" example:"https://plugins.example.com/device"`
	VerificationURIComplete string             `json:"verification_uri_complete,omitempty" example:"https://plugins.example.com/device?user_code=WDJB-MJHT"`
	ExpiresAt               *time.Time         `json:"expires_at,omitempty"`
	Interval                int                `json:"interval,omitempty"`
	Error                   string             `json:"error,omitempty" example:"device code expired"`
	Account                 *MarketAccountInfo `json:"account,omitempty"`
}

type registryDeviceCode struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete"`
	ExpiresIn               int    `json:"expires_in"`
	Interval                int    `json:"interval"`
}

type registryUser struct {
	ID        int64  `json:"id"`
	Login     string `json:"login"`
	Name      string `json:"name"`
	AvatarURL string `json:"avatar_url"`
	Points    int    `json:"points"`
}

type registryDeviceToken struct {
	Status  MarketLoginPhase `json:"status"`
	Token   string           `json:"token"`
	TokenID string           `json:"token_id"`
	User    registryUser     `json:"user"`
	Points  int              `json:"points"`
}

type accountLoginSession struct {
	deviceCode              string
	source                  string
	userCode                string
	verificationURI         string
	verificationURIComplete string
	expiresAt               time.Time
	interval                time.Duration
	status                  MarketLoginPhase
	errMessage              string
	lastPoll                time.Time
}

var (
	accountLoginMu    sync.Mutex
	accountLoginState *accountLoginSession
)

// marketClientName labels the credential in the website's device list.
func marketClientName(audience Audience) string {
	name := "UIAutoDev Server"
	if audience == AudienceDesktop {
		name = "UIAutoDev Desktop"
	}
	if host, err := os.Hostname(); err == nil && host != "" {
		return fmt.Sprintf("%s (%s)", name, host)
	}
	return name
}

// registryRequest performs one JSON request against the registry and returns
// the HTTP status code. Non-2xx responses are not errors so callers can react
// to 401/402 explicitly.
func registryRequest(ctx context.Context, method, target string, body any, token string, out any) (int, []byte, error) {
	var reader io.Reader
	if body != nil {
		payload, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		reader = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, reader)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "uiautodev/"+version.Version)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	client := &http.Client{Timeout: accountHTTPTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return resp.StatusCode, nil, err
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 && out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return resp.StatusCode, raw, fmt.Errorf("invalid registry response: %w", err)
		}
	}
	return resp.StatusCode, raw, nil
}

// startDeviceLogin asks the registry for a device code.
func startDeviceLogin(ctx context.Context, baseURL string, audience Audience) (*registryDeviceCode, error) {
	var out registryDeviceCode
	status, raw, err := registryRequest(
		ctx,
		http.MethodPost,
		strings.TrimRight(baseURL, "/")+"/api/auth/device/code",
		map[string]string{"client_name": marketClientName(audience), "audience": string(audience)},
		"",
		&out,
	)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("device login start failed (HTTP %d): %s", status, registryErrorMessage(raw))
	}
	if out.DeviceCode == "" || out.UserCode == "" {
		return nil, errors.New("device login start returned an incomplete response")
	}
	return &out, nil
}

// pollDeviceLogin checks whether the user approved the request.
func pollDeviceLogin(ctx context.Context, baseURL, deviceCode string) (*registryDeviceToken, error) {
	var out registryDeviceToken
	status, raw, err := registryRequest(
		ctx,
		http.MethodPost,
		strings.TrimRight(baseURL, "/")+"/api/auth/device/token",
		map[string]string{"device_code": deviceCode},
		"",
		&out,
	)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("device login poll failed (HTTP %d): %s", status, registryErrorMessage(raw))
	}
	return &out, nil
}

// fetchRegistryAccount refreshes the cached profile and points.
func fetchRegistryAccount(ctx context.Context, baseURL, token string) (*registryUser, int, error) {
	var out registryUser
	status, _, err := registryRequest(
		ctx,
		http.MethodGet,
		strings.TrimRight(baseURL, "/")+"/api/auth/me",
		nil,
		token,
		&out,
	)
	if err != nil {
		return nil, status, err
	}
	if status < 200 || status >= 300 {
		return nil, status, fmt.Errorf("account refresh failed (HTTP %d)", status)
	}
	return &out, status, nil
}

// revokeRegistryToken signs the app out on the registry side (best effort).
func revokeRegistryToken(ctx context.Context, baseURL, token string) error {
	status, raw, err := registryRequest(
		ctx,
		http.MethodDelete,
		strings.TrimRight(baseURL, "/")+"/api/auth/client-tokens/current",
		nil,
		token,
		nil,
	)
	if err != nil {
		return err
	}
	if status != http.StatusOK && status != http.StatusNoContent {
		return fmt.Errorf("revoke failed (HTTP %d): %s", status, registryErrorMessage(raw))
	}
	return nil
}

func registryErrorMessage(raw []byte) string {
	var payload struct {
		Message string `json:"message"`
		Detail  string `json:"detail"`
	}
	if err := json.Unmarshal(raw, &payload); err == nil {
		if payload.Message != "" {
			return payload.Message
		}
		if payload.Detail != "" {
			return payload.Detail
		}
	}
	text := strings.TrimSpace(string(raw))
	if len(text) > 200 {
		text = text[:200]
	}
	return text
}

// normalizeMarketSource trims trailing slashes for source comparisons.
func normalizeMarketSource(source string) string {
	return strings.TrimRight(strings.TrimSpace(source), "/")
}

// accountMatchesSource reports whether the stored credential was issued by
// *source*. Accounts saved before the binding existed are treated as belonging
// to the default market, never to a custom mirror.
func accountMatchesSource(account *MarketAccount, source string) bool {
	if account == nil || account.Token == "" {
		return false
	}
	bound := normalizeMarketSource(account.Source)
	if bound == "" {
		bound = defaultPluginMarketURL
	}
	return bound == normalizeMarketSource(source)
}

// accountInfoFromConfig converts the stored account to the frontend payload.
// An account bound to a different market source is reported as signed out so
// the UI never claims to be logged in to the market currently in use.
func accountInfoFromConfig() (MarketAccountInfo, error) {
	account, err := getMarketAccount()
	if err != nil {
		return MarketAccountInfo{}, err
	}
	if account == nil || account.Token == "" {
		return MarketAccountInfo{LoggedIn: false}, nil
	}
	source, err := resolveMarketSource()
	if err != nil {
		return MarketAccountInfo{}, err
	}
	if !accountMatchesSource(account, source) {
		return MarketAccountInfo{LoggedIn: false}, nil
	}
	return MarketAccountInfo{
		LoggedIn:  true,
		UserID:    account.UserID,
		Login:     account.Login,
		Name:      account.Name,
		AvatarURL: account.AvatarURL,
		Points:    account.Points,
		UpdatedAt: account.UpdatedAt,
	}, nil
}

func accountJSON(c echo.Context, statusCode int, data any) error {
	code := 0
	if statusCode >= 400 {
		code = statusCode
	}
	return c.JSONPretty(statusCode, APIResponse{Code: code, Message: "ok", Data: data}, "  ")
}

func accountError(c echo.Context, statusCode int, message string) error {
	code := 0
	if statusCode >= 400 {
		code = statusCode
	}
	return c.JSONPretty(statusCode, APIResponse{Code: code, Message: message}, "  ")
}

// Starts a device login and returns the code the frontend must open.
//
// Request: none
// Response: APIResponse<MarketLoginStatus>
func accountLoginStartHandler(audience Audience) echo.HandlerFunc {
	return func(c echo.Context) error {
		baseURL, err := resolveMarketSource()
		if err != nil {
			return accountError(c, http.StatusInternalServerError, err.Error())
		}
		started, err := startDeviceLogin(c.Request().Context(), baseURL, audience)
		if err != nil {
			return accountError(c, http.StatusBadGateway, err.Error())
		}

		interval := time.Duration(started.Interval) * time.Second
		if interval <= 0 {
			interval = accountPollDefaultInterval
		}
		if interval > accountPollMaxInterval {
			interval = accountPollMaxInterval
		}
		expiresAt := time.Now().Add(time.Duration(started.ExpiresIn) * time.Second)
		session := &accountLoginSession{
			deviceCode:              started.DeviceCode,
			source:                  baseURL,
			userCode:                started.UserCode,
			verificationURI:         started.VerificationURI,
			verificationURIComplete: started.VerificationURIComplete,
			expiresAt:               expiresAt,
			interval:                interval,
			status:                  MarketLoginPending,
		}

		accountLoginMu.Lock()
		accountLoginState = session
		accountLoginMu.Unlock()

		return accountJSON(c, http.StatusOK, loginStatusPayload(session, nil))
	}
}

// Polls the in-flight device login.
//
// Request: none
// Response: APIResponse<MarketLoginStatus>
func accountLoginStatusHandler() echo.HandlerFunc {
	return func(c echo.Context) error {
		now := time.Now()

		accountLoginMu.Lock()
		session := accountLoginState
		if session == nil {
			accountLoginMu.Unlock()
			return accountJSON(c, http.StatusOK, MarketLoginStatus{Status: MarketLoginIdle})
		}
		if session.status == MarketLoginPending && now.After(session.expiresAt) {
			session.status = MarketLoginExpired
		}
		pollDue := session.status == MarketLoginPending && now.Sub(session.lastPoll) >= session.interval
		if pollDue {
			// Reserve the slot before releasing the lock so concurrent status
			// calls do not poll the registry twice.
			session.lastPoll = now
		}
		if !pollDue {
			status := loginStatusPayload(session, nil)
			accountLoginMu.Unlock()
			return accountJSON(c, http.StatusOK, status)
		}
		deviceCode := session.deviceCode
		source := session.source
		accountLoginMu.Unlock()

		if source == "" {
			return finishLoginPoll(c, session, nil, errors.New("login request has no market source"))
		}

		// The poll must outlive the browser request: the frontend cancels it
		// when the panel closes, reloads or the user navigates away, and that
		// must not leave the session stuck in an error state.
		ctx, cancel := context.WithTimeout(context.Background(), accountHTTPTimeout)
		defer cancel()
		result, pollErr := pollDeviceLogin(ctx, source, deviceCode)
		return finishLoginPoll(c, session, result, pollErr)
	}
}

// finishLoginPoll applies a completed registry poll to the session that started
// it. A session cancelled or replaced while the request was in flight is left
// alone so cancel and re-login never race with a stale result.
func finishLoginPoll(c echo.Context, session *accountLoginSession, result *registryDeviceToken, pollErr error) error {
	accountLoginMu.Lock()
	current := accountLoginState
	if current != session {
		if current == nil {
			accountLoginMu.Unlock()
			return accountJSON(c, http.StatusOK, MarketLoginStatus{Status: MarketLoginIdle})
		}
		status := loginStatusPayload(current, nil)
		accountLoginMu.Unlock()
		return accountJSON(c, http.StatusOK, status)
	}
	if session.status != MarketLoginPending {
		status := loginStatusPayload(session, nil)
		accountLoginMu.Unlock()
		return accountJSON(c, http.StatusOK, status)
	}

	var info *MarketAccountInfo
	switch {
	case pollErr != nil:
		session.status = MarketLoginError
		session.errMessage = pollErr.Error()
	case result != nil && result.Status == MarketLoginApproved:
		account := MarketAccount{
			Token:     result.Token,
			Source:    session.source,
			UserID:    result.User.ID,
			Login:     result.User.Login,
			Name:      result.User.Name,
			AvatarURL: result.User.AvatarURL,
			Points:    result.Points,
		}
		now := time.Now()
		account.UpdatedAt = &now
		if err := setMarketAccount(account); err != nil {
			session.status = MarketLoginError
			session.errMessage = "failed to save account: " + err.Error()
		} else {
			session.status = MarketLoginApproved
			info = &MarketAccountInfo{
				LoggedIn:  true,
				UserID:    account.UserID,
				Login:     account.Login,
				Name:      account.Name,
				AvatarURL: account.AvatarURL,
				Points:    account.Points,
				UpdatedAt: account.UpdatedAt,
			}
		}
	case result != nil && result.Status == MarketLoginExpired:
		session.status = MarketLoginExpired
	}

	status := loginStatusPayload(session, info)
	accountLoginMu.Unlock()
	return accountJSON(c, http.StatusOK, status)
}

// loginStatusPayload renders the current session state for the frontend.
func loginStatusPayload(session *accountLoginSession, account *MarketAccountInfo) MarketLoginStatus {
	expiresAt := session.expiresAt
	return MarketLoginStatus{
		Status:                  session.status,
		UserCode:                session.userCode,
		VerificationURI:         session.verificationURI,
		VerificationURIComplete: session.verificationURIComplete,
		ExpiresAt:               &expiresAt,
		Interval:                int(session.interval / time.Second),
		Error:                   session.errMessage,
		Account:                 account,
	}
}

// Abandons the in-flight device login.
//
// Request: none
// Response: APIResponse<MarketLoginStatus>
func accountLoginCancelHandler() echo.HandlerFunc {
	return func(c echo.Context) error {
		accountLoginMu.Lock()
		accountLoginState = nil
		accountLoginMu.Unlock()
		return accountJSON(c, http.StatusOK, MarketLoginStatus{Status: MarketLoginIdle})
	}
}

// Returns the signed-in market account. `refresh=1` re-reads it from the
// registry (profile + points) and clears it when the token was revoked.
//
// Request: query refresh: string "Set to 1 to refresh from the registry."
// Response: APIResponse<MarketAccountInfo>
func accountGetHandler() echo.HandlerFunc {
	return func(c echo.Context) error {
		info, err := accountInfoFromConfig()
		if err != nil {
			return accountError(c, http.StatusInternalServerError, err.Error())
		}
		if !info.LoggedIn || c.QueryParam("refresh") != "1" {
			return accountJSON(c, http.StatusOK, info)
		}

		account, err := getMarketAccount()
		if err != nil {
			return accountError(c, http.StatusInternalServerError, err.Error())
		}
		baseURL, err := resolveMarketSource()
		if err != nil {
			return accountError(c, http.StatusInternalServerError, err.Error())
		}
		if !accountMatchesSource(account, baseURL) {
			return accountJSON(c, http.StatusOK, MarketAccountInfo{LoggedIn: false})
		}
		user, status, err := fetchRegistryAccount(c.Request().Context(), baseURL, account.Token)
		if status == http.StatusUnauthorized {
			// The credential was revoked on the website: sign out locally.
			_ = clearMarketAccount()
			return accountJSON(c, http.StatusOK, MarketAccountInfo{LoggedIn: false})
		}
		if err != nil {
			return accountJSON(c, http.StatusOK, info)
		}

		account.UserID = user.ID
		account.Login = user.Login
		account.Name = user.Name
		account.AvatarURL = user.AvatarURL
		account.Points = user.Points
		now := time.Now()
		account.UpdatedAt = &now
		if err := setMarketAccount(*account); err != nil {
			return accountError(c, http.StatusInternalServerError, err.Error())
		}
		return accountJSON(c, http.StatusOK, MarketAccountInfo{
			LoggedIn:  true,
			UserID:    account.UserID,
			Login:     account.Login,
			Name:      account.Name,
			AvatarURL: account.AvatarURL,
			Points:    account.Points,
			UpdatedAt: account.UpdatedAt,
		})
	}
}

// Signs the app out: revokes the credential on the registry, then clears it
// locally. Website logout does not affect this token, and this does not affect
// the website session.
//
// Request: none
// Response: APIResponse<MarketAccountInfo>
func accountLogoutHandler() echo.HandlerFunc {
	return func(c echo.Context) error {
		account, err := getMarketAccount()
		if err != nil {
			return accountError(c, http.StatusInternalServerError, err.Error())
		}
		if account != nil && account.Token != "" {
			// Revoke against the issuer, not the currently configured source:
			// the two can differ after the user edits plugin_market_source.
			revokeBase := normalizeMarketSource(account.Source)
			if revokeBase == "" {
				revokeBase = defaultPluginMarketURL
			}
			// Best effort: a network failure must not trap the user in a
			// signed-in state locally.
			_ = revokeRegistryToken(c.Request().Context(), revokeBase, account.Token)
		}
		if err := clearMarketAccount(); err != nil {
			return accountError(c, http.StatusInternalServerError, err.Error())
		}
		accountLoginMu.Lock()
		accountLoginState = nil
		accountLoginMu.Unlock()
		return accountJSON(c, http.StatusOK, MarketAccountInfo{LoggedIn: false})
	}
}
