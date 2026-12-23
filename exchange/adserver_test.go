package exchange

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prebid/openrtb/v20/openrtb2"
	"github.com/prebid/prebid-server/v4/adapters"
	"github.com/prebid/prebid-server/v4/analytics"
	"github.com/prebid/prebid-server/v4/config"
	"github.com/prebid/prebid-server/v4/currency"
	"github.com/prebid/prebid-server/v4/errortypes"
	"github.com/prebid/prebid-server/v4/exchange/entities"
	"github.com/prebid/prebid-server/v4/gdpr"
	"github.com/prebid/prebid-server/v4/hooks/hookexecution"
	"github.com/prebid/prebid-server/v4/metrics"
	metricsConfig "github.com/prebid/prebid-server/v4/metrics/config"
	"github.com/prebid/prebid-server/v4/openrtb_ext"
	"github.com/prebid/prebid-server/v4/stored_responses"
	"github.com/prebid/prebid-server/v4/util/jsonutil"
	"github.com/prebid/prebid-server/v4/util/ptrutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type testDeal struct {
	dealType openrtb_ext.DealType
	priority int // 0 = no priority
	cpm      float64
	pac      float64
}

func dealBid(impID string, price float64, d testDeal) *entities.PbsOrtbBid {
	deal := &openrtb_ext.ExtBidPrebidDeal{Type: d.dealType, Source: openrtb_ext.DealSourceAdServer}
	if d.priority != 0 {
		deal.Priority = ptrutil.ToPtr(d.priority)
	}
	if d.cpm != 0 {
		deal.CPM = ptrutil.ToPtr(d.cpm)
	}
	if d.pac != 0 {
		deal.PriorityAdjustedCPM = ptrutil.ToPtr(d.pac)
	}
	return &entities.PbsOrtbBid{Bid: &openrtb2.Bid{ID: impID + "-deal", ImpID: impID, Price: price, DealID: "deal-1"}, Deal: deal}
}

func openBid(impID string, price float64) *entities.PbsOrtbBid {
	return &entities.PbsOrtbBid{Bid: &openrtb2.Bid{ID: impID + "-open", ImpID: impID, Price: price}}
}

const (
	sponsorship    = openrtb_ext.DealTypeSponsorship
	reservation    = openrtb_ext.DealTypeReservation
	nonReservation = openrtb_ext.DealTypeNonReservation
	house          = openrtb_ext.DealTypeHouse
)

func TestBidRankerBetterDealAndOpenBid(t *testing.T) {
	adServer := &openrtb_ext.ExtRequestPrebidAdServer{AllowPriority: true, AllowPriorityBidders: []string{"as"}}

	tests := []struct {
		description      string
		givenDeal        *entities.PbsOrtbBid
		givenOpen        *entities.PbsOrtbBid
		expectedDealWins bool
	}{
		{
			description:      "sponsorship cheaper than the open bid",
			givenDeal:        dealBid("imp", 4, testDeal{dealType: sponsorship, priority: 4, cpm: 20}),
			givenOpen:        openBid("imp", 6),
			expectedDealWins: true,
		},
		{
			description:      "sponsorship with priority 10",
			givenDeal:        dealBid("imp", 4, testDeal{dealType: sponsorship, priority: 10, cpm: 20}),
			givenOpen:        openBid("imp", 6),
			expectedDealWins: true,
		},
		{
			description:      "reservation with priority 8",
			givenDeal:        dealBid("imp", 4, testDeal{dealType: reservation, priority: 8, cpm: 10}),
			givenOpen:        openBid("imp", 6),
			expectedDealWins: true,
		},
		{
			description:      "non-guaranteed without priority, cheaper",
			givenDeal:        dealBid("imp", 2, testDeal{dealType: nonReservation}),
			givenOpen:        openBid("imp", 6),
			expectedDealWins: false,
		},
		{
			description:      "non-guaranteed without priority, more expensive",
			givenDeal:        dealBid("imp", 8, testDeal{dealType: nonReservation}),
			givenOpen:        openBid("imp", 6),
			expectedDealWins: true,
		},
		{
			description:      "non-guaranteed without priority, lower price and higher priority_adjusted_cpm",
			givenDeal:        dealBid("imp", 2, testDeal{dealType: nonReservation, pac: 7}),
			givenOpen:        openBid("imp", 6),
			expectedDealWins: true,
		},
		{
			description:      "non-guaranteed without priority, cpm is used when priority_adjusted_cpm is absent",
			givenDeal:        dealBid("imp", 2, testDeal{dealType: nonReservation, cpm: 7}),
			givenOpen:        openBid("imp", 6),
			expectedDealWins: true,
		},
		{
			description:      "non-guaranteed with priority 8, cheaper",
			givenDeal:        dealBid("imp", 2, testDeal{dealType: nonReservation, priority: 8}),
			givenOpen:        openBid("imp", 6),
			expectedDealWins: true,
		},
		{
			description:      "house bid with priority above 12",
			givenDeal:        dealBid("imp", 0, testDeal{dealType: house, priority: 14}),
			givenOpen:        openBid("imp", 1.5),
			expectedDealWins: false,
		},
		{
			description:      "bid whose deal was removed competes on price",
			givenDeal:        openBid("imp", 4),
			givenOpen:        openBid("imp", 6),
			expectedDealWins: false,
		},
	}
	for _, test := range tests {
		t.Run(test.description, func(t *testing.T) {
			ranker := newBidRanker(adServer, false)
			assert.Equal(t, test.expectedDealWins, ranker.better(test.givenDeal, "as", test.givenOpen, "ssp"), "deal against open bid")
			assert.Equal(t, !test.expectedDealWins, ranker.better(test.givenOpen, "ssp", test.givenDeal, "as"), "open bid against deal")
		})
	}
}

func TestBidRankerBetterTwoDeals(t *testing.T) {
	apb := []string{"first", "second"}

	tests := []struct {
		description        string
		givenOffsets       map[string]int
		givenFirst         *entities.PbsOrtbBid
		givenSecond        *entities.PbsOrtbBid
		expectedFirstWins  bool
		expectedSecondWins bool
	}{
		{
			description:        "lower priority wins, the deal type does not rank",
			givenFirst:         dealBid("imp", 5, testDeal{dealType: sponsorship, priority: 10, cpm: 5}),
			givenSecond:        dealBid("imp", 5, testDeal{dealType: reservation, priority: 4, cpm: 5}),
			expectedSecondWins: true,
		},
		{
			description:        "equal priority, higher priority_adjusted_cpm wins",
			givenFirst:         dealBid("imp", 5, testDeal{dealType: reservation, priority: 4, cpm: 5, pac: 9}),
			givenSecond:        dealBid("imp", 5, testDeal{dealType: reservation, priority: 4, cpm: 5, pac: 12.5}),
			expectedSecondWins: true,
		},
		{
			description:       "equal priority and value, the first in apb wins",
			givenFirst:        dealBid("imp", 5, testDeal{dealType: reservation, priority: 4, cpm: 5, pac: 9}),
			givenSecond:       dealBid("imp", 5, testDeal{dealType: reservation, priority: 4, cpm: 5, pac: 9}),
			expectedFirstWins: true,
		},
		{
			description:       "positive offset lowers a bidder's deals",
			givenOffsets:      map[string]int{"second": 3},
			givenFirst:        dealBid("imp", 5, testDeal{dealType: reservation, priority: 4, cpm: 5}),
			givenSecond:       dealBid("imp", 5, testDeal{dealType: reservation, priority: 2, cpm: 5}),
			expectedFirstWins: true,
		},
		{
			description:        "negative offset raises a bidder's deals, then value decides",
			givenOffsets:       map[string]int{"SECOND": -2},
			givenFirst:         dealBid("imp", 5, testDeal{dealType: reservation, priority: 4, cpm: 5, pac: 6}),
			givenSecond:        dealBid("imp", 5, testDeal{dealType: reservation, priority: 6, cpm: 5, pac: 9}),
			expectedSecondWins: true,
		},
	}
	for _, test := range tests {
		t.Run(test.description, func(t *testing.T) {
			ranker := newBidRanker(&openrtb_ext.ExtRequestPrebidAdServer{AllowPriority: true, AllowPriorityBidders: apb, PriorityOffsets: test.givenOffsets}, false)
			assert.Equal(t, test.expectedFirstWins, ranker.better(test.givenFirst, "first", test.givenSecond, "second"))
			assert.Equal(t, test.expectedSecondWins, ranker.better(test.givenSecond, "second", test.givenFirst, "first"))
		})
	}
}

func TestBidRankerPriorityNoDeal(t *testing.T) {
	ranker := newBidRanker(&openrtb_ext.ExtRequestPrebidAdServer{
		AllowPriority:        true,
		AllowPriorityBidders: []string{"as"},
		PriorityOffsets:      map[string]int{"as": -5},
	}, false)

	assert.Equal(t, defaultDealPriority, ranker.priority(openBid("imp", 1), "as"), "no offset without a deal")
	assert.Equal(t, defaultDealPriority-5, ranker.priority(dealBid("imp", 1, testDeal{dealType: nonReservation}), "as"), "offset with a deal")
}

func TestBidRankerBetterNoAdServer(t *testing.T) {
	deal := dealBid("imp", 4, testDeal{dealType: sponsorship, priority: 1, cpm: 20})
	open := openBid("imp", 6)

	for _, adServer := range []*openrtb_ext.ExtRequestPrebidAdServer{nil, {AllowPriorityBidders: []string{"as"}}} {
		ranker := newBidRanker(adServer, false)
		assert.False(t, ranker.better(deal, "as", open, "ssp"))
		assert.True(t, ranker.better(open, "ssp", deal, "as"))

		assert.True(t, newBidRanker(adServer, true).better(deal, "as", open, "ssp"), "preferDeals")
	}
}

func TestBidRankerBetterPreferDeals(t *testing.T) {
	ranker := newBidRanker(&openrtb_ext.ExtRequestPrebidAdServer{AllowPriority: true, AllowPriorityBidders: []string{"as"}}, true)

	houseBid := dealBid("imp", 0, testDeal{dealType: house, priority: 14})
	assert.False(t, ranker.better(houseBid, "as", openBid("imp", 1.5), "ssp"), "priority 14 loses to an open bid although it has a dealid")

	pmp := &entities.PbsOrtbBid{Bid: &openrtb2.Bid{ImpID: "imp", Price: 1, DealID: "pmp"}}
	assert.True(t, ranker.better(pmp, "ssp", openBid("imp", 2), "other"), "on equal priority preferDeals still applies")
}

func TestNewAuctionDealPriority(t *testing.T) {
	deal := dealBid("imp", 4, testDeal{dealType: sponsorship, priority: 4, cpm: 20})
	open := openBid("imp", 6)
	seatBids := map[openrtb_ext.BidderName]*entities.PbsOrtbSeatBid{
		"as":  {Bids: []*entities.PbsOrtbBid{deal}},
		"ssp": {Bids: []*entities.PbsOrtbBid{open}},
	}
	adServer := &openrtb_ext.ExtRequestPrebidAdServer{AllowPriority: true, AllowPriorityBidders: []string{"as"}}

	assert.Same(t, deal, newAuction(seatBids, 1, newBidRanker(adServer, false)).winningBids["imp"])
	assert.Same(t, open, newAuction(seatBids, 1, newBidRanker(nil, false)).winningBids["imp"])
}

func seatBidsOf(bids map[string][]*entities.PbsOrtbBid) map[openrtb_ext.BidderName]*entities.PbsOrtbSeatBid {
	seatBids := make(map[openrtb_ext.BidderName]*entities.PbsOrtbSeatBid, len(bids))
	for bidder, bidderBids := range bids {
		seatBids[openrtb_ext.BidderName(bidder)] = &entities.PbsOrtbSeatBid{Bids: bidderBids, Seat: bidder, Currency: "USD"}
	}
	return seatBids
}

func requestWithImps(imps ...openrtb2.Imp) *openrtb_ext.RequestWrapper {
	return &openrtb_ext.RequestWrapper{BidRequest: &openrtb2.BidRequest{Imp: imps, TMax: 1000}}
}

func TestShortCircuit(t *testing.T) {
	limit4 := &openrtb_ext.ExtRequestPrebidAdServerShortCircuit{Enabled: true, MaxPriority: ptrutil.ToPtr(4)}
	noLimit := &openrtb_ext.ExtRequestPrebidAdServerShortCircuit{Enabled: true}

	tests := []struct {
		description       string
		givenShortCircuit *openrtb_ext.ExtRequestPrebidAdServerShortCircuit
		givenOffsets      map[string]int
		givenBid          *entities.PbsOrtbBid
		expected          bool
	}{
		{
			description:       "sponsorship within the limit",
			givenShortCircuit: limit4,
			givenOffsets:      nil,
			givenBid:          dealBid("imp", 4, testDeal{dealType: sponsorship, priority: 4, cpm: 20}),
			expected:          true,
		},
		{
			description:       "sponsorship above the limit always qualifies",
			givenShortCircuit: limit4,
			givenOffsets:      nil,
			givenBid:          dealBid("imp", 4, testDeal{dealType: sponsorship, priority: 10, cpm: 20}),
			expected:          true,
		},
		{
			description:       "sponsorship without a limit",
			givenShortCircuit: noLimit,
			givenOffsets:      nil,
			givenBid:          dealBid("imp", 4, testDeal{dealType: sponsorship, priority: 4, cpm: 20}),
			expected:          true,
		},
		{
			description:       "reservation at the limit",
			givenShortCircuit: limit4,
			givenOffsets:      nil,
			givenBid:          dealBid("imp", 4, testDeal{dealType: reservation, priority: 4, cpm: 10}),
			expected:          true,
		},
		{
			description:       "reservation above the limit",
			givenShortCircuit: limit4,
			givenOffsets:      nil,
			givenBid:          dealBid("imp", 4, testDeal{dealType: reservation, priority: 8, cpm: 10}),
			expected:          false,
		},
		{
			description:       "reservation without a limit",
			givenShortCircuit: noLimit,
			givenOffsets:      nil,
			givenBid:          dealBid("imp", 4, testDeal{dealType: reservation, priority: 1, cpm: 10}),
			expected:          false,
		},
		{
			description:       "non-guaranteed deal within the limit",
			givenShortCircuit: limit4,
			givenOffsets:      nil,
			givenBid:          dealBid("imp", 2, testDeal{dealType: nonReservation, priority: 3}),
			expected:          true,
		},
		{
			description:       "non-guaranteed deal above the limit",
			givenShortCircuit: limit4,
			givenOffsets:      nil,
			givenBid:          dealBid("imp", 2, testDeal{dealType: nonReservation, priority: 8}),
			expected:          false,
		},
		{
			description:       "non-guaranteed deal without priority",
			givenShortCircuit: limit4,
			givenOffsets:      nil,
			givenBid:          dealBid("imp", 2, testDeal{dealType: nonReservation}),
			expected:          false,
		},
		{
			description:       "negative offset moves the deal inside the limit",
			givenShortCircuit: limit4,
			givenOffsets:      map[string]int{"as": -2},
			givenBid:          dealBid("imp", 4, testDeal{dealType: reservation, priority: 6, cpm: 10}),
			expected:          true,
		},
		{
			description:       "positive offset moves the deal outside the limit",
			givenShortCircuit: limit4,
			givenOffsets:      map[string]int{"as": 1},
			givenBid:          dealBid("imp", 4, testDeal{dealType: reservation, priority: 4, cpm: 10}),
			expected:          false,
		},
		{
			description:       "bid whose deal was removed",
			givenShortCircuit: limit4,
			givenOffsets:      nil,
			givenBid:          openBid("imp", 4),
			expected:          false,
		},
	}
	for _, test := range tests {
		t.Run(test.description, func(t *testing.T) {
			bidding := adServerAuction{
				adServer: &openrtb_ext.ExtRequestPrebidAdServer{AllowPriority: true, AllowPriorityBidders: []string{"as"}, ShortCircuit: test.givenShortCircuit, PriorityOffsets: test.givenOffsets},
				request:  requestWithImps(openrtb2.Imp{ID: "imp"}),
			}
			kept, ok := bidding.shortCircuit(seatBidsOf(map[string][]*entities.PbsOrtbBid{"as": {test.givenBid}}))
			assert.Equal(t, test.expected, ok)
			if test.expected {
				assert.Equal(t, []*entities.PbsOrtbBid{test.givenBid}, kept["as"].Bids)
			}
		})
	}
}

