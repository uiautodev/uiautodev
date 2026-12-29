package webserver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/uiautodev/uiautodev/internal/pluginsign"
	"github.com/uiautodev/uiautodev/internal/update"
	"github.com/uiautodev/uiautodev/version"

	"github.com/Masterminds/semver"
	"github.com/labstack/echo/v4"
)

const (
	// defaultPluginMarketURL is the official plugin registry base URL.
	defaultPluginMarketURL = "https://get.uiauto.dev"
	// marketHTTPTimeout caps a single registry request.
	marketHTTPTimeout = 30 * time.Second
)

// PluginSummary mirrors the Registry plugin summary payload.
type PluginSummary struct {
	ID            string   `json:"id" example:"device-doctor"`
	Name          string   `json:"name" example:"Device Doctor"`
	Author        string   `json:"author" example:"uiautodev"`
	Description   string   `json:"description" example:"Checks device health and reports common issues."`
	IconURL       string   `json:"icon_url,omitempty" example:"https://plugins.example.com/icons/device-doctor.png"`
	Homepage      string   `json:"homepage,omitempty" example:"https://github.com/uiautodev/device-doctor"`
	Repository    string   `json:"repository,omitempty" example:"https://github.com/uiautodev/device-doctor"`
	License       string   `json:"license,omitempty" example:"MIT"`
	Tags          []string `json:"tags" example:"[\"device\",\"diagnostics\"]"`
	Platforms     []string `json:"platforms" example:"[\"android\",\"ios\"]"`
	LatestVersion string   `json:"latest_version" example:"1.0.0"`
	Downloads     int      `json:"downloads"`
	PricePoints   int      `json:"price_points"`
	UpdatedAt     string   `json:"updated_at" example:"2026-01-15T08:00:00Z"`
	Official      bool     `json:"official"`
	KeyID         string   `json:"key_id,omitempty" example:"market-key-1"`
	// Owned is only present when the request carried a market credential.
	Owned bool `json:"owned,omitempty"`
}

// PluginVersion mirrors the Registry plugin version payload.
type PluginVersion struct {
	Version       string `json:"version"`
	Sha256        string `json:"sha256"`
	Size          int64  `json:"size"`
	PricePoints   int    `json:"price_points"`
	MinAppVersion string `json:"min_app_version,omitempty"`
	Changelog     string `json:"changelog,omitempty"`
	PublishedAt   string `json:"published_at"`
	DownloadURL   string `json:"download_url"`
	Official      bool   `json:"official"`
	KeyID         string `json:"key_id,omitempty"`
	SignedAt      string `json:"signed_at,omitempty"`
	// Owned and Balance are only present when the request carried a market
	// account credential.
	Owned   bool `json:"owned"`
	Balance *int `json:"balance,omitempty"`
}

// MarketItem is a PluginSummary enriched with local installation state.
type MarketItem struct {
	PluginSummary
	Installed        bool   `json:"installed"`
	InstalledVersion string `json:"installed_version,omitempty" example:"0.9.0"`
	UpdateAvailable  bool   `json:"update_available"`
	Owned            bool   `json:"owned"`
}

// MarketSourceInfo describes the effective plugin market source.
type MarketSourceInfo struct {
	URL        string `json:"url" example:"https://get.uiauto.dev"`
	DefaultURL string `json:"default_url" example:"https://get.uiauto.dev"`
	IsCustom   bool   `json:"is_custom"`
}

// marketListResponse is the Registry plugin list payload.
type marketListResponse struct {
	Total    int             `json:"total"`
	Page     int             `json:"page"`
	PageSize int             `json:"page_size"`
	Balance  *int            `json:"balance,omitempty"`
	Items    []PluginSummary `json:"items"`
}

// marketPurchaseResponse is the Registry plugin purchase payload.
type marketPurchaseResponse struct {
	PluginID    string `json:"plugin_id"`
	Owned       bool   `json:"owned"`
	PricePoints int    `json:"price_points"`
	Balance     int    `json:"balance"`
}

