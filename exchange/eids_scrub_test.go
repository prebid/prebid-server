package exchange

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/prebid/openrtb/v20/openrtb2"
	"github.com/prebid/prebid-server/v4/config"
	"github.com/prebid/prebid-server/v4/gdpr"
	"github.com/prebid/prebid-server/v4/metrics"
	"github.com/prebid/prebid-server/v4/openrtb_ext"
	"github.com/prebid/prebid-server/v4/util/jsonutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
)

// Without bidder info the request is downgraded to OpenRTB 2.5, which moves user.eids into
// user.ext.eids. These tests check both outgoing locations for every privacy policy that scrubs EIDs.
func TestCleanOpenRTBRequestsScrubsAllEIDLocations(t *testing.T) {
	one := int8(1)

	testCases := []struct {
		description string
		regs        *openrtb2.Regs
		lmt         *int8
		privacy     config.Privacy
	}{
		{
			description: "CCPA opt out",
			regs:        &openrtb2.Regs{USPrivacy: "1-Y-"},
			privacy:     config.Privacy{CCPA: config.CCPA{Enforce: true}},
		},
		{
			description: "LMT",
			lmt:         &one,
			privacy:     config.Privacy{LMT: config.LMT{Enforce: true}},
		},
		{
			description: "COPPA",
			regs:        &openrtb2.Regs{COPPA: 1},
		},
	}

	for _, test := range testCases {
		t.Run(test.description, func(t *testing.T) {
			req := newBidRequest()
			req.Regs = test.regs
			req.Device.Lmt = test.lmt

			auctionReq := AuctionRequest{
				BidRequestWrapper: &openrtb_ext.RequestWrapper{BidRequest: req},
				UserSyncs:         &emptyUsersync{},
				TCF2Config:        gdpr.NewTCF2Config(config.TCF2{}, config.AccountGDPR{}),
			}

			metricsMock := metrics.MetricsEngineMock{}
			metricsMock.Mock.On("RecordAdapterBuyerUIDScrubbed", mock.Anything).Return()

			splitter := &requestSplitter{
				bidderToSyncerKey: map[string]string{},
				me:                &metricsMock,
				privacyConfig:     test.privacy,
				gdprPermsBuilder: fakePermissionsBuilder{
					permissions: &permissionsMock{allowAllBidders: true, passGeo: true, passID: true},
				}.Builder,
				bidderInfo: config.BidderInfos{},
			}

			results, _, errs := splitter.cleanOpenRTBRequests(context.Background(), auctionReq, nil, map[string]float64{})
			assert.Empty(t, errs)
			if assert.NotEmpty(t, results) {
				r := results[0].BidRequest
				assert.Empty(t, r.User.BuyerUID)
				assert.Empty(t, r.User.EIDs)
				var userExt map[string]json.RawMessage
				assert.NoError(t, jsonutil.Unmarshal(r.User.Ext, &userExt))
				assert.NotContains(t, userExt, "eids")
			}
		})
	}
}
