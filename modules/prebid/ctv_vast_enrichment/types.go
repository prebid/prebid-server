// Package ctv_vast_enrichment provides CTV VAST processing capabilities for Prebid Server.
// It includes bid selection, VAST enrichment, and formatting for various receivers.
package ctv_vast_enrichment

import "github.com/prebid/prebid-server/v4/modules/prebid/ctv_vast_enrichment/types"

// The shared types live in the types subpackage so that this package can import
// its enrich subpackage without an import cycle. These aliases keep the public
// names of this package unchanged.
type (
	ReceiverType      = types.ReceiverType
	SelectionStrategy = types.SelectionStrategy
	CollisionPolicy   = types.CollisionPolicy
	VastResult        = types.VastResult
	SelectedBid       = types.SelectedBid
	CanonicalMeta     = types.CanonicalMeta
	ReceiverConfig    = types.ReceiverConfig
	PlacementRules    = types.PlacementRules
	PricingRules      = types.PricingRules
	AdvertiserRules   = types.AdvertiserRules
	CategoryRules     = types.CategoryRules
	BidSelector       = types.BidSelector
	Enricher          = types.Enricher
	EnrichedAd        = types.EnrichedAd
	Formatter         = types.Formatter
)

const (
	ReceiverGAMSSU       = types.ReceiverGAMSSU
	ReceiverGeneric      = types.ReceiverGeneric
	SelectionSingle      = types.SelectionSingle
	SelectionTopN        = types.SelectionTopN
	SelectionBalanced    = types.SelectionBalanced
	SelectionMaxRevenue  = types.SelectionMaxRevenue
	SelectionMinDuration = types.SelectionMinDuration
	CollisionReject      = types.CollisionReject
	CollisionWarn        = types.CollisionWarn
	CollisionIgnore      = types.CollisionIgnore
	CollisionVastWins    = types.CollisionVastWins
)
