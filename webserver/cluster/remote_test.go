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

	generic := errors.New("failed to set location: device offline")
	assert.Equal(t, generic, forwardLocationError(generic))
}
