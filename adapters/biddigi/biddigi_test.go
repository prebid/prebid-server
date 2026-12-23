package biddigi

import (
	"testing"

	"github.com/prebid/openrtb/v20/openrtb2"
	"github.com/prebid/prebid-server/v4/adapters"
	"github.com/prebid/prebid-server/v4/adapters/adapterstest"
	"github.com/prebid/prebid-server/v4/config"
	"github.com/prebid/prebid-server/v4/openrtb_ext"
	"github.com/prebid/prebid-server/v4/util/jsonutil"
	"github.com/stretchr/testify/assert"
)

const testsBidderEndpoint = "https://biddigi-auction-service.biddigi25.workers.dev/inbound/openrtb2/auction"

func buildTestBidder(t *testing.T) adapters.Bidder {
	t.Helper()
	bidder, buildErr := Builder(openrtb_ext.BidderBiddigi, config.Adapter{
		Endpoint: testsBidderEndpoint}, config.Server{})
	if buildErr != nil {
		t.Fatalf("Builder returned unexpected error %v", buildErr)
	}
	return bidder
}

func TestJsonSamples(t *testing.T) {
	adapterstest.RunJSONBidderTest(t, "biddigitest", buildTestBidder(t))
}

func TestNoContentResponse(t *testing.T) {
	bidResponse, errs := buildTestBidder(t).MakeBids(nil, nil, &adapters.ResponseData{StatusCode: 204})
	assert.Nil(t, bidResponse)
	assert.Empty(t, errs)
}

// The Authorization header, the seat key's absence from the body and the grouping of imps by seat
// key are covered by the JSON fixtures in biddigitest/exemplary (expectedRequest.headers and the
// two-call multiple-seat-keys.json), which compare the full outgoing headers and body.

// A bad imp must not take the rest of the request down with it.
func TestBadImpIsReportedAndOthersSurvive(t *testing.T) {
	request := &openrtb2.BidRequest{
		ID: "req-1",
		Imp: []openrtb2.Imp{
			{ID: "imp-bad", Ext: jsonRaw(`{"bidder":"not-an-object"}`)},
			{ID: "imp-good", Ext: jsonRaw(`{"bidder":{"seatKey":"key-a"}}`)},
		},
	}

	reqs, errs := buildTestBidder(t).MakeRequests(request, &adapters.ExtraRequestInfo{})
	assert.Len(t, errs, 1)
	assert.Contains(t, errs[0].Error(), "imp imp-bad: failed to parse biddigi params")
	assert.Len(t, reqs, 1)
	assert.Equal(t, []string{"imp-good"}, reqs[0].ImpIDs)
}

// ext.prebid and friends belong to PBS and other modules; an adapter that flattens imp.ext breaks
// features it has nothing to do with.
func TestOtherImpExtFieldsArePreserved(t *testing.T) {
	request := &openrtb2.BidRequest{
		ID:  "req-1",
		Imp: []openrtb2.Imp{{ID: "imp-1", Ext: jsonRaw(`{"bidder":{"seatKey":"k"},"gpid":"/1/home","data":{"x":1}}`)}},
	}

	reqs, errs := buildTestBidder(t).MakeRequests(request, &adapters.ExtraRequestInfo{})
	assert.Empty(t, errs)
	assert.Len(t, reqs, 1)

	var sent openrtb2.BidRequest
	assert.NoError(t, jsonutil.Unmarshal(reqs[0].Body, &sent))
	assert.JSONEq(t, `{"gpid":"/1/home","data":{"x":1}}`, string(sent.Imp[0].Ext))
}

