package exchange

import (
	"context"
	"errors"
	"fmt"
	"math"
	"runtime/debug"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/prebid/prebid-server/v4/analytics"
	"github.com/prebid/prebid-server/v4/config"
	"github.com/prebid/prebid-server/v4/currency"
	"github.com/prebid/prebid-server/v4/dsa"
	"github.com/prebid/prebid-server/v4/errortypes"
	"github.com/prebid/prebid-server/v4/exchange/entities"
	"github.com/prebid/prebid-server/v4/floors"
	"github.com/prebid/prebid-server/v4/logger"
	"github.com/prebid/prebid-server/v4/openrtb_ext"
	"github.com/prebid/prebid-server/v4/util/ptrutil"
)

// defaultDealPriority is the priority of a bid without deal metadata, the same as in Prebid.js
const defaultDealPriority = 12

// maxTMaxMS is the largest tmax_ms that fits in a time.Duration
const maxTMaxMS = int64(math.MaxInt64 / time.Millisecond)

// bidRanker picks the better of two bids for an imp
type bidRanker struct {
	adServer *openrtb_ext.ExtRequestPrebidAdServer
	// priority_offsets by lower case bidder code
	offsets     map[string]int
	preferDeals bool
}

func newBidRanker(adServer *openrtb_ext.ExtRequestPrebidAdServer, preferDeals bool) bidRanker {
	if adServer == nil || !adServer.AllowPriority {
		return bidRanker{preferDeals: preferDeals}
	}
	codes := make([]string, 0, len(adServer.PriorityOffsets))
	for code := range adServer.PriorityOffsets {
		codes = append(codes, code)
	}
	sort.Strings(codes)
	offsets := make(map[string]int, len(codes))
	for _, code := range codes {
		// of the keys that differ only by case, the first in alphabetical order is used
		if _, ok := offsets[strings.ToLower(code)]; !ok {
			offsets[strings.ToLower(code)] = adServer.PriorityOffsets[code]
		}
	}
	return bidRanker{adServer: adServer, offsets: offsets, preferDeals: preferDeals}
}

// better returns true if bid wins against other. The order is priority (lower wins), preferDeals,
// deal value, position of the bidder in apb.
func (r bidRanker) better(bid *entities.PbsOrtbBid, bidder openrtb_ext.BidderName, other *entities.PbsOrtbBid, otherBidder openrtb_ext.BidderName) bool {
	if r.adServer == nil {
		return isNewWinningBid(bid.Bid, other.Bid, r.preferDeals)
	}

	priority := r.priority(bid, bidder)
	otherPriority := r.priority(other, otherBidder)
	if priority != otherPriority {
		return priority < otherPriority
	}

	if r.preferDeals {
		if len(other.Bid.DealID) > 0 && len(bid.Bid.DealID) == 0 {
			return false
		}
		if len(other.Bid.DealID) == 0 && len(bid.Bid.DealID) > 0 {
			return true
		}
	}

	value := dealValue(bid)
	otherValue := dealValue(other)
	if value != otherValue {
		return value > otherValue
	}
	return r.position(bidder) < r.position(otherBidder)
}

// priority returns the deal priority plus the offset of the bidder
func (r bidRanker) priority(bid *entities.PbsOrtbBid, bidder openrtb_ext.BidderName) int {
	if bid.Deal == nil {
		return defaultDealPriority
	}
	priority := defaultDealPriority
	if bid.Deal.Priority != nil {
		priority = *bid.Deal.Priority
	}
	return priority + r.offset(bidder)
}

// offset returns the priority_offsets value of the bidder: the exact key first, then without case
func (r bidRanker) offset(bidder openrtb_ext.BidderName) int {
	if offset, ok := r.adServer.PriorityOffsets[string(bidder)]; ok {
		return offset
	}
	return r.offsets[strings.ToLower(string(bidder))]
}

// position returns the index of the bidder in apb
func (r bidRanker) position(bidder openrtb_ext.BidderName) int {
	for i, code := range r.adServer.AllowPriorityBidders {
		if strings.EqualFold(code, string(bidder)) {
			return i
		}
	}
	return len(r.adServer.AllowPriorityBidders)
}

// dealValue returns the amount that decides between bids of the same priority
func dealValue(bid *entities.PbsOrtbBid) float64 {
	if bid.Deal != nil {
		if bid.Deal.PriorityAdjustedCPM != nil {
			return *bid.Deal.PriorityAdjustedCPM
		}
		if bid.Deal.CPM != nil {
			return *bid.Deal.CPM
		}
	}
	return bid.Bid.Price
}

