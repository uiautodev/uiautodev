package device

import (
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDeviceLocationValidate(t *testing.T) {
	validAltitude := 10.0
	tests := []struct {
		name     string
		location DeviceLocation
		wantErr  string
	}{
		{name: "zero", location: DeviceLocation{}},
		{name: "bounds", location: DeviceLocation{Latitude: -90, Longitude: 180}},
		{name: "altitude", location: DeviceLocation{Latitude: 31.2, Longitude: 121.4, Altitude: &validAltitude}},
		{name: "lat nan", location: DeviceLocation{Latitude: math.NaN()}, wantErr: "latitude"},
		{name: "lat inf", location: DeviceLocation{Latitude: math.Inf(1)}, wantErr: "latitude"},
		{name: "lat high", location: DeviceLocation{Latitude: 90.5}, wantErr: "between -90 and 90"},
		{name: "lat low", location: DeviceLocation{Latitude: -90.5}, wantErr: "between -90 and 90"},
		{name: "lon nan", location: DeviceLocation{Longitude: math.NaN()}, wantErr: "longitude"},
		{name: "lon inf", location: DeviceLocation{Longitude: math.Inf(-1)}, wantErr: "longitude"},
		{name: "lon high", location: DeviceLocation{Longitude: 180.5}, wantErr: "between -180 and 180"},
		{name: "lon low", location: DeviceLocation{Longitude: -180.5}, wantErr: "between -180 and 180"},
		{name: "altitude nan", location: DeviceLocation{Altitude: ptrFloat(math.NaN())}, wantErr: "altitude"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.location.Validate()
			if tt.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}
}

func ptrFloat(v float64) *float64 { return &v }
