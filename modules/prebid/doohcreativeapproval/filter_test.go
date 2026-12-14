package doohcreativeapproval

import (
	"context"
	"testing"

	"github.com/prebid/prebid-server/v4/exchange/entities"
	"github.com/prebid/prebid-server/v4/hooks/hookstage"
	"github.com/prebid/prebid-server/v4/openrtb_ext"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFilterResponsesByApproval(t *testing.T) {
	module := newTestModule(&fakeApprovalProvider{}, nil)
	cfg := module.cfg
	cfg.ExemptBidders = map[string]struct{}{"house": {}}
	accountID := "acct"
	for crid, status := range map[string]approvalStatus{"approved": approvalStatusApproved, "rejected": approvalStatusRejected, "pending": approvalStatusPending} {
		require.NoError(t, module.cache.set(cfg.cachePrefix+creativeApprovalID(accountID, "appnexus", crid), status, 60))
	}

	approvedBid := testBid("approved")
	exemptBid := testBid("")
	responses := map[openrtb_ext.BidderName]*entities.PbsOrtbSeatBid{
		"appnexus": {Bids: []*entities.PbsOrtbBid{approvedBid, testBid("rejected"), testBid("pending"), testBid("unknown"), testBid("unknown"), testBid("approved")}},
		"rubicon":  {Bids: []*entities.PbsOrtbBid{testBid("approved")}},
		"House":    {Bids: []*entities.PbsOrtbBid{exemptBid}},
	}

	filter, refreshes, warnings := module.planApprovalFilter(cfg, accountID, responses)
	assert.Empty(t, warnings)
	require.Len(t, refreshes, 2)
	assert.ElementsMatch(t, []string{creativeApprovalID(accountID, "appnexus", "unknown"), creativeApprovalID(accountID, "rubicon", "approved")},
		[]string{refreshes[0].Creative.CreativeApprovalID, refreshes[1].Creative.CreativeApprovalID})
	assert.Len(t, responses["appnexus"].Bids, 6, "only the mutation may change the auction")

	// An earlier mutation removed one approved bid. Applying ours must not restore it.
	responses["appnexus"].Bids = responses["appnexus"].Bids[:5]
	_, err := filter.apply(hookstage.AllProcessedBidResponsesPayload{Responses: responses})
	require.NoError(t, err)
	require.Contains(t, responses, openrtb_ext.BidderName("appnexus"))
	assert.Equal(t, []*entities.PbsOrtbBid{approvedBid}, responses["appnexus"].Bids)
	assert.NotContains(t, responses, openrtb_ext.BidderName("rubicon"))
	assert.Equal(t, []*entities.PbsOrtbBid{exemptBid}, responses["House"].Bids)
}

func TestMissingCreativeIDsAreFilteredWithWarning(t *testing.T) {
	provider := &fakeApprovalProvider{}
	module := newTestModule(provider, nil)
	payload := hookstage.AllProcessedBidResponsesPayload{Responses: testResponses("appnexus", testBid(""), testBid("  "), nil, &entities.PbsOrtbBid{})}
	result, err := module.HandleAllProcessedBidResponsesHook(context.Background(), hookstage.ModuleInvocationContext{ModuleContext: testActiveModuleContext(module.cfg)}, payload)

	require.NoError(t, err)
	require.Len(t, result.Warnings, 1)
	assert.Contains(t, result.Warnings[0], "removed 4 bid(s) with missing bid.crid")
	assert.Len(t, payload.Responses["appnexus"].Bids, 4)
	assert.Empty(t, applyAllProcessedMutations(payload, result).Responses)
	assert.Zero(t, provider.callCount())
}

func TestApprovalFilterPreservesOtherSeatData(t *testing.T) {
	responses := testResponses("appnexus", testBid("rejected"))
	responses["appnexus"].FledgeAuctionConfigs = []*openrtb_ext.FledgeAuctionConfig{{}}
	filter := approvalFilter{"appnexus": {"rejected": false}, "already-removed": {}}
	_, err := filter.apply(hookstage.AllProcessedBidResponsesPayload{Responses: responses})
	require.NoError(t, err)
	require.Len(t, responses, 1)
	assert.Empty(t, responses["appnexus"].Bids)
	assert.Len(t, responses["appnexus"].FledgeAuctionConfigs, 1)
}