type bidderCaller func(ctx context.Context, requests []BidderRequest, tmaxAdjustments *TmaxAdjustmentsPreprocessed) (map[openrtb_ext.BidderName]*entities.PbsOrtbSeatBid, map[openrtb_ext.BidderName]*seatResponseExtra, extraAuctionResponseInfo)

// adServerAuction calls the bidders according to request.ext.prebid.as
type adServerAuction struct {
	adServer    *openrtb_ext.ExtRequestPrebidAdServer
	request     *openrtb_ext.RequestWrapper
	conversions currency.Conversions
	// set only when the account adjusts floors by the bid adjustment factors
	floorAdjustments map[string]float64
	tmaxAdjustments  *TmaxAdjustmentsPreprocessed
	// nil when no bid is rejected by bid validation
	rejection func(bid *entities.PbsOrtbBid) (NonBidReason, string)
	// nil when price floors are disabled
	enforce floorEnforcer
	call    bidderCaller
	// nil unless an analytics module records this auction
	lifecycle *analytics.AuctionLifecycle
}

// adServerOutcome holds the result of adServerAuction for the response. It is nil unless ap is true.
type adServerOutcome struct {
	summary *openrtb_ext.ExtResponsePrebidAdServer
	// bidders left out by a short-circuit
	skipped []string
	// deals removed from the ad server bids, set by a short-circuit
	stripped []openrtb_ext.ExtResponseDebugAdServerStrippedDeal
	phases   *openrtb_ext.ExtResponseDebugAdServerPhases
	// deals considered for the floor of each imp
	floors map[string]openrtb_ext.ExtResponseDebugAdServerFloor
	errs   []error
	// nil when floors were not enforced on the ad server bids separately
	floorPass *adServerFloorPass
}

// adServerFloorPass holds the result of floor enforcement on the ad server bids
type adServerFloorPass struct {
	rateDecision *bool
	passed       map[*entities.PbsOrtbBid]struct{}
	errs         []error
	rejected     []*entities.PbsOrtbSeatBid
}

type floorEnforcer func(bids map[openrtb_ext.BidderName]*entities.PbsOrtbSeatBid, rateDecision *bool) (map[openrtb_ext.BidderName]*entities.PbsOrtbSeatBid, []error, []*entities.PbsOrtbSeatBid, *bool)

func newAdServerOutcome(adServer *openrtb_ext.ExtRequestPrebidAdServer) *adServerOutcome {
	if adServer == nil || !adServer.AllowPriority {
		return nil
	}
	return &adServerOutcome{summary: &openrtb_ext.ExtResponsePrebidAdServer{Mode: openrtb_ext.AdServerModeParallel}}
}

func (a adServerAuction) getBids(ctx context.Context, requests []BidderRequest) (map[openrtb_ext.BidderName]*entities.PbsOrtbSeatBid, map[openrtb_ext.BidderName]*seatResponseExtra, extraAuctionResponseInfo, *adServerOutcome) {
	outcome := newAdServerOutcome(a.adServer)
	if outcome == nil {
		bids, extra, info := a.call(ctx, requests, a.tmaxAdjustments)
		return bids, extra, info, nil
	}

	var adServers, others []BidderRequest
	for _, request := range requests {
		if a.adServer.Trusts(string(request.BidderName)) {
			adServers = append(adServers, request)
		} else {
			others = append(others, request)
		}
	}
	preAuction := a.adServer.Mode == openrtb_ext.AdServerModePreAuction
	shortCircuit := a.adServer.ShortCircuit != nil && a.adServer.ShortCircuit.Enabled
	if len(adServers) == 0 || (!preAuction && !shortCircuit) {
		bids, extra, info := a.call(ctx, requests, a.tmaxAdjustments)
		return bids, extra, info, outcome
	}

	if preAuction {
		outcome.summary.Mode = openrtb_ext.AdServerModePreAuction
		return a.getBidsPreAuction(ctx, adServers, others, shortCircuit, outcome)
	}
	return a.getBidsWithShortCircuit(ctx, adServers, others, outcome)
}

