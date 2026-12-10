package privacy

import (
	"testing"

	"github.com/prebid/openrtb/v20/openrtb2"
	"github.com/prebid/prebid-server/v4/openrtb_ext"
	"github.com/stretchr/testify/assert"
)

func TestUserInProhibitedGeoState(t *testing.T) {
	tests := []struct {
		name             string
		userRegion       string
		userCountry      string
		deviceRegion     string
		deviceCountry    string
		prohibitedStates []string
		expected         bool
	}{
		{
			name:             "empty prohibited list returns false",
			userRegion:       "MD",
			prohibitedStates: []string{},
			expected:         false,
		},
		{
			name:             "nil prohibited list returns false",
			userRegion:       "MD",
			prohibitedStates: nil,
			expected:         false,
		},
		{
			name:             "user geo region matches prohibited state",
			userRegion:       "MD",
			prohibitedStates: []string{"MD", "NJ", "CT", "VA", "OR"},
			expected:         true,
		},
		{
			name:             "device geo region matches prohibited state",
			deviceRegion:     "OR",
			prohibitedStates: []string{"MD", "NJ", "CT", "VA", "OR"},
			expected:         true,
		},
		{
			name:             "case insensitive match",
			userRegion:       "md",
			prohibitedStates: []string{"MD"},
			expected:         true,
		},
		{
			name:             "state not in prohibited list",
			userRegion:       "CA",
			prohibitedStates: []string{"MD", "NJ", "CT", "VA", "OR"},
			expected:         false,
		},
		{
			name:             "no geo data returns false",
			prohibitedStates: []string{"MD", "NJ"},
			expected:         false,
		},
		{
			name:             "user geo takes precedence over non-matching device geo",
			userRegion:       "MD",
			deviceRegion:     "CA",
			prohibitedStates: []string{"MD"},
			expected:         true,
		},
		{
			name:             "device geo matches when user geo does not",
			userRegion:       "CA",
			deviceRegion:     "NJ",
			prohibitedStates: []string{"NJ"},
			expected:         true,
		},
		{
			name:             "configured states are case insensitive",
			userRegion:       "MD",
			prohibitedStates: []string{"md"},
			expected:         true,
		},
		{
			name:             "US alpha-3 country matches",
			userRegion:       "MD",
			userCountry:      "USA",
			prohibitedStates: []string{"MD"},
			expected:         true,
		},
		{
			name:             "US alpha-2 country matches, case insensitive",
			userRegion:       "MD",
			userCountry:      "us",
			prohibitedStates: []string{"MD"},
			expected:         true,
		},
		{
			name:             "same region code in another country does not match",
			userRegion:       "MD",
			userCountry:      "ESP",
			deviceRegion:     "CT",
			deviceCountry:    "ESP",
			prohibitedStates: []string{"MD", "CT"},
			expected:         false,
		},
		{
			name:             "device in a prohibited US state matches when user geo is in another country",
			userRegion:       "CT",
			userCountry:      "ESP",
			deviceRegion:     "CT",
			deviceCountry:    "USA",
			prohibitedStates: []string{"CT"},
			expected:         true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := &openrtb2.BidRequest{}

			if tc.userRegion != "" {
				req.User = &openrtb2.User{
					Geo: &openrtb2.Geo{Region: tc.userRegion, Country: tc.userCountry},
				}
			}

			if tc.deviceRegion != "" {
				req.Device = &openrtb2.Device{
					Geo: &openrtb2.Geo{Region: tc.deviceRegion, Country: tc.deviceCountry},
				}
			}

			wrapper := &openrtb_ext.RequestWrapper{BidRequest: req}
			result := UserInProhibitedGeoState(wrapper, NewUSStates(tc.prohibitedStates))
			assert.Equal(t, tc.expected, result)
		})
	}
}
