package metron

import (
	"encoding/json"
	"testing"

	"github.com/prebid/openrtb/v20/openrtb2"
	"github.com/prebid/prebid-server/v4/adapters"
	"github.com/prebid/prebid-server/v4/adapters/adapterstest"
	"github.com/prebid/prebid-server/v4/config"
	"github.com/prebid/prebid-server/v4/openrtb_ext"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestJsonSamples(t *testing.T) {
	bidder, buildErr := Builder(openrtb_ext.BidderMetron, config.Adapter{
		Endpoint: "https://bid.mtrnx.com/v1/request",
	}, config.Server{ExternalUrl: "http://hosturl.com", GvlID: 1464, DataCenter: "2"})
	if buildErr != nil {
		t.Fatalf("Builder returned unexpected error %v", buildErr)
	}

	adapterstest.RunJSONBidderTest(t, "metrontest", bidder)
}

func TestBuilderRequiresEndpoint(t *testing.T) {
	_, err := Builder(openrtb_ext.BidderMetron, config.Adapter{Endpoint: "  "}, config.Server{})
	require.EqualError(t, err, "metron: endpoint is required")
}

func TestMakeRequestsEdges(t *testing.T) {
	bidder := newTestBidder(t)

	t.Run("no impressions", func(t *testing.T) {
		reqs, errs := bidder.MakeRequests(nil, nil)
		require.Nil(t, reqs)
		require.EqualError(t, errs[0], "metron: request has no impressions")
	})

	t.Run("requires site or app", func(t *testing.T) {
		reqs, errs := bidder.MakeRequests(&openrtb2.BidRequest{
			ID:  "a",
			Imp: []openrtb2.Imp{bidderImp("imp-1", "placement-1", "site-1")},
		}, nil)
		require.Nil(t, reqs)
		require.EqualError(t, errs[0], "metron: request requires a site or app object")
	})

	t.Run("bad ext and site mismatch", func(t *testing.T) {
		reqs, errs := bidder.MakeRequests(&openrtb2.BidRequest{
			ID: "a",
			Site: &openrtb2.Site{
				Domain: "example.com",
			},
			Imp: []openrtb2.Imp{
				{ID: "bad", Ext: []byte(`{`)},
				{ID: "bad-bidder", Ext: []byte(`{"bidder":[]}`)},
				bidderImp("ok", "p", "site-1"),
				bidderImp("other-site", "p2", "site-2"),
			},
			Ext: []byte(`{"metron":[]}`),
		}, nil)
		require.Nil(t, reqs)
		require.GreaterOrEqual(t, len(errs), 3)
		assert.Contains(t, errs[0].Error(), "failed to parse ext")
		assert.Contains(t, errs[1].Error(), "failed to parse bidder params")
		assert.Contains(t, errs[2].Error(), "siteId mismatch")
	})

	t.Run("keeps an existing ext.metron field and page site", func(t *testing.T) {
		reqs, errs := bidder.MakeRequests(&openrtb2.BidRequest{
			ID: "a",
			Site: &openrtb2.Site{
				ID:     "page-site",
				Domain: "example.com",
			},
			User: &openrtb2.User{BuyerUID: "uid-1"},
			Ext:  []byte(`{"prebid":{"debug":1},"metron":{"trace":true}}`),
			Imp:  []openrtb2.Imp{bidderImp("imp-1", " placement-1 ", " site-1 ")},
		}, nil)
		require.Empty(t, errs)
		require.Len(t, reqs, 1)
		assert.Contains(t, string(reqs[0].Body), `"entry":"s2s"`)
		assert.Contains(t, string(reqs[0].Body), `"trace":true`)
		assert.Contains(t, string(reqs[0].Body), `"siteId":"site-1"`)
		assert.Contains(t, string(reqs[0].Body), `"tagid":"placement-1"`)
		assert.Contains(t, string(reqs[0].Body), `"placementId":"placement-1"`)
		assert.NotContains(t, string(reqs[0].Body), `"bidder"`)
		assert.NotContains(t, string(reqs[0].Body), `"prebid"`)
		assert.Contains(t, string(reqs[0].Body), `"buyeruid":"uid-1"`)
		assert.Contains(t, string(reqs[0].Body), `"id":"page-site"`)
		assert.Equal(t, "https://bid.mtrnx.com/v1/request", reqs[0].Uri)
	})

	t.Run("uses imp.ext.placementId when bidder placementId is omitted", func(t *testing.T) {
		reqs, errs := bidder.MakeRequests(&openrtb2.BidRequest{
			ID:   "a",
			Site: &openrtb2.Site{Domain: "example.com"},
			Imp: []openrtb2.Imp{{
				ID:     "imp-1",
				Banner: &openrtb2.Banner{Format: []openrtb2.Format{{W: 300, H: 250}}},
				Ext:    []byte(`{"placementId":"ext-placement","bidder":{"siteId":"site-1"}}`),
			}},
		}, nil)
		require.Empty(t, errs)
		require.Len(t, reqs, 1)
		var sent openrtb2.BidRequest
		require.NoError(t, json.Unmarshal(reqs[0].Body, &sent))
		assert.Equal(t, "ext-placement", sent.Imp[0].TagID)
		assert.Contains(t, string(sent.Imp[0].Ext), `"placementId":"ext-placement"`)
	})

	t.Run("requires placementId or tagid", func(t *testing.T) {
		reqs, errs := bidder.MakeRequests(&openrtb2.BidRequest{
			ID:   "a",
			Site: &openrtb2.Site{Domain: "example.com"},
			Imp: []openrtb2.Imp{{
				ID:     "imp-1",
				Banner: &openrtb2.Banner{Format: []openrtb2.Format{{W: 300, H: 250}}},
				Ext:    []byte(`{"bidder":{"siteId":"site-1"}}`),
			}},
		}, nil)
		require.Nil(t, reqs)
		require.EqualError(t, errs[0], `metron: imp "imp-1" requires placementId or tagid`)
	})

	t.Run("rejects invalid request ext", func(t *testing.T) {
		reqs, errs := bidder.MakeRequests(&openrtb2.BidRequest{
			ID:   "a",
			Site: &openrtb2.Site{Domain: "example.com"},
			Imp:  []openrtb2.Imp{bidderImp("imp-1", "placement-1", "site-1")},
			Ext:  []byte(`[]`),
		}, nil)
		require.Nil(t, reqs)
		require.Contains(t, errs[0].Error(), "failed to stamp ext.metron")
	})

	t.Run("uses tagid when placementId is omitted", func(t *testing.T) {
		reqs, errs := bidder.MakeRequests(&openrtb2.BidRequest{
			ID:   "a",
			Site: &openrtb2.Site{Domain: "example.com"},
			Imp: []openrtb2.Imp{{
				ID:     "imp-1",
				TagID:  "tag-9",
				Banner: &openrtb2.Banner{Format: []openrtb2.Format{{W: 300, H: 250}}},
				Ext:    []byte(`{"bidder":{"siteId":"site-1"}}`),
			}},
		}, nil)
		require.Empty(t, errs)
		require.Len(t, reqs, 1)
		var sent openrtb2.BidRequest
		require.NoError(t, json.Unmarshal(reqs[0].Body, &sent))
		assert.Equal(t, "tag-9", sent.Imp[0].TagID)
		assert.Contains(t, string(sent.Imp[0].Ext), `"placementId":"tag-9"`)
	})
}

func TestMakeBidsEdges(t *testing.T) {
	bidder := newTestBidder(t)
	request := &openrtb2.BidRequest{Imp: []openrtb2.Imp{{
		ID:     "imp-1",
		Banner: &openrtb2.Banner{Format: []openrtb2.Format{{W: 300, H: 250}}},
	}}}

	t.Run("skips empty and rejects the rest", func(t *testing.T) {
		resp, errs := bidder.MakeBids(request, nil, &adapters.ResponseData{
			StatusCode: 200,
			Body: []byte(`{"cur":"USD","seatbid":[{"seat":"appnexus","bid":[
				{"impid":"imp-1","price":0},
				{"price":1},
				{"impid":"imp-1","price":1,"mtype":99},
				{"impid":"imp-1","price":1,"mtype":2,"adm":"<VAST></VAST>","crid":"cr-video","nurl":"https://bid.mtrnx.com/nurl","burl":"https://bid.mtrnx.com/burl"},
				{"impid":"imp-1","price":1.5,"adm":"<div></div>"}
			]}]}`),
		})
		require.Len(t, errs, 2)
		assert.Contains(t, errs[0].Error(), "missing impid")
		assert.Contains(t, errs[1].Error(), "unsupported mediaType")
		assert.Contains(t, errs[1].Error(), "imp-1")
		require.Len(t, resp.Bids, 2)
		assert.Equal(t, openrtb_ext.BidTypeVideo, resp.Bids[0].BidType)
		assert.Equal(t, "https://bid.mtrnx.com/nurl", resp.Bids[0].Bid.NURL)
		assert.Equal(t, "https://bid.mtrnx.com/burl", resp.Bids[0].Bid.BURL)
		assert.Empty(t, resp.Bids[0].Seat)
		require.NotNil(t, resp.Bids[0].BidMeta)
		assert.Equal(t, "appnexus", resp.Bids[0].BidMeta.DemandSource)
		assert.Equal(t, "appnexus", resp.Bids[0].BidMeta.Seat)
		assert.Equal(t, openrtb_ext.BidTypeBanner, resp.Bids[1].BidType)
		assert.Equal(t, "USD", resp.Currency)
	})

	t.Run("copies video duration and bid meta", func(t *testing.T) {
		resp, errs := bidder.MakeBids(&openrtb2.BidRequest{Imp: []openrtb2.Imp{{
			ID:    "imp-1",
			Video: &openrtb2.Video{MIMEs: []string{"video/mp4"}},
		}}}, nil, &adapters.ResponseData{
			StatusCode: 200,
			Body: []byte(`{"cur":"USD","seatbid":[{"seat":"appnexus","bid":[
				{"impid":"imp-1","price":2.5,"mtype":2,"adm":"<VAST></VAST>","dur":15,"cat":["IAB1-6"],"adomain":["advertiser.example"],"ext":{"prebid":{"type":"video","meta":{"brandName":"Example","advertiserDomains":["advertiser.example"]}}}}
			]}]}`),
		})
		require.Empty(t, errs)
		require.Len(t, resp.Bids, 1)
		require.NotNil(t, resp.Bids[0].BidVideo)
		assert.Equal(t, 15, resp.Bids[0].BidVideo.Duration)
		assert.Empty(t, resp.Bids[0].BidVideo.PrimaryCategory)
		assert.Equal(t, []string{"IAB1-6"}, resp.Bids[0].Bid.Cat)
		assert.Empty(t, resp.Bids[0].Seat)
		require.NotNil(t, resp.Bids[0].BidMeta)
		assert.Equal(t, "Example", resp.Bids[0].BidMeta.BrandName)
		assert.Equal(t, []string{"advertiser.example"}, resp.Bids[0].BidMeta.AdvertiserDomains)
		assert.Equal(t, "appnexus", resp.Bids[0].BidMeta.DemandSource)
		assert.Equal(t, "appnexus", resp.Bids[0].BidMeta.Seat)
	})

	t.Run("falls back to adomain meta and request media type", func(t *testing.T) {
		resp, errs := bidder.MakeBids(&openrtb2.BidRequest{Imp: []openrtb2.Imp{
			{ID: "native-1", Native: &openrtb2.Native{Request: `{}`}},
			{ID: "audio-1", Audio: &openrtb2.Audio{MIMEs: []string{"audio/mp4"}}},
			{ID: "video-1", Video: &openrtb2.Video{MIMEs: []string{"video/mp4"}}},
			{ID: "banner-1", Banner: &openrtb2.Banner{Format: []openrtb2.Format{{W: 300, H: 250}}}},
		}}, nil, &adapters.ResponseData{
			StatusCode: 200,
			Body: []byte(`{"seatbid":[{"seat":"appnexus","bid":[
				{"impid":"native-1","price":1,"mtype":4,"adm":"{}"},
				{"impid":"audio-1","price":1,"mtype":3,"adm":"<VAST></VAST>"},
				{"impid":"video-1","price":1,"adm":"<VAST></VAST>","ext":{"prebid":{"type":"video"}}},
				{"impid":"banner-1","price":1,"adm":"<div></div>","adomain":["advertiser.example"]},
				{"impid":"missing","price":1,"adm":"<div></div>","ext":"{"},
				{"impid":"banner-1","price":1,"adm":"<div></div>","ext":{"prebid":{"type":"unknown"}}}
			]}]}`),
		})
		require.Len(t, errs, 1)
		assert.Contains(t, errs[0].Error(), "unsupported mediaType")
		require.Len(t, resp.Bids, 5)
		assert.Equal(t, openrtb_ext.BidTypeNative, resp.Bids[0].BidType)
		assert.Equal(t, openrtb_ext.BidTypeAudio, resp.Bids[1].BidType)
		assert.Equal(t, openrtb_ext.BidTypeVideo, resp.Bids[2].BidType)
		assert.Equal(t, openrtb_ext.BidTypeBanner, resp.Bids[3].BidType)
		require.NotNil(t, resp.Bids[3].BidMeta)
		assert.Equal(t, []string{"advertiser.example"}, resp.Bids[3].BidMeta.AdvertiserDomains)
		assert.Equal(t, openrtb_ext.BidTypeBanner, resp.Bids[4].BidType)
	})
}

func newTestBidder(t *testing.T) adapters.Bidder {
	t.Helper()
	bidder, err := Builder(openrtb_ext.BidderMetron, config.Adapter{Endpoint: "https://bid.mtrnx.com/v1/request"}, config.Server{})
	require.NoError(t, err)
	return bidder
}

func bidderImp(id, placementID, siteID string) openrtb2.Imp {
	return openrtb2.Imp{
		ID: id,
		Banner: &openrtb2.Banner{
			Format: []openrtb2.Format{{W: 300, H: 250}},
		},
		Ext: []byte(`{"bidder":{"placementId":"` + placementID + `","siteId":"` + siteID + `"}}`),
	}
}