// getBidsWithShortCircuit calls all bidders at the same time and stops waiting for the bidders
// outside apb after a short-circuit
func (a adServerAuction) getBidsWithShortCircuit(ctx context.Context, adServers, others []BidderRequest, outcome *adServerOutcome) (map[openrtb_ext.BidderName]*entities.PbsOrtbSeatBid, map[openrtb_ext.BidderName]*seatResponseExtra, extraAuctionResponseInfo, *adServerOutcome) {
	// the other bidders share the hook executor of the request, so every return waits for them
	start := time.Now()
	othersCtx, stopOthers := context.WithCancel(ctx)
	defer stopOthers()
	othersDone := a.callInBackground(othersCtx, others)

	bids, extra, info := a.call(ctx, adServers, a.tmaxAdjustments)
	outcome.phases = &openrtb_ext.ExtResponseDebugAdServerPhases{AdServerMS: time.Since(start).Milliseconds()}
	bids, outcome.floorPass = a.enforceAdServerFloors(bids)
	if kept, ok := a.shortCircuit(bids); ok {
		stopOthers()
		result := <-othersDone
		outcome.stripped = strippedDeals(bids)
		outcome.skip(others)
		info.seatNonBidBuilder = rejectResponses(others, result.bids, info.seatNonBidBuilder)
		a.recordDroppedBids(bids, kept, extra)
		recordStoppedBidders(a.lifecycle, result)
		return kept, extra, info, outcome
	}
	result := <-othersDone
	if len(others) > 0 {
		outcome.phases.BiddersMS = ptrutil.ToPtr(result.elapsed.Milliseconds())
	}
	bids, extra, info = mergeBidderCalls(bids, extra, info, result)
	return bids, extra, info, outcome
}

// getBidsPreAuction calls the ad server adapters first and the other bidders after them
func (a adServerAuction) getBidsPreAuction(ctx context.Context, adServers, others []BidderRequest, shortCircuit bool, outcome *adServerOutcome) (map[openrtb_ext.BidderName]*entities.PbsOrtbSeatBid, map[openrtb_ext.BidderName]*seatResponseExtra, extraAuctionResponseInfo, *adServerOutcome) {
	start := time.Now()
	adServerCtx, cancel := ctx, context.CancelFunc(func() {})
	tmaxAdjustments := a.tmaxAdjustments
	if a.adServer.TMaxMS != nil && *a.adServer.TMaxMS > 0 {
		adServerCtx, cancel = context.WithTimeout(ctx, time.Duration(min(*a.adServer.TMaxMS, maxTMaxMS))*time.Millisecond)
		if tmaxAdjustments != nil {
			// the response is prepared after the other bidders, so tmax_ms does not include that time
			preparation := time.Duration(tmaxAdjustments.PBSResponsePreparationDuration) * time.Millisecond
			phaseEnd, _ := adServerCtx.Deadline()
			if deadline, ok := ctx.Deadline(); !ok || !phaseEnd.Add(preparation).After(deadline) {
				adjusted := *tmaxAdjustments
				adjusted.PBSResponsePreparationDuration = 0
				tmaxAdjustments = &adjusted
			}
		}
		for _, request := range adServers {
			if request.BidRequest.TMax == 0 || request.BidRequest.TMax > *a.adServer.TMaxMS {
				request.BidRequest.TMax = *a.adServer.TMaxMS
			}
		}
	}
	bids, extra, info := a.call(adServerCtx, adServers, tmaxAdjustments)
	cancel()
	outcome.phases = &openrtb_ext.ExtResponseDebugAdServerPhases{AdServerMS: time.Since(start).Milliseconds()}
	deriveFloor := a.adServer.Floor != nil && a.adServer.Floor.Enabled
	if shortCircuit || deriveFloor {
		bids, outcome.floorPass = a.enforceAdServerFloors(bids)
	}

	if shortCircuit {
		if kept, ok := a.shortCircuit(bids); ok {
			outcome.stripped = strippedDeals(bids)
			outcome.skip(others)
			info.seatNonBidBuilder = rejectRequests(others, RequestBlockedOptimized, info.seatNonBidBuilder)
			a.recordDroppedBids(bids, kept, extra)
			for _, request := range others {
				recordSkippedBidder(a.lifecycle, request)
			}
			return kept, extra, info, outcome
		}
	}
	if len(others) == 0 {
		return bids, extra, info, outcome
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		bids, extra, info = a.getBidsWithoutTime(ctx, others, bids, extra, info)
		return bids, extra, info, outcome
	}
	if deriveFloor {
		outcome.summary.DerivedFloors, outcome.floors, outcome.errs = a.deriveFloors(bids, others)
	}
	othersStart := time.Now()
	elapsed := othersStart.Sub(start).Milliseconds()
	for _, request := range others {
		if request.BidRequest.TMax > 0 {
			request.BidRequest.TMax = max(request.BidRequest.TMax-elapsed, 1)
		}
	}
	var result bidderCallResult
	result.bids, result.extra, result.info = a.call(ctx, others, a.tmaxAdjustments)
	outcome.phases.BiddersMS = ptrutil.ToPtr(time.Since(othersStart).Milliseconds())
	bids, extra, info = mergeBidderCalls(bids, extra, info, result)
	return bids, extra, info, outcome
}