// marketAPIError carries the upstream status code and envelope so handlers can
// map authentication and payment failures to the right local response.
type marketAPIError struct {
	StatusCode int
	Code       int
	Message    string
	Data       json.RawMessage
}

func (e *marketAPIError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("market error %d: %s", e.Code, e.Message)
	}
	return fmt.Sprintf("market request failed (HTTP %d)", e.StatusCode)
}

// marketEnvelope is the shared Registry response envelope.
type marketEnvelope struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

// marketClient is a minimal Registry API client.
type marketClient struct {
	baseURL string
	token   string
	http    *http.Client
}

func newMarketClient(baseURL, token string) *marketClient {
	return &marketClient{
		baseURL: strings.TrimRight(baseURL, "/"),
		token:   token,
		http:    newMarketHTTPClient(marketHTTPTimeout),
	}
}

// isOfficialMarketHost reports whether u belongs to the trusted uiauto.dev
// domain tree. Redirects issued by this domain are trusted to any destination,
// so the registry can move its canonical origin without hardcoded targets.
func isOfficialMarketHost(u *url.URL) bool {
	if u == nil || !strings.EqualFold(u.Scheme, "https") {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "uiauto.dev" || strings.HasSuffix(host, ".uiauto.dev")
}

// preserveMarketAuth re-attaches the Authorization header when a *.uiauto.dev
// host redirects elsewhere. net/http drops sensitive headers on cross-host
// redirects by default, which would turn authenticated requests into
// anonymous ones.
func preserveMarketAuth(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	if len(via) == 0 {
		return nil
	}
	orig := via[0]
	auth := orig.Header.Get("Authorization")
	if auth != "" && isOfficialMarketHost(orig.URL) {
		req.Header.Set("Authorization", auth)
	}
	return nil
}

func newMarketHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, CheckRedirect: preserveMarketAuth}
}

func (c *marketClient) endpoint(path string) string {
	return c.baseURL + "/api/v1/market" + path
}

// applyAuth attaches the market account credential when one is signed in.
func (c *marketClient) applyAuth(req *http.Request) {
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
}

// marketErrorFrom builds a typed error from an upstream response.
func marketErrorFrom(status int, body []byte) *marketAPIError {
	apiErr := &marketAPIError{StatusCode: status}
	var env marketEnvelope
	if err := json.Unmarshal(body, &env); err == nil {
		apiErr.Code = env.Code
		apiErr.Message = env.Message
		apiErr.Data = env.Data
	}
	if apiErr.Code == 0 {
		apiErr.Code = status
	}
	if apiErr.Message == "" {
		apiErr.Message = strings.TrimSpace(string(body))
	}
	return apiErr
}

// doJSON performs a request and decodes the envelope data into out.
func (c *marketClient) doJSON(ctx context.Context, method, rawURL string, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, rawURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "uiautodev/"+version.Version)
	// A download URL may point at a CDN. Never forward the account credential
	// to another origin: a malicious or misconfigured index could exfiltrate it.
	officialRequest := isOfficialMarketHost(req.URL)
	if c.token != "" && sameOrigin(rawURL, c.baseURL) {
		c.applyAuth(req)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if officialRequest && resp.Request != nil && resp.Request.URL != nil {
		// Remember the destination *.uiauto.dev redirected to so subsequent
		// requests (purchase, download) talk to it directly with credentials.
		origin := resp.Request.URL.Scheme + "://" + resp.Request.URL.Host
		if origin != "" {
			c.baseURL = origin
		}
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return marketErrorFrom(resp.StatusCode, body)
	}

	var env marketEnvelope
	if err := json.Unmarshal(body, &env); err != nil {
		return fmt.Errorf("invalid market response: %w", err)
	}
	if env.Code != 0 {
		return marketErrorFrom(resp.StatusCode, body)
	}
	if out != nil {
		if err := json.Unmarshal(env.Data, out); err != nil {
			return fmt.Errorf("invalid market data: %w", err)
		}
	}
	return nil
}

