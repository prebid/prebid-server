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

// Uses the real permissions builder (not a mock) to verify that a request without an explicit GDPR
// signal from an EEA geo is scrubbed when the host default is "0". The endpoint passes the geo-derived
// signal (SignalYes) down, see endpoints/openrtb2 processGDPR.
func TestCleanOpenRTBRequestsGDPRGeoDerivedSignalHostDefaultZero(t *testing.T) {
	hostGDPR := config.GDPR{Enabled: true, DefaultValue: "0", HostVendorID: 1}

	req := newBidRequest()
	req.Device.Geo = &openrtb2.Geo{Country: "DEU"}
	req.User.Geo = &openrtb2.Geo{Country: "DEU"}
	req.User.Consent = ""

	wrapper := &openrtb_ext.RequestWrapper{BidRequest: req}
	accountConfig := config.Account{}
	auctionReq := AuctionRequest{
		BidRequestWrapper: wrapper,
		UserSyncs:         &emptyUsersync{},
		Account:           accountConfig,
		TCF2Config:        gdpr.NewTCF2Config(config.TCF2{}, accountConfig.GDPR),
		GDPRSignal:        gdpr.SignalYes,
		GDPREnforced:      true,
	}

	metricsMock := metrics.MetricsEngineMock{}
	metricsMock.Mock.On("RecordAdapterBuyerUIDScrubbed", mock.Anything).Return()

	splitter := &requestSplitter{
		bidderToSyncerKey: map[string]string{},
		me:                &metricsMock,
		privacyConfig:     config.Privacy{GDPR: hostGDPR},
		gdprPermsBuilder:  gdpr.NewPermissionsBuilder(hostGDPR, nil, nil, nil, &metrics.MetricsEngineMock{}),
		bidderInfo:        config.BidderInfos{},
	}

	results, labels, errs := splitter.cleanOpenRTBRequests(context.Background(), auctionReq, nil, map[string]float64{})
	assert.Empty(t, errs)
	assert.True(t, labels.GDPREnforced)
	if assert.NotEmpty(t, results) {
		r := results[0].BidRequest
		assert.Empty(t, r.User.BuyerUID)
		assert.Empty(t, r.User.ID)
		assert.Empty(t, r.Device.IFA)
		// Without bidder info the request is downgraded to OpenRTB 2.5, which moves user.eids into
		// user.ext.eids. Check both outgoing locations so the downgrade cannot hide leftover EIDs.
		assert.Empty(t, r.User.EIDs)
		var userExt map[string]json.RawMessage
		assert.NoError(t, jsonutil.Unmarshal(r.User.Ext, &userExt))
		assert.NotContains(t, userExt, "eids")
	}
}
