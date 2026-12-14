package doohcreativeapproval

import (
	"fmt"
	"slices"
	"strings"

	"github.com/prebid/prebid-server/v4/exchange/entities"
	"github.com/prebid/prebid-server/v4/hooks/hookstage"
	"github.com/prebid/prebid-server/v4/openrtb_ext"
)

// Only seats with removals need a mutation. Within each seat, duplicate
// creative IDs share the same decision, even if a refresh finishes mid-auction.
type approvalFilter map[openrtb_ext.BidderName]map[string]bool

func (m *Module) planApprovalFilter(
	cfg moduleConfig,
	accountID string,
	responses map[openrtb_ext.BidderName]*entities.PbsOrtbSeatBid,
) (approvalFilter, []approvalRefresh, []string) {
	filter := make(approvalFilter)
	var refreshes []approvalRefresh
	var missingIDs int

	for bidder, seat := range responses {
		if seat == nil || len(seat.Bids) == 0 {
			continue
		}
		if _, exempt := cfg.ExemptBidders[strings.ToLower(bidder.String())]; exempt {
			continue
		}

		approved := make(map[string]bool, len(seat.Bids))
		for _, bid := range seat.Bids {
			if bid == nil || bid.Bid == nil || strings.TrimSpace(bid.Bid.CrID) == "" {
				missingIDs++
				filter[bidder] = approved
				continue
			}
			crid := bid.Bid.CrID
			if _, seen := approved[crid]; seen {
				continue
			}

			id := creativeApprovalID(accountID, bidder, crid)
			key := cfg.cachePrefix + id
			cached, found := m.cache.get(key)
			approved[crid] = cached.Status == approvalStatusApproved
			if !approved[crid] {
				filter[bidder] = approved
			}
			if !found || cached.RefreshDue {
				refreshes = append(refreshes, approvalRefresh{
					Key:      key,
					Creative: newCreativeApproval(id, bidder, bid),
				})
			}
		}
	}

	var warnings []string
	if missingIDs > 0 {
		warnings = append(warnings, fmt.Sprintf("DOOH creative approval removed %d bid(s) with missing bid.crid", missingIDs))
	}
	return filter, refreshes, warnings
}

func (filter approvalFilter) apply(payload hookstage.AllProcessedBidResponsesPayload) (hookstage.AllProcessedBidResponsesPayload, error) {
	// Use the current bids so earlier hook mutations are preserved.
	for bidder, approved := range filter {
		seat := payload.Responses[bidder]
		if seat == nil {
			continue
		}
		seat.Bids = slices.DeleteFunc(seat.Bids, func(bid *entities.PbsOrtbBid) bool {
			return bid == nil || bid.Bid == nil || !approved[bid.Bid.CrID]
		})
		if len(seat.Bids) == 0 && len(seat.FledgeAuctionConfigs) == 0 {
			delete(payload.Responses, bidder)
		}
	}
	return payload, nil
}
