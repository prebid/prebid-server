package between

import (
	"testing"

	"github.com/prebid/prebid-server/v4/adapters/adapterstest"
	"github.com/prebid/prebid-server/v4/config"
	"github.com/prebid/prebid-server/v4/openrtb_ext"
	"github.com/stretchr/testify/assert"
)

func TestJsonSamples(t *testing.T) {
	bidder, buildErr := Builder(openrtb_ext.BidderBetween, config.Adapter{
		Endpoint: "http://{{.Host}}/{{.PublisherID}}"}, config.Server{ExternalUrl: "http://hosturl.com", GvlID: 1, DataCenter: "2"})

	if buildErr != nil {
		t.Fatalf("Builder returned unexpected error %v", buildErr)
	}

	adapterstest.RunJSONBidderTest(t, "betweentest", bidder)
}

func TestEndpointTemplateMalformed(t *testing.T) {
	_, buildErr := Builder(openrtb_ext.BidderBetween, config.Adapter{
		Endpoint: "{{Malformed}}"}, config.Server{ExternalUrl: "http://hosturl.com", GvlID: 1, DataCenter: "2"})

	assert.Error(t, buildErr)
}

func TestHostOptionalWithFixedEndpoint(t *testing.T) {
	bidder, buildErr := Builder(openrtb_ext.BidderBetween, config.Adapter{
		Endpoint: "http://lbs-eu1.ads.betweendigital.com/openrtb_bid?sspId={{.PublisherID}}"}, config.Server{})
	assert.NoError(t, buildErr)

	adapter := bidder.(*BetweenAdapter)
	endpoint, err := adapter.buildEndpointURL(&openrtb_ext.ExtImpBetween{PublisherID: "123"})
	assert.NoError(t, err)
	assert.Equal(t, "http://lbs-eu1.ads.betweendigital.com/openrtb_bid?sspId=123", endpoint)
}

func TestHostRequiredWithHostMacro(t *testing.T) {
	bidder, buildErr := Builder(openrtb_ext.BidderBetween, config.Adapter{
		Endpoint: "http://{{.Host}}.betweendigital.com/openrtb_bid?sspId={{.PublisherID}}"}, config.Server{})
	assert.NoError(t, buildErr)

	adapter := bidder.(*BetweenAdapter)
	_, err := adapter.buildEndpointURL(&openrtb_ext.ExtImpBetween{PublisherID: "123"})
	assert.Error(t, err)
}
