package webserver

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/uiautodev/uiautodev/webserver/device"
)

func TestMCPSetLanguage(t *testing.T) {
	stub := &stubDeviceSettingsDevice{}
	withMCPLocationDevice(t, stub)

	result, err := mcpSetLanguageHandler(context.Background(), newMCPLocationRequest(map[string]any{
		"device_id": "x-test",
		"language":  "zh_CN",
	}))
	require.NoError(t, err)
	assert.Equal(t, "zh-CN", stub.language)
	data := mcpResultJSON(t, result)
	assert.Equal(t, "zh-CN", data["language"])
	assert.NotEmpty(t, data["note"])
}

func TestMCPSetCountry(t *testing.T) {
	stub := &stubDeviceSettingsDevice{}
	withMCPLocationDevice(t, stub)

	result, err := mcpSetCountryHandler(context.Background(), newMCPLocationRequest(map[string]any{
		"device_id": "x-test",
		"country":   "cn",
	}))
	require.NoError(t, err)
	assert.Equal(t, "CN", stub.country)
	data := mcpResultJSON(t, result)
	assert.Equal(t, "CN", data["country"])
}

func TestMCPSetTimezone(t *testing.T) {
	stub := &stubDeviceSettingsDevice{}
	withMCPLocationDevice(t, stub)

	result, err := mcpSetTimezoneHandler(context.Background(), newMCPLocationRequest(map[string]any{
		"device_id": "x-test",
		"timezone":  "Asia/Shanghai",
	}))
	require.NoError(t, err)
	assert.Equal(t, "Asia/Shanghai", stub.timezone)
	data := mcpResultJSON(t, result)
	assert.Equal(t, "Asia/Shanghai", data["timezone"])
}

func TestMCPSetDeviceSettingsValidation(t *testing.T) {
	stub := &stubDeviceSettingsDevice{}
	withMCPLocationDevice(t, stub)

	_, err := mcpSetLanguageHandler(context.Background(), newMCPLocationRequest(map[string]any{"device_id": "x-test", "language": "bad language"}))
	require.Error(t, err)
	_, err = mcpSetCountryHandler(context.Background(), newMCPLocationRequest(map[string]any{"device_id": "x-test", "country": "CHN"}))
	require.Error(t, err)
	_, err = mcpSetTimezoneHandler(context.Background(), newMCPLocationRequest(map[string]any{"device_id": "x-test", "timezone": "../UTC"}))
	require.Error(t, err)
	_, err = mcpSetLanguageHandler(context.Background(), newMCPLocationRequest(map[string]any{"device_id": "x-test"}))
	require.Error(t, err)
	assert.Empty(t, stub.language)
	assert.Empty(t, stub.country)
	assert.Empty(t, stub.timezone)
}

func TestMCPSetDeviceSettingsUnsupported(t *testing.T) {
	withMCPLocationDevice(t, &stubTapDevice{})
	_, err := mcpSetLanguageHandler(context.Background(), newMCPLocationRequest(map[string]any{"device_id": "x-test", "language": "zh-CN"}))
	require.ErrorIs(t, err, device.ErrSettingsUnsupported)
	_, err = mcpSetCountryHandler(context.Background(), newMCPLocationRequest(map[string]any{"device_id": "x-test", "country": "CN"}))
	require.ErrorIs(t, err, device.ErrSettingsUnsupported)
	_, err = mcpSetTimezoneHandler(context.Background(), newMCPLocationRequest(map[string]any{"device_id": "x-test", "timezone": "Asia/Shanghai"}))
	require.ErrorIs(t, err, device.ErrSettingsUnsupported)
}
