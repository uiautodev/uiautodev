package cluster

import (
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/uiautodev/uiautodev/webserver/device"
)

func TestForwardLocationError(t *testing.T) {
	assert.NoError(t, forwardLocationError(nil))

	unsupported := forwardLocationError(fmt.Errorf("failed to set location: %s", device.ErrLocationUnsupported))
	require.ErrorIs(t, unsupported, device.ErrLocationUnsupported)

	clearUnsupported := forwardLocationError(fmt.Errorf("failed to clear location: %s", device.ErrLocationClearUnsupported))
	require.ErrorIs(t, clearUnsupported, device.ErrLocationClearUnsupported)

	altitudeUnsupported := forwardLocationError(fmt.Errorf("failed to set location: %s", device.ErrLocationAltitudeUnsupported))
	require.ErrorIs(t, altitudeUnsupported, device.ErrLocationAltitudeUnsupported)

	generic := errors.New("failed to set location: device offline")
	assert.Equal(t, generic, forwardLocationError(generic))
}

func TestForwardSettingsError(t *testing.T) {
	assert.NoError(t, forwardSettingsError(nil))

	unsupported := forwardSettingsError(fmt.Errorf("failed to set language: %s", device.ErrSettingsUnsupported))
	require.ErrorIs(t, unsupported, device.ErrSettingsUnsupported)

	generic := errors.New("slave offline")
	assert.Equal(t, generic, forwardSettingsError(generic))
}

func TestForwardOpenURLError(t *testing.T) {
	assert.NoError(t, forwardOpenURLError(nil))

	unsupported := forwardOpenURLError(fmt.Errorf("failed to open url: %s", device.ErrOpenURLUnsupported))
	require.ErrorIs(t, unsupported, device.ErrOpenURLUnsupported)

	generic := errors.New("failed to open url: slave offline")
	assert.Equal(t, generic, forwardOpenURLError(generic))
}
