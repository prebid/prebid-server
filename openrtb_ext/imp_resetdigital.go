package openrtb_ext

type ImpExtResetDigital struct {
	PubID string `json:"pubId"`
	// Deprecated: PlacementID is only used as a fallback for PubID and will be removed in the next major release.
	PlacementID string `json:"placement_id"`
}