func TestShortCircuitMultipleImps(t *testing.T) {
	adServer := &openrtb_ext.ExtRequestPrebidAdServer{
		AllowPriority:        true,
		AllowPriorityBidders: []string{"as"},
		ShortCircuit:         &openrtb_ext.ExtRequestPrebidAdServerShortCircuit{Enabled: true, MaxPriority: ptrutil.ToPtr(4)},
	}
	sponsorshipImp1 := dealBid("imp-1", 4, testDeal{dealType: sponsorship, priority: 4, cpm: 20})

	tests := []struct {
		description        string
		givenSecondImpBids []*entities.PbsOrtbBid
		expected           bool
	}{
		{
			description:        "second imp has a qualifying deal",
			givenSecondImpBids: []*entities.PbsOrtbBid{dealBid("imp-2", 4, testDeal{dealType: reservation, priority: 3, cpm: 10})},
			expected:           true,
		},
		{
			description:        "second imp has no ad server bid",
			givenSecondImpBids: nil,
			expected:           false,
		},
		{
			description:        "second imp has a deal above the limit",
			givenSecondImpBids: []*entities.PbsOrtbBid{dealBid("imp-2", 4, testDeal{dealType: reservation, priority: 8, cpm: 10})},
			expected:           false,
		},
	}
	for _, test := range tests {
		t.Run(test.description, func(t *testing.T) {
			bidding := adServerAuction{adServer: adServer, request: requestWithImps(openrtb2.Imp{ID: "imp-1"}, openrtb2.Imp{ID: "imp-2"})}
			kept, ok := bidding.shortCircuit(seatBidsOf(map[string][]*entities.PbsOrtbBid{"as": append([]*entities.PbsOrtbBid{sponsorshipImp1}, test.givenSecondImpBids...)}))
			assert.Equal(t, test.expected, ok)
			if test.expected {
				assert.Len(t, kept["as"].Bids, 2)
			}
		})
	}
}

func TestShortCircuitMultipleBids(t *testing.T) {
	bidding := adServerAuction{
		adServer: &openrtb_ext.ExtRequestPrebidAdServer{
			AllowPriority:        true,
			AllowPriorityBidders: []string{"exampleAdServer", "exampleSsp"},
			ShortCircuit:         &openrtb_ext.ExtRequestPrebidAdServerShortCircuit{Enabled: true, MaxPriority: ptrutil.ToPtr(4)},
			PriorityOffsets:      map[string]int{"exampleSsp": -2},
		},
		request: requestWithImps(openrtb2.Imp{ID: "imp"}),
	}
	adServerBid := dealBid("imp", 5, testDeal{dealType: reservation, priority: 4, cpm: 5, pac: 6})
	sspBid := dealBid("imp", 5, testDeal{dealType: reservation, priority: 6, cpm: 5, pac: 9})
	notQualifying := dealBid("imp", 5, testDeal{dealType: reservation, priority: 9, cpm: 5})

	kept, ok := bidding.shortCircuit(seatBidsOf(map[string][]*entities.PbsOrtbBid{"exampleAdServer": {adServerBid, notQualifying}, "exampleSsp": {sspBid}}))

	assert.True(t, ok)
	assert.Len(t, kept, 2)
	assert.Equal(t, []*entities.PbsOrtbBid{adServerBid}, kept["exampleAdServer"].Bids)
	assert.Equal(t, []*entities.PbsOrtbBid{sspBid}, kept["exampleSsp"].Bids)
	assert.Equal(t, 6, *sspBid.Deal.Priority, "the response keeps the returned priority")
}

type recordedCall struct {
	bidders   []string
	floors    map[string]float64
	tmax      map[string]int64
	deadline  bool
	cancelled bool
	// nil when the call had no tmax adjustments
	responsePreparation *uint
}

// fakeBidders returns the given bids. A slow bidder waits until its context ends.
type fakeBidders struct {
	mu    sync.Mutex
	bids  map[string][]*entities.PbsOrtbBid
	slow  map[string]bool
	calls []recordedCall
}

func (f *fakeBidders) call(ctx context.Context, requests []BidderRequest, tmaxAdjustments *TmaxAdjustmentsPreprocessed) (map[openrtb_ext.BidderName]*entities.PbsOrtbSeatBid, map[openrtb_ext.BidderName]*seatResponseExtra, extraAuctionResponseInfo) {
	recorded := recordedCall{floors: map[string]float64{}, tmax: map[string]int64{}}
	_, recorded.deadline = ctx.Deadline()
	if tmaxAdjustments != nil {
		recorded.responsePreparation = &tmaxAdjustments.PBSResponsePreparationDuration
	}
	bids := map[string][]*entities.PbsOrtbBid{}
	extra := map[openrtb_ext.BidderName]*seatResponseExtra{}
	for _, request := range requests {
		name := string(request.BidderName)
		recorded.bidders = append(recorded.bidders, name)
		recorded.tmax[name] = request.BidRequest.TMax
		for _, imp := range request.BidRequest.Imp {
			recorded.floors[name+"/"+imp.ID] = imp.BidFloor
		}
		extra[request.BidderName] = &seatResponseExtra{}
		if f.slow[name] {
			select {
			case <-ctx.Done():
				recorded.cancelled = true
			case <-time.After(5 * time.Second):
			}
			continue
		}
		if len(f.bids[name]) > 0 {
			bids[name] = f.bids[name]
		}
	}
	sort.Strings(recorded.bidders)
	f.mu.Lock()
	f.calls = append(f.calls, recorded)
	f.mu.Unlock()
	return seatBidsOf(bids), extra, extraAuctionResponseInfo{bidsFound: len(bids) > 0}
}

func bidderRequestsFor(imp openrtb2.Imp, bidders ...string) []BidderRequest {
	requests := make([]BidderRequest, 0, len(bidders))
	for _, bidder := range bidders {
		requests = append(requests, BidderRequest{BidderName: openrtb_ext.BidderName(bidder), BidRequest: &openrtb2.BidRequest{Imp: []openrtb2.Imp{imp}, TMax: 1000}})
	}
	return requests
}

func TestGetBids(t *testing.T) {
	sponsorshipBid := dealBid("imp", 4, testDeal{dealType: sponsorship, priority: 4, cpm: 20})
	lowPriorityDeal := dealBid("imp", 4, testDeal{dealType: reservation, priority: 8, cpm: 10})
	sspBid := openBid("imp", 6)
	shortCircuitOn := &openrtb_ext.ExtRequestPrebidAdServerShortCircuit{Enabled: true, MaxPriority: ptrutil.ToPtr(4)}

	tests := []struct {
		description            string
		givenAdServer          *openrtb_ext.ExtRequestPrebidAdServer
		givenAdServerBid       *entities.PbsOrtbBid
		givenSlowSSP           bool
		expectedCalls          [][]string
		expectedBidders        []string
		expectedMode           string
		expectedShortCircuited bool
		expectedSkipped        []string
		expectedSSPCancelled   bool
		expectedNonBids        SeatNonBidBuilder
	}{
		{
			description:      "without ap the bidders are called once and there is no outcome",
			givenAdServer:    &openrtb_ext.ExtRequestPrebidAdServer{AllowPriorityBidders: []string{"as"}, Mode: openrtb_ext.AdServerModePreAuction, ShortCircuit: shortCircuitOn},
			givenAdServerBid: sponsorshipBid,
			expectedCalls:    [][]string{{"as", "ssp"}},
			expectedBidders:  []string{"as", "ssp"},
		},
		{
			description:      "parallel is the default mode: one call",
			givenAdServer:    &openrtb_ext.ExtRequestPrebidAdServer{AllowPriority: true, AllowPriorityBidders: []string{"as"}},
			givenAdServerBid: sponsorshipBid,
			expectedCalls:    [][]string{{"as", "ssp"}},
			expectedBidders:  []string{"as", "ssp"},
			expectedMode:     "parallel",
		},
		{
			description:      "pre-auction calls the ad servers first",
			givenAdServer:    &openrtb_ext.ExtRequestPrebidAdServer{AllowPriority: true, AllowPriorityBidders: []string{"as"}, Mode: openrtb_ext.AdServerModePreAuction},
			givenAdServerBid: sponsorshipBid,
			expectedCalls:    [][]string{{"as"}, {"ssp"}},
			expectedBidders:  []string{"as", "ssp"},
			expectedMode:     "pre-auction",
		},
		{
			description:            "pre-auction short-circuit does not call the other bidders",
			givenAdServer:          &openrtb_ext.ExtRequestPrebidAdServer{AllowPriority: true, AllowPriorityBidders: []string{"as"}, Mode: openrtb_ext.AdServerModePreAuction, ShortCircuit: shortCircuitOn},
			givenAdServerBid:       sponsorshipBid,
			expectedCalls:          [][]string{{"as"}},
			expectedBidders:        []string{"as"},
			expectedMode:           "pre-auction",
			expectedShortCircuited: true,
			expectedSkipped:        []string{"ssp"},
			expectedNonBids:        SeatNonBidBuilder{"ssp": {{ImpId: "imp", StatusCode: int(RequestBlockedOptimized)}}},
		},
		{
			description:      "pre-auction without a qualifying deal runs the full auction",
			givenAdServer:    &openrtb_ext.ExtRequestPrebidAdServer{AllowPriority: true, AllowPriorityBidders: []string{"as"}, Mode: openrtb_ext.AdServerModePreAuction, ShortCircuit: shortCircuitOn},
			givenAdServerBid: lowPriorityDeal,
			expectedCalls:    [][]string{{"as"}, {"ssp"}},
			expectedBidders:  []string{"as", "ssp"},
			expectedMode:     "pre-auction",
		},
		{
			description:            "parallel short-circuit stops waiting for the other bidders and drops their bids",
			givenAdServer:          &openrtb_ext.ExtRequestPrebidAdServer{AllowPriority: true, AllowPriorityBidders: []string{"as"}, ShortCircuit: shortCircuitOn},
			givenAdServerBid:       sponsorshipBid,
			givenSlowSSP:           true,
			expectedCalls:          [][]string{{"as"}, {"ssp"}},
			expectedBidders:        []string{"as"},
			expectedMode:           "parallel",
			expectedShortCircuited: true,
			expectedSkipped:        []string{"ssp"},
			expectedSSPCancelled:   true,
			expectedNonBids:        SeatNonBidBuilder{"ssp": {{ImpId: "imp", StatusCode: int(ResponseRejectedGeneral)}}},
		},
		{
			description:            "parallel short-circuit drops the bid of a bidder that answered",
			givenAdServer:          &openrtb_ext.ExtRequestPrebidAdServer{AllowPriority: true, AllowPriorityBidders: []string{"as"}, ShortCircuit: shortCircuitOn},
			givenAdServerBid:       sponsorshipBid,
			expectedCalls:          [][]string{{"as"}, {"ssp"}},
			expectedBidders:        []string{"as"},
			expectedMode:           "parallel",
			expectedShortCircuited: true,
			expectedSkipped:        []string{"ssp"},
			expectedNonBids: SeatNonBidBuilder{"ssp": {{
				ImpId:      "imp",
				StatusCode: int(ResponseRejectedGeneral),
				Ext:        &openrtb_ext.NonBidExt{Prebid: openrtb_ext.ExtResponseNonBidPrebid{Bid: openrtb_ext.NonBidObject{Price: 6}}},
			}}},
		},
		{
			description:      "parallel without a qualifying deal keeps all bids",
			givenAdServer:    &openrtb_ext.ExtRequestPrebidAdServer{AllowPriority: true, AllowPriorityBidders: []string{"as"}, ShortCircuit: shortCircuitOn},
			givenAdServerBid: lowPriorityDeal,
			expectedCalls:    [][]string{{"as"}, {"ssp"}},
			expectedBidders:  []string{"as", "ssp"},
			expectedMode:     "parallel",
		},
	}
	for _, test := range tests {
		t.Run(test.description, func(t *testing.T) {
			imp := openrtb2.Imp{ID: "imp"}
			bidders := &fakeBidders{bids: map[string][]*entities.PbsOrtbBid{"as": {test.givenAdServerBid}, "ssp": {sspBid}}, slow: map[string]bool{"ssp": test.givenSlowSSP}}
			bidding := adServerAuction{adServer: test.givenAdServer, request: requestWithImps(imp), conversions: currency.NewConstantRates(), call: bidders.call}

			bids, extra, info, outcome := bidding.getBids(context.Background(), bidderRequestsFor(imp, "as", "ssp"))

			calls := make([][]string, 0, len(bidders.calls))
			for _, call := range bidders.calls {
				calls = append(calls, call.bidders)
				if call.bidders[0] == "ssp" {
					assert.Equal(t, test.expectedSSPCancelled, call.cancelled, "ssp context cancelled")
				}
			}
			assert.ElementsMatch(t, test.expectedCalls, calls)
			if test.givenAdServer.Mode == openrtb_ext.AdServerModePreAuction {
				assert.Equal(t, test.expectedCalls, calls, "call order")
			}

			gotBidders := make([]string, 0, len(bids))
			for bidder := range bids {
				gotBidders = append(gotBidders, string(bidder))
			}
			assert.ElementsMatch(t, test.expectedBidders, gotBidders)
			assert.True(t, info.bidsFound)
			assert.Contains(t, extra, openrtb_ext.BidderName("as"))

			if test.expectedMode == "" {
				assert.Nil(t, outcome)
				return
			}
			assert.Equal(t, test.expectedMode, outcome.summary.Mode)
			assert.Equal(t, test.expectedShortCircuited, outcome.summary.ShortCircuited)
			assert.Equal(t, test.expectedSkipped, outcome.skipped)
			if test.expectedShortCircuited {
				assert.Equal(t, test.expectedNonBids, info.seatNonBidBuilder)
			}
		})
	}
}

func TestGetBidsPreAuctionTimeout(t *testing.T) {
	imp := openrtb2.Imp{ID: "imp"}
	bidders := &fakeBidders{bids: map[string][]*entities.PbsOrtbBid{"ssp": {openBid("imp", 6)}}, slow: map[string]bool{"as": true}}
	bidding := adServerAuction{
		adServer:    &openrtb_ext.ExtRequestPrebidAdServer{AllowPriority: true, AllowPriorityBidders: []string{"as"}, Mode: openrtb_ext.AdServerModePreAuction, TMaxMS: ptrutil.ToPtr(int64(20))},
		request:     requestWithImps(imp),
		conversions: currency.NewConstantRates(),
		call:        bidders.call,
	}

	bids, _, _, _ := bidding.getBids(context.Background(), bidderRequestsFor(imp, "as", "ssp"))

	assert.Len(t, bidders.calls, 2)
	adServerCall, sspCall := bidders.calls[0], bidders.calls[1]
	assert.Equal(t, []string{"as"}, adServerCall.bidders)
	assert.True(t, adServerCall.deadline, "the ad server phase has its own deadline")
	assert.True(t, adServerCall.cancelled, "a late ad server is not waited for")
	assert.Equal(t, int64(20), adServerCall.tmax["as"])
	assert.False(t, sspCall.deadline, "tmax_ms does not limit the other bidders")
	assert.Less(t, sspCall.tmax["ssp"], int64(1000), "the other bidders get the time that is left")
	assert.Contains(t, bids, openrtb_ext.BidderName("ssp"), "PBS proceeds with whatever responded")
}