// getBidsWithoutTime returns the stored bid responses of the bidders and gives a timeout error for the imps that need a call
func (a adServerAuction) getBidsWithoutTime(ctx context.Context, others []BidderRequest, bids map[openrtb_ext.BidderName]*entities.PbsOrtbSeatBid, extra map[openrtb_ext.BidderName]*seatResponseExtra, info extraAuctionResponseInfo) (map[openrtb_ext.BidderName]*entities.PbsOrtbSeatBid, map[openrtb_ext.BidderName]*seatResponseExtra, extraAuctionResponseInfo) {
	var stored, notCalled []BidderRequest
	for _, request := range others {
		if len(request.BidRequest.Imp) > 0 {
			notCalled = append(notCalled, request)
		}
		if len(request.BidderStoredResponses) > 0 {
			stored = append(stored, request)
		}
	}
	info.seatNonBidBuilder = rejectRequests(notCalled, ErrorTimeout, info.seatNonBidBuilder)
	for _, request := range notCalled {
		filterImps(a.lifecycle, string(request.BidderName), request.BidRequest.Imp, analytics.ErrorTimeout, analytics.ReasonDetailAdServerNoTime)
	}
	if len(stored) > 0 {
		// without imps the bidder makes no HTTP call
		for _, request := range stored {
			request.BidRequest.Imp = nil
		}
		var result bidderCallResult
		result.bids, result.extra, result.info = a.call(ctx, stored, a.tmaxAdjustments)
		bids, extra, info = mergeBidderCalls(bids, extra, info, result)
	}
	if extra == nil {
		extra = make(map[openrtb_ext.BidderName]*seatResponseExtra, len(notCalled))
	}
	for _, request := range notCalled {
		if extra[request.BidderName] == nil {
			extra[request.BidderName] = &seatResponseExtra{}
		}
		extra[request.BidderName].Errors = append(extra[request.BidderName].Errors, openrtb_ext.ExtBidderMessage{Code: errortypes.TimeoutErrorCode, Message: ctx.Err().Error()})
	}
	return bids, extra, info
}

// callInBackground calls the bidders in a goroutine. A panic gives an empty result.
func (a adServerAuction) callInBackground(ctx context.Context, requests []BidderRequest) <-chan bidderCallResult {
	done := make(chan bidderCallResult, 1)
	if len(requests) == 0 {
		done <- bidderCallResult{}
		return done
	}
	go func() {
		var result bidderCallResult
		start := time.Now()
		defer func() {
			if r := recover(); r != nil {
				logger.Errorf("OpenRTB auction recovered panic while calling the bidders outside request.ext.prebid.as.apb: %v. Stack trace is: %v", r, string(debug.Stack()))
			}
			result.elapsed = time.Since(start)
			done <- result
		}()
		result.bids, result.extra, result.info = a.call(ctx, requests, a.tmaxAdjustments)
	}()
	return done
}

type bidderCallResult struct {
	bids    map[openrtb_ext.BidderName]*entities.PbsOrtbSeatBid
	extra   map[openrtb_ext.BidderName]*seatResponseExtra
	info    extraAuctionResponseInfo
	elapsed time.Duration
}

func mergeBidderCalls(bids map[openrtb_ext.BidderName]*entities.PbsOrtbSeatBid, extra map[openrtb_ext.BidderName]*seatResponseExtra, info extraAuctionResponseInfo, other bidderCallResult) (map[openrtb_ext.BidderName]*entities.PbsOrtbSeatBid, map[openrtb_ext.BidderName]*seatResponseExtra, extraAuctionResponseInfo) {
	if bids == nil {
		bids = make(map[openrtb_ext.BidderName]*entities.PbsOrtbSeatBid, len(other.bids))
	}
	for seat, seatBid := range other.bids {
		if existing, ok := bids[seat]; ok {
			existing.Bids = append(existing.Bids, seatBid.Bids...)
		} else {
			bids[seat] = seatBid
		}
	}
	if extra == nil {
		extra = make(map[openrtb_ext.BidderName]*seatResponseExtra, len(other.extra))
	}
	for bidder, bidderExtra := range other.extra {
		extra[bidder] = bidderExtra
	}

	info.bidsFound = info.bidsFound || other.info.bidsFound
	if !other.info.bidderResponseStartTime.IsZero() {
		info.bidderResponseStartTime = other.info.bidderResponseStartTime
	}
	if other.info.fledge != nil {
		if info.fledge == nil {
			info.fledge = other.info.fledge
		} else {
			info.fledge.AuctionConfigs = append(info.fledge.AuctionConfigs, other.info.fledge.AuctionConfigs...)
		}
	}
	if info.seatNonBidBuilder == nil {
		info.seatNonBidBuilder = other.info.seatNonBidBuilder
	} else {
		info.seatNonBidBuilder.append(other.info.seatNonBidBuilder)
	}
	return bids, extra, info
}

