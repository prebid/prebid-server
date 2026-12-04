package azberry

import (
	"errors"
	"testing"

	"github.com/prebid/openrtb/v20/openrtb2"
	"github.com/prebid/prebid-server/v4/adapters"
	"github.com/prebid/prebid-server/v4/adapters/adapterstest"
	"github.com/prebid/prebid-server/v4/config"
	"github.com/prebid/prebid-server/v4/errortypes"
	"github.com/prebid/prebid-server/v4/openrtb_ext"
	"github.com/prebid/prebid-server/v4/util/jsonutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	usEndpoint = "https://us1rtb.oneadtag.com/api/v1/bid?sid={{.SourceId}}"
	sampleExt  = `{"bidder":{"sid":"azberry_x_g"}}`
	sampleURI  = "https://us1rtb.oneadtag.com/api/v1/bid?sid=azberry_x_g"
)

func newBidder(t *testing.T, endpoint string) adapters.Bidder {
	t.Helper()
	bidder, err := Builder(openrtb_ext.BidderAzberry, config.Adapter{Endpoint: endpoint},
		config.Server{ExternalUrl: "http://hosturl.com", GvlID: 1, DataCenter: "2"})
	require.NoError(t, err)
	return bidder
}

func bidResponse(body string) *adapters.ResponseData {
	return &adapters.ResponseData{StatusCode: 200, Body: []byte(body)}
}

func TestJsonSamples(t *testing.T) {
	adapterstest.RunJSONBidderTest(t, "azberrytest", newBidder(t, usEndpoint))
}

func TestBuilderRejectsBadTemplate(t *testing.T) {
	_, err := Builder(openrtb_ext.BidderAzberry, config.Adapter{Endpoint: "{{Malformed}}"},
		config.Server{ExternalUrl: "http://hosturl.com", GvlID: 1, DataCenter: "2"})
	assert.Error(t, err)
}

func TestRequestURI(t *testing.T) {
	testCases := []struct {
		name     string
		endpoint string
		sid      string
		expected string
	}{
		{
			name:     "us",
			endpoint: usEndpoint,
			sid:      "azberry_x_g",
			expected: sampleURI,
		},
		{
			name:     "eu host override",
			endpoint: "https://eu1rtb.oneadtag.com/api/v1/bid?sid={{.SourceId}}",
			sid:      "azberry_x_g",
			expected: "https://eu1rtb.oneadtag.com/api/v1/bid?sid=azberry_x_g",
		},
		{
			name:     "sid is query escaped",
			endpoint: usEndpoint,
			sid:      "azberry_x&evil=1_g",
			expected: "https://us1rtb.oneadtag.com/api/v1/bid?sid=azberry_x%26evil%3D1_g",
		},
	}

	for _, test := range testCases {
		t.Run(test.name, func(t *testing.T) {
			requests, errs := newBidder(t, test.endpoint).MakeRequests(&openrtb2.BidRequest{
				ID:  "req-1",
				Imp: []openrtb2.Imp{{ID: "imp-1", Banner: &openrtb2.Banner{}, Ext: []byte(`{"bidder":{"sid":"` + test.sid + `"}}`)}},
			}, &adapters.ExtraRequestInfo{})

			assert.Empty(t, errs)
			require.Len(t, requests, 1)
			assert.Equal(t, test.expected, requests[0].Uri)
		})
	}
}

// All imps go out in one call, under the first imp's sid.
func TestSingleCallPerRequest(t *testing.T) {
	requests, errs := newBidder(t, usEndpoint).MakeRequests(&openrtb2.BidRequest{
		ID: "req-1",
		Imp: []openrtb2.Imp{
			{ID: "imp-1", Banner: &openrtb2.Banner{}, Ext: []byte(sampleExt)},
			{ID: "imp-2", Video: &openrtb2.Video{}, Ext: []byte(`{"bidder":{"sid":"azberry_y_g"}}`)},
			{ID: "imp-3", Native: &openrtb2.Native{}, Ext: []byte(sampleExt)},
		},
	}, &adapters.ExtraRequestInfo{})

	assert.Empty(t, errs)
	require.Len(t, requests, 1)
	assert.Equal(t, sampleURI, requests[0].Uri)
	assert.Equal(t, []string{"imp-1", "imp-2", "imp-3"}, requests[0].ImpIDs)

	var body openrtb2.BidRequest
	require.NoError(t, jsonutil.Unmarshal(requests[0].Body, &body))
	assert.Len(t, body.Imp, 3)
}

func TestUnreadableImpExt(t *testing.T) {
	for name, ext := range map[string]string{
		"sid is a number": `{"bidder":{"sid":123}}`,
		"truncated ext":   `{"bidder":`,
	} {
		t.Run(name, func(t *testing.T) {
			requests, errs := newBidder(t, usEndpoint).MakeRequests(&openrtb2.BidRequest{
				ID:  "req-1",
				Imp: []openrtb2.Imp{{ID: "imp-1", Banner: &openrtb2.Banner{}, Ext: []byte(ext)}},
			}, &adapters.ExtraRequestInfo{})

			assert.Empty(t, requests)
			require.Len(t, errs, 1)
			var badInput *errortypes.BadInput
			assert.True(t, errors.As(errs[0], &badInput), "got %T", errs[0])
		})
	}
}