// Preserving imp.ext means preserving the BYTES, not a value that happens to compare equal.
// Decoding into interface{} turns every JSON number into a float64, and re-marshalling a float64
// does not reproduce what arrived: an int64 id above 2^53 is rounded and a uint64 deal id loses
// its last digits outright.
//
// Compared with assert.Equal on the raw bytes rather than assert.JSONEq, deliberately: JSONEq
// decodes both sides through the same float64 path and so agrees with the wrong answer. Key order
// is alphabetical because that is how a Go map marshals.
func TestImpExtNumbersSurviveByteForByte(t *testing.T) {
	for _, tc := range []struct{ name, ext, want string }{
		{
			"int64 id above 2^53",
			`{"bidder":{"seatKey":"k"},"data":{"lineItemId":9007199254740993}}`,
			`{"data":{"lineItemId":9007199254740993}}`,
		},
		{
			"uint64 id near max",
			`{"bidder":{"seatKey":"k"},"data":{"dealId":18446744073709551615}}`,
			`{"data":{"dealId":18446744073709551615}}`,
		},
		{
			"decimal is not reformatted",
			`{"bidder":{"seatKey":"k"},"data":{"floor":1.10}}`,
			`{"data":{"floor":1.10}}`,
		},
		{
			"exponent is not expanded",
			`{"bidder":{"seatKey":"k"},"data":{"n":1e2}}`,
			`{"data":{"n":1e2}}`,
		},
		{
			"untouched keys survive alongside an injected placementId",
			`{"bidder":{"seatKey":"k","placementId":"p1"},"gpid":"/1/home","data":{"lineItemId":9007199254740993}}`,
			`{"biddigi":{"placementId":"p1"},"data":{"lineItemId":9007199254740993},"gpid":"/1/home"}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, seatKey, err := prepareImp(openrtb2.Imp{ID: "imp-1", Ext: jsonRaw(tc.ext)})
			assert.NoError(t, err)
			assert.Equal(t, "k", seatKey)
			assert.Equal(t, tc.want, string(out.Ext))
		})
	}
}

// With no placementId and nothing else in imp.ext, an empty object would be noise on the wire.
func TestEmptyImpExtIsDropped(t *testing.T) {
	request := &openrtb2.BidRequest{
		ID:  "req-1",
		Imp: []openrtb2.Imp{{ID: "imp-1", Ext: jsonRaw(`{"bidder":{"seatKey":"k"}}`)}},
	}

	reqs, errs := buildTestBidder(t).MakeRequests(request, &adapters.ExtraRequestInfo{})
	assert.Empty(t, errs)

	var sent openrtb2.BidRequest
	assert.NoError(t, jsonutil.Unmarshal(reqs[0].Body, &sent))
	assert.Nil(t, sent.Imp[0].Ext)
}

// PBS hands every adapter the same *BidRequest. Writing Imp on it would corrupt what other
// bidders see.
func TestCallerRequestIsNotMutated(t *testing.T) {
	request := &openrtb2.BidRequest{
		ID: "req-1",
		Imp: []openrtb2.Imp{
			{ID: "imp-a", Ext: jsonRaw(`{"bidder":{"seatKey":"key-a"}}`)},
			{ID: "imp-b", Ext: jsonRaw(`{"bidder":{"seatKey":"key-b"}}`)},
		},
	}

	_, errs := buildTestBidder(t).MakeRequests(request, &adapters.ExtraRequestInfo{})
	assert.Empty(t, errs)

	assert.Len(t, request.Imp, 2, "the caller's imp slice must be untouched")
	assert.JSONEq(t, `{"bidder":{"seatKey":"key-a"}}`, string(request.Imp[0].Ext))
	assert.JSONEq(t, `{"bidder":{"seatKey":"key-b"}}`, string(request.Imp[1].Ext))
}

func TestGetMediaTypeForBid(t *testing.T) {
	bidType, err := getMediaTypeForBid(openrtb2.Bid{MType: openrtb2.MarkupBanner})
	assert.NoError(t, err)
	assert.Equal(t, openrtb_ext.BidTypeBanner, bidType)

	bidType, err = getMediaTypeForBid(openrtb2.Bid{MType: openrtb2.MarkupVideo})
	assert.NoError(t, err)
	assert.Equal(t, openrtb_ext.BidTypeVideo, bidType)

	bidType, err = getMediaTypeForBid(openrtb2.Bid{MType: openrtb2.MarkupNative})
	assert.NoError(t, err)
	assert.Equal(t, openrtb_ext.BidTypeNative, bidType)

	_, err = getMediaTypeForBid(openrtb2.Bid{ID: "no-mtype"})
	assert.Error(t, err)

	_, err = getMediaTypeForBid(openrtb2.Bid{ID: "audio", MType: openrtb2.MarkupAudio})
	assert.Error(t, err)
}

func jsonRaw(s string) []byte { return []byte(s) }