func TestGetBidsPreAuctionTMax(t *testing.T) {
	tests := []struct {
		description      string
		givenTmaxMS      *int64
		expectedDeadline bool
		expectedTMax     int64
	}{
		{
			description:      "not set",
			givenTmaxMS:      nil,
			expectedDeadline: false,
			expectedTMax:     1000,
		},
		{
			description:      "zero is no limit",
			givenTmaxMS:      ptrutil.ToPtr(int64(0)),
			expectedDeadline: false,
			expectedTMax:     1000,
		},
		{
			description:      "negative is no limit",
			givenTmaxMS:      ptrutil.ToPtr(int64(-5)),
			expectedDeadline: false,
			expectedTMax:     1000,
		},
		{
			description:      "below the tmax of the request",
			givenTmaxMS:      ptrutil.ToPtr(int64(300)),
			expectedDeadline: true,
			expectedTMax:     300,
		},
		{
			description:      "above the tmax of the request",
			givenTmaxMS:      ptrutil.ToPtr(int64(4000)),
			expectedDeadline: true,
			expectedTMax:     1000,
		},
	}
	for _, test := range tests {
		t.Run(test.description, func(t *testing.T) {
			imp := openrtb2.Imp{ID: "imp"}
			bidders := &fakeBidders{bids: map[string][]*entities.PbsOrtbBid{"as": {openBid("imp", 4)}, "as2": {openBid("imp", 5)}}}
			bidding := adServerAuction{
				adServer:    &openrtb_ext.ExtRequestPrebidAdServer{AllowPriority: true, AllowPriorityBidders: []string{"as", "as2"}, Mode: openrtb_ext.AdServerModePreAuction, TMaxMS: test.givenTmaxMS},
				request:     requestWithImps(imp),
				conversions: currency.NewConstantRates(),
				call:        bidders.call,
			}

			bidding.getBids(context.Background(), bidderRequestsFor(imp, "as", "as2", "ssp"))

			require.Len(t, bidders.calls, 2)
			adServerCall := bidders.calls[0]
			assert.Equal(t, test.expectedDeadline, adServerCall.deadline)
			assert.Equal(t, map[string]int64{"as": test.expectedTMax, "as2": test.expectedTMax}, adServerCall.tmax)
		})
	}
}

func TestGetBidsPreAuctionTMaxAdjustments(t *testing.T) {
	tests := []struct {
		description                 string
		givenTmaxMS                 *int64
		givenTimeout                time.Duration
		expectedResponsePreparation uint
	}{
		{
			description:                 "tmax_ms not set",
			givenTmaxMS:                 nil,
			givenTimeout:                time.Second,
			expectedResponsePreparation: 100,
		},
		{
			description:                 "tmax_ms ends before the response is prepared",
			givenTmaxMS:                 ptrutil.ToPtr(int64(150)),
			givenTimeout:                time.Second,
			expectedResponsePreparation: 0,
		},
		{
			description:                 "tmax_ms ends when the response is prepared",
			givenTmaxMS:                 ptrutil.ToPtr(int64(950)),
			givenTimeout:                time.Second,
			expectedResponsePreparation: 100,
		},
	}
	for _, test := range tests {
		t.Run(test.description, func(t *testing.T) {
			imp := openrtb2.Imp{ID: "imp"}
			bidders := &fakeBidders{bids: map[string][]*entities.PbsOrtbBid{"as": {openBid("imp", 4)}}}
			bidding := adServerAuction{
				adServer:        &openrtb_ext.ExtRequestPrebidAdServer{AllowPriority: true, AllowPriorityBidders: []string{"as"}, Mode: openrtb_ext.AdServerModePreAuction, TMaxMS: test.givenTmaxMS},
				request:         requestWithImps(imp),
				conversions:     currency.NewConstantRates(),
				tmaxAdjustments: &TmaxAdjustmentsPreprocessed{BidderNetworkLatencyBuffer: 50, PBSResponsePreparationDuration: 100, BidderResponseDurationMin: 50, IsEnforced: true},
				call:            bidders.call,
			}
			ctx, cancel := context.WithTimeout(context.Background(), test.givenTimeout)
			defer cancel()

			bidding.getBids(ctx, bidderRequestsFor(imp, "as", "ssp"))

			require.Len(t, bidders.calls, 2)
			assert.Equal(t, test.expectedResponsePreparation, *bidders.calls[0].responsePreparation, "ad server call")
			assert.Equal(t, uint(100), *bidders.calls[1].responsePreparation, "call of the other bidders")
			assert.Equal(t, uint(100), bidding.tmaxAdjustments.PBSResponsePreparationDuration)
		})
	}
}

func TestGetBidsShortCircuitStrippedDeals(t *testing.T) {
	sponsorshipBid := dealBid("imp", 4, testDeal{dealType: sponsorship, priority: 4, cpm: 20})
	strippedBid := openBid("imp", 5)
	strippedBid.DealRemovedReason = "reason"
	imp := openrtb2.Imp{ID: "imp"}
	bidders := &fakeBidders{bids: map[string][]*entities.PbsOrtbBid{"as": {sponsorshipBid, strippedBid}}}
	bidding := adServerAuction{
		adServer:    &openrtb_ext.ExtRequestPrebidAdServer{AllowPriority: true, AllowPriorityBidders: []string{"as"}, Mode: openrtb_ext.AdServerModePreAuction, ShortCircuit: &openrtb_ext.ExtRequestPrebidAdServerShortCircuit{Enabled: true}},
		request:     requestWithImps(imp),
		conversions: currency.NewConstantRates(),
		call:        bidders.call,
	}

	bids, _, _, outcome := bidding.getBids(context.Background(), bidderRequestsFor(imp, "as", "ssp"))

	assert.Equal(t, []*entities.PbsOrtbBid{sponsorshipBid}, bids["as"].Bids)
	ext := &openrtb_ext.ExtBidResponse{Debug: &openrtb_ext.ExtResponseDebug{}}
	outcome.write(ext)
	assert.Equal(t, []openrtb_ext.ExtResponseDebugAdServerStrippedDeal{{Seat: "as", ImpID: "imp", BidID: "imp-open", Reason: "reason"}}, ext.Debug.AdServer.StrippedDeals)
}

func TestGetBidsOneGroupOfBidders(t *testing.T) {
	sponsorshipBid := dealBid("imp", 4, testDeal{dealType: sponsorship, priority: 4, cpm: 20})
	shortCircuitOn := &openrtb_ext.ExtRequestPrebidAdServerShortCircuit{Enabled: true}
	tests := []struct {
		description            string
		givenMode              string
		givenBidders           []string
		expectedMode           string
		expectedShortCircuited bool
		expectedPhases         bool
	}{
		{
			description:            "pre-auction, no ad server in the request",
			givenMode:              openrtb_ext.AdServerModePreAuction,
			givenBidders:           []string{"ssp", "ssp2"},
			expectedMode:           openrtb_ext.AdServerModeParallel,
			expectedShortCircuited: false,
		},
		{
			description:            "parallel, no ad server in the request",
			givenMode:              openrtb_ext.AdServerModeParallel,
			givenBidders:           []string{"ssp", "ssp2"},
			expectedMode:           openrtb_ext.AdServerModeParallel,
			expectedShortCircuited: false,
		},
		{
			description:            "pre-auction, only ad servers in the request",
			givenMode:              openrtb_ext.AdServerModePreAuction,
			givenBidders:           []string{"as"},
			expectedMode:           openrtb_ext.AdServerModePreAuction,
			expectedShortCircuited: true,
			expectedPhases:         true,
		},
		{
			description:            "parallel, only ad servers in the request",
			givenMode:              openrtb_ext.AdServerModeParallel,
			givenBidders:           []string{"as"},
			expectedMode:           openrtb_ext.AdServerModeParallel,
			expectedShortCircuited: true,
			expectedPhases:         true,
		},
	}
	for _, test := range tests {
		t.Run(test.description, func(t *testing.T) {
			imp := openrtb2.Imp{ID: "imp"}
			bidders := &fakeBidders{bids: map[string][]*entities.PbsOrtbBid{"as": {sponsorshipBid}, "ssp": {openBid("imp", 6)}}}
			bidding := adServerAuction{
				adServer:    &openrtb_ext.ExtRequestPrebidAdServer{AllowPriority: true, AllowPriorityBidders: []string{"as"}, Mode: test.givenMode, ShortCircuit: shortCircuitOn},
				request:     requestWithImps(imp),
				conversions: currency.NewConstantRates(),
				call:        bidders.call,
			}

			bids, _, _, outcome := bidding.getBids(context.Background(), bidderRequestsFor(imp, test.givenBidders...))

			require.Len(t, bidders.calls, 1, "all bidders go out in one call")
			assert.Equal(t, test.givenBidders, bidders.calls[0].bidders)
			assert.Len(t, bids, 1)
			assert.Equal(t, test.expectedMode, outcome.summary.Mode)
			assert.Equal(t, test.expectedShortCircuited, outcome.summary.ShortCircuited)
			assert.Empty(t, outcome.skipped)
			assert.Equal(t, test.expectedPhases, outcome.phases != nil)
		})
	}
}

func TestGetBidsShortCircuitMultipleImps(t *testing.T) {
	sponsorship1 := dealBid("imp-1", 4, testDeal{dealType: sponsorship, priority: 4, cpm: 20})
	sponsorship2 := dealBid("imp-2", 4, testDeal{dealType: sponsorship, priority: 4, cpm: 20})
	tests := []struct {
		description            string
		givenAdServerBids      []*entities.PbsOrtbBid
		expectedShortCircuited bool
		expectedCalls          int
	}{
		{
			description:            "a sponsorship for every imp",
			givenAdServerBids:      []*entities.PbsOrtbBid{sponsorship1, sponsorship2},
			expectedShortCircuited: true,
			expectedCalls:          1,
		},
		{
			description:            "one imp has no sponsorship",
			givenAdServerBids:      []*entities.PbsOrtbBid{sponsorship1, openBid("imp-2", 9)},
			expectedShortCircuited: false,
			expectedCalls:          2,
		},
	}
	for _, test := range tests {
		t.Run(test.description, func(t *testing.T) {
			imps := []openrtb2.Imp{{ID: "imp-1"}, {ID: "imp-2"}}
			bidders := &fakeBidders{bids: map[string][]*entities.PbsOrtbBid{"as": test.givenAdServerBids, "ssp": {openBid("imp-1", 6)}}}
			requests := bidderRequestsFor(imps[0], "as", "ssp")
			for _, request := range requests {
				request.BidRequest.Imp = append(request.BidRequest.Imp, imps[1])
			}
			bidding := adServerAuction{
				adServer: &openrtb_ext.ExtRequestPrebidAdServer{
					AllowPriority: true, AllowPriorityBidders: []string{"as"}, Mode: openrtb_ext.AdServerModePreAuction,
					ShortCircuit: &openrtb_ext.ExtRequestPrebidAdServerShortCircuit{Enabled: true},
				},
				request:     requestWithImps(imps...),
				conversions: currency.NewConstantRates(),
				call:        bidders.call,
			}

			bids, _, info, outcome := bidding.getBids(context.Background(), requests)

			assert.Equal(t, test.expectedShortCircuited, outcome.summary.ShortCircuited)
			assert.Len(t, bidders.calls, test.expectedCalls)
			assert.Len(t, bids["as"].Bids, 2)
			if test.expectedShortCircuited {
				skipped := int(RequestBlockedOptimized)
				assert.Equal(t, SeatNonBidBuilder{"ssp": {{ImpId: "imp-1", StatusCode: skipped}, {ImpId: "imp-2", StatusCode: skipped}}}, info.seatNonBidBuilder)
				assert.NotContains(t, bids, openrtb_ext.BidderName("ssp"))
			} else {
				assert.Len(t, bids["ssp"].Bids, 1, "the full auction covers every imp")
			}
		})
	}
}

func TestDeriveFloorsBidderFloor(t *testing.T) {
	deal := dealBid("imp", 4, testDeal{dealType: reservation, priority: 4, cpm: 10, pac: 12.5})
	rates := currency.NewRates(map[string]map[string]float64{"USD": {"EUR": 0.5}})
	tests := []struct {
		description      string
		givenOwnFloor    float64
		givenOwnCurrency string
		givenConversions currency.Conversions
		expectedFloor    float64
		expectedCurrency string
		expectedWarning  string
	}{
		{
			description:      "own floor above the deal stays",
			givenOwnFloor:    20,
			givenOwnCurrency: "USD",
			givenConversions: rates,
			expectedFloor:    20,
			expectedCurrency: "USD",
			expectedWarning:  "",
		},
		{
			description:      "own floor below the deal is raised",
			givenOwnFloor:    3,
			givenOwnCurrency: "USD",
			givenConversions: rates,
			expectedFloor:    12.5,
			expectedCurrency: "USD",
			expectedWarning:  "",
		},
		{
			description:      "own floor in another currency above the deal stays",
			givenOwnFloor:    8,
			givenOwnCurrency: "EUR",
			givenConversions: rates,
			expectedFloor:    8,
			expectedCurrency: "EUR",
			expectedWarning:  "",
		},
		{
			description:      "own floor in another currency below the deal is raised",
			givenOwnFloor:    5,
			givenOwnCurrency: "EUR",
			givenConversions: rates,
			expectedFloor:    12.5,
			expectedCurrency: "USD",
			expectedWarning:  "",
		},
		{
			description:      "own floor that cannot be compared stays",
			givenOwnFloor:    3,
			givenOwnCurrency: "EUR",
			givenConversions: currency.NewRates(map[string]map[string]float64{}),
			expectedFloor:    3,
			expectedCurrency: "EUR",
			expectedWarning:  "floor of bidder ssp for impression id imp stays as it is",
		},
	}
	for _, test := range tests {
		t.Run(test.description, func(t *testing.T) {
			imp := openrtb2.Imp{ID: "imp", BidFloor: 1, BidFloorCur: "USD"}
			bidders := &fakeBidders{bids: map[string][]*entities.PbsOrtbBid{"as": {deal}}}
			requests := bidderRequestsFor(imp, "as", "ssp")
			sspImp := &requests[1].BidRequest.Imp[0]
			sspImp.BidFloor, sspImp.BidFloorCur = test.givenOwnFloor, test.givenOwnCurrency
			bidding := adServerAuction{
				adServer:    &openrtb_ext.ExtRequestPrebidAdServer{AllowPriority: true, AllowPriorityBidders: []string{"as"}, Mode: openrtb_ext.AdServerModePreAuction, Floor: &openrtb_ext.ExtRequestPrebidAdServerFloor{Enabled: true}},
				request:     requestWithImps(imp),
				conversions: test.givenConversions,
				call:        bidders.call,
			}

			_, _, _, outcome := bidding.getBids(context.Background(), requests)

			assert.Equal(t, test.expectedFloor, sspImp.BidFloor)
			assert.Equal(t, test.expectedCurrency, sspImp.BidFloorCur)
			assert.Equal(t, 12.5, outcome.summary.DerivedFloors["imp"].Floor, "the floor of the request is the deal value in every case")
			if test.expectedWarning == "" {
				assert.Empty(t, outcome.errs)
				return
			}
			require.Len(t, outcome.errs, 1)
			assert.Contains(t, outcome.errs[0].Error(), test.expectedWarning)
			assert.IsType(t, &errortypes.Warning{}, outcome.errs[0])
		})
	}
}

func TestGetBidsPreAuctionFloorEnforcement(t *testing.T) {
	imp := openrtb2.Imp{ID: "imp", BidFloor: 1}
	bidders := &fakeBidders{bids: map[string][]*entities.PbsOrtbBid{
		"as":  {dealBid("imp", 4, testDeal{dealType: reservation, priority: 4, cpm: 10})},
		"ssp": {openBid("imp", 6)},
	}}
	var enforced [][]string
	enforce := rejectBelow(0, &enforced)
	bidding := adServerAuction{
		adServer:    &openrtb_ext.ExtRequestPrebidAdServer{AllowPriority: true, AllowPriorityBidders: []string{"as"}, Mode: openrtb_ext.AdServerModePreAuction},
		request:     requestWithImps(imp),
		conversions: currency.NewConstantRates(),
		enforce:     enforce,
		call:        bidders.call,
	}

	bids, _, _, outcome := bidding.getBids(context.Background(), bidderRequestsFor(imp, "as", "ssp"))
	assert.Empty(t, enforced)
	outcome.enforceOtherFloors(enforce, bids)

	assert.Equal(t, [][]string{{"imp-deal", "imp-open"}}, enforced)
}

