package openrtb_ext

// ImpExtAmlimedia defines the contract for bidrequest.imp[i].ext.prebid.bidder.amlimedia
type ImpExtAmlimedia struct {
	// PID is the placement id from the Amli Media dashboard (string or number).
	PID any `json:"pid"`
	// Test set to 1 enables non-billable test creatives.
	Test *int `json:"test,omitempty"`
	// BidFloor is an optional static floor in USD when the floors module did not set one.
	BidFloor *float64 `json:"bidfloor,omitempty"`
}
