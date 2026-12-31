package ctv_vast_enrichment

import (
	"context"
	"encoding/json"

	"github.com/prebid/prebid-server/v4/adapters"
	"github.com/prebid/prebid-server/v4/hooks/hookstage"
	"github.com/prebid/prebid-server/v4/modules/moduledeps"
	"github.com/prebid/prebid-server/v4/modules/prebid/ctv_vast_enrichment/enrich"
	"github.com/prebid/prebid-server/v4/modules/prebid/ctv_vast_enrichment/model"
	"github.com/prebid/prebid-server/v4/openrtb_ext"
)

// Builder creates a new CTV VAST enrichment module instance.
// It parses the host-level configuration and initializes the module with the VAST enricher.
func Builder(cfg json.RawMessage, deps moduledeps.ModuleDeps) (interface{}, error) {
	var hostCfg CTVVastConfig
	if len(cfg) > 0 {
		if err := json.Unmarshal(cfg, &hostCfg); err != nil {
			return nil, err
		}
	}

	return Module{
		hostConfig: hostCfg,
		enricher:   enrich.NewEnricher(),
	}, nil
}

// Module implements the CTV VAST enrichment functionality as a PBS hook module.
// It processes raw bidder responses to enrich VAST XML with additional metadata
// such as pricing, categories, and advertiser information.
type Module struct {
	hostConfig CTVVastConfig
	enricher   Enricher
}

// HandleRawBidderResponseHook processes bidder responses to enrich VAST XML.
// For each video bid whose AdM is an InLine VAST, the hook:
//   - Parses the VAST XML from the bid's AdM
//   - Enriches the first Ad with pricing, category, and advertiser metadata
//   - Writes only the changed elements back into the AdM, leaving the rest as it was
//
// Limitation: this stage runs before currency conversion and bid adjustments, so
// <Pricing> carries the bidder's own price and currency, which can differ from the
// price PBS returns for the bid. The design places this module at exitpoint; moving
// it there depends on the GET interface (https://github.com/prebid/prebid-server/pull/4820).
//
// The enrichment is controlled by the module configuration at host and account levels.
// If enrichment is disabled, or nothing changes, the response passes through unchanged.
func (m Module) HandleRawBidderResponseHook(
	ctx context.Context,
	miCtx hookstage.ModuleInvocationContext,
	payload hookstage.RawBidderResponsePayload,
) (hookstage.HookResult[hookstage.RawBidderResponsePayload], error) {
	result := hookstage.HookResult[hookstage.RawBidderResponsePayload]{}

	// Parse account-level config if present
	var accountCfg *CTVVastConfig
	if len(miCtx.AccountConfig) > 0 {
		var cfg CTVVastConfig
		if err := json.Unmarshal(miCtx.AccountConfig, &cfg); err != nil {
			return result, err
		}
		accountCfg = &cfg
	}

	// Merge configurations: host < account
	mergedCfg := MergeCTVVastConfig(&m.hostConfig, accountCfg, nil)

	// Check if module is enabled; nil is treated as disabled (explicit opt-in required)
	if !mergedCfg.IsEnabled() {
		return result, nil
	}

	// No bids to process
	if payload.BidderResponse == nil || len(payload.BidderResponse.Bids) == 0 {
		return result, nil
	}

	receiverCfg := mergedCfg.ReceiverConfig()

	// Tests may construct Module{} directly, without Builder.
	enricher := m.enricher
	if enricher == nil {
		enricher = enrich.NewEnricher()
	}

	// BidderResponse.Currency is the currency the bidder priced its bids in.
	// When it is empty, PBS core treats the price as USD right after this hook
	// (exchange/bidder.go), so the VAST must say USD too, whatever default_currency is.
	bidCurrency := payload.BidderResponse.Currency
	if bidCurrency == "" {
		bidCurrency = "USD"
	}

	// modifiedBids is allocated only when the first bid actually changes.
	var modifiedBids []*adapters.TypedBid

	for i, typedBid := range payload.BidderResponse.Bids {
		enrichedAdM, changed := enrichAdM(typedBid, payload.Bidder, bidCurrency, receiverCfg, enricher)
		if !changed {
			if modifiedBids != nil {
				modifiedBids = append(modifiedBids, typedBid)
			}
			continue
		}

		// First change: copy the bids before this one as they were.
		if modifiedBids == nil {
			modifiedBids = make([]*adapters.TypedBid, i, len(payload.BidderResponse.Bids))
			copy(modifiedBids, payload.BidderResponse.Bids[:i])
		}
		modifiedBids = append(modifiedBids, withAdM(typedBid, enrichedAdM))
	}

	if modifiedBids != nil {
		changeSet := hookstage.ChangeSet[hookstage.RawBidderResponsePayload]{}
		changeSet.RawBidderResponse().Bids().UpdateBids(modifiedBids)
		result.ChangeSet = changeSet
	}

	return result, nil
}

// enrichAdM returns the bid's AdM with the enrichment applied, and whether it changed.
// Only video bids whose first Ad is InLine are enriched; anything else is left untouched.
func enrichAdM(typedBid *adapters.TypedBid, bidder string, currency string, cfg ReceiverConfig, enricher Enricher) (string, bool) {
	if typedBid == nil || typedBid.Bid == nil {
		return "", false
	}
	bid := typedBid.Bid

	// Explicit type check prevents banner/native AdM from being parsed as VAST
	if typedBid.BidType != openrtb_ext.BidTypeVideo || bid.AdM == "" {
		return "", false
	}

	vastDoc, err := model.ParseVastAdm(bid.AdM)
	if err != nil {
		return "", false
	}

	ad := model.ExtractFirstAd(vastDoc)
	if ad == nil || ad.InLine == nil {
		// Wrapper ads are out of scope (no unwinding): keep them byte for byte.
		return "", false
	}
	inlineBeforeEnrichment := ad.DeepCopy().InLine

	meta := CanonicalMeta{
		BidID:    bid.ID,
		ImpID:    bid.ImpID,
		DealID:   bid.DealID,
		Seat:     bidder,
		Price:    bid.Price,
		Currency: currency,
		Adomain:  primaryDomain(bid.ADomain),
		Cats:     bid.Cat,
		DurSec:   int(bid.Dur),
	}

	if _, err := enricher.Enrich(ad, meta, cfg); err != nil {
		return "", false
	}

	enrichedAdM, changed, err := model.ApplyInLineChanges(bid.AdM, inlineBeforeEnrichment, ad.InLine)
	if err != nil {
		return "", false
	}
	return enrichedAdM, changed
}

// withAdM returns a copy of typedBid whose bid carries adm. The original bid is not modified.
func withAdM(typedBid *adapters.TypedBid, adm string) *adapters.TypedBid {
	bid := *typedBid.Bid
	bid.AdM = adm

	copied := *typedBid
	copied.Bid = &bid
	return &copied
}

// primaryDomain returns the first domain from a slice, or empty string if none.
// VAST <Advertiser> is a single human-readable string — joining multiple domains is non-standard.
func primaryDomain(domains []string) string {
	if len(domains) == 0 {
		return ""
	}
	return domains[0]
}