// getJSON performs a GET request and decodes the envelope data into out.
func (c *marketClient) getJSON(ctx context.Context, rawURL string, out any) error {
	return c.doJSON(ctx, http.MethodGet, rawURL, out)
}

// purchase buys a paid plugin (one-off; grants every future version).
func (c *marketClient) purchase(ctx context.Context, id string) (*marketPurchaseResponse, error) {
	var out marketPurchaseResponse
	target := c.endpoint("/plugins/" + url.PathEscape(id) + "/purchases")
	if err := c.doJSON(ctx, http.MethodPost, target, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// listPlugins fetches the plugin list from the Registry.
func (c *marketClient) listPlugins(ctx context.Context, query url.Values, out *marketListResponse) error {
	target := c.endpoint("/plugins")
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	return c.getJSON(ctx, target, out)
}

// getVersion fetches a single plugin version. An empty version resolves latest.
func (c *marketClient) getVersion(ctx context.Context, id, ver string) (*PluginVersion, error) {
	if ver == "" {
		ver = "latest"
	}
	var pv PluginVersion
	target := c.endpoint("/plugins/" + url.PathEscape(id) + "/versions/" + url.PathEscape(ver))
	if err := c.getJSON(ctx, target, &pv); err != nil {
		return nil, err
	}
	if pv.DownloadURL != "" {
		if abs, err := resolveURL(c.baseURL, pv.DownloadURL); err == nil {
			pv.DownloadURL = abs
		}
	}
	return &pv, nil
}

// downloadToTemp downloads a plugin archive to a temp file, enforcing maxSize and
// returning the file path, its size and its SHA-256 (lowercase hex).
func (c *marketClient) downloadToTemp(ctx context.Context, rawURL string, maxSize int64) (string, int64, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", 0, "", err
	}
	req.Header.Set("User-Agent", "uiautodev/"+version.Version)
	// A download URL may point at a CDN. Never forward the account credential
	// to another origin: a malicious or misconfigured index could exfiltrate it.
	if c.token != "" && sameOrigin(rawURL, c.baseURL) {
		c.applyAuth(req)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return "", 0, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		return "", 0, "", marketErrorFrom(resp.StatusCode, body)
	}

	tmp, err := os.CreateTemp("", "uiautodev-market-*.zip")
	if err != nil {
		return "", 0, "", err
	}
	tmpPath := tmp.Name()

	hasher := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(tmp, hasher), io.LimitReader(resp.Body, maxSize+1))
	closeErr := tmp.Close()
	if copyErr != nil {
		os.Remove(tmpPath)
		return "", 0, "", copyErr
	}
	if closeErr != nil {
		os.Remove(tmpPath)
		return "", 0, "", closeErr
	}
	if n > maxSize {
		os.Remove(tmpPath)
		return "", 0, "", fmt.Errorf("plugin archive too large")
	}
	return tmpPath, n, hex.EncodeToString(hasher.Sum(nil)), nil
}

// resolveURL resolves ref against base when ref is relative.
func resolveURL(base, ref string) (string, error) {
	u, err := url.Parse(ref)
	if err != nil {
		return "", err
	}
	if u.IsAbs() {
		return u.String(), nil
	}
	b, err := url.Parse(base)
	if err != nil {
		return "", err
	}
	return b.ResolveReference(u).String(), nil
}

// --- source resolution ---

// isLoopbackHost reports whether host (without port) is localhost or a loopback IP.
func isLoopbackHost(host string) bool {
	host = strings.TrimSpace(host)
	if host == "" {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// resolveMarketSource returns the effective market source.
func resolveMarketSource() (string, error) {
	source, err := getMarketSource()
	if err != nil {
		return "", err
	}
	source = strings.TrimRight(strings.TrimSpace(source), "/")
	if source == "" {
		return defaultPluginMarketURL, nil
	}
	return source, nil
}

// validateMarketSourceURL validates a user-supplied market source. An empty
// input restores the default source.
func validateMarketSourceURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("invalid url: %w", err)
	}
	if u.Host == "" {
		return "", fmt.Errorf("invalid url: missing host")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("custom plugin source must use http or https")
	}
	// Setting the source back to the official one is always allowed.
	normalized := strings.TrimRight(raw, "/")
	if normalized == defaultPluginMarketURL {
		return defaultPluginMarketURL, nil
	}
	// Only loopback sources may use plain http; everything else needs https.
	if u.Scheme != "https" && !isLoopbackHost(u.Hostname()) {
		return "", fmt.Errorf("custom plugin source must use https")
	}
	return normalized, nil
}

