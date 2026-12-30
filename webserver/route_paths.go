package webserver

// Public route patterns that have compatibility aliases or are also matched by
// path-based middleware. Keeping them in one place prevents route
// registration, alias hiding, and presence checks from drifting apart.
const (
	mePath               = "/api/v1/me"
	legacyMeNicknamePath = "/api/v1/me/nickname"

	deviceUITreePath = "/api/v1/devices/:device_id/uitree"

	harmonyWirelessPath       = "/api/v1/harmony/wireless"
	harmonyWirelessTargetPath = "/api/v1/harmony/wireless/:address"

	deviceActionPressKeyPath        = "/api/v1/devices/:device_id/actions/press-key"
	deviceActionPressKeyLegacyPath  = "/api/v1/devices/:device_id/actions/press_key"
	deviceActionInputTextPath       = "/api/v1/devices/:device_id/actions/input-text"
	deviceActionInputTextLegacyPath = "/api/v1/devices/:device_id/actions/input_text"
	deviceActionClearTextPath       = "/api/v1/devices/:device_id/actions/clear-text"
	deviceActionClearTextLegacyPath = "/api/v1/devices/:device_id/actions/clear_text"
	deviceActionOpenURLPath         = "/api/v1/devices/:device_id/actions/open-url"
	deviceActionOpenURLLegacyPath   = "/api/v1/devices/:device_id/actions/open_url"
	deviceActionTapPath             = "/api/v1/devices/:device_id/actions/tap"
	deviceActionLongPressPath       = "/api/v1/devices/:device_id/actions/long-press"
	deviceActionSwipePath           = "/api/v1/devices/:device_id/actions/swipe"
	uiXPathQueryPath                = "/api/v1/ui/xpath-query"
	uiXPathQueryLegacyPath          = "/api/v1/ui/xpath_query"

	serverConfigPath = "/api/v1/server/config"

	settingsAccessPath = "/api/v1/settings/access"
	settingsJevPath    = "/api/v1/settings/jev"
	settingsMytPath    = "/api/v1/settings/myt"
	settingsOpenAIPath = "/api/v1/settings/openai"
	settingsMarketPath = "/api/v1/settings/market"
	settingsLocalePath = "/api/v1/settings/locale"
)
