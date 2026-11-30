package anzuprebid

import (
	"encoding/json"
	"testing"

	"github.com/prebid/openrtb/v20/openrtb2"
	"github.com/prebid/prebid-server/v4/adapters"
	"github.com/prebid/prebid-server/v4/adapters/adapterstest"
	"github.com/prebid/prebid-server/v4/config"
	"github.com/prebid/prebid-server/v4/openrtb_ext"
	"github.com/stretchr/testify/assert"
)

func TestJsonSamples(t *testing.T) {
	bidder, buildErr := Builder(openrtb_ext.BidderAnzuPrebid, config.Adapter{
		Endpoint: "https://bid.example.com/?anzu_id={{.PlacementID}}"},
		config.Server{ExternalUrl: "http://hosturl.com", GvlID: 1, DataCenter: "2"})

	if buildErr != nil {
		t.Fatalf("Builder returned unexpected error %v", buildErr)
	}

	adapterstest.RunJSONBidderTest(t, "anzuprebidtest", bidder)
}

func TestEndpointTemplateMalformed(t *testing.T) {
	_, buildErr := Builder(openrtb_ext.BidderAnzuPrebid, config.Adapter{
		Endpoint: "{{Malformed}}"}, config.Server{})

	assert.Error(t, buildErr)
}

// TestEndpointComesFromConfig checks the host and path are the configured endpoint, and that
// the anzuId is the only part taken from the request.
func TestEndpointComesFromConfig(t *testing.T) {
	bidder, buildErr := Builder(openrtb_ext.BidderAnzuPrebid, config.Adapter{
		Endpoint: "https://host.example.org/bid?src=pbs&anzu_id={{.PlacementID}}"}, config.Server{})
	if buildErr != nil {
		t.Fatalf("Builder returned unexpected error %v", buildErr)
	}

	request := &openrtb2.BidRequest{
		ID: "req-1",
		Imp: []openrtb2.Imp{
			{ID: "imp-1", Banner: &openrtb2.Banner{}, Ext: json.RawMessage(`{"bidder":{"anzuId":"pub-a"}}`)},
			{ID: "imp-2", Banner: &openrtb2.Banner{}, Ext: json.RawMessage(`{"bidder":{"anzuId":"pub-b"}}`)},
			{ID: "imp-3", Banner: &openrtb2.Banner{}, Ext: json.RawMessage(`{"bidder":{"anzuId":"pub-a"}}`)},
		},
	}
	requests, errs := bidder.MakeRequests(request, &adapters.ExtraRequestInfo{})
	assert.Empty(t, errs)
	if assert.Len(t, requests, 2) {
		assert.Equal(t, "https://host.example.org/bid?src=pbs&anzu_id=pub-a", requests[0].Uri)
		assert.Equal(t, []string{"imp-1", "imp-3"}, requests[0].ImpIDs)
		assert.Equal(t, "https://host.example.org/bid?src=pbs&anzu_id=pub-b", requests[1].Uri)
		assert.Equal(t, []string{"imp-2"}, requests[1].ImpIDs)
	}
}