// marketSourceError maps a source resolution/validation error to an HTTP response.
func marketSourceError(c echo.Context, err error) error {
	return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: err.Error()}, "  ")
}

// --- handlers ---

// Lists plugins from the configured market.
//
// Request: query `q`, `tag`, `platform`, `author`, `sort`, `page`, `page_size`
// Params: query q: string "Search text.", query tag: string "Filter by tag.", query platform: string "Filter by platform.", query author: string "Filter by author.", query sort: string "Sort order.", query page: integer "Page number (default 1).", query page_size: integer "Items per page."
// Response: APIResponse<{source: string = "https://get.uiauto.dev", total: integer, page: integer, page_size: integer, balance: integer, items: []MarketItem}>
func marketListHandler() echo.HandlerFunc {
	return func(c echo.Context) error {
		source, err := resolveMarketSource()
		if err != nil {
			return marketSourceError(c, err)
		}

		query := url.Values{}
		for _, key := range []string{"q", "tag", "platform", "author", "sort", "page", "page_size"} {
			if v := c.QueryParam(key); v != "" {
				query.Set(key, v)
			}
		}

		list := &marketListResponse{}
		client := newMarketClient(source, marketTokenFor(source))
		err = client.listPlugins(c.Request().Context(), query, list)
		if clearRejectedCredential(client, err) {
			err = client.listPlugins(c.Request().Context(), query, list)
		}
		if err != nil {
			return c.JSONPretty(http.StatusBadGateway, APIResponse{
				Code:    502,
				Message: "market request failed: " + err.Error(),
			}, "  ")
		}

		if list.Balance != nil {
			if err := updateMarketPoints(*list.Balance); err != nil {
				slog.Warn("failed to cache market points", "error", err)
			}
		}

		data := map[string]any{
			"source":    source,
			"total":     list.Total,
			"page":      list.Page,
			"page_size": list.PageSize,
			"items":     mergeMarketItems(list.Items),
		}
		if list.Balance != nil {
			data["balance"] = *list.Balance
		}
		return c.JSONPretty(http.StatusOK, APIResponse{Code: 0, Message: "ok", Data: data}, "  ")
	}
}

// marketTokenFor returns the stored credential when it was issued by *source*.
// A token from another market is never sent: users may point the app at a
// mirror after signing in to the official registry.
func marketTokenFor(source string) string {
	account, err := getMarketAccount()
	if err != nil || !accountMatchesSource(account, source) {
		return ""
	}
	return account.Token
}

// clearRejectedCredential forgets a stored credential that the registry
// rejected. It reports whether the caller should retry anonymously; that keeps
// free plugins installable after the token was revoked on the website.
func clearRejectedCredential(client *marketClient, err error) bool {
	var apiErr *marketAPIError
	if client.token == "" || !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusUnauthorized {
		return false
	}
	if clearErr := clearMarketAccount(); clearErr != nil {
		slog.Warn("failed to clear revoked market account", "error", clearErr)
	}
	client.token = ""
	return true
}

// sameOrigin reports whether two absolute URLs share scheme and host.
func sameOrigin(a, b string) bool {
	ua, err := url.Parse(a)
	if err != nil {
		return false
	}
	ub, err := url.Parse(b)
	if err != nil {
		return false
	}
	return strings.EqualFold(ua.Scheme, ub.Scheme) && strings.EqualFold(ua.Host, ub.Host)
}