func TestDeriveFloors(t *testing.T) {
	reservationBid := func(cpm, pac float64) *entities.PbsOrtbBid {
		return dealBid("imp", 4, testDeal{dealType: reservation, priority: 4, cpm: cpm, pac: pac})
	}

	tests := []struct {
		description           string
		givenMode             string
		givenFloor            *openrtb_ext.ExtRequestPrebidAdServerFloor
		givenImpFloor         float64
		givenBids             map[string][]*entities.PbsOrtbBid
		givenAdjustments      map[string]float64
		expectedSSPFloor      float64
		expectedImpFloor      float64
		expectedDerived       map[string]openrtb_ext.ExtResponsePrebidAdServerFloor
		expectedAdServerFloor float64
	}{
		{
			description:      "floor off",
			givenMode:        openrtb_ext.AdServerModePreAuction,
			givenImpFloor:    1,
			givenBids:        map[string][]*entities.PbsOrtbBid{"as": {reservationBid(10, 12.5)}},
			expectedSSPFloor: 1, expectedImpFloor: 1, expectedAdServerFloor: 1,
		},
		{
			description:      "floor on has no effect in parallel mode",
			givenMode:        openrtb_ext.AdServerModeParallel,
			givenFloor:       &openrtb_ext.ExtRequestPrebidAdServerFloor{Enabled: true},
			givenImpFloor:    1,
			givenBids:        map[string][]*entities.PbsOrtbBid{"as": {reservationBid(10, 12.5)}},
			expectedSSPFloor: 1, expectedImpFloor: 1, expectedAdServerFloor: 1,
		},
		{
			description:      "default source is priority_adjusted_cpm",
			givenMode:        openrtb_ext.AdServerModePreAuction,
			givenFloor:       &openrtb_ext.ExtRequestPrebidAdServerFloor{Enabled: true},
			givenImpFloor:    1,
			givenBids:        map[string][]*entities.PbsOrtbBid{"as": {reservationBid(10, 12.5)}},
			expectedSSPFloor: 12.5, expectedImpFloor: 12.5, expectedAdServerFloor: 1,
			expectedDerived: map[string]openrtb_ext.ExtResponsePrebidAdServerFloor{"imp": {Floor: 12.5, Cur: "USD", Bidder: "as"}},
		},
		{
			description:      "source cpm",
			givenMode:        openrtb_ext.AdServerModePreAuction,
			givenFloor:       &openrtb_ext.ExtRequestPrebidAdServerFloor{Enabled: true, Source: openrtb_ext.AdServerFloorSourceCPM},
			givenImpFloor:    1,
			givenBids:        map[string][]*entities.PbsOrtbBid{"as": {reservationBid(10, 12.5)}},
			expectedSSPFloor: 10, expectedImpFloor: 10, expectedAdServerFloor: 1,
			expectedDerived: map[string]openrtb_ext.ExtResponsePrebidAdServerFloor{"imp": {Floor: 10, Cur: "USD", Bidder: "as"}},
		},
		{
			description:      "cpm is the fallback for a missing priority_adjusted_cpm",
			givenMode:        openrtb_ext.AdServerModePreAuction,
			givenFloor:       &openrtb_ext.ExtRequestPrebidAdServerFloor{Enabled: true},
			givenImpFloor:    1,
			givenBids:        map[string][]*entities.PbsOrtbBid{"as": {reservationBid(10, 0)}},
			expectedSSPFloor: 10, expectedImpFloor: 10, expectedAdServerFloor: 1,
			expectedDerived: map[string]openrtb_ext.ExtResponsePrebidAdServerFloor{"imp": {Floor: 10, Cur: "USD", Bidder: "as"}},
		},
		{
			description:      "a higher existing floor stays",
			givenMode:        openrtb_ext.AdServerModePreAuction,
			givenFloor:       &openrtb_ext.ExtRequestPrebidAdServerFloor{Enabled: true},
			givenImpFloor:    15,
			givenBids:        map[string][]*entities.PbsOrtbBid{"as": {reservationBid(10, 12.5)}},
			expectedSSPFloor: 15, expectedImpFloor: 15, expectedAdServerFloor: 15,
		},
		{
			description:      "the highest value across ad servers",
			givenMode:        openrtb_ext.AdServerModePreAuction,
			givenFloor:       &openrtb_ext.ExtRequestPrebidAdServerFloor{Enabled: true},
			givenImpFloor:    1,
			givenBids:        map[string][]*entities.PbsOrtbBid{"as": {reservationBid(5, 9)}, "as2": {reservationBid(5, 12.5)}},
			expectedSSPFloor: 12.5, expectedImpFloor: 12.5, expectedAdServerFloor: 1,
			expectedDerived: map[string]openrtb_ext.ExtResponsePrebidAdServerFloor{"imp": {Floor: 12.5, Cur: "USD", Bidder: "as2"}},
		},
		{
			description:      "a bid whose deal was removed sets no floor",
			givenMode:        openrtb_ext.AdServerModePreAuction,
			givenFloor:       &openrtb_ext.ExtRequestPrebidAdServerFloor{Enabled: true},
			givenImpFloor:    1,
			givenBids:        map[string][]*entities.PbsOrtbBid{"as": {openBid("imp", 12.5)}},
			expectedSSPFloor: 1, expectedImpFloor: 1, expectedAdServerFloor: 1,
		},
		{
			description:      "a deal without amounts sets no floor",
			givenMode:        openrtb_ext.AdServerModePreAuction,
			givenFloor:       &openrtb_ext.ExtRequestPrebidAdServerFloor{Enabled: true},
			givenImpFloor:    1,
			givenBids:        map[string][]*entities.PbsOrtbBid{"as": {dealBid("imp", 12.5, testDeal{dealType: nonReservation, priority: 8})}},
			expectedSSPFloor: 1, expectedImpFloor: 1, expectedAdServerFloor: 1,
		},
		{
			description:      "the bid adjustment of the bidder applies to the new floor",
			givenMode:        openrtb_ext.AdServerModePreAuction,
			givenFloor:       &openrtb_ext.ExtRequestPrebidAdServerFloor{Enabled: true},
			givenImpFloor:    1,
			givenBids:        map[string][]*entities.PbsOrtbBid{"as": {reservationBid(10, 12.5)}},
			givenAdjustments: map[string]float64{"ssp": 0.5},
			expectedSSPFloor: 25, expectedImpFloor: 12.5, expectedAdServerFloor: 1,
			expectedDerived: map[string]openrtb_ext.ExtResponsePrebidAdServerFloor{"imp": {Floor: 12.5, Cur: "USD", Bidder: "as"}},
		},
	}
	for _, test := range tests {
		t.Run(test.description, func(t *testing.T) {
			imp := openrtb2.Imp{ID: "imp", BidFloor: test.givenImpFloor}
			bidders := &fakeBidders{bids: test.givenBids}
			request := requestWithImps(imp)
			bidding := adServerAuction{
				adServer:         &openrtb_ext.ExtRequestPrebidAdServer{AllowPriority: true, AllowPriorityBidders: []string{"as", "as2"}, Mode: test.givenMode, Floor: test.givenFloor},
				request:          request,
				conversions:      currency.NewConstantRates(),
				floorAdjustments: test.givenAdjustments,
				call:             bidders.call,
			}

			_, _, _, outcome := bidding.getBids(context.Background(), bidderRequestsFor(imp, "as", "as2", "ssp"))

			floors := map[string]float64{}
			for _, call := range bidders.calls {
				for key, floor := range call.floors {
					floors[key] = floor
				}
			}
			assert.Equal(t, test.expectedSSPFloor, floors["ssp/imp"], "floor sent to the other bidder")
			assert.Equal(t, test.expectedAdServerFloor, floors["as/imp"], "floor the ad server saw")
			assert.Equal(t, test.expectedImpFloor, request.Imp[0].BidFloor, "floor of the request, which enforcement reads")
			assert.Equal(t, test.expectedDerived, outcome.summary.DerivedFloors)
		})
	}
}

func TestDeriveFloorsCurrency(t *testing.T) {
	imp := openrtb2.Imp{ID: "imp", BidFloor: 1, BidFloorCur: "EUR"}
	bidders := &fakeBidders{bids: map[string][]*entities.PbsOrtbBid{"as": {dealBid("imp", 4, testDeal{dealType: reservation, priority: 4, cpm: 10})}}}
	request := requestWithImps(imp)
	bidding := adServerAuction{
		adServer:    &openrtb_ext.ExtRequestPrebidAdServer{AllowPriority: true, AllowPriorityBidders: []string{"as"}, Mode: openrtb_ext.AdServerModePreAuction, Floor: &openrtb_ext.ExtRequestPrebidAdServerFloor{Enabled: true}},
		request:     request,
		conversions: currency.NewRates(map[string]map[string]float64{"USD": {"EUR": 0.5}}),
		call:        bidders.call,
	}

	_, _, _, outcome := bidding.getBids(context.Background(), bidderRequestsFor(imp, "as", "ssp"))

	assert.Equal(t, map[string]openrtb_ext.ExtResponsePrebidAdServerFloor{"imp": {Floor: 5, Cur: "EUR", Bidder: "as"}}, outcome.summary.DerivedFloors)
	assert.Equal(t, 5.0, request.Imp[0].BidFloor)
	assert.Equal(t, map[string]openrtb_ext.ExtResponseDebugAdServerFloor{
		"imp": {Floor: 1, Cur: "EUR", Deals: []openrtb_ext.ExtResponseDebugAdServerFloorDeal{{Bidder: "as", DealID: "deal-1", Value: 5}}},
	}, outcome.floors)
}

func TestDeriveFloorsDebug(t *testing.T) {
	tests := []struct {
		description   string
		givenImpFloor float64
		givenBids     map[string][]*entities.PbsOrtbBid
		expectedDeals []openrtb_ext.ExtResponseDebugAdServerFloorDeal
	}{
		{
			description:   "deals of several ad servers in the order of the bidder names",
			givenImpFloor: 1,
			givenBids: map[string][]*entities.PbsOrtbBid{
				"as2": {dealBid("imp", 4, testDeal{dealType: reservation, priority: 4, cpm: 12.5})},
				"as":  {dealBid("imp", 4, testDeal{dealType: reservation, priority: 4, cpm: 9})},
			},
			expectedDeals: []openrtb_ext.ExtResponseDebugAdServerFloorDeal{
				{Bidder: "as", DealID: "deal-1", Value: 9},
				{Bidder: "as2", DealID: "deal-1", Value: 12.5},
			},
		},
		{
			description:   "a deal under the floor of the request",
			givenImpFloor: 15,
			givenBids: map[string][]*entities.PbsOrtbBid{
				"as": {dealBid("imp", 4, testDeal{dealType: reservation, priority: 4, cpm: 9})},
			},
			expectedDeals: []openrtb_ext.ExtResponseDebugAdServerFloorDeal{{Bidder: "as", DealID: "deal-1", Value: 9}},
		},
		{
			description:   "no deal",
			givenImpFloor: 1,
			givenBids:     map[string][]*entities.PbsOrtbBid{"as": {openBid("imp", 9)}},
		},
	}

	for _, test := range tests {
		t.Run(test.description, func(t *testing.T) {
			imp := openrtb2.Imp{ID: "imp", BidFloor: test.givenImpFloor}
			bidders := &fakeBidders{bids: test.givenBids}
			bidding := adServerAuction{
				adServer:    &openrtb_ext.ExtRequestPrebidAdServer{AllowPriority: true, AllowPriorityBidders: []string{"as", "as2"}, Mode: openrtb_ext.AdServerModePreAuction, Floor: &openrtb_ext.ExtRequestPrebidAdServerFloor{Enabled: true}},
				request:     requestWithImps(imp),
				conversions: currency.NewConstantRates(),
				call:        bidders.call,
			}

			_, _, _, outcome := bidding.getBids(context.Background(), bidderRequestsFor(imp, "as", "as2", "ssp"))

			if test.expectedDeals == nil {
				assert.Empty(t, outcome.floors)
				return
			}
			assert.Equal(t, map[string]openrtb_ext.ExtResponseDebugAdServerFloor{
				"imp": {Floor: test.givenImpFloor, Cur: "USD", Deals: test.expectedDeals},
			}, outcome.floors)
		})
	}
}

func TestAdServerOutcomeWrite(t *testing.T) {
	var none *adServerOutcome
	ext := &openrtb_ext.ExtBidResponse{}
	none.write(ext)
	assert.Nil(t, ext.Prebid, "nothing is written without ap")

	outcome := &adServerOutcome{summary: &openrtb_ext.ExtResponsePrebidAdServer{Mode: "pre-auction", ShortCircuited: true}, skipped: []string{"ssp"}}
	outcome.write(ext)
	assert.Equal(t, outcome.summary, ext.Prebid.AdServer)
	assert.Nil(t, ext.Debug, "the skipped bidders are debug output")

	ext = &openrtb_ext.ExtBidResponse{Debug: &openrtb_ext.ExtResponseDebug{}}
	outcome.write(ext)
	assert.Equal(t, []string{"ssp"}, ext.Debug.AdServer.SkippedBidders)

	outcome = &adServerOutcome{
		summary: &openrtb_ext.ExtResponsePrebidAdServer{Mode: "pre-auction"},
		phases:  &openrtb_ext.ExtResponseDebugAdServerPhases{AdServerMS: 20, BiddersMS: ptrutil.ToPtr(int64(30))},
		floors:  map[string]openrtb_ext.ExtResponseDebugAdServerFloor{"imp": {Floor: 1, Cur: "USD"}},
	}
	stripped := []openrtb_ext.ExtResponseDebugAdServerStrippedDeal{{Seat: "ssp", ImpID: "imp", BidID: "bid", Reason: "reason"}}
	ext = &openrtb_ext.ExtBidResponse{Debug: &openrtb_ext.ExtResponseDebug{AdServer: &openrtb_ext.ExtResponseDebugAdServer{StrippedDeals: stripped}}}
	outcome.write(ext)
	assert.Equal(t, &openrtb_ext.ExtResponseDebugAdServer{StrippedDeals: stripped, Phases: outcome.phases, Floors: outcome.floors}, ext.Debug.AdServer)
}

// adapterCallMetrics keeps the adapters that got a request and a time metric
type adapterCallMetrics struct {
	metricsConfig.NilMetricsEngine
	sync.Mutex
	requests []openrtb_ext.BidderName
	times    []openrtb_ext.BidderName
}

func (m *adapterCallMetrics) RecordAdapterRequest(labels metrics.AdapterLabels) {
	m.Lock()
	defer m.Unlock()
	m.requests = append(m.requests, labels.Adapter)
}

func (m *adapterCallMetrics) RecordAdapterTime(labels metrics.AdapterLabels, length time.Duration) {
	m.Lock()
	defer m.Unlock()
	m.times = append(m.times, labels.Adapter)
}

func (m *adapterCallMetrics) calls() (requests, times []openrtb_ext.BidderName) {
	m.Lock()
	defer m.Unlock()
	return slices.Clone(m.requests), slices.Clone(m.times)
}

// adServerAuctionTest runs the auction with appnexus as the ad server and telaria as the SSP
type adServerAuctionTest struct {
	exchange        *exchange
	adServer        *goodSingleBidder
	ssp             *goodSingleBidder
	sspCalls        atomic.Int32
	seatNonBid      []openrtb_ext.SeatNonBid
	tmaxAdjustments *TmaxAdjustmentsPreprocessed
	lifecycle       *analytics.AuctionLifecycle
	hookExecutor    hookexecution.StageExecutor

	storedBidResponses     stored_responses.ImpBidderStoredResp
	storedAuctionResponses stored_responses.ImpsWithBidResponses
	debugOff               bool
	enforceDealFloors      bool
}

