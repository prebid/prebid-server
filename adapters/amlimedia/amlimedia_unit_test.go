package amlimedia

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/prebid/openrtb/v20/openrtb2"
	"github.com/prebid/prebid-server/v4/adapters"
	"github.com/prebid/prebid-server/v4/config"
	"github.com/prebid/prebid-server/v4/currency"
	"github.com/prebid/prebid-server/v4/errortypes"
	"github.com/prebid/prebid-server/v4/openrtb_ext"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBuilderRequiresEndpoint(t *testing.T) {
	_, err := Builder(openrtb_ext.BidderAmlimedia, config.Adapter{}, config.Server{})
	require.Error(t, err)

	_, err = Builder(openrtb_ext.BidderAmlimedia, config.Adapter{
		Endpoint: "://bad-endpoint",
	}, config.Server{})
	require.Error(t, err)

	bidder, err := Builder(openrtb_ext.BidderAmlimedia, config.Adapter{
		Endpoint: "https://rtb.amlimedia.com/?intg=pbs",
	}, config.Server{})
	require.NoError(t, err)
	require.NotNil(t, bidder)
}

func TestStringifyPID(t *testing.T) {
	pid, err := stringifyPID("  abc  ")
	require.NoError(t, err)
	assert.Equal(t, "abc", pid)

	pid, err = stringifyPID(float64(42))
	require.NoError(t, err)
	assert.Equal(t, "42", pid)

	pid, err = stringifyPID(1.5)
	require.NoError(t, err)
	assert.Equal(t, "1.5", pid)

	_, err = stringifyPID(nil)
	require.Error(t, err)

	_, err = stringifyPID("   ")
	require.Error(t, err)

	pid, err = stringifyPID(struct{}{})
	require.NoError(t, err)
	assert.Equal(t, "{}", pid)
}

func TestApplyFloor(t *testing.T) {
	paramsFloor := 0.4
	imp := openrtb2.Imp{}
	require.NoError(t, applyFloor(&imp, &parsedParams{bidFloor: &paramsFloor}, nil))
	assert.Equal(t, 0.4, imp.BidFloor)
	assert.Equal(t, "USD", imp.BidFloorCur)

	imp = openrtb2.Imp{BidFloor: 2, BidFloorCur: "eur"}
	require.NoError(t, applyFloor(&imp, &parsedParams{}, nil))
	assert.Equal(t, float64(0), imp.BidFloor)
	assert.Equal(t, "", imp.BidFloorCur)

	imp = openrtb2.Imp{BidFloor: 2, BidFloorCur: ""}
	require.NoError(t, applyFloor(&imp, &parsedParams{}, nil))
	assert.Equal(t, "USD", imp.BidFloorCur)

	imp = openrtb2.Imp{BidFloor: 2, BidFloorCur: "USD"}
	require.NoError(t, applyFloor(&imp, &parsedParams{}, nil))
	assert.Equal(t, 2.0, imp.BidFloor)
	assert.Equal(t, "USD", imp.BidFloorCur)

	imp = openrtb2.Imp{BidFloor: 2, BidFloorCur: "EUR"}
	reqInfo := adapters.NewExtraRequestInfo(currency.NewRates(map[string]map[string]float64{
		"EUR": {"USD": 1.1},
	}))
	require.NoError(t, applyFloor(&imp, &parsedParams{}, &reqInfo))
	assert.InDelta(t, 2.2, imp.BidFloor, 0.0001)
	assert.Equal(t, "USD", imp.BidFloorCur)

	imp = openrtb2.Imp{BidFloor: 2, BidFloorCur: "EUR"}
	badInfo := adapters.NewExtraRequestInfo(currency.NewRates(map[string]map[string]float64{}))
	require.NoError(t, applyFloor(&imp, &parsedParams{}, &badInfo))
	assert.Equal(t, float64(0), imp.BidFloor)
}

func TestEndpointFor(t *testing.T) {
	assert.Equal(t,
		"https://rtb.amlimedia.com/?intg=pbs&pid=abc",
		endpointFor("https://rtb.amlimedia.com/?intg=pbs", "abc"),
	)
	assert.Equal(t,
		"https://rtb.amlimedia.com/?intg=pbs&pid=abc",
		endpointFor("https://rtb.amlimedia.com/", "abc"),
	)
	assert.Contains(t, endpointFor("://not a url", "abc"), "pid=abc")
}