// refreshMarketAccount refreshes the cached profile and points after a market
// operation. It is best effort: the install already succeeded.
func refreshMarketAccount(ctx context.Context, source string) {
	token := marketTokenFor(source)
	if token == "" {
		return
	}
	user, status, err := fetchRegistryAccount(ctx, source, token)
	if status == http.StatusUnauthorized {
		if clearErr := clearMarketAccount(); clearErr != nil {
			slog.Warn("failed to clear revoked market account", "error", clearErr)
		}
		return
	}
	if err != nil || user == nil {
		slog.Warn("failed to refresh market account", "error", err)
		return
	}
	account, err := getMarketAccount()
	if err != nil || account == nil {
		return
	}
	account.UserID = user.ID
	account.Login = user.Login
	account.Name = user.Name
	account.AvatarURL = user.AvatarURL
	account.Points = user.Points
	now := time.Now()
	account.UpdatedAt = &now
	if err := setMarketAccount(*account); err != nil {
		slog.Warn("failed to save refreshed market account", "error", err)
	}
}

// mergeMarketItems enriches registry summaries with local installation state.
func mergeMarketItems(summaries []PluginSummary) []MarketItem {
	pm := GetPluginManager()
	records, _ := getPluginRecords()
	items := make([]MarketItem, 0, len(summaries))
	for _, s := range summaries {
		item := MarketItem{PluginSummary: s, Owned: s.Owned}
		if p, ok := pm.GetPlugin(s.ID); ok {
			item.Installed = true
			ver := ""
			if rec, ok := records[s.ID]; ok {
				ver = rec.Version
			}
			if ver == "" {
				ver = p.Manifest.Version
			}
			item.InstalledVersion = ver
			item.UpdateAvailable = isNewerVersion(s.LatestVersion, ver)
		}
		items = append(items, item)
	}
	return items
}

// isNewerVersion compares plugin manifest versions. App versions must go
// through isNewAppVersion instead.
func isNewerVersion(latest, current string) bool {
	if latest == "" || current == "" {
		return false
	}
	l, err1 := semver.NewVersion(latest)
	c, err2 := semver.NewVersion(current)
	if err1 != nil || err2 != nil {
		return false
	}
	return l.GreaterThan(c)
}

type marketInstallRequest struct {
	Version string `json:"version,omitempty" example:"1.0.0"`
}