// skip records the short-circuit and the bidders left out
func (o *adServerOutcome) skip(others []BidderRequest) {
	o.summary.ShortCircuited = true
	o.skipped = make([]string, 0, len(others))
	for _, request := range others {
		o.skipped = append(o.skipped, string(request.BidderName))
	}
	sort.Strings(o.skipped)
}

// rejectRequests adds a non bid for each imp of the bidders that were not called
func rejectRequests(requests []BidderRequest, reason NonBidReason, nonBids SeatNonBidBuilder) SeatNonBidBuilder {
	if nonBids == nil {
		nonBids = SeatNonBidBuilder{}
	}
	for _, request := range requests {
		impIDs := make([]string, 0, len(request.BidRequest.Imp))
		for _, imp := range request.BidRequest.Imp {
			impIDs = append(impIDs, imp.ID)
		}
		nonBids.rejectImps(impIDs, reason, string(request.BidderName))
	}
	return nonBids
}

// rejectResponses adds a non bid for the bidders that were called and whose response is not used:
// one for each bid that came back and one for each imp without a bid
func rejectResponses(requests []BidderRequest, bids map[openrtb_ext.BidderName]*entities.PbsOrtbSeatBid, nonBids SeatNonBidBuilder) SeatNonBidBuilder {
	if nonBids == nil {
		nonBids = SeatNonBidBuilder{}
	}
	for seat, seatBid := range bids {
		for _, bid := range seatBid.Bids {
			nonBids.rejectBid(bid, int(ResponseRejectedGeneral), string(seat))
		}
	}
	for _, request := range requests {
		answered := make(map[string]struct{})
		if seatBid, ok := bids[request.BidderName]; ok {
			for _, bid := range seatBid.Bids {
				answered[bid.Bid.ImpID] = struct{}{}
			}
		}
		impIDs := make([]string, 0, len(request.BidRequest.Imp))
		for _, imp := range request.BidRequest.Imp {
			if _, ok := answered[imp.ID]; !ok {
				impIDs = append(impIDs, imp.ID)
			}
		}
		nonBids.rejectImps(impIDs, ResponseRejectedGeneral, string(request.BidderName))
	}
	return nonBids
}

// shortCircuit returns the qualifying bids, if every imp has one
func (a adServerAuction) shortCircuit(bids map[openrtb_ext.BidderName]*entities.PbsOrtbSeatBid) (map[openrtb_ext.BidderName]*entities.PbsOrtbSeatBid, bool) {
	imps := a.request.GetImp()
	if len(imps) == 0 {
		return nil, false
	}
	ranker := newBidRanker(a.adServer, false)
	covered := make(map[string]struct{}, len(imps))
	kept := make(map[openrtb_ext.BidderName]*entities.PbsOrtbSeatBid, len(bids))
	for bidder, seatBid := range bids {
		if seatBid == nil {
			continue
		}
		for _, bid := range seatBid.Bids {
			if !a.qualifies(ranker, bid, bidder) || a.rejects(bid) {
				continue
			}
			if _, ok := kept[bidder]; !ok {
				copied := *seatBid
				copied.Bids = nil
				kept[bidder] = &copied
			}
			kept[bidder].Bids = append(kept[bidder].Bids, bid)
			covered[bid.Bid.ImpID] = struct{}{}
		}
	}
	for _, imp := range imps {
		if _, ok := covered[imp.ID]; !ok {
			return nil, false
		}
	}
	return kept, true
}