func TestResolveBidType(t *testing.T) {
	typ, err := resolveBidType(openrtb2.Bid{MType: openrtb2.MarkupBanner}, nil)
	require.NoError(t, err)
	assert.Equal(t, openrtb_ext.BidTypeBanner, typ)

	typ, err = resolveBidType(openrtb2.Bid{MType: openrtb2.MarkupVideo}, nil)
	require.NoError(t, err)
	assert.Equal(t, openrtb_ext.BidTypeVideo, typ)

	typ, err = resolveBidType(openrtb2.Bid{MType: openrtb2.MarkupAudio}, nil)
	require.NoError(t, err)
	assert.Equal(t, openrtb_ext.BidTypeAudio, typ)

	typ, err = resolveBidType(openrtb2.Bid{MType: openrtb2.MarkupNative}, nil)
	require.NoError(t, err)
	assert.Equal(t, openrtb_ext.BidTypeNative, typ)

	typ, err = resolveBidType(openrtb2.Bid{ImpID: "1"}, []openrtb2.Imp{{ID: "1", Banner: &openrtb2.Banner{}}})
	require.NoError(t, err)
	assert.Equal(t, openrtb_ext.BidTypeBanner, typ)

	typ, err = resolveBidType(openrtb2.Bid{ImpID: "1"}, []openrtb2.Imp{{ID: "1", Video: &openrtb2.Video{}}})
	require.NoError(t, err)
	assert.Equal(t, openrtb_ext.BidTypeVideo, typ)

	typ, err = resolveBidType(openrtb2.Bid{ImpID: "1"}, []openrtb2.Imp{{ID: "1", Audio: &openrtb2.Audio{}}})
	require.NoError(t, err)
	assert.Equal(t, openrtb_ext.BidTypeAudio, typ)

	typ, err = resolveBidType(openrtb2.Bid{ImpID: "1"}, []openrtb2.Imp{{ID: "1", Native: &openrtb2.Native{}}})
	require.NoError(t, err)
	assert.Equal(t, openrtb_ext.BidTypeNative, typ)

	_, err = resolveBidType(openrtb2.Bid{ImpID: "missing"}, []openrtb2.Imp{{ID: "1", Banner: &openrtb2.Banner{}}})
	require.Error(t, err)
}

func TestMakeBidsBadResponses(t *testing.T) {
	a := &adapter{endpoint: "https://rtb.amlimedia.com/?intg=pbs"}
	req := &openrtb2.BidRequest{Imp: []openrtb2.Imp{{ID: "1", Banner: &openrtb2.Banner{}}}}

	_, errs := a.MakeBids(req, nil, &adapters.ResponseData{StatusCode: http.StatusNoContent})
	assert.Nil(t, errs)

	_, errs = a.MakeBids(req, nil, &adapters.ResponseData{StatusCode: http.StatusBadRequest})
	require.Len(t, errs, 1)
	assert.IsType(t, &errortypes.BadInput{}, errs[0])

	_, errs = a.MakeBids(req, nil, &adapters.ResponseData{StatusCode: http.StatusInternalServerError})
	require.Len(t, errs, 1)
	assert.IsType(t, &errortypes.BadServerResponse{}, errs[0])

	_, errs = a.MakeBids(req, nil, &adapters.ResponseData{StatusCode: http.StatusOK, Body: []byte("not-json")})
	require.Len(t, errs, 1)

	body, _ := json.Marshal(openrtb2.BidResponse{
		SeatBid: []openrtb2.SeatBid{{
			Bid: []openrtb2.Bid{{ID: "empty", ImpID: "1"}},
		}},
	})
	resp, errs := a.MakeBids(req, nil, &adapters.ResponseData{StatusCode: http.StatusOK, Body: body})
	require.NotNil(t, resp)
	assert.Empty(t, resp.Bids)
	require.Len(t, errs, 1)
}

func TestMakeRequestsMissingPID(t *testing.T) {
	a := &adapter{endpoint: "https://rtb.amlimedia.com/?intg=pbs"}
	out, errs := a.MakeRequests(&openrtb2.BidRequest{}, nil)
	assert.Nil(t, out)
	assert.Nil(t, errs)

	req := &openrtb2.BidRequest{
		Imp: []openrtb2.Imp{{
			ID:     "1",
			Banner: &openrtb2.Banner{},
			Ext:    json.RawMessage(`{"bidder":{}}`),
		}},
	}
	out, errs = a.MakeRequests(req, nil)
	assert.Empty(t, out)
	require.NotEmpty(t, errs)

	req.Imp[0].Ext = json.RawMessage(`{`)
	out, errs = a.MakeRequests(req, nil)
	assert.Empty(t, out)
	require.NotEmpty(t, errs)
}

func TestMakeBidsUnknownMediaType(t *testing.T) {
	a := &adapter{endpoint: "https://rtb.amlimedia.com/?intg=pbs"}
	req := &openrtb2.BidRequest{Imp: []openrtb2.Imp{{ID: "1"}}}
	body, _ := json.Marshal(openrtb2.BidResponse{
		SeatBid: []openrtb2.SeatBid{{
			Bid: []openrtb2.Bid{{ID: "b1", ImpID: "1", AdM: "<div/>", Price: 1}},
		}},
	})
	resp, errs := a.MakeBids(req, nil, &adapters.ResponseData{StatusCode: http.StatusOK, Body: body})
	require.NotNil(t, resp)
	assert.Empty(t, resp.Bids)
	require.NotEmpty(t, errs)
}
