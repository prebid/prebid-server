package privacy

import (
	"strings"

	"github.com/prebid/openrtb/v20/openrtb2"
	"github.com/prebid/prebid-server/v4/openrtb_ext"
)

// USStates is a set of uppercase US state codes, as found in geo.region.
type USStates map[string]struct{}

// NewUSStates builds the set once from the host configuration, so each request only does lookups.
func NewUSStates(states []string) USStates {
	set := make(USStates, len(states))
	for _, state := range states {
		set[strings.ToUpper(state)] = struct{}{}
	}
	return set
}

// UserInProhibitedGeoState returns true when the user or device geo is in one of the
// states where the sale of precise geo data is banned.
// Returns false when prohibitedStates is empty (feature is opt-in).
func UserInProhibitedGeoState(reqWrapper *openrtb_ext.RequestWrapper, prohibitedStates USStates) bool {
	if len(prohibitedStates) == 0 {
		return false
	}

	req := reqWrapper.BidRequest
	if req == nil {
		return false
	}

	if req.User != nil && geoInStates(req.User.Geo, prohibitedStates) {
		return true
	}

	if req.Device != nil && geoInStates(req.Device.Geo, prohibitedStates) {
		return true
	}

	return false
}

// geoInStates matches geo.region against US state codes. ISO-3166-2 region codes are only
// unique within a country (CT and MD are also regions of Spain), so a geo whose country is
// set to anything but the US never matches. A geo without a country still matches.
func geoInStates(geo *openrtb2.Geo, states USStates) bool {
	if geo == nil {
		return false
	}

	if geo.Country != "" && !isUnitedStates(geo.Country) {
		return false
	}

	_, ok := states[strings.ToUpper(geo.Region)]
	return ok
}

// isUnitedStates accepts the ISO-3166-1 alpha-3 code that OpenRTB specifies, and the alpha-2
// code that some sources send.
func isUnitedStates(country string) bool {
	return strings.EqualFold(country, "USA") || strings.EqualFold(country, "US")
}