// Installs a plugin from the configured market.
//
// Request: JSON {version?: string}
// Response: APIResponse<{id: string = "device-doctor", name: string = "Device Doctor", version: string = "1.0.0", official: boolean}>
func marketInstallHandler() echo.HandlerFunc {
	return func(c echo.Context) error {
		id := c.Param("plugin_id")
		if err := validatePluginID(id); err != nil {
			return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: err.Error()}, "  ")
		}

		var req marketInstallRequest
		if c.Request().ContentLength != 0 {
			if err := c.Bind(&req); err != nil {
				return c.JSONPretty(http.StatusBadRequest, APIResponse{
					Code:    400,
					Message: "invalid request body: " + err.Error(),
				}, "  ")
			}
		}

		source, err := resolveMarketSource()
		if err != nil {
			return marketSourceError(c, err)
		}

		ctx := c.Request().Context()
		client := newMarketClient(source, marketTokenFor(source))
		pv, err := client.getVersion(ctx, id, req.Version)
		if clearRejectedCredential(client, err) {
			pv, err = client.getVersion(ctx, id, req.Version)
		}
		if err != nil {
			return marketUpstreamError(c, err, "failed to resolve version")
		}
		if pv.Balance != nil {
			if err := updateMarketPoints(*pv.Balance); err != nil {
				slog.Warn("failed to cache market points", "error", err)
			}
		}
		if err := checkMinAppVersion(pv.MinAppVersion, version.Version); err != nil {
			return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: err.Error()}, "  ")
		}

		pm := GetPluginManager()

		// Already installed at the requested version: nothing to do.
		if records, _ := getPluginRecords(); records != nil {
			if rec, ok := records[id]; ok && rec.Version == pv.Version {
				if _, statErr := os.Stat(filepath.Join(GetUserPluginDir(), id, "plugin.json")); statErr == nil {
					pm.LoadAll(getPluginDirs())
					c.Response().Header().Set("Location", "/api/v1/plugins/"+id)
					return c.JSONPretty(http.StatusOK, APIResponse{
						Code:    0,
						Message: "ok",
						Data:    marketInstallData(pm, id, pv.Version),
					}, "  ")
				}
			}
		}

		// Paid plugins are bought once per account before downloading. The
		// registry is authoritative: it also enforces ownership on download.
		if pv.PricePoints > 0 && !pv.Owned {
			if client.token == "" {
				return marketLoginRequired(c)
			}
			purchased, err := client.purchase(ctx, id)
			if err != nil {
				clearRejectedCredential(client, err)
				return marketUpstreamError(c, err, "failed to purchase plugin")
			}
			if err := updateMarketPoints(purchased.Balance); err != nil {
				slog.Warn("failed to cache market points", "error", err)
			}
		}

		zipPath, _, sha, err := client.downloadToTemp(ctx, pv.DownloadURL, pluginZipMaxSize)
		// Only the registry itself validates our credential; a CDN 401 must
		// not clear the account. Retrying anonymously keeps free downloads
		// working when the stored token was revoked.
		if err != nil && sameOrigin(pv.DownloadURL, client.baseURL) && clearRejectedCredential(client, err) {
			zipPath, _, sha, err = client.downloadToTemp(ctx, pv.DownloadURL, pluginZipMaxSize)
		}
		if err != nil {
			return marketUpstreamError(c, err, "download failed")
		}
		defer os.Remove(zipPath)

		if pv.Sha256 == "" || !strings.EqualFold(sha, pv.Sha256) {
			return c.JSONPretty(http.StatusBadRequest, APIResponse{
				Code:    400,
				Message: "checksum mismatch",
			}, "  ")
		}

		targetDir, err := installPluginFromMarketZip(zipPath, id, GetUserPluginDir())
		if err != nil {
			return c.JSONPretty(http.StatusBadRequest, APIResponse{
				Code:    400,
				Message: "failed to install plugin: " + err.Error(),
			}, "  ")
		}

		pm.LoadAll(getPluginDirs())

		now := time.Now()
		if err := recordPluginInstall(id, PluginRecord{
			Version:     pv.Version,
			Source:      source,
			Sha256:      sha,
			InstalledAt: &now,
		}); err != nil {
			slog.Warn("failed to record plugin install", "id", id, "error", err)
		}

		slog.Info("installed plugin from market", "id", id, "version", pv.Version, "dir", targetDir)
		refreshMarketAccount(ctx, source)
		c.Response().Header().Set("Location", "/api/v1/plugins/"+id)
		return c.JSONPretty(http.StatusCreated, APIResponse{
			Code:    0,
			Message: "ok",
			Data:    marketInstallData(pm, id, pv.Version),
		}, "  ")
	}
}

// marketLoginRequired tells the frontend to ask the user to sign in to the
// market. 428 is deliberate: 401 would be mistaken for an expired management
// session by the settings UI.
func marketLoginRequired(c echo.Context) error {
	return c.JSONPretty(http.StatusPreconditionRequired, APIResponse{
		Code:    http.StatusPreconditionRequired,
		Message: "market login required",
		Data:    map[string]any{"reason": "login_required"},
	}, "  ")
}

