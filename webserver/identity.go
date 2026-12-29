package webserver

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"net"
	"net/http"
	"strings"

	"github.com/labstack/echo/v4"
)

// sessionCookieName is the cookie that distinguishes anonymous browser
// sessions. It is not an authentication credential.
const sessionCookieName = "ua_sid"

// sessionCookieMaxAge is one year, in seconds.
const sessionCookieMaxAge = 365 * 24 * 60 * 60

// AuthSource describes where an identity came from.
type AuthSource string

const (
	AuthSourceProxy     AuthSource = "proxy"
	AuthSourceLogin     AuthSource = "login"
	AuthSourceMCP       AuthSource = "mcp"
	AuthSourceToken     AuthSource = "token"
	AuthSourceAnonymous AuthSource = "anonymous"
)

// AuthSourceList lists every supported authentication source.
var AuthSourceList = []AuthSource{
	AuthSourceProxy, AuthSourceLogin, AuthSourceMCP, AuthSourceToken, AuthSourceAnonymous,
}

// Valid reports whether the source is one of the supported values.
func (s AuthSource) Valid() bool {
	for _, source := range AuthSourceList {
		if s == source {
			return true
		}
	}
	return false
}

// Identity is the authenticated (or anonymous) caller behind a request.
type Identity struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Nickname is the name an anonymous browser chose for itself. Name already
	// carries it; the separate field lets the frontend tell a chosen nickname
	// from the default "Anonymous" label without comparing UI strings.
	Nickname  string   `json:"nickname,omitempty"`
	Email     string   `json:"email,omitempty"`
	Groups    []string `json:"groups,omitempty"`
	AvatarURL string   `json:"avatar_url,omitempty"`
	Anonymous bool     `json:"anonymous"`
	// TokenRole is set when the identity came from an API token or from a
	// persisted user record. It is never serialized so occupancy listings do
	// not expose token roles.
	TokenRole TokenRole `json:"-"`
}

// requestIdentity couples an Identity with the session ID and its source.
type requestIdentity struct {
	Identity
	SessionID string
	Source    AuthSource
	// UserToken is the persisted per-user token attached to logged-in
	// (non-anonymous) browser identities. It is empty for token-authenticated
	// and anonymous requests.
	UserToken string
}

// hydrateUserIdentity attaches the persisted user record (and its token) to a
// logged-in browser identity, creating one on first use. Token-authenticated
// and anonymous callers are left untouched.
func hydrateUserIdentity(identity *requestIdentity) {
	if identity == nil || identity.Anonymous {
		return
	}
	if identity.Source != AuthSourceProxy && identity.Source != AuthSourceLogin {
		return
	}
	record, err := ensureUserToken(identity.Identity)
	if err != nil {
		slog.Warn("failed to ensure user token", "user", identity.ID, "error", err)
		return
	}
	identity.UserToken = record.Token
	identity.TokenRole = record.Role
}

const (
	identityContextKey = "request-identity"
	presenceCtxKey     = "presence-session"
)

// identityFrom returns the identity resolved by the identity middleware.
func identityFrom(c echo.Context) (*requestIdentity, bool) {
	id, ok := c.Get(identityContextKey).(*requestIdentity)
	return id, ok && id != nil
}

// clientIP returns the direct peer IP of the request, ignoring forwarding
// headers (which are only honored for trusted proxies).
func clientIP(c echo.Context) string {
	addr := c.Request().RemoteAddr
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	return host
}

// ipInNetworks reports whether the IP belongs to one of the networks.
func ipInNetworks(ip string, networks []*net.IPNet) bool {
	parsed := net.ParseIP(ip)
	if parsed == nil {
		return false
	}
	for _, network := range networks {
		if network.Contains(parsed) {
			return true
		}
	}
	return false
}

// proxyIdentity parses the X-Forwarded-* / X-Auth-Request-* identity headers.
func proxyIdentity(h http.Header) (Identity, bool) {
	user := h.Get("X-Forwarded-User")
	if user == "" {
		user = h.Get("X-Auth-Request-User")
	}
	if user == "" {
		return Identity{}, false
	}
	name := h.Get("X-Forwarded-Preferred-Username")
	if name == "" {
		name = user
	}
	email := h.Get("X-Forwarded-Email")
	if email == "" {
		email = h.Get("X-Auth-Request-Email")
	}
	var groups []string
	if raw := h.Get("X-Forwarded-Groups"); raw != "" {
		for _, group := range strings.Split(raw, ",") {
			if group = strings.TrimSpace(group); group != "" {
				groups = append(groups, group)
			}
		}
	}
	return Identity{
		ID:        "proxy:" + user,
		Name:      name,
		Email:     email,
		Groups:    groups,
		AvatarURL: h.Get("X-Forwarded-Avatar"),
		Anonymous: false,
	}, true
}