func newAdServerAuctionTest(t *testing.T, adServerBid *openrtb2.Bid, slowSSP bool) *adServerAuctionTest {
	test := &adServerAuctionTest{hookExecutor: &hookexecution.EmptyHookExecutor{}}
	testDone := make(chan struct{})
	adServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{}`))
	}))
	t.Cleanup(adServer.Close)
	ssp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		test.sspCalls.Add(1)
		if slowSSP {
			select {
			case <-r.Context().Done():
			case <-testDone:
			case <-time.After(10 * time.Second):
			}
		}
		w.Write([]byte(`{}`))
	}))
	t.Cleanup(ssp.Close)
	// runs before ssp.Close, which waits for the handler
	t.Cleanup(func() { close(testDone) })

	bidder := func(server *httptest.Server, bid *openrtb2.Bid) *goodSingleBidder {
		return &goodSingleBidder{
			httpRequest: &adapters.RequestData{Method: "POST", Uri: server.URL, Body: []byte(`{}`), Headers: http.Header{}},
			bidResponse: &adapters.BidderResponse{Bids: []*adapters.TypedBid{{Bid: bid, BidType: openrtb_ext.BidTypeBanner}}},
		}
	}
	adapter := func(server *httptest.Server, name openrtb_ext.BidderName, bidder *goodSingleBidder) AdaptedBidder {
		return AdaptBidder(bidder, server.Client(), &config.Configuration{}, &metricsConfig.NilMetricsEngine{}, name, nil, "")
	}
	test.adServer = bidder(adServer, adServerBid)
	test.ssp = bidder(ssp, &openrtb2.Bid{ID: "open-bid", ImpID: "imp", Price: 6, W: 300, H: 250, CrID: "creative-2"})

	e := new(exchange)
	e.cache = &wellBehavedCache{}
	e.me = &metricsConfig.NilMetricsEngine{}
	e.bidIDGenerator = &fakeBidIDGenerator{}
	e.gdprPermsBuilder = fakePermissionsBuilder{permissions: &permissionsMock{allowAllBidders: true}}.Builder
	e.currencyConverter = currency.NewRateConverter(&http.Client{}, time.Duration(1), "", time.Duration(0))
	e.requestSplitter = requestSplitter{me: e.me, gdprPermsBuilder: e.gdprPermsBuilder}
	e.priceFloorEnabled = true
	e.priceFloorFetcher = &mockPriceFloorFetcher{}
	e.adapterMap = map[openrtb_ext.BidderName]AdaptedBidder{
		openrtb_ext.BidderAppnexus: adapter(adServer, openrtb_ext.BidderAppnexus, test.adServer),
		openrtb_ext.BidderTelaria:  adapter(ssp, openrtb_ext.BidderTelaria, test.ssp),
	}
	test.exchange = e
	return test
}

func (test *adServerAuctionTest) hold(t *testing.T, adServerConfig string) (*openrtb2.BidResponse, openrtb_ext.ExtBidResponse) {
	response, err := test.holdAuction(adServerConfig)
	require.NoError(t, err)
	var ext openrtb_ext.ExtBidResponse
	require.NoError(t, jsonutil.UnmarshalValid(response.BidResponse.Ext, &ext))
	test.seatNonBid = response.GetSeatNonBid()
	return response.BidResponse, ext
}

func (test *adServerAuctionTest) holdAuction(adServerConfig string) (*AuctionResponse, error) {
	bidRequest := &openrtb2.BidRequest{
		ID: "request-id",
		Imp: []openrtb2.Imp{{
			ID:          "imp",
			Banner:      &openrtb2.Banner{Format: []openrtb2.Format{{W: 300, H: 250}}},
			BidFloor:    1,
			BidFloorCur: "USD",
			Ext:         json.RawMessage(`{"prebid":{"bidder":{"appnexus":{"placementId":1},"telaria":{"placementId":2}}}}`),
		}},
		Site: &openrtb2.Site{Page: "prebid.org"},
		TMax: 5000,
		Ext:  json.RawMessage(`{"prebid":{"debug":` + strconv.FormatBool(!test.debugOff) + `,"floors":{"enabled":true,"enforcement":{"enforcerate":100,"floordeals":` + strconv.FormatBool(test.enforceDealFloors) + `}},"as":` + adServerConfig + `}}`),
	}
	auctionRequest := &AuctionRequest{
		BidRequestWrapper:      &openrtb_ext.RequestWrapper{BidRequest: bidRequest},
		Account:                config.Account{DebugAllow: true, PriceFloors: config.AccountPriceFloors{Enabled: true, EnforceDealFloors: test.enforceDealFloors}},
		UserSyncs:              &emptyUsersync{},
		StartTime:              time.Now(),
		HookExecutor:           test.hookExecutor,
		TCF2Config:             gdpr.NewTCF2Config(config.TCF2{}, config.AccountGDPR{}),
		TmaxAdjustments:        test.tmaxAdjustments,
		Lifecycle:              test.lifecycle,
		ImpExtInfoMap:          map[string]ImpExtInfo{"imp": {}},
		StoredBidResponses:     test.storedBidResponses,
		StoredAuctionResponses: test.storedAuctionResponses,
	}

	return test.exchange.HoldAuction(context.Background(), auctionRequest, &DebugLog{})
}

func TestHoldAuctionShortCircuit(t *testing.T) {
	for _, mode := range []string{openrtb_ext.AdServerModePreAuction, openrtb_ext.AdServerModeParallel} {
		t.Run(mode, func(t *testing.T) {
			test := newAdServerAuctionTest(t, &openrtb2.Bid{
				ID: "deal-bid", ImpID: "imp", Price: 4, DealID: "sponsorship-1", W: 300, H: 250, CrID: "creative-1",
				Ext: json.RawMessage(`{"prebid":{"deal":{"type":1,"cpm":20,"priority":4}}}`),
			}, true)

			recorded := &adapterCallMetrics{}
			test.exchange.me = recorded

			start := time.Now()
			response, ext := test.hold(t, `{"ap":true,"apb":["appnexus"],"mode":"`+mode+`","short_circuit":{"enabled":true}}`)
			assert.Less(t, time.Since(start), 4*time.Second, "PBS must not wait for the SSP")
			// the request metric is recorded after the bidder returns its bids
			assert.Eventually(t, func() bool {
				requests, _ := recorded.calls()
				return len(requests) > 0
			}, time.Second, time.Millisecond)
			requests, times := recorded.calls()
			assert.Equal(t, []openrtb_ext.BidderName{openrtb_ext.BidderAppnexus}, requests)
			assert.Equal(t, []openrtb_ext.BidderName{openrtb_ext.BidderAppnexus}, times)

			require.Len(t, response.SeatBid, 1)
			assert.Equal(t, "appnexus", response.SeatBid[0].Seat)
			require.Len(t, response.SeatBid[0].Bid, 1)
			assert.Equal(t, "deal-bid", response.SeatBid[0].Bid[0].ID)

			assert.Equal(t, &openrtb_ext.ExtResponsePrebidAdServer{Mode: mode, ShortCircuited: true}, ext.Prebid.AdServer)
			assert.Equal(t, []string{"telaria"}, ext.Debug.AdServer.SkippedBidders)
			require.NotNil(t, ext.Debug.AdServer.Phases)
			assert.Nil(t, ext.Debug.AdServer.Phases.BiddersMS, "the SSP phase did not run")
			reason := ResponseRejectedGeneral
			if mode == openrtb_ext.AdServerModePreAuction {
				reason = RequestBlockedOptimized
			}
			assert.Equal(t, []openrtb_ext.SeatNonBid{{
				Seat:   "telaria",
				NonBid: []openrtb_ext.NonBid{{ImpId: "imp", StatusCode: int(reason)}},
			}}, test.seatNonBid)
			assert.NotContains(t, ext.ResponseTimeMillis, openrtb_ext.BidderTelaria)
			assert.NotContains(t, ext.Errors, openrtb_ext.BidderTelaria)

			if mode == openrtb_ext.AdServerModePreAuction {
				assert.Zero(t, test.sspCalls.Load(), "the SSP must not be called")
			}
		})
	}
}

func TestHoldAuctionTMaxAdjustments(t *testing.T) {
	test := newAdServerAuctionTest(t, &openrtb2.Bid{
		ID: "deal-bid", ImpID: "imp", Price: 4, DealID: "reservation-1", W: 300, H: 250, CrID: "creative-1",
		Ext: json.RawMessage(`{"prebid":{"deal":{"type":2,"cpm":10,"priority":4}}}`),
	}, false)
	test.tmaxAdjustments = &TmaxAdjustmentsPreprocessed{BidderNetworkLatencyBuffer: 100, PBSResponsePreparationDuration: 1900, BidderResponseDurationMin: 50, IsEnforced: true}

	response, ext := test.hold(t, `{"ap":true,"apb":["appnexus"],"mode":"pre-auction","tmax_ms":2000}`)

	assert.NotContains(t, ext.Errors, openrtb_ext.BidderAppnexus)
	seats := make([]string, 0, len(response.SeatBid))
	for _, seatBid := range response.SeatBid {
		seats = append(seats, seatBid.Seat)
	}
	assert.Contains(t, seats, "appnexus")
}

func TestHoldAuctionCreativeValidation(t *testing.T) {
	tests := []struct {
		description   string
		givenAdServer string
	}{
		{
			description:   "short-circuit",
			givenAdServer: `{"ap":true,"apb":["appnexus"],"mode":"pre-auction","short_circuit":{"enabled":true}}`,
		},
		{
			description:   "floor",
			givenAdServer: `{"ap":true,"apb":["appnexus"],"mode":"pre-auction","floor":{"enabled":true}}`,
		},
	}
	for _, test := range tests {
		t.Run(test.description, func(t *testing.T) {
			auctionTest := newAdServerAuctionTest(t, &openrtb2.Bid{
				ID: "deal-bid", ImpID: "imp", Price: 4, DealID: "sponsorship-1", W: 970, H: 250, CrID: "creative-1",
				Ext: json.RawMessage(`{"prebid":{"deal":{"type":1,"cpm":20,"priority":1}}}`),
			}, false)
			auctionTest.exchange.bidValidationEnforcement = config.Validations{BannerCreativeMaxSize: config.ValidationEnforce, MaxCreativeWidth: 300, MaxCreativeHeight: 250}

			response, ext := auctionTest.hold(t, test.givenAdServer)

			assert.Equal(t, &openrtb_ext.ExtResponsePrebidAdServer{Mode: openrtb_ext.AdServerModePreAuction}, ext.Prebid.AdServer)
			bids := map[string]int{}
			for _, seatBid := range response.SeatBid {
				bids[seatBid.Seat] = len(seatBid.Bid)
			}
			assert.Equal(t, map[string]int{"appnexus": 0, "telaria": 1}, bids)
		})
	}
}

func TestRejectsBid(t *testing.T) {
	tests := []struct {
		description string
		givenBid    *entities.PbsOrtbBid
		givenRegs   *openrtb2.Regs
		expected    NonBidReason
		detail      string
	}{
		{
			description: "banner within the size",
			givenBid:    &entities.PbsOrtbBid{Bid: &openrtb2.Bid{ImpID: "imp", W: 300, H: 250, AdM: "https://domain.com"}, BidType: openrtb_ext.BidTypeBanner},
		},
		{
			description: "banner above the size",
			givenBid:    &entities.PbsOrtbBid{Bid: &openrtb2.Bid{ImpID: "imp", W: 970, H: 250}, BidType: openrtb_ext.BidTypeBanner},
			expected:    ResponseRejectedCreativeSizeNotAllowed,
			detail:      "creativeSizeNotAllowed",
		},
		{
			description: "video above the size",
			givenBid:    &entities.PbsOrtbBid{Bid: &openrtb2.Bid{ImpID: "imp", W: 970, H: 250}, BidType: openrtb_ext.BidTypeVideo},
		},
		{
			description: "markup not secure",
			givenBid:    &entities.PbsOrtbBid{Bid: &openrtb2.Bid{ImpID: "imp", W: 300, H: 250, AdM: "http://domain.com"}, BidType: openrtb_ext.BidTypeBanner},
			expected:    ResponseRejectedCreativeNotSecure,
			detail:      "creativeNotSecure",
		},
		{
			description: "markup not secure, imp without info",
			givenBid:    &entities.PbsOrtbBid{Bid: &openrtb2.Bid{ImpID: "other", W: 300, H: 250, AdM: "http://domain.com"}, BidType: openrtb_ext.BidTypeBanner},
		},
		{
			description: "markup not secure, native",
			givenBid:    &entities.PbsOrtbBid{Bid: &openrtb2.Bid{ImpID: "imp", AdM: "http://domain.com"}, BidType: openrtb_ext.BidTypeNative},
		},
		{
			description: "ext.prebid.meta with a wrong type",
			givenBid:    &entities.PbsOrtbBid{Bid: &openrtb2.Bid{ImpID: "imp", W: 300, H: 250, Ext: json.RawMessage(`{"prebid":{"meta":{"advertiserId":"abc"}}}`)}, BidType: openrtb_ext.BidTypeBanner},
			expected:    ResponseRejectedGeneral,
			detail:      "filtered",
		},
		{
			description: "DSA missing",
			givenBid:    &entities.PbsOrtbBid{Bid: &openrtb2.Bid{ImpID: "imp", W: 300, H: 250}, BidType: openrtb_ext.BidTypeBanner},
			givenRegs:   &openrtb2.Regs{Ext: json.RawMessage(`{"dsa":{"dsarequired":2}}`)},
			expected:    ResponseRejectedGeneral,
			detail:      "dsa",
		},
	}
	e := &exchange{bidValidationEnforcement: config.Validations{BannerCreativeMaxSize: config.ValidationEnforce, MaxCreativeWidth: 300, MaxCreativeHeight: 250, SecureMarkup: config.ValidationEnforce}}
	for _, test := range tests {
		t.Run(test.description, func(t *testing.T) {
			request := &AuctionRequest{
				BidRequestWrapper: &openrtb_ext.RequestWrapper{BidRequest: &openrtb2.BidRequest{Regs: test.givenRegs}},
				ImpExtInfoMap:     map[string]ImpExtInfo{"imp": {}},
			}
			reason, detail := e.bidRejection(test.givenBid, request)
			assert.Equal(t, test.expected, reason)
			assert.Equal(t, test.detail, detail)
		})
	}
}

// bidCopyingExecutor replaces the bids of a bidder with copies, as a raw bidder response hook can do
type bidCopyingExecutor struct {
	hookexecution.EmptyHookExecutor
}

func (bidCopyingExecutor) ExecuteRawBidderResponseStage(response *adapters.BidderResponse, _ string) *hookexecution.RejectError {
	for i, typedBid := range response.Bids {
		copied, bid := *typedBid, *typedBid.Bid
		copied.Bid = &bid
		response.Bids[i] = &copied
	}
	return nil
}

func TestHoldAuctionLifecycle(t *testing.T) {
	const shortCircuit = `,"short_circuit":{"enabled":true}`

	tests := []struct {
		description             string
		givenAdServer           string
		givenSlowSSP            bool
		givenHookExecutor       hookexecution.StageExecutor
		expectedBids            []analytics.BidResult
		expectedFilteredBidders []analytics.FilteredBidderImpDetail
		expectedSSPErrorCode    int
		expectedSSPErrorReason  string
	}{
		{
			description:   "pre-auction short-circuit",
			givenAdServer: `{"ap":true,"apb":["appnexus"],"mode":"pre-auction"` + shortCircuit + `}`,
			givenSlowSSP:  true,
			expectedBids: []analytics.BidResult{
				{BidderRequestID: "appnexus-0", Seat: "appnexus", BidID: "deal-bid", ImpID: "imp"},
				{BidderRequestID: "appnexus-0", Seat: "appnexus", BidID: "dropped-bid", ImpID: "imp", IsFiltered: true, ReasonCode: 300, ReasonDetail: "adServerShortCircuit"},
				{BidderRequestID: "appnexus-0", Seat: "appnexus", BidID: "below-floor-bid", ImpID: "imp", IsFiltered: true, ReasonCode: 301, ReasonDetail: "belowFloor"},
			},
			expectedFilteredBidders: []analytics.FilteredBidderImpDetail{
				{Bidder: "telaria", ImpID: "imp", Scope: analytics.FilterScopeBidder, ReasonCode: 203, ReasonDetail: "adServerShortCircuit"},
			},
		},
		{
			description:       "pre-auction short-circuit, a hook copies the bids",
			givenAdServer:     `{"ap":true,"apb":["appnexus"],"mode":"pre-auction"` + shortCircuit + `}`,
			givenHookExecutor: bidCopyingExecutor{},
			expectedBids: []analytics.BidResult{
				{BidderRequestID: "appnexus-0", Seat: "appnexus", BidID: "deal-bid", ImpID: "imp"},
				{BidderRequestID: "appnexus-0", Seat: "appnexus", BidID: "dropped-bid", ImpID: "imp", IsFiltered: true, ReasonCode: 300, ReasonDetail: "adServerShortCircuit"},
				{BidderRequestID: "appnexus-0", Seat: "appnexus", BidID: "below-floor-bid", ImpID: "imp", IsFiltered: true, ReasonCode: 301, ReasonDetail: "belowFloor"},
			},
			expectedFilteredBidders: []analytics.FilteredBidderImpDetail{
				{Bidder: "telaria", ImpID: "imp", Scope: analytics.FilterScopeBidder, ReasonCode: 203, ReasonDetail: "adServerShortCircuit"},
			},
		},
		{
			description:   "parallel short-circuit",
			givenAdServer: `{"ap":true,"apb":["appnexus"]` + shortCircuit + `}`,
			givenSlowSSP:  true,
			expectedBids: []analytics.BidResult{
				{BidderRequestID: "appnexus-0", Seat: "appnexus", BidID: "deal-bid", ImpID: "imp"},
				{BidderRequestID: "appnexus-0", Seat: "appnexus", BidID: "dropped-bid", ImpID: "imp", IsFiltered: true, ReasonCode: 300, ReasonDetail: "adServerShortCircuit"},
				{BidderRequestID: "appnexus-0", Seat: "appnexus", BidID: "below-floor-bid", ImpID: "imp", IsFiltered: true, ReasonCode: 301, ReasonDetail: "belowFloor"},
			},
			expectedSSPErrorCode:   300,
			expectedSSPErrorReason: "adServerShortCircuit",
		},
		{
			description:   "no short-circuit, a bid whose deal was removed stays in the auction",
			givenAdServer: `{"ap":true,"apb":["appnexus"]}`,
			expectedBids: []analytics.BidResult{
				{BidderRequestID: "appnexus-0", Seat: "appnexus", BidID: "deal-bid", ImpID: "imp"},
				{BidderRequestID: "appnexus-0", Seat: "appnexus", BidID: "dropped-bid", ImpID: "imp"},
				{BidderRequestID: "appnexus-0", Seat: "appnexus", BidID: "below-floor-bid", ImpID: "imp", IsFiltered: true, ReasonCode: 301, ReasonDetail: "belowFloor"},
				{BidderRequestID: "telaria-0", Seat: "telaria", BidID: "open-bid", ImpID: "imp"},
			},
		},
	}
	for _, test := range tests {
		t.Run(test.description, func(t *testing.T) {
			auctionTest := newAdServerAuctionTest(t, &openrtb2.Bid{
				ID: "deal-bid", ImpID: "imp", Price: 4, DealID: "sponsorship-1", W: 300, H: 250, CrID: "creative-1",
				Ext: json.RawMessage(`{"prebid":{"deal":{"type":1,"cpm":20,"priority":4}}}`),
			}, test.givenSlowSSP)
			auctionTest.adServer.bidResponse.Bids = append(auctionTest.adServer.bidResponse.Bids,
				&adapters.TypedBid{Bid: &openrtb2.Bid{ID: "dropped-bid", ImpID: "imp", Price: 3, W: 300, H: 250, CrID: "creative-3"}, BidType: openrtb_ext.BidTypeBanner},
				&adapters.TypedBid{Bid: &openrtb2.Bid{ID: "below-floor-bid", ImpID: "imp", Price: 0.5, W: 300, H: 250, CrID: "creative-4"}, BidType: openrtb_ext.BidTypeBanner},
			)
			auctionTest.ssp.bidResponse.Bids[0].Bid.Ext = json.RawMessage(`{"prebid":{"deal":{"type":1}}}`)
			auctionTest.lifecycle = recordedLifecycle()
			if test.givenHookExecutor != nil {
				auctionTest.hookExecutor = test.givenHookExecutor
			}

			auctionTest.hold(t, test.givenAdServer)

			assert.ElementsMatch(t, test.expectedBids, auctionTest.lifecycle.Bids)
			assert.Equal(t, test.expectedFilteredBidders, auctionTest.lifecycle.FilteredBidderImpDetails)
			calls := map[string]analytics.BidderRequestDetail{}
			for _, call := range auctionTest.lifecycle.BidderRequestDetails {
				calls[call.Bidder] = call
			}
			assert.Contains(t, calls, "appnexus")
			if len(test.expectedFilteredBidders) > 0 {
				assert.NotContains(t, calls, "telaria")
				return
			}
			require.Contains(t, calls, "telaria")
			assert.Equal(t, test.expectedSSPErrorCode, calls["telaria"].ErrorCode)
			assert.Equal(t, test.expectedSSPErrorReason, calls["telaria"].ErrorReason)
		})
	}
}

func TestHoldAuctionLifecycleDroppedBids(t *testing.T) {
	auctionTest := newAdServerAuctionTest(t, &openrtb2.Bid{
		ID: "same-id", ImpID: "imp", Price: 4, DealID: "sponsorship-1", W: 300, H: 250, CrID: "creative-1",
		Ext: json.RawMessage(`{"prebid":{"deal":{"type":1,"cpm":20,"priority":4}}}`),
	}, false)
	auctionTest.adServer.bidResponse.Bids = append(auctionTest.adServer.bidResponse.Bids,
		&adapters.TypedBid{Bid: &openrtb2.Bid{ID: "same-id", ImpID: "imp", Price: 3, W: 300, H: 250, CrID: "creative-2", Ext: json.RawMessage(`{"prebid":{"deal":1}}`)}, BidType: openrtb_ext.BidTypeBanner},
		&adapters.TypedBid{Bid: &openrtb2.Bid{ID: "alternate-seat", ImpID: "imp", Price: 3, W: 300, H: 250, CrID: "creative-3"}, BidType: openrtb_ext.BidTypeBanner, Seat: "groupm"},
		&adapters.TypedBid{Bid: &openrtb2.Bid{ID: "same-id", ImpID: "imp", Price: 3, W: 970, H: 250, CrID: "creative-4"}, BidType: openrtb_ext.BidTypeBanner},
	)
	auctionTest.exchange.bidValidationEnforcement = config.Validations{BannerCreativeMaxSize: config.ValidationEnforce, MaxCreativeWidth: 300, MaxCreativeHeight: 250}
	auctionTest.lifecycle = recordedLifecycle()

	response, _ := auctionTest.hold(t, `{"ap":true,"apb":["appnexus"],"mode":"pre-auction","short_circuit":{"enabled":true}},"alternatebiddercodes":{"enabled":true,"bidders":{"appnexus":{"enabled":true,"allowedbiddercodes":["groupm"]}}}`)

	require.Len(t, response.SeatBid, 1)
	require.Len(t, response.SeatBid[0].Bid, 1)
	assert.Equal(t, 4.0, response.SeatBid[0].Bid[0].Price)
	assert.Equal(t, []analytics.BidResult{
		{BidderRequestID: "appnexus-0", Seat: "appnexus", BidID: "same-id", ImpID: "imp"},
		{BidderRequestID: "appnexus-0", Seat: "appnexus", BidID: "same-id", ImpID: "imp", IsFiltered: true, ReasonCode: 300, ReasonDetail: "adServerShortCircuit"},
		{BidderRequestID: "appnexus-0", Seat: "groupm", BidID: "alternate-seat", ImpID: "imp", IsFiltered: true, ReasonCode: 300, ReasonDetail: "adServerShortCircuit"},
		{BidderRequestID: "appnexus-0", Seat: "appnexus", BidID: "same-id", ImpID: "imp", IsFiltered: true, ReasonCode: 351, ReasonDetail: "creativeSizeNotAllowed"},
	}, auctionTest.lifecycle.Bids)
	assert.Same(t, &auctionTest.lifecycle.Bids[0], auctionTest.lifecycle.BidResultOf(auctionTest.adServer.bidResponse.Bids[1].Bid), "the bids are not linked after the auction")
}

func TestHoldAuctionLifecycleSameBidID(t *testing.T) {
	for _, mode := range []string{openrtb_ext.AdServerModePreAuction, openrtb_ext.AdServerModeParallel} {
		t.Run(mode, func(t *testing.T) {
			auctionTest := newAdServerAuctionTest(t, &openrtb2.Bid{
				ID: "same-id", ImpID: "imp", Price: 4, DealID: "sponsorship-1", W: 300, H: 250, CrID: "creative-1",
				Ext: json.RawMessage(`{"prebid":{"deal":{"type":1,"cpm":20,"priority":4}}}`),
			}, false)
			auctionTest.ssp.bidResponse.Bids[0].Bid.ID = "same-id"
			auctionTest.lifecycle = recordedLifecycle()

			response, _ := auctionTest.hold(t, `{"ap":true,"apb":["appnexus","telaria"],"mode":"`+mode+`","short_circuit":{"enabled":true}}`)

			require.Len(t, response.SeatBid, 1)
			assert.Equal(t, "appnexus", response.SeatBid[0].Seat)
			assert.ElementsMatch(t, []analytics.BidResult{
				{BidderRequestID: "appnexus-0", Seat: "appnexus", BidID: "same-id", ImpID: "imp"},
				{BidderRequestID: "telaria-0", Seat: "telaria", BidID: "same-id", ImpID: "imp", IsFiltered: true, ReasonCode: 300, ReasonDetail: "adServerShortCircuit"},
			}, auctionTest.lifecycle.Bids)
			assert.Len(t, auctionTest.lifecycle.BidderRequestDetails, 2, "each call is recorded once")
		})
	}
}

func TestHoldAuctionLifecycleStoredBidResponses(t *testing.T) {
	auctionTest := newAdServerAuctionTest(t, &openrtb2.Bid{
		ID: "deal-bid", ImpID: "imp", Price: 4, DealID: "sponsorship-1", W: 300, H: 250, CrID: "creative-1",
		Ext: json.RawMessage(`{"prebid":{"deal":{"type":1,"cpm":20,"priority":4}}}`),
	}, false)
	auctionTest.storedBidResponses = stored_responses.ImpBidderStoredResp{"imp": {"telaria": json.RawMessage(`{}`)}}
	auctionTest.lifecycle = recordedLifecycle()

	auctionTest.hold(t, `{"ap":true,"apb":["appnexus"],"mode":"pre-auction","short_circuit":{"enabled":true}}`)

	assert.Equal(t, []analytics.FilteredBidderImpDetail{
		{Bidder: "telaria", ImpID: "imp", Scope: analytics.FilterScopeBidder, ReasonCode: 203, ReasonDetail: "adServerShortCircuit"},
	}, auctionTest.lifecycle.FilteredBidderImpDetails)
}

func TestHoldAuctionLifecycleDerivedFloor(t *testing.T) {
	auctionTest := newAdServerAuctionTest(t, &openrtb2.Bid{
		ID: "deal-bid", ImpID: "imp", Price: 4, DealID: "reservation-1", W: 300, H: 250, CrID: "creative-1",
		Ext: json.RawMessage(`{"prebid":{"deal":{"type":2,"cpm":10,"priority":4}}}`),
	}, false)
	auctionTest.adServer.bidResponse.Bids = append(auctionTest.adServer.bidResponse.Bids,
		&adapters.TypedBid{Bid: &openrtb2.Bid{ID: "below-floor-bid", ImpID: "imp", Price: 0.5, W: 300, H: 250, CrID: "creative-3"}, BidType: openrtb_ext.BidTypeBanner},
	)
	auctionTest.ssp.bidResponse.Bids = append(auctionTest.ssp.bidResponse.Bids,
		&adapters.TypedBid{Bid: &openrtb2.Bid{ID: "ssp-deal-bid", ImpID: "imp", Price: 6, DealID: "ssp-deal", W: 300, H: 250, CrID: "creative-4"}, BidType: openrtb_ext.BidTypeBanner},
		&adapters.TypedBid{Bid: &openrtb2.Bid{ID: "high-bid", ImpID: "imp", Price: 11, W: 300, H: 250, CrID: "creative-5"}, BidType: openrtb_ext.BidTypeBanner},
	)
	auctionTest.enforceDealFloors = true
	auctionTest.lifecycle = recordedLifecycle()

	auctionTest.hold(t, `{"ap":true,"apb":["appnexus"],"mode":"pre-auction","floor":{"enabled":true}}`)

	assert.ElementsMatch(t, []analytics.BidResult{
		{BidderRequestID: "appnexus-0", Seat: "appnexus", BidID: "deal-bid", ImpID: "imp"},
		{BidderRequestID: "appnexus-0", Seat: "appnexus", BidID: "below-floor-bid", ImpID: "imp", IsFiltered: true, ReasonCode: 301, ReasonDetail: "belowFloor"},
		{BidderRequestID: "telaria-0", Seat: "telaria", BidID: "open-bid", ImpID: "imp", IsFiltered: true, ReasonCode: 301, ReasonDetail: "adServerDerivedFloor"},
		{BidderRequestID: "telaria-0", Seat: "telaria", BidID: "ssp-deal-bid", ImpID: "imp", IsFiltered: true, ReasonCode: 304, ReasonDetail: "adServerDerivedFloor"},
		{BidderRequestID: "telaria-0", Seat: "telaria", BidID: "high-bid", ImpID: "imp"},
	}, auctionTest.lifecycle.Bids)
}

func TestHoldAuctionLifecycleRejectedBids(t *testing.T) {
	const brandCategory = `{"ap":true,"apb":["appnexus"]},"targeting":{"includewinners":true,"pricegranularity":{"precision":2,"ranges":[{"min":0,"max":20,"increment":0.1}]},"includebrandcategory":{"primaryadserver":1,"withcategory":true,"translatecategories":false}}`
	tests := []struct {
		description      string
		givenAdServer    string
		givenValidations config.Validations
		givenRejectedBid openrtb2.Bid
		expectedReason   int
		expectedDetail   string
	}{
		{
			description:      "creative size",
			givenAdServer:    `{"ap":true,"apb":["appnexus"]}`,
			givenValidations: config.Validations{BannerCreativeMaxSize: config.ValidationEnforce, MaxCreativeWidth: 300, MaxCreativeHeight: 250},
			givenRejectedBid: openrtb2.Bid{W: 970, H: 250},
			expectedReason:   351,
			expectedDetail:   "creativeSizeNotAllowed",
		},
		{
			description:      "markup not secure",
			givenAdServer:    `{"ap":true,"apb":["appnexus"]}`,
			givenValidations: config.Validations{SecureMarkup: config.ValidationEnforce},
			givenRejectedBid: openrtb2.Bid{AdM: "http://domain.com"},
			expectedReason:   352,
			expectedDetail:   "creativeNotSecure",
		},
		{
			description:      "no category",
			givenAdServer:    brandCategory,
			givenRejectedBid: openrtb2.Bid{},
			expectedReason:   303,
			expectedDetail:   "categoryMapping",
		},
	}
	for _, test := range tests {
		t.Run(test.description, func(t *testing.T) {
			auctionTest := newAdServerAuctionTest(t, &openrtb2.Bid{ID: "ad-server-bid", ImpID: "imp", Price: 4, W: 300, H: 250, CrID: "creative-1", AdM: "https://domain.com", Cat: []string{"IAB1"}}, false)
			returned, rejected := auctionTest.ssp.bidResponse.Bids[0].Bid, test.givenRejectedBid
			returned.AdM, returned.Cat = "https://domain.com", []string{"IAB2"}
			rejected.ID, rejected.ImpID, rejected.Price, rejected.CrID = returned.ID, "imp", 5, "creative-3"
			auctionTest.ssp.bidResponse.Bids = append(auctionTest.ssp.bidResponse.Bids, &adapters.TypedBid{Bid: &rejected, BidType: openrtb_ext.BidTypeBanner})
			auctionTest.exchange.bidValidationEnforcement = test.givenValidations
			auctionTest.lifecycle = recordedLifecycle()

			auctionTest.hold(t, test.givenAdServer)

			require.Len(t, auctionTest.seatNonBid, 1)
			assert.Equal(t, test.expectedReason, auctionTest.seatNonBid[0].NonBid[0].StatusCode)
			assert.ElementsMatch(t, []analytics.BidResult{
				{BidderRequestID: "appnexus-0", Seat: "appnexus", BidID: "ad-server-bid", ImpID: "imp"},
				{BidderRequestID: "telaria-0", Seat: "telaria", BidID: "open-bid", ImpID: "imp"},
				{BidderRequestID: "telaria-0", Seat: "telaria", BidID: "open-bid", ImpID: "imp", IsFiltered: true, ReasonCode: test.expectedReason, ReasonDetail: test.expectedDetail},
			}, auctionTest.lifecycle.Bids)
		})
	}
}

func TestMakeBidLifecycleDSA(t *testing.T) {
	bid := &openrtb2.Bid{ID: "bid", ImpID: "imp"}
	lifecycle := recordedLifecycle()
	lifecycle.RecordBid(bid, analytics.BidResult{BidID: "bid", ImpID: "imp"})
	request := &openrtb_ext.RequestWrapper{BidRequest: &openrtb2.BidRequest{Regs: &openrtb2.Regs{Ext: json.RawMessage(`{"dsa":{"dsarequired":2}}`)}}}
	bidResponseExt := &openrtb_ext.ExtBidResponse{Warnings: map[openrtb_ext.BidderName][]openrtb_ext.ExtBidderMessage{}}

	new(exchange).makeBid([]*entities.PbsOrtbBid{{Bid: bid}}, nil, true, nil, request, bidResponseExt, "appnexus", "", &SeatNonBidBuilder{}, lifecycle)

	assert.Equal(t, []analytics.BidResult{{BidID: "bid", ImpID: "imp", IsFiltered: true, ReasonCode: 300, ReasonDetail: "dsa"}}, lifecycle.Bids)
}

func TestHoldAuctionLifecycleFailedAuction(t *testing.T) {
	auctionTest := newAdServerAuctionTest(t, &openrtb2.Bid{ID: "ad-server-bid", ImpID: "imp", Price: 0.5, W: 300, H: 250, CrID: "creative-1"}, false)
	auctionTest.lifecycle = recordedLifecycle()

	_, err := auctionTest.holdAuction(`{"ap":true,"apb":["appnexus"]},"targeting":{"includewinners":true,"includebrandcategory":{"primaryadserver":9,"withcategory":true}}`)

	assert.EqualError(t, err, "Error in category mapping : Primary ad server 9 not recognized")
	assert.ElementsMatch(t, []analytics.BidResult{
		{BidderRequestID: "appnexus-0", Seat: "appnexus", BidID: "ad-server-bid", ImpID: "imp", IsFiltered: true, ReasonCode: 301, ReasonDetail: "belowFloor"},
		{BidderRequestID: "telaria-0", Seat: "telaria", BidID: "open-bid", ImpID: "imp", IsFiltered: true, ReasonCode: 300, ReasonDetail: "filtered"},
	}, auctionTest.lifecycle.Bids)
	assert.Equal(t, &analytics.AdServerLifecycle{Mode: openrtb_ext.AdServerModeParallel}, auctionTest.lifecycle.AdServer)
}

func TestHoldAuctionLifecycleAdServer(t *testing.T) {
	tests := []struct {
		description                 string
		givenAdServer               string
		givenStoredAuctionResponses stored_responses.ImpsWithBidResponses
		expectedAdServer            *analytics.AdServerLifecycle
		expectedPhases              bool
	}{
		{
			description:   "short-circuit",
			givenAdServer: `{"ap":true,"apb":["appnexus"],"mode":"pre-auction","short_circuit":{"enabled":true}}`,
			expectedAdServer: &analytics.AdServerLifecycle{
				Mode: "pre-auction", ShortCircuited: true, SkippedBidders: []string{"telaria"},
				StrippedDeals: []openrtb_ext.ExtResponseDebugAdServerStrippedDeal{{Seat: "appnexus", ImpID: "imp", BidID: "invalid-deal-bid", Reason: "deal metadata must be a JSON object"}},
			},
			expectedPhases: true,
		},
		{
			description:   "derived floor",
			givenAdServer: `{"ap":true,"apb":["appnexus"],"mode":"pre-auction","floor":{"enabled":true}}`,
			expectedAdServer: &analytics.AdServerLifecycle{
				Mode:          "pre-auction",
				DerivedFloors: map[string]openrtb_ext.ExtResponsePrebidAdServerFloor{"imp": {Floor: 5, Cur: "USD", Bidder: "appnexus"}},
				Floors: map[string]openrtb_ext.ExtResponseDebugAdServerFloor{
					"imp": {Floor: 1, Cur: "USD", Deals: []openrtb_ext.ExtResponseDebugAdServerFloorDeal{{Bidder: "appnexus", DealID: "sponsorship-1", Value: 5}}},
				},
				StrippedDeals: []openrtb_ext.ExtResponseDebugAdServerStrippedDeal{
					{Seat: "appnexus", ImpID: "imp", BidID: "invalid-deal-bid", Reason: "deal metadata must be a JSON object"},
					{Seat: "telaria", ImpID: "imp", BidID: "open-bid", Reason: "bidder telaria is not in request.ext.prebid.as.apb"},
				},
			},
			expectedPhases: true,
		},
		{
			description:   "stored auction response",
			givenAdServer: `{"ap":true,"apb":["appnexus"]}`,
			givenStoredAuctionResponses: stored_responses.ImpsWithBidResponses{
				"imp": json.RawMessage(`[{"seat":"telaria","bid":[{"id":"stored-bid","impid":"imp","price":6,"dealid":"stored-deal","w":300,"h":250,"crid":"creative-4","ext":{"prebid":{"type":"banner","deal":{"type":1}}}}]}]`),
			},
			expectedAdServer: &analytics.AdServerLifecycle{
				Mode:          "parallel",
				StrippedDeals: []openrtb_ext.ExtResponseDebugAdServerStrippedDeal{{Seat: "telaria", ImpID: "imp", BidID: "stored-bid", Reason: "bidder telaria is not in request.ext.prebid.as.apb"}},
			},
		},
		{
			description:   "without ap",
			givenAdServer: `{"apb":["appnexus"]}`,
		},
	}
	for _, test := range tests {
		t.Run(test.description, func(t *testing.T) {
			auctionTest := newAdServerAuctionTest(t, &openrtb2.Bid{
				ID: "deal-bid", ImpID: "imp", Price: 4, DealID: "sponsorship-1", W: 300, H: 250, CrID: "creative-1",
				Ext: json.RawMessage(`{"prebid":{"deal":{"type":1,"cpm":5,"priority":4}}}`),
			}, false)
			auctionTest.adServer.bidResponse.Bids = append(auctionTest.adServer.bidResponse.Bids,
				&adapters.TypedBid{Bid: &openrtb2.Bid{ID: "invalid-deal-bid", ImpID: "imp", Price: 3, W: 300, H: 250, CrID: "creative-3", Ext: json.RawMessage(`{"prebid":{"deal":1}}`)}, BidType: openrtb_ext.BidTypeBanner},
			)
			auctionTest.ssp.bidResponse.Bids[0].Bid.Ext = json.RawMessage(`{"prebid":{"deal":{"type":1}}}`)
			auctionTest.storedAuctionResponses = test.givenStoredAuctionResponses
			auctionTest.lifecycle = recordedLifecycle()
			auctionTest.debugOff = true

			_, ext := auctionTest.hold(t, test.givenAdServer)

			assert.Nil(t, ext.Debug)
			adServer := auctionTest.lifecycle.AdServer
			if adServer != nil {
				assert.Equal(t, test.expectedPhases, adServer.Phases != nil)
				adServer.Phases = nil
			}
			assert.Equal(t, test.expectedAdServer, adServer)
		})
	}
}

func TestGetBidsPreAuctionNoTimeLeft(t *testing.T) {
	imp := openrtb2.Imp{ID: "imp"}
	bidders := &fakeBidders{slow: map[string]bool{"as": true}}
	bidding := adServerAuction{
		adServer:    &openrtb_ext.ExtRequestPrebidAdServer{AllowPriority: true, AllowPriorityBidders: []string{"as"}, Mode: openrtb_ext.AdServerModePreAuction},
		request:     requestWithImps(imp),
		conversions: currency.NewConstantRates(),
		call:        bidders.call,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()

	_, extra, info, _ := bidding.getBids(ctx, bidderRequestsFor(imp, "as", "ssp"))

	require.Len(t, bidders.calls, 1, "the other bidders are not called")
	assert.Equal(t, []string{"as"}, bidders.calls[0].bidders)
	assert.Equal(t, SeatNonBidBuilder{"ssp": {{ImpId: "imp", StatusCode: int(ErrorTimeout)}}}, info.seatNonBidBuilder)
	assert.Equal(t, []openrtb_ext.ExtBidderMessage{{Code: errortypes.TimeoutErrorCode, Message: "context deadline exceeded"}}, extra["ssp"].Errors)
}

func TestGetBidsPreAuctionNoTimeLeftStoredResponses(t *testing.T) {
	imp := openrtb2.Imp{ID: "imp"}
	bidders := &fakeBidders{slow: map[string]bool{"as": true}, bids: map[string][]*entities.PbsOrtbBid{"stored": {openBid("imp", 5)}}}
	bidding := adServerAuction{
		adServer:    &openrtb_ext.ExtRequestPrebidAdServer{AllowPriority: true, AllowPriorityBidders: []string{"as"}, Mode: openrtb_ext.AdServerModePreAuction},
		request:     requestWithImps(imp),
		conversions: currency.NewConstantRates(),
		call:        bidders.call,
		lifecycle:   recordedLifecycle(),
	}
	requests := bidderRequestsFor(imp, "as", "ssp", "stored", "both")
	requests[2].BidRequest.Imp = nil
	requests[2].BidderStoredResponses = map[string]json.RawMessage{"imp": json.RawMessage(`{}`)}
	requests[3].BidderStoredResponses = map[string]json.RawMessage{"imp-2": json.RawMessage(`{}`)}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()

	bids, extra, info, _ := bidding.getBids(ctx, requests)

	timeout := []openrtb_ext.ExtBidderMessage{{Code: errortypes.TimeoutErrorCode, Message: "context deadline exceeded"}}
	require.Len(t, bidders.calls, 2)
	assert.Equal(t, []string{"both", "stored"}, bidders.calls[1].bidders)
	assert.Empty(t, bidders.calls[1].floors, "the bidders get no imp to call for")
	assert.Len(t, bids["stored"].Bids, 1)
	assert.Equal(t, SeatNonBidBuilder{
		"ssp":  {{ImpId: "imp", StatusCode: int(ErrorTimeout)}},
		"both": {{ImpId: "imp", StatusCode: int(ErrorTimeout)}},
	}, info.seatNonBidBuilder)
	assert.Equal(t, []analytics.FilteredBidderImpDetail{
		{Bidder: "ssp", ImpID: "imp", Scope: analytics.FilterScopeBidder, ReasonCode: analytics.ErrorTimeout, ReasonDetail: "adServerNoTime"},
		{Bidder: "both", ImpID: "imp", Scope: analytics.FilterScopeBidder, ReasonCode: analytics.ErrorTimeout, ReasonDetail: "adServerNoTime"},
	}, bidding.lifecycle.FilteredBidderImpDetails)
	assert.Empty(t, extra["stored"].Errors)
	assert.Equal(t, timeout, extra["both"].Errors)
	assert.Equal(t, timeout, extra["ssp"].Errors)
}

func TestGetBidsPreAuctionTMaxOverflow(t *testing.T) {
	imp := openrtb2.Imp{ID: "imp"}
	bidders := &fakeBidders{slow: map[string]bool{"as": true}}
	bidding := adServerAuction{
		adServer:    &openrtb_ext.ExtRequestPrebidAdServer{AllowPriority: true, AllowPriorityBidders: []string{"as"}, Mode: openrtb_ext.AdServerModePreAuction, TMaxMS: ptrutil.ToPtr(int64(math.MaxInt64))},
		request:     requestWithImps(imp),
		conversions: currency.NewConstantRates(),
		call:        bidders.call,
	}
	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	bidding.getBids(ctx, bidderRequestsFor(imp, "as"))

	assert.GreaterOrEqual(t, time.Since(start), 50*time.Millisecond, "the ad server has the time of the request")
}

func TestHoldAuctionDerivedFloor(t *testing.T) {
	test := newAdServerAuctionTest(t, &openrtb2.Bid{
		ID: "deal-bid", ImpID: "imp", Price: 4, DealID: "reservation-1", W: 300, H: 250, CrID: "creative-1",
		Ext: json.RawMessage(`{"prebid":{"deal":{"type":2,"cpm":10,"priority_adjusted_cpm":12.5,"priority":4}}}`),
	}, false)

	response, ext := test.hold(t, `{"ap":true,"apb":["appnexus"],"mode":"pre-auction","floor":{"enabled":true}}`)

	assert.Equal(t, &openrtb_ext.ExtResponsePrebidAdServer{
		Mode:          openrtb_ext.AdServerModePreAuction,
		DerivedFloors: map[string]openrtb_ext.ExtResponsePrebidAdServerFloor{"imp": {Floor: 12.5, Cur: "USD", Bidder: "appnexus"}},
	}, ext.Prebid.AdServer)

	require.NotNil(t, ext.Debug.AdServer.Phases)
	assert.NotNil(t, ext.Debug.AdServer.Phases.BiddersMS)
	assert.Equal(t, map[string]openrtb_ext.ExtResponseDebugAdServerFloor{
		"imp": {Floor: 1, Cur: "USD", Deals: []openrtb_ext.ExtResponseDebugAdServerFloorDeal{{Bidder: "appnexus", DealID: "reservation-1", Value: 12.5}}},
	}, ext.Debug.AdServer.Floors)

	require.NotNil(t, test.ssp.bidRequest, "the SSP is called")
	assert.Equal(t, 12.5, test.ssp.bidRequest.Imp[0].BidFloor, "floor sent to the SSP")

	require.Len(t, response.SeatBid, 1, "the SSP bid of 6 is under the derived floor")
	assert.Equal(t, "appnexus", response.SeatBid[0].Seat)

	var messages []string
	for _, bidderMessages := range ext.Warnings {
		for _, message := range bidderMessages {
			messages = append(messages, message.Message)
		}
	}
	assert.Contains(t, messages, "telaria bid id open-bid rejected - bid price 6.0000 USD is less than bid floor 12.5000 USD for imp imp")
}

func rejectBelow(floor float64, seen *[][]string) floorEnforcer {
	return func(bids map[openrtb_ext.BidderName]*entities.PbsOrtbSeatBid, rateDecision *bool) (map[openrtb_ext.BidderName]*entities.PbsOrtbSeatBid, []error, []*entities.PbsOrtbSeatBid, *bool) {
		var ids []string
		var rejected []*entities.PbsOrtbSeatBid
		for _, seatBid := range bids {
			kept := make([]*entities.PbsOrtbBid, 0, len(seatBid.Bids))
			for _, bid := range seatBid.Bids {
				ids = append(ids, bid.Bid.ID)
				if bid.Bid.Price < floor {
					rejected = append(rejected, &entities.PbsOrtbSeatBid{Seat: seatBid.Seat, Bids: []*entities.PbsOrtbBid{bid}})
				} else {
					kept = append(kept, bid)
				}
			}
			seatBid.Bids = kept
		}
		sort.Strings(ids)
		if rateDecision != nil {
			ids = append(ids, "keeps the rate decision")
		}
		*seen = append(*seen, ids)
		return bids, nil, rejected, ptrutil.ToPtr(true)
	}
}

func TestGetBidsShortCircuitFloorRejection(t *testing.T) {
	for _, mode := range []string{openrtb_ext.AdServerModePreAuction, openrtb_ext.AdServerModeParallel} {
		t.Run(mode, func(t *testing.T) {
			imp := openrtb2.Imp{ID: "imp", BidFloor: 5}
			sponsorshipBid := dealBid("imp", 4, testDeal{dealType: sponsorship, priority: 4, cpm: 20})
			bidders := &fakeBidders{bids: map[string][]*entities.PbsOrtbBid{"as": {sponsorshipBid}, "ssp": {openBid("imp", 6)}}}
			var enforced [][]string
			bidding := adServerAuction{
				adServer: &openrtb_ext.ExtRequestPrebidAdServer{
					AllowPriority: true, AllowPriorityBidders: []string{"as"}, Mode: mode,
					ShortCircuit: &openrtb_ext.ExtRequestPrebidAdServerShortCircuit{Enabled: true},
				},
				request:     requestWithImps(imp),
				conversions: currency.NewConstantRates(),
				enforce:     rejectBelow(5, &enforced),
				call:        bidders.call,
			}

			bids, _, _, outcome := bidding.getBids(context.Background(), bidderRequestsFor(imp, "as", "ssp"))

			assert.False(t, outcome.summary.ShortCircuited, "a sponsorship under the floor must not end the auction")
			assert.Empty(t, outcome.skipped)
			assert.Len(t, bids["ssp"].Bids, 1, "the other bidder was called and its bid is kept")
			assert.Empty(t, bids["as"].Bids)
			assert.Equal(t, [][]string{{"imp-deal"}}, enforced, "only the ad server bids are enforced at this point")
			require.Len(t, outcome.floorPass.rejected, 1)
			assert.Same(t, sponsorshipBid, outcome.floorPass.rejected[0].Bids[0])
		})
	}
}

func TestEnforceOtherFloors(t *testing.T) {
	t.Run("without an ad server phase all bids are enforced once", func(t *testing.T) {
		var enforced [][]string
		bids := seatBidsOf(map[string][]*entities.PbsOrtbBid{"as": {dealBid("imp", 4, testDeal{dealType: reservation, priority: 4, cpm: 10})}, "ssp": {openBid("imp", 6)}})

		for _, outcome := range []*adServerOutcome{nil, {summary: &openrtb_ext.ExtResponsePrebidAdServer{}}} {
			enforced = nil
			_, _, rejected := outcome.enforceOtherFloors(rejectBelow(1, &enforced), bids)
			assert.Equal(t, [][]string{{"imp-deal", "imp-open"}}, enforced)
			assert.Empty(t, rejected)
		}
	})

	t.Run("ad server bids are not judged by the derived floor", func(t *testing.T) {
		deal := dealBid("imp", 4, testDeal{dealType: reservation, priority: 4, cpm: 10, pac: 12.5})
		sameSeat := &entities.PbsOrtbBid{Bid: &openrtb2.Bid{ID: "same-seat", ImpID: "imp", Price: 6}}
		low := openBid("imp", 6)
		high := &entities.PbsOrtbBid{Bid: &openrtb2.Bid{ID: "high", ImpID: "imp", Price: 13}}
		earlier := &entities.PbsOrtbSeatBid{Seat: "as", Bids: []*entities.PbsOrtbBid{openBid("imp", 0.5)}}
		outcome := &adServerOutcome{
			summary: &openrtb_ext.ExtResponsePrebidAdServer{},
			floorPass: &adServerFloorPass{
				passed:   map[*entities.PbsOrtbBid]struct{}{deal: {}},
				rejected: []*entities.PbsOrtbSeatBid{earlier},
			},
		}
		bids := seatBidsOf(map[string][]*entities.PbsOrtbBid{"as": {deal, sameSeat}, "ssp": {low, high}})

		var enforced [][]string
		result, _, rejected := outcome.enforceOtherFloors(rejectBelow(12.5, &enforced), bids)

		assert.Equal(t, [][]string{{"high", "imp-open", "same-seat"}}, enforced, "the deal is not enforced again")
		assert.Equal(t, []*entities.PbsOrtbBid{deal}, result["as"].Bids)
		assert.Equal(t, []*entities.PbsOrtbBid{high}, result["ssp"].Bids)
		require.Len(t, rejected, 3, "rejections of both passes are reported")
		assert.Same(t, earlier, rejected[0])
	})
}

func TestBelowDerivedFloor(t *testing.T) {
	seatBid := func(impID string, price float64, cur string) *entities.PbsOrtbSeatBid {
		return &entities.PbsOrtbSeatBid{Currency: cur, Bids: []*entities.PbsOrtbBid{openBid(impID, price)}}
	}
	adServerBid := seatBid("imp", 6, "USD")
	outcome := &adServerOutcome{
		summary:   &openrtb_ext.ExtResponsePrebidAdServer{DerivedFloors: map[string]openrtb_ext.ExtResponsePrebidAdServerFloor{"imp": {Floor: 12.5, Cur: "USD"}}},
		floors:    map[string]openrtb_ext.ExtResponseDebugAdServerFloor{"imp": {Floor: 1, Cur: "USD"}},
		floorPass: &adServerFloorPass{rejected: []*entities.PbsOrtbSeatBid{adServerBid}},
	}
	conversions := currency.NewRates(map[string]map[string]float64{"EUR": {"USD": 2}})

	assert.True(t, outcome.belowDerivedFloor(seatBid("imp", 6, "USD"), conversions))
	assert.True(t, outcome.belowDerivedFloor(seatBid("imp", 0.995, "USD"), conversions), "floor enforcement accepts this price for a floor of 1")
	assert.True(t, outcome.belowDerivedFloor(seatBid("imp", 0.6, "EUR"), conversions), "1.2 USD")
	assert.False(t, outcome.belowDerivedFloor(seatBid("imp", 0.5, "USD"), conversions), "below the original floor too")
	assert.False(t, outcome.belowDerivedFloor(seatBid("imp", 0.4, "EUR"), conversions), "0.8 USD")
	assert.False(t, outcome.belowDerivedFloor(adServerBid, conversions), "rejected before the floor was derived")
	assert.False(t, outcome.belowDerivedFloor(seatBid("imp-2", 6, "USD"), conversions), "the imp has no derived floor")
	outcome = nil
	assert.False(t, outcome.belowDerivedFloor(seatBid("imp", 6, "USD"), conversions), "without ap")
}

func TestDeriveFloorsFloorRuleValue(t *testing.T) {
	imp := openrtb2.Imp{ID: "imp", BidFloor: 1, BidFloorCur: "USD", Ext: json.RawMessage(`{"prebid":{"floors":{"floorrule":"*|*","floorrulevalue":1,"floorvalue":1}}}`)}
	bidders := &fakeBidders{bids: map[string][]*entities.PbsOrtbBid{"as": {dealBid("imp", 4, testDeal{dealType: reservation, priority: 4, cpm: 10, pac: 12.5})}}}
	request := requestWithImps(imp)
	bidding := adServerAuction{
		adServer:    &openrtb_ext.ExtRequestPrebidAdServer{AllowPriority: true, AllowPriorityBidders: []string{"as"}, Mode: openrtb_ext.AdServerModePreAuction, Floor: &openrtb_ext.ExtRequestPrebidAdServerFloor{Enabled: true}},
		request:     request,
		conversions: currency.NewConstantRates(),
		call:        bidders.call,
	}

	bidding.getBids(context.Background(), bidderRequestsFor(imp, "as", "ssp"))

	impExt, err := request.GetImp()[0].GetImpExt()
	require.NoError(t, err)
	floors := impExt.GetPrebid().Floors
	assert.Equal(t, 12.5, floors.FloorValue, "floor enforcement reports this value for the rejected bids")
	assert.Empty(t, floors.FloorRule, "the matched rule is not the source of the floor any more")
	assert.Zero(t, floors.FloorRuleValue)
	assert.JSONEq(t, `{"prebid":{"floors":{"floorvalue":12.5}}}`, string(request.Imp[0].Ext), "the raw ext of the imp follows")
}

func TestDoRequestImplCancelledContext(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := server.URL
	server.Close()
	bidder := BidderAdapter{me: &metricsConfig.NilMetricsEngine{}, Client: http.DefaultClient}
	bidder.config.ThrottleConfig.enabled = true
	bidder.config.ThrottleConfig.bulkValue = 0.9
	bidder.config.ThrottleConfig.deltaValue = 0.1
	request := &adapters.RequestData{Method: "POST", Uri: url, Body: []byte(`{}`)}
	logger := func(msg string, args ...any) {}

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	bidder.doRequestImpl(cancelled, request, logger, time.Now(), nil)
	assert.Zero(t, bidder.getHealth(), "a call PBS cancelled does not make the bidder unhealthy")

	bidder.doRequestImpl(context.Background(), request, logger, time.Now(), nil)
	assert.NotZero(t, bidder.getHealth(), "a failed call does")
}

func TestBidRankerOffsetCase(t *testing.T) {
	ranker := newBidRanker(&openrtb_ext.ExtRequestPrebidAdServer{
		AllowPriority:        true,
		AllowPriorityBidders: []string{"as"},
		PriorityOffsets:      map[string]int{"AS": 5, "As": 3, "as": -2},
	}, false)
	bid := dealBid("imp", 4, testDeal{dealType: reservation, priority: 6, cpm: 10})

	assert.Equal(t, 4, ranker.priority(bid, "as"), "the exact key wins")
	assert.Equal(t, 11, ranker.priority(bid, "aS"), "without an exact key the first in alphabetical order wins")
	assert.Equal(t, 6, ranker.priority(bid, "other"))
}

func TestDeriveFloorsConversionError(t *testing.T) {
	imp := openrtb2.Imp{ID: "imp", BidFloor: 1, BidFloorCur: "EUR"}
	bidders := &fakeBidders{bids: map[string][]*entities.PbsOrtbBid{"as": {dealBid("imp", 4, testDeal{dealType: reservation, priority: 4, cpm: 10})}}}
	request := requestWithImps(imp)
	bidding := adServerAuction{
		adServer:    &openrtb_ext.ExtRequestPrebidAdServer{AllowPriority: true, AllowPriorityBidders: []string{"as"}, Mode: openrtb_ext.AdServerModePreAuction, Floor: &openrtb_ext.ExtRequestPrebidAdServerFloor{Enabled: true}},
		request:     request,
		conversions: currency.NewRates(map[string]map[string]float64{}),
		call:        bidders.call,
	}

	_, _, _, outcome := bidding.getBids(context.Background(), bidderRequestsFor(imp, "as", "ssp"))

	assert.Nil(t, outcome.summary.DerivedFloors)
	assert.Equal(t, 1.0, request.Imp[0].BidFloor)
	require.Len(t, outcome.errs, 1)
	assert.Contains(t, outcome.errs[0].Error(), "no floor from the deal of bidder as for impression id imp")
	assert.IsType(t, &errortypes.Warning{}, outcome.errs[0])
}

func TestHoldAuctionDebugLog(t *testing.T) {
	e := new(exchange)
	e.cache = &wellBehavedCache{}
	e.me = &metricsConfig.NilMetricsEngine{}
	e.bidIDGenerator = &fakeBidIDGenerator{}
	e.currencyConverter = currency.NewRateConverter(&http.Client{}, time.Duration(1), "", time.Duration(0))
	e.gdprPermsBuilder = fakePermissionsBuilder{permissions: &permissionsMock{allowAllBidders: true}}.Builder

	bidRequest := &openrtb2.BidRequest{
		ID:  "request-id",
		Imp: []openrtb2.Imp{{ID: "imp1", Banner: &openrtb2.Banner{Format: []openrtb2.Format{{W: 300, H: 250}}}}},
		Ext: json.RawMessage(`{"prebid":{"as":{"ap":true,"apb":["appnexus"]},"targeting":{"pricegranularity":{"precision":2,"ranges":[{"min":0,"max":20,"increment":0.1}]},"includewinners":true,"includebidderkeys":false}}}`),
	}
	auctionRequest := &AuctionRequest{
		BidRequestWrapper: &openrtb_ext.RequestWrapper{BidRequest: bidRequest},
		Account:           config.Account{DebugAllow: true},
		UserSyncs:         &emptyUsersync{},
		StoredAuctionResponses: map[string]json.RawMessage{"imp1": json.RawMessage(
			`[{"seat":"appnexus","bid":[{"id":"bid1","price":3,"dealid":"deal1","ext":{"prebid":{"type":"banner","deal":{"type":1,"cpm":5}}}}]}]`)},
		HookExecutor: &hookexecution.EmptyHookExecutor{},
		TCF2Config:   gdpr.NewTCF2Config(config.TCF2{}, config.AccountGDPR{}),
	}
	debugLog := &DebugLog{DebugEnabledOrOverridden: true}

	_, err := e.HoldAuction(context.Background(), auctionRequest, debugLog)

	require.NoError(t, err)
	assert.Contains(t, debugLog.Data.Response, `"as":{"mode":"parallel","short_circuited":false}`)
}

func TestGetBidsEnforceRateDecision(t *testing.T) {
	tests := []struct {
		description   string
		givenImpFloor float64
		expected      [][]string
	}{
		{
			description:   "the first pass drew the rate",
			givenImpFloor: 1,
			expected:      [][]string{{"imp-deal"}, {"imp-open", "keeps the rate decision"}},
		},
		{
			description:   "the first pass drew no rate, so the second pass draws it",
			givenImpFloor: 0,
			expected:      [][]string{{"imp-deal"}, {"imp-open"}},
		},
	}
	for _, test := range tests {
		t.Run(test.description, func(t *testing.T) {
			imp := openrtb2.Imp{ID: "imp", BidFloor: test.givenImpFloor}
			bidders := &fakeBidders{bids: map[string][]*entities.PbsOrtbBid{
				"as":  {dealBid("imp", 4, testDeal{dealType: reservation, priority: 4, cpm: 10, pac: 12.5})},
				"ssp": {openBid("imp", 6)},
			}}
			var enforced [][]string
			reject := rejectBelow(0, &enforced)
			enforce := func(bids map[openrtb_ext.BidderName]*entities.PbsOrtbSeatBid, rateDecision *bool) (map[openrtb_ext.BidderName]*entities.PbsOrtbSeatBid, []error, []*entities.PbsOrtbSeatBid, *bool) {
				bids, errs, rejected, rateDecision := reject(bids, rateDecision)
				if test.givenImpFloor == 0 {
					rateDecision = nil
				}
				return bids, errs, rejected, rateDecision
			}
			bidding := adServerAuction{
				adServer:    &openrtb_ext.ExtRequestPrebidAdServer{AllowPriority: true, AllowPriorityBidders: []string{"as"}, Mode: openrtb_ext.AdServerModePreAuction, Floor: &openrtb_ext.ExtRequestPrebidAdServerFloor{Enabled: true}},
				request:     requestWithImps(imp),
				conversions: currency.NewConstantRates(),
				enforce:     enforce,
				call:        bidders.call,
			}

			bids, _, _, outcome := bidding.getBids(context.Background(), bidderRequestsFor(imp, "as", "ssp"))
			outcome.enforceOtherFloors(enforce, bids)

			assert.Equal(t, test.expected, enforced)
		})
	}
}

func TestCallInBackgroundPanic(t *testing.T) {
	imp := openrtb2.Imp{ID: "imp"}
	low := dealBid("imp", 4, testDeal{dealType: reservation, priority: 8, cpm: 10})
	bidders := &fakeBidders{bids: map[string][]*entities.PbsOrtbBid{"as": {low}}}
	bidding := adServerAuction{
		adServer: &openrtb_ext.ExtRequestPrebidAdServer{
			AllowPriority: true, AllowPriorityBidders: []string{"as"},
			ShortCircuit: &openrtb_ext.ExtRequestPrebidAdServerShortCircuit{Enabled: true, MaxPriority: ptrutil.ToPtr(4)},
		},
		request:     requestWithImps(imp),
		conversions: currency.NewConstantRates(),
		call: func(ctx context.Context, requests []BidderRequest, tmaxAdjustments *TmaxAdjustmentsPreprocessed) (map[openrtb_ext.BidderName]*entities.PbsOrtbSeatBid, map[openrtb_ext.BidderName]*seatResponseExtra, extraAuctionResponseInfo) {
			if requests[0].BidderName == "ssp" {
				panic("the call of the other bidders fails")
			}
			return bidders.call(ctx, requests, tmaxAdjustments)
		},
	}

	bids, _, _, outcome := bidding.getBids(context.Background(), bidderRequestsFor(imp, "as", "ssp"))

	assert.Equal(t, []*entities.PbsOrtbBid{low}, bids["as"].Bids, "the ad server bids are kept")
	assert.False(t, outcome.summary.ShortCircuited)
}

func TestValidateAndUpdateMultiBidDealPriority(t *testing.T) {
	deal := dealBid("imp", 2, testDeal{dealType: nonReservation, priority: 8})
	open := openBid("imp", 6)
	seatBids := map[openrtb_ext.BidderName]*entities.PbsOrtbSeatBid{"as": {Bids: []*entities.PbsOrtbBid{open, deal}}}
	ranker := newBidRanker(&openrtb_ext.ExtRequestPrebidAdServer{AllowPriority: true, AllowPriorityBidders: []string{"as"}}, false)

	auc := newAuction(seatBids, 1, ranker)
	auc.validateAndUpdateMultiBid(seatBids, ranker, 1)

	assert.Equal(t, []*entities.PbsOrtbBid{deal}, auc.allBidsByBidder["imp"]["as"], "with a limit of one bid the deal stays")
	assert.Equal(t, []*entities.PbsOrtbBid{deal}, seatBids["as"].Bids)
}
