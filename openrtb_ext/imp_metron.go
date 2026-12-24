package openrtb_ext

// ExtImpMetron carries the per-impression params for the Metron bidder.
// siteId is required. placementId is written to imp.tagid and imp.ext.placementId
// when present; otherwise the request tagid is kept. publisherId is accepted and
// ignored: the Metron endpoint fills publisher from the site document.
type ExtImpMetron struct {
	PlacementID string `json:"placementId,omitempty"`
	SiteID      string `json:"siteId"`
	PublisherID string `json:"publisherId,omitempty"`
}