// recordDroppedBids records the ad server bids that a short-circuit leaves out of the response
func (a adServerAuction) recordDroppedBids(bids, kept map[openrtb_ext.BidderName]*entities.PbsOrtbSeatBid, extra map[openrtb_ext.BidderName]*seatResponseExtra) {
	if a.lifecycle == nil {
		return
	}
	// two bidders can return the same bid id, so the bids are looked up after the records are merged.
	// The merged records are cleared, because HoldAuction merges the records left in extra.
	for _, bidderExtra := range extra {
		if bidderExtra != nil {
			a.lifecycle.Merge(bidderExtra.lifecycle)
			bidderExtra.lifecycle = nil
		}
	}
	for seat, seatBid := range bids {
		if seatBid == nil {
			continue
		}
		var keptBids []*entities.PbsOrtbBid
		if keptSeat, ok := kept[seat]; ok {
			keptBids = keptSeat.Bids
		}
		for _, bid := range seatBid.Bids {
			if slices.Contains(keptBids, bid) {
				continue
			}
			reason, detail := ResponseRejectedGeneral, analytics.ReasonDetailAdServerShortCircuit
			// a bid that fails bid validation is not dropped because of the short-circuit
			if a.rejects(bid) {
				reason, detail = a.rejection(bid)
			}
			markFilteredBid(a.lifecycle, bid, int(reason), detail)
		}
	}
}

// rejects returns true for a bid that fails bid validation
func (a adServerAuction) rejects(bid *entities.PbsOrtbBid) bool {
	if a.rejection == nil {
		return false
	}
	reason, _ := a.rejection(bid)
	return reason != 0
}

// qualifies returns true for a sponsorship and for a deal with a priority at or below max_priority
func (a adServerAuction) qualifies(ranker bidRanker, bid *entities.PbsOrtbBid, bidder openrtb_ext.BidderName) bool {
	if bid.Deal == nil {
		return false
	}
	if bid.Deal.Type == openrtb_ext.DealTypeSponsorship {
		return true
	}
	maxPriority := a.adServer.ShortCircuit.MaxPriority
	return maxPriority != nil && ranker.priority(bid, bidder) <= *maxPriority
}

// deriveFloors raises the floor of each imp, on the request and for the other bidders, to the highest deal value
func (a adServerAuction) deriveFloors(bids map[openrtb_ext.BidderName]*entities.PbsOrtbSeatBid, others []BidderRequest) (map[string]openrtb_ext.ExtResponsePrebidAdServerFloor, map[string]openrtb_ext.ExtResponseDebugAdServerFloor, []error) {
	ranker := newBidRanker(a.adServer, false)
	derived := make(map[string]openrtb_ext.ExtResponsePrebidAdServerFloor)
	considered := make(map[string]openrtb_ext.ExtResponseDebugAdServerFloor)
	var errs []error
	for _, imp := range a.request.GetImp() {
		floorCurrency := imp.BidFloorCur
		if floorCurrency == "" {
			floorCurrency = "USD"
		}
		highest, highestBidder := imp.BidFloor, openrtb_ext.BidderName("")
		var deals []openrtb_ext.ExtResponseDebugAdServerFloorDeal
		for bidder, seatBid := range bids {
			if seatBid == nil {
				continue
			}
			for _, bid := range seatBid.Bids {
				value, ok := a.floorValue(bid)
				if !ok || bid.Bid.ImpID != imp.ID || a.rejects(bid) {
					continue
				}
				bidCurrency := seatBid.Currency
				if bidCurrency == "" {
					bidCurrency = "USD"
				}
				rate, err := a.conversions.GetRate(bidCurrency, floorCurrency)
				if err != nil {
					errs = append(errs, &errortypes.Warning{
						Message:     fmt.Sprintf("no floor from the deal of bidder %s for impression id %s: error in rate conversion from = %s to %s error = %v", bidder, imp.ID, bidCurrency, floorCurrency, err),
						WarningCode: errortypes.UnknownWarningCode})
					continue
				}
				value *= rate
				deals = append(deals, openrtb_ext.ExtResponseDebugAdServerFloorDeal{Bidder: string(bidder), DealID: bid.Bid.DealID, Value: value})
				if value > highest || (value == highest && highestBidder != "" && ranker.position(bidder) < ranker.position(highestBidder)) {
					highest, highestBidder = value, bidder
				}
			}
		}
		if len(deals) > 0 {
			sort.Slice(deals, func(i, j int) bool {
				if deals[i].Bidder != deals[j].Bidder {
					return deals[i].Bidder < deals[j].Bidder
				}
				return deals[i].DealID < deals[j].DealID
			})
			considered[imp.ID] = openrtb_ext.ExtResponseDebugAdServerFloor{Floor: imp.BidFloor, Cur: floorCurrency, Deals: deals}
		}
		if highestBidder == "" {
			continue
		}
		imp.BidFloor, imp.BidFloorCur = highest, floorCurrency
		// floor enforcement reports the floor from imp.ext.prebid.floors
		if impExt, err := imp.GetImpExt(); err == nil {
			if prebid := impExt.GetPrebid(); prebid != nil && prebid.Floors != nil {
				prebid.Floors.FloorValue, prebid.Floors.FloorRule, prebid.Floors.FloorRuleValue = highest, "", 0
				impExt.SetPrebid(prebid)
				if err := imp.RebuildImp(); err != nil {
					errs = append(errs, err)
				}
			}
		}
		derived[imp.ID] = openrtb_ext.ExtResponsePrebidAdServerFloor{Floor: highest, Cur: floorCurrency, Bidder: string(highestBidder)}
	}
	if len(derived) == 0 {
		return nil, considered, errs
	}

	for _, request := range others {
		adjustment := 1.0
		if factor, ok := a.floorAdjustments[string(request.BidderName)]; ok && factor != 0 {
			adjustment = factor
		}
		for i := range request.BidRequest.Imp {
			imp := &request.BidRequest.Imp[i]
			floor, ok := derived[imp.ID]
			if !ok {
				continue
			}
			value := floor.Floor / adjustment
			// keep a higher floor of the bidder
			if imp.BidFloor > 0 {
				ownCurrency := imp.BidFloorCur
				if ownCurrency == "" {
					ownCurrency = "USD"
				}
				rate, err := a.conversions.GetRate(ownCurrency, floor.Cur)
				if err != nil {
					errs = append(errs, &errortypes.Warning{
						Message:     fmt.Sprintf("floor of bidder %s for impression id %s stays as it is: error in rate conversion from = %s to %s error = %v", request.BidderName, imp.ID, ownCurrency, floor.Cur, err),
						WarningCode: errortypes.UnknownWarningCode})
					continue
				}
				if imp.BidFloor*rate >= value {
					continue
				}
			}
			imp.BidFloor, imp.BidFloorCur = value, floor.Cur
		}
	}
	return derived, considered, errs
}

