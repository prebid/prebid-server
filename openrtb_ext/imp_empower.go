package openrtb_ext

import "encoding/json"

// ExtImpEmpower defines the contract for bidrequest.imp[i].ext.prebid.bidder.empower
type ExtImpEmpower struct {
	Zone json.Number `json:"zone"`
	Site string      `json:"site,omitempty"`
}