// hashShort returns the first 16 hex characters of the SHA-256 of value.
func hashShort(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])[:16]
}

// newSessionID returns a 32 character hex session ID.
func newSessionID() string {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		// crypto/rand failing is fatal for security-sensitive code, but the
		// session ID is not a credential; fall back to a timestamp-free hash.
		return hashShort("fallback-session")
	}
	return hex.EncodeToString(buf)
}

// acceptsHTML reports whether the request looks like a browser navigation (as
// opposed to an API/script call).
func acceptsHTML(c echo.Context) bool {
	return strings.Contains(c.Request().Header.Get(echo.HeaderAccept), "text/html")
}

// resolveSessionID determines the caller's session ID from an explicit
// credential: the cookie or a bearer token. It returns an empty string when the
// request carries neither, leaving the fallback to resolveIdentity.
func resolveSessionID(c echo.Context) string {
	if cookie, err := c.Cookie(sessionCookieName); err == nil {
		if value := strings.TrimSpace(cookie.Value); len(value) >= 16 {
			return value
		}
	}
	if token := extractBearerToken(c); token != "" {
		return hashShort(token)
	}
	return ""
}

// resolveIdentitySource determines who the caller is, independently of the
// session ID.
func resolveIdentitySource(c echo.Context, cfg AccessConfig) (Identity, AuthSource) {
	networks := compileTrustedProxies(cfg.Auth.TrustedProxies)
	if ipInNetworks(clientIP(c), networks) {
		if identity, ok := proxyIdentity(c.Request().Header); ok {
			return identity, AuthSourceProxy
		}
	}
	if username, ok := c.Get("username").(string); ok && username != "" {
		return Identity{
			ID:   "login:" + username,
			Name: username,
		}, AuthSourceLogin
	}
	return Identity{Name: "Anonymous", Anonymous: true}, AuthSourceAnonymous
}

// fallbackSessionID derives a deterministic session for requests without a
// cookie or bearer token. An authenticated identity is part of the hash because
// users behind the same trusted proxy (or several Basic Auth accounts) usually
// share an IP and user agent; without it the later one would reuse the earlier
// one's presence session and silently take over its device.
func fallbackSessionID(c echo.Context, identity Identity) string {
	if identity.ID != "" {
		return hashShort(clientIP(c) + "|" + c.Request().UserAgent() + "|" + identity.ID)
	}
	if acceptsHTML(c) {
		// Let the middleware mint a random session and persist it in a cookie
		// so two browsers behind the same IP get distinct identities.
		return ""
	}
	return hashShort(clientIP(c) + "|" + c.Request().UserAgent())
}

// desktopIdentity returns the fixed identity for the single-user desktop app.
// Its webview origin (wails://...) makes cookie handling differ between HTTP
// requests and WebSocket handshakes, so deriving the identity from cookies or
// User-Agent would make a session owned by one identity and forbidden to the
// other.
func desktopIdentity() *requestIdentity {
	sessionID := hashShort("uiautodev-desktop")
	return &requestIdentity{
		Identity: Identity{
			ID:        "anon:" + sessionID[:8],
			Name:      "Anonymous",
			Anonymous: true,
		},
		SessionID: sessionID,
		Source:    AuthSourceAnonymous,
	}
}

// resolveIdentity builds the request identity from the trusted proxy headers,
// the login session or the anonymous session cookie.
func resolveIdentity(c echo.Context, cfg AccessConfig) *requestIdentity {
	if currentAudience() == AudienceDesktop {
		return desktopIdentity()
	}
	identity, source := resolveIdentitySource(c, cfg)
	sessionID := resolveSessionID(c)
	if sessionID == "" {
		sessionID = fallbackSessionID(c, identity)
	}
	if sessionID == "" {
		sessionID = newSessionID()
	}
	if identity.Anonymous {
		identity.ID = "anon:" + sessionID[:8]
		if nickname := nicknameFromCookie(c); nickname != "" {
			identity.Name = nickname
			identity.Nickname = nickname
		}
	}
	return &requestIdentity{Identity: identity, SessionID: sessionID, Source: source}
}

