package openrtb_ext

import "github.com/prebid/prebid-server/v4/util/jsonutil"

// ExtImpRediads defines the contract for bidrequest.imp[i].ext.prebid.bidder.rediads.
// account_id and slot may be sent as a string or a number.
type ExtImpRediads struct {
	AccountID jsonutil.IntString `json:"account_id"`
	Slot      jsonutil.IntString `json:"slot"`
	Endpoint  string             `json:"endpoint"`
}
