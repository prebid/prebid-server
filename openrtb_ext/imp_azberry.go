package openrtb_ext

// ExtImpAzberry defines the contract for bidrequest.imp[i].ext.prebid.bidder.azberry
type ExtImpAzberry struct {
	// SID is the publisher id that Azberry issues. The adapter does not
	// interpret it and only puts it in the endpoint URL.
	SID string `json:"sid"`
}
