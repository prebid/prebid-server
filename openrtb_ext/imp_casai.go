package openrtb_ext

// ExtImpCasai defines the contract for bidrequest.imp[i].ext.prebid.bidder.casai
type ExtImpCasai struct {
	SupplyID string `json:"supplyId"`
	Region   string `json:"region"`
}