func TestRequestHeaders(t *testing.T) {
	testCases := []struct {
		name     string
		device   *openrtb2.Device
		expected map[string][]string
	}{
		{
			name:     "no device",
			expected: map[string][]string{},
		},
		{
			name:   "ua and ipv4",
			device: &openrtb2.Device{UA: "test-agent", IP: "1.2.3.4"},
			expected: map[string][]string{
				"User-Agent":      {"test-agent"},
				"X-Forwarded-For": {"1.2.3.4"},
			},
		},
		{
			name:   "ipv4 and ipv6",
			device: &openrtb2.Device{IP: "1.2.3.4", IPv6: "2001:db8::1"},
			expected: map[string][]string{
				"X-Forwarded-For": {"1.2.3.4", "2001:db8::1"},
			},
		},
		{
			name:     "empty fields",
			device:   &openrtb2.Device{},
			expected: map[string][]string{},
		},
	}

	for _, test := range testCases {
		t.Run(test.name, func(t *testing.T) {
			requests, errs := newBidder(t, usEndpoint).MakeRequests(&openrtb2.BidRequest{
				ID:     "req-1",
				Device: test.device,
				Imp:    []openrtb2.Imp{{ID: "imp-1", Banner: &openrtb2.Banner{}, Ext: []byte(sampleExt)}},
			}, &adapters.ExtraRequestInfo{})

			assert.Empty(t, errs)
			require.Len(t, requests, 1)
			headers := requests[0].Headers
			assert.Equal(t, "application/json;charset=utf-8", headers.Get("Content-Type"))
			assert.Equal(t, "2.5", headers.Get("X-OpenRTB-Version"))
			for _, name := range []string{"User-Agent", "X-Forwarded-For"} {
				assert.Equal(t, test.expected[name], headers.Values(name), name)
			}
		})
	}
}

// The JSON samples only compare messages, so the error types are checked here.
func TestStatusCodeErrors(t *testing.T) {
	bidder := newBidder(t, usEndpoint)
	request := &openrtb2.BidRequest{ID: "req-1", Imp: []openrtb2.Imp{{ID: "imp-1"}}}

	response, errs := bidder.MakeBids(request, nil, &adapters.ResponseData{StatusCode: 204})
	assert.Nil(t, response)
	assert.Nil(t, errs)

	_, errs = bidder.MakeBids(request, nil, &adapters.ResponseData{StatusCode: 400})
	require.Len(t, errs, 1)
	var badInput *errortypes.BadInput
	assert.True(t, errors.As(errs[0], &badInput), "got %T", errs[0])

	_, errs = bidder.MakeBids(request, nil, &adapters.ResponseData{StatusCode: 500})
	require.Len(t, errs, 1)
	var badServer *errortypes.BadServerResponse
	assert.True(t, errors.As(errs[0], &badServer), "got %T", errs[0])
}

func TestBidTypeResolution(t *testing.T) {
	multiFormat := openrtb2.Imp{ID: "imp-1", Banner: &openrtb2.Banner{}, Video: &openrtb2.Video{}}

	testCases := []struct {
		name     string
		imp      openrtb2.Imp
		bid      string
		expected openrtb_ext.BidType
	}{
		{name: "mtype wins on a multi format imp", imp: multiFormat, bid: `"mtype":2`, expected: openrtb_ext.BidTypeVideo},
		{name: "banner imp without mtype", imp: openrtb2.Imp{ID: "imp-1", Banner: &openrtb2.Banner{}}, expected: openrtb_ext.BidTypeBanner},
		{name: "video imp without mtype", imp: openrtb2.Imp{ID: "imp-1", Video: &openrtb2.Video{}}, expected: openrtb_ext.BidTypeVideo},
		{name: "native imp without mtype", imp: openrtb2.Imp{ID: "imp-1", Native: &openrtb2.Native{}}, expected: openrtb_ext.BidTypeNative},
	}

	for _, test := range testCases {
		t.Run(test.name, func(t *testing.T) {
			bid := `{"id":"b1","impid":"imp-1","price":1`
			if test.bid != "" {
				bid += "," + test.bid
			}
			response, errs := newBidder(t, usEndpoint).MakeBids(
				&openrtb2.BidRequest{ID: "req-1", Imp: []openrtb2.Imp{test.imp}}, nil,
				bidResponse(`{"id":"req-1","seatbid":[{"bid":[`+bid+`}]}]}`))

			assert.Empty(t, errs)
			require.Len(t, response.Bids, 1)
			assert.Equal(t, test.expected, response.Bids[0].BidType)
		})
	}
}

func TestUnattributableBids(t *testing.T) {
	testCases := []struct {
		name    string
		imp     openrtb2.Imp
		bid     string
		message string
	}{
		{
			name:    "audio mtype",
			imp:     openrtb2.Imp{ID: "imp-1", Banner: &openrtb2.Banner{}},
			bid:     `{"id":"b1","impid":"imp-1","price":1,"mtype":3}`,
			message: "audio",
		},
		{
			name:    "multi format imp without mtype",
			imp:     openrtb2.Imp{ID: "imp-1", Banner: &openrtb2.Banner{}, Video: &openrtb2.Video{}},
			bid:     `{"id":"b1","impid":"imp-1","price":1}`,
			message: "mtype",
		},
		{
			name:    "unknown imp",
			imp:     openrtb2.Imp{ID: "imp-1", Banner: &openrtb2.Banner{}},
			bid:     `{"id":"b1","impid":"imp-9","price":1}`,
			message: "imp-9",
		},
	}

	for _, test := range testCases {
		t.Run(test.name, func(t *testing.T) {
			response, errs := newBidder(t, usEndpoint).MakeBids(
				&openrtb2.BidRequest{ID: "req-1", Imp: []openrtb2.Imp{test.imp}}, nil,
				bidResponse(`{"id":"req-1","seatbid":[{"bid":[`+test.bid+`]}]}`))

			assert.Empty(t, response.Bids)
			require.Len(t, errs, 1)
			var badServer *errortypes.BadServerResponse
			assert.True(t, errors.As(errs[0], &badServer), "got %T", errs[0])
			assert.Contains(t, errs[0].Error(), test.message)
		})
	}
}
