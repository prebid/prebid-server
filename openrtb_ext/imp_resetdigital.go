package openrtb_ext

type ImpExtResetDigital struct {
	PlacementID string `json:"placement_id"`
	// ZoneID carries the placement ID in the shape Prebid.js sends,
	// zoneId.placement_id, so publishers can use one param shape.
	ZoneID *ImpExtResetDigitalZoneID `json:"zoneId,omitempty"`
}

type ImpExtResetDigitalZoneID struct {
	PlacementID      string `json:"placement_id"`
	PlacementIDCamel string `json:"placementId"`
}

// ResolvePlacementID returns the top-level placement_id when set,
// otherwise the nested zoneId value.
func (e ImpExtResetDigital) ResolvePlacementID() string {
	if e.PlacementID != "" {
		return e.PlacementID
	}
	if e.ZoneID != nil {
		if e.ZoneID.PlacementID != "" {
			return e.ZoneID.PlacementID
		}
		return e.ZoneID.PlacementIDCamel
	}
	return ""
}