// identityRequiredPath reports whether require_identity applies to the request.
// The signed-out frontend still needs GET /api/v1/me to render its state, but
// other methods on that resource (such as PATCH to set a nickname) remain
// gated like the rest of the API. Only API traffic is rejected except for the
// OpenAPI document; uploaded avatars are rejected too so anonymous callers
// cannot fetch them by identity ID when identity is required. The MCP
// endpoints authenticate with their own token and the frontend shell plus
// static assets stay reachable so the page can show the 401 instead of raw
// JSON.
func identityRequiredPath(method, path string) bool {
	switch {
	case (method == http.MethodGet || method == http.MethodHead) && path == "/api/v1/me":
		return false
	case path == "/api/v1/openapi.json":
		return false
	case strings.HasPrefix(path, "/api/"), strings.HasPrefix(path, "/avatars/"),
		strings.HasPrefix(path, "/proxy/"), strings.HasPrefix(path, "/stream/"):
		return true
	default:
		return false
	}
}

// identityMiddleware resolves the caller identity, issues the anonymous session
// cookie and enforces require_identity on API and avatar traffic. An identity
// already resolved by the API token middleware is left untouched.
func identityMiddleware() echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			cfg := getAccessConfig()
			identity, ok := identityFrom(c)
			if !ok {
				identity = resolveIdentity(c, cfg)
				hydrateUserIdentity(identity)
				c.Set(identityContextKey, identity)

				// Keep the anonymous session stable across tabs and requests. A
				// cookie is only issued when the client has none.
				if _, err := c.Cookie(sessionCookieName); err != nil && extractBearerToken(c) == "" {
					c.SetCookie(&http.Cookie{
						Name:     sessionCookieName,
						Value:    identity.SessionID,
						Path:     "/",
						HttpOnly: true,
						SameSite: http.SameSiteLaxMode,
						Secure:   c.Scheme() == "https",
						MaxAge:   sessionCookieMaxAge,
					})
				}
			}

			if cfg.Auth.RequireIdentity && identity.Anonymous && identityRequiredPath(c.Request().Method, c.Request().URL.Path) {
				return c.JSONPretty(http.StatusUnauthorized, APIResponse{
					Code:    401,
					Message: "identity required",
				}, "  ")
			}
			return next(c)
		}
	}
}

// MeResponse is the payload of GET /api/v1/me.
type MeResponse struct {
	ID              string     `json:"id" example:"login:alice"`
	Name            string     `json:"name" example:"Alice"`
	Nickname        string     `json:"nickname,omitempty" example:"Alice"`
	Email           string     `json:"email" example:"alice@example.com"`
	Anonymous       bool       `json:"anonymous"`
	AuthSource      AuthSource `json:"auth_source"`
	AvatarURL       string     `json:"avatar_url" example:"https://avatars.githubusercontent.com/u/1"`
	SignoutURL      string     `json:"signout_url" example:"/oauth2/sign_out"`
	PresenceEnabled bool       `json:"presence_enabled"`
	AuthRequired    bool       `json:"auth_required"`
	// Token is the caller's own persistent token, generated on first use for
	// logged-in users. It is omitted for anonymous callers.
	Token string    `json:"token,omitempty" example:"ua-demo-token"`
	Role  TokenRole `json:"role,omitempty" example:"user"`
}

// Returns the authenticated identity of the caller.
//
// Request: none
// Response: APIResponse<MeResponse>
func meHandler(c echo.Context) error {
	identity, ok := identityFrom(c)
	if !ok {
		return c.JSONPretty(http.StatusInternalServerError, APIResponse{
			Code:    500,
			Message: "identity unavailable",
		}, "  ")
	}
	cfg := getAccessConfig()
	return c.JSONPretty(http.StatusOK, APIResponse{
		Code:    0,
		Message: "ok",
		Data: MeResponse{
			ID:              identity.ID,
			Name:            identity.Name,
			Nickname:        identity.Nickname,
			Email:           identity.Email,
			Anonymous:       identity.Anonymous,
			AuthSource:      identity.Source,
			AvatarURL:       resolveAvatarURL(identity.ID, identity.AvatarURL),
			SignoutURL:      cfg.Auth.SignoutURL,
			PresenceEnabled: cfg.Presence.Enabled,
			AuthRequired:    cfg.Auth.RequireIdentity,
			Token:           identity.UserToken,
			Role:            identity.TokenRole,
		},
	}, "  ")
}