// floorValue returns the deal amount named by floor.source. priority_adjusted_cpm falls back to cpm.
func (a adServerAuction) floorValue(bid *entities.PbsOrtbBid) (float64, bool) {
	if bid.Deal == nil {
		return 0, false
	}
	if a.adServer.Floor.Source != openrtb_ext.AdServerFloorSourceCPM && bid.Deal.PriorityAdjustedCPM != nil {
		return *bid.Deal.PriorityAdjustedCPM, true
	}
	if bid.Deal.CPM != nil {
		return *bid.Deal.CPM, true
	}
	return 0, false
}

func (o *adServerOutcome) write(ext *openrtb_ext.ExtBidResponse) {
	if o == nil {
		return
	}
	if ext.Prebid == nil {
		ext.Prebid = &openrtb_ext.ExtResponsePrebid{}
	}
	ext.Prebid.AdServer = o.summary
	if ext.Debug == nil || (len(o.skipped) == 0 && o.phases == nil && len(o.floors) == 0) {
		return
	}
	if ext.Debug.AdServer == nil {
		ext.Debug.AdServer = &openrtb_ext.ExtResponseDebugAdServer{}
	}
	if len(o.stripped) > 0 {
		ext.Debug.AdServer.StrippedDeals = o.stripped
	}
	ext.Debug.AdServer.SkippedBidders = o.skipped
	ext.Debug.AdServer.Phases = o.phases
	ext.Debug.AdServer.Floors = o.floors
}

// lifecycle returns the result for analytics, or nil without ap
func (o *adServerOutcome) lifecycle(adapterBids map[openrtb_ext.BidderName]*entities.PbsOrtbSeatBid) *analytics.AdServerLifecycle {
	if o == nil {
		return nil
	}
	stripped := o.stripped
	if len(stripped) == 0 {
		stripped = strippedDeals(adapterBids)
	}
	return &analytics.AdServerLifecycle{
		Mode:           o.summary.Mode,
		ShortCircuited: o.summary.ShortCircuited,
		DerivedFloors:  o.summary.DerivedFloors,
		SkippedBidders: o.skipped,
		StrippedDeals:  stripped,
		Floors:         o.floors,
		Phases:         o.phases,
	}
}

// belowDerivedFloor returns true if floor enforcement rejected a bid only because of a floor derived from a deal.
// rejected holds one bid. The ad server bids are enforced before the floor is derived.
func (o *adServerOutcome) belowDerivedFloor(rejected *entities.PbsOrtbSeatBid, conversions currency.Conversions) bool {
	if o == nil {
		return false
	}
	bid := rejected.Bids[0]
	if _, ok := o.summary.DerivedFloors[bid.Bid.ImpID]; !ok {
		return false
	}
	original := o.floors[bid.Bid.ImpID]
	rate, err := conversions.GetRate(rejected.Currency, original.Cur)
	if err != nil || bid.Bid.Price*rate+floors.FloorPrecision < original.Floor {
		return false
	}
	return !slices.ContainsFunc(o.floorPass.rejected, func(seatBid *entities.PbsOrtbSeatBid) bool {
		return slices.Contains(seatBid.Bids, bid)
	})
}