// marketUpstreamError maps registry failures to local responses the frontend
// can act on (sign in, top up points) and keeps the rest as a gateway error.
func marketUpstreamError(c echo.Context, err error, prefix string) error {
	var apiErr *marketAPIError
	if errors.As(err, &apiErr) {
		switch apiErr.StatusCode {
		case http.StatusUnauthorized:
			return marketLoginRequired(c)
		case http.StatusPaymentRequired:
			data := map[string]any{"reason": "insufficient_points"}
			var detail struct {
				Balance     int `json:"balance"`
				PricePoints int `json:"price_points"`
			}
			if json.Unmarshal(apiErr.Data, &detail) == nil {
				data["balance"] = detail.Balance
				data["required"] = detail.PricePoints
			}
			return c.JSONPretty(http.StatusPaymentRequired, APIResponse{
				Code:    http.StatusPaymentRequired,
				Message: "insufficient points",
				Data:    data,
			}, "  ")
		}
	}
	return c.JSONPretty(http.StatusBadGateway, APIResponse{
		Code:    502,
		Message: prefix + ": " + err.Error(),
	}, "  ")
}

// marketInstallData builds the install response from the local verification
// result, not from the registry's official metadata.
func marketInstallData(pm *PluginManager, id, version string) map[string]any {
	name := id
	official := false
	if p, ok := pm.GetPlugin(id); ok {
		if p.Manifest.Name != "" {
			name = p.Manifest.Name
		}
		official = p.Signature == string(pluginsign.StatusValid)
	}
	return map[string]any{
		"id":       id,
		"name":     name,
		"version":  version,
		"official": official,
	}
}

// checkMinAppVersion rejects plugins that require a newer app version. A
// current version that cannot be recognized as a release version, such as an
// unknown registry tag, skips the check rather than guessing.
func checkMinAppVersion(minAppVersion, currentVersion string) error {
	if minAppVersion == "" {
		return nil
	}
	min, err := semver.NewVersion(minAppVersion)
	if err != nil {
		return nil
	}
	cur, err := semver.NewVersion(update.NormalizeVersion(currentVersion))
	if err != nil {
		return nil
	}
	if min.GreaterThan(cur) {
		return fmt.Errorf("plugin requires app version %s or newer", minAppVersion)
	}
	return nil
}

// buildMarketSourceInfo assembles the market source response payload.
func buildMarketSourceInfo() (MarketSourceInfo, error) {
	source, err := resolveMarketSource()
	if err != nil {
		return MarketSourceInfo{}, err
	}
	return MarketSourceInfo{
		URL:        source,
		DefaultURL: defaultPluginMarketURL,
		IsCustom:   source != defaultPluginMarketURL,
	}, nil
}

// Returns the configured plugin market source.
//
// Request: none
// Response: APIResponse{data: MarketSourceInfo}
func marketSourceGetHandler() echo.HandlerFunc {
	return func(c echo.Context) error {
		info, err := buildMarketSourceInfo()
		if err != nil {
			return c.JSONPretty(http.StatusInternalServerError, APIResponse{Code: 500, Message: err.Error()}, "  ")
		}
		return c.JSONPretty(http.StatusOK, APIResponse{Code: 0, Message: "ok", Data: info}, "  ")
	}
}

type marketSourceRequest struct {
	URL string `json:"url" example:"https://get.uiauto.dev"`
}

// Changes the plugin market source.
//
// Request: JSON {url: string}
// Response: APIResponse{data: MarketSourceInfo}
func marketSourcePutHandler() echo.HandlerFunc {
	return func(c echo.Context) error {
		var req marketSourceRequest
		if err := c.Bind(&req); err != nil {
			return c.JSONPretty(http.StatusBadRequest, APIResponse{
				Code:    400,
				Message: "invalid request body: " + err.Error(),
			}, "  ")
		}
		normalized, err := validateMarketSourceURL(req.URL)
		if err != nil {
			return marketSourceError(c, err)
		}
		if err := setMarketSource(normalized); err != nil {
			return c.JSONPretty(http.StatusInternalServerError, APIResponse{
				Code:    500,
				Message: "failed to save market source: " + err.Error(),
			}, "  ")
		}

		info, err := buildMarketSourceInfo()
		if err != nil {
			return c.JSONPretty(http.StatusInternalServerError, APIResponse{Code: 500, Message: err.Error()}, "  ")
		}
		return c.JSONPretty(http.StatusOK, APIResponse{Code: 0, Message: "ok", Data: info}, "  ")
	}
}
