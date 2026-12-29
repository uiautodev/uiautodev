package webserver

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/labstack/echo/v4"
)

// nicknameCookieName stores the display name an anonymous browser chose. It is
// not a credential: it only labels the anonymous session in occupancy listings.
const nicknameCookieName = "ua_nickname"

// nicknameMaxRunes bounds the name shown in occupancy badges, device lists and
// websocket close reasons.
const nicknameMaxRunes = 32

// normalizeNickname trims and validates a nickname. Control and invisible
// characters are rejected because the name ends up in lists, logs and close
// reasons: a newline or escape corrupts the surrounding line, while bidi
// overrides or zero-width characters make occupants visually indistinguishable
// or blank.
func normalizeNickname(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", errors.New("nickname is required")
	}
	if !utf8.ValidString(name) {
		return "", errors.New("nickname must be valid UTF-8")
	}
	if utf8.RuneCountInString(name) > nicknameMaxRunes {
		return "", fmt.Errorf("nickname must be at most %d characters", nicknameMaxRunes)
	}
	for _, r := range name {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) {
			return "", errors.New("nickname must not contain control or invisible characters")
		}
	}
	return name, nil
}

// nicknameFromCookie returns the stored nickname of an anonymous browser. The
// value is base64 encoded so non-ASCII names survive the cookie grammar; an
// invalid or tampered value is ignored instead of trusted.
func nicknameFromCookie(c echo.Context) string {
	cookie, err := c.Cookie(nicknameCookieName)
	if err != nil || cookie.Value == "" {
		return ""
	}
	raw, err := base64.RawURLEncoding.DecodeString(cookie.Value)
	if err != nil {
		return ""
	}
	name, err := normalizeNickname(string(raw))
	if err != nil {
		return ""
	}
	return name
}

// setNicknameCookie keeps the nickname for as long as ua_sid, so the browser
// keeps its name across server restarts and updates.
func setNicknameCookie(c echo.Context, name string) {
	c.SetCookie(&http.Cookie{
		Name:     nicknameCookieName,
		Value:    base64.RawURLEncoding.EncodeToString([]byte(name)),
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   c.Scheme() == "https",
		MaxAge:   sessionCookieMaxAge,
	})
}

type nicknamePatchRequest struct {
	Nickname string `json:"nickname" example:"Alice"`
}

// Updates the display name of the anonymous caller.
//
// Request: JSON {nickname: string}
// Response: APIResponse<MeResponse>
func nicknamePatchHandler(c echo.Context) error {
	identity, ok := identityFrom(c)
	if !ok {
		return c.JSONPretty(http.StatusInternalServerError, APIResponse{
			Code:    500,
			Message: "identity unavailable",
		}, "  ")
	}
	if !identity.Anonymous {
		return c.JSONPretty(http.StatusConflict, APIResponse{
			Code:    409,
			Message: "nickname is only available to anonymous callers",
		}, "  ")
	}
	var req nicknamePatchRequest
	if err := c.Bind(&req); err != nil {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{
			Code:    400,
			Message: "invalid request body: " + err.Error(),
		}, "  ")
	}
	name, err := normalizeNickname(req.Nickname)
	if err != nil {
		return c.JSONPretty(http.StatusBadRequest, APIResponse{Code: 400, Message: err.Error()}, "  ")
	}
	setNicknameCookie(c, name)
	identity.Name = name
	identity.Nickname = name
	return meHandler(c)
}