// enforceAdServerFloors enforces floors on the ad server bids before a short-circuit and before
// their deals raise the floor for the other bidders
func (a adServerAuction) enforceAdServerFloors(bids map[openrtb_ext.BidderName]*entities.PbsOrtbSeatBid) (map[openrtb_ext.BidderName]*entities.PbsOrtbSeatBid, *adServerFloorPass) {
	if a.enforce == nil {
		return bids, nil
	}
	pass := &adServerFloorPass{passed: make(map[*entities.PbsOrtbBid]struct{})}
	bids, pass.errs, pass.rejected, pass.rateDecision = a.enforce(bids, nil)
	for _, seatBid := range bids {
		if seatBid == nil {
			continue
		}
		for _, bid := range seatBid.Bids {
			pass.passed[bid] = struct{}{}
		}
	}
	return bids, pass
}

// enforceOtherFloors enforces floors on the bids that enforceAdServerFloors did not see
func (o *adServerOutcome) enforceOtherFloors(enforce floorEnforcer, bids map[openrtb_ext.BidderName]*entities.PbsOrtbSeatBid) (map[openrtb_ext.BidderName]*entities.PbsOrtbSeatBid, []error, []*entities.PbsOrtbSeatBid) {
	if o == nil || o.floorPass == nil {
		bids, errs, rejected, _ := enforce(bids, nil)
		return bids, errs, rejected
	}
	pass := o.floorPass

	// with alternate bidder codes a seat can hold bids of both groups
	rest := make(map[openrtb_ext.BidderName]*entities.PbsOrtbSeatBid, len(bids))
	enforced := make(map[openrtb_ext.BidderName][]*entities.PbsOrtbBid)
	for seat, seatBid := range bids {
		var others []*entities.PbsOrtbBid
		for _, bid := range seatBid.Bids {
			if _, ok := pass.passed[bid]; ok {
				enforced[seat] = append(enforced[seat], bid)
			} else {
				others = append(others, bid)
			}
		}
		if len(others) > 0 || len(enforced[seat]) == 0 {
			copied := *seatBid
			copied.Bids = others
			rest[seat] = &copied
		}
	}

	rest, errs, rejected, _ := enforce(rest, pass.rateDecision)
	for seat, adServerBids := range enforced {
		if seatBid, ok := rest[seat]; ok {
			seatBid.Bids = append(adServerBids, seatBid.Bids...)
		} else {
			copied := *bids[seat]
			copied.Bids = adServerBids
			rest[seat] = &copied
		}
	}
	return rest, append(pass.errs, errs...), append(pass.rejected, rejected...)
}

// bidRejection returns why makeBid leaves the bid out of the response, or 0 for a bid it returns
func (e *exchange) bidRejection(bid *entities.PbsOrtbBid, r *AuctionRequest) (NonBidReason, string) {
	if dsa.Validate(r.BidRequestWrapper, bid) != nil {
		return ResponseRejectedGeneral, filterDetailDSA
	}
	validations := e.bidValidationEnforcement
	validations.SetBannerCreativeMaxSize(r.Account.Validations)
	if validations.BannerCreativeMaxSize == config.ValidationEnforce && bid.BidType == openrtb_ext.BidTypeBanner {
		if exceedsMaxCreativeSize(bid.Bid, validations) {
			return ResponseRejectedCreativeSizeNotAllowed, filterDetailCreativeSize
		}
	}
	if _, ok := r.ImpExtInfoMap[bid.Bid.ImpID]; ok && validations.SecureMarkup == config.ValidationEnforce && (bid.BidType == openrtb_ext.BidTypeBanner || bid.BidType == openrtb_ext.BidTypeVideo) {
		if isInsecureAdM(bid.Bid.AdM) {
			return ResponseRejectedCreativeNotSecure, filterDetailCreativeNotSecure
		}
	}
	prebid := &openrtb_ext.ExtBidPrebid{Meta: ptrutil.Clone(bid.BidMeta)}
	if _, err := makeBidExtJSON(bid.Bid.Ext, prebid, r.ImpExtInfoMap, bid.Bid.ImpID, bid.OriginalBidCPM, bid.OriginalBidCur, bid.AdapterCode); err != nil {
		return ResponseRejectedGeneral, filterDetailFiltered
	}
	return 0, ""
}
