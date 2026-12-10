package ctv_vast_enrichment

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/prebid/openrtb/v20/openrtb2"
	"github.com/prebid/prebid-server/v4/adapters"
	"github.com/prebid/prebid-server/v4/hooks/hookstage"
	"github.com/prebid/prebid-server/v4/modules/moduledeps"
	"github.com/prebid/prebid-server/v4/openrtb_ext"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A VAST 4.2 InLine creative with elements the model does not know.
const vast42InLine = `<VAST version="4.2"><Ad id="a1" conditionalAd="false"><InLine><AdSystem>DSP</AdSystem><AdTitle>T</AdTitle>` +
	`<AdServingId>srv-1</AdServingId><Impression><![CDATA[https://imp]]></Impression>` +
	`<Category authority="https://iabtechlab.com">IAB1</Category>` +
	`<AdVerifications><Verification vendor="ias"><JavaScriptResource apiFramework="omid"><![CDATA[https://omid.js]]></JavaScriptResource></Verification></AdVerifications>` +
	`<Creatives><Creative id="c1"><Linear><Duration>00:00:15</Duration>` +
	`<MediaFiles><MediaFile delivery="progressive" type="video/mp4" width="1920" height="1080"><![CDATA[https://m.mp4]]></MediaFile></MediaFiles>` +
	`<Icons><Icon program="AdChoices"/></Icons></Linear></Creative>` +
	`<Creative id="c2"><CompanionAds><Companion width="300" height="250"/></CompanionAds></Creative></Creatives></InLine></Ad></VAST>`

func runHook(t *testing.T, cfg string, bid *openrtb2.Bid) (string, bool) {
	t.Helper()
	built, err := Builder(json.RawMessage(cfg), moduledeps.ModuleDeps{})
	require.NoError(t, err)

	payload := hookstage.RawBidderResponsePayload{
		Bidder: "dsp",
		BidderResponse: &adapters.BidderResponse{
			Currency: "EUR",
			Bids:     []*adapters.TypedBid{{BidType: openrtb_ext.BidTypeVideo, Bid: bid}},
		},
	}
	result, err := built.(Module).HandleRawBidderResponseHook(context.Background(), hookstage.ModuleInvocationContext{}, payload)
	require.NoError(t, err)

	mutations := result.ChangeSet.Mutations()
	if len(mutations) == 0 {
		return payload.BidderResponse.Bids[0].Bid.AdM, false
	}
	for _, mutation := range mutations {
		payload, err = mutation.Apply(payload)
		require.NoError(t, err)
	}
	return payload.BidderResponse.Bids[0].Bid.AdM, true
}

func TestHook_KeepsUnknownVastElements(t *testing.T) {
	adm, changed := runHook(t, `{"enabled":true}`, &openrtb2.Bid{ID: "b1", Price: 1.5, AdM: vast42InLine, ADomain: []string{"brand.com"}})

	require.True(t, changed)
	for element, count := range map[string]int{
		"<Linear":               1,
		"<Duration":             1,
		"<MediaFile ":           1,
		"<Icons":                1,
		"<CompanionAds":         1,
		"<AdVerifications":      1,
		"<Category ":            1,
		"<AdServingId":          1,
		`conditionalAd="false"`: 1,
		"<Pricing":              1,
		"<Advertiser":           1,
	} {
		assert.Equal(t, count, strings.Count(adm, element), element)
	}
	assert.Contains(t, adm, `<Pricing model="CPM" currency="EUR">1.5</Pricing>`)
	assert.Contains(t, adm, `<Advertiser>brand.com</Advertiser>`)
	assert.True(t, strings.HasPrefix(adm, vast42InLine[:strings.Index(vast42InLine, "</Creatives>")]),
		"everything before the inserted elements is kept byte for byte")
}

func TestHook_LeavesWrapperUntouched(t *testing.T) {
	wrapper := `<VAST version="4.2"><Ad id="w1"><Wrapper followAdditionalWrappers="false"><AdSystem>DSP</AdSystem>` +
		`<VASTAdTagURI><![CDATA[https://next]]></VASTAdTagURI><Impression><![CDATA[https://imp]]></Impression>` +
		`<AdVerifications><Verification vendor="moat"/></AdVerifications></Wrapper></Ad></VAST>`

	adm, changed := runHook(t, `{"enabled":true}`, &openrtb2.Bid{ID: "b1", Price: 1.5, AdM: wrapper, ADomain: []string{"brand.com"}})

	assert.False(t, changed, "a wrapper is not enriched, so the bid must not be replaced")
	assert.Equal(t, wrapper, adm)
}

func TestHook_NoChangeKeepsOriginalBid(t *testing.T) {
	complete := `<VAST version="3.0"><Ad><InLine><AdSystem>DSP</AdSystem><Advertiser>brand.com</Advertiser>` +
		`<Pricing model="CPM" currency="USD">2.0</Pricing></InLine></Ad></VAST>`

	adm, changed := runHook(t, `{"enabled":true}`, &openrtb2.Bid{ID: "b1", Price: 1.5, AdM: complete, ADomain: []string{"other.com"}})

	assert.False(t, changed, "VAST_WINS with nothing to add must not rewrite the AdM")
	assert.Equal(t, complete, adm)
}

func TestHook_EmptyBidderCurrencyIsUSD(t *testing.T) {
	built, err := Builder(json.RawMessage(`{"enabled":true,"default_currency":"EUR"}`), moduledeps.ModuleDeps{})
	require.NoError(t, err)
	adm := `<VAST version="3.0"><Ad><InLine><AdSystem>DSP</AdSystem></InLine></Ad></VAST>`
	payload := hookstage.RawBidderResponsePayload{
		Bidder: "dsp",
		BidderResponse: &adapters.BidderResponse{
			Bids: []*adapters.TypedBid{{BidType: openrtb_ext.BidTypeVideo, Bid: &openrtb2.Bid{ID: "b1", Price: 2, AdM: adm}}},
		},
	}

	result, err := built.(Module).HandleRawBidderResponseHook(context.Background(), hookstage.ModuleInvocationContext{}, payload)
	require.NoError(t, err)
	for _, mutation := range result.ChangeSet.Mutations() {
		payload, err = mutation.Apply(payload)
		require.NoError(t, err)
	}

	assert.Contains(t, payload.BidderResponse.Bids[0].Bid.AdM, `<Pricing model="CPM" currency="USD">2</Pricing>`,
		"PBS core prices a bid without currency in USD, so the VAST must say USD")
}

func TestHook_PlacementFromConfigIsApplied(t *testing.T) {
	adm, changed := runHook(t, `{"enabled":true,"placement":{"pricing_placement":"EXTENSION","advertiser_placement":"EXTENSION"}}`,
		&openrtb2.Bid{ID: "b1", Price: 1.5, ADomain: []string{"brand.com"},
			AdM: `<VAST version="3.0"><Ad><InLine><AdSystem>DSP</AdSystem></InLine></Ad></VAST>`})

	require.True(t, changed)
	assert.NotContains(t, adm, "<Pricing")
	assert.Contains(t, adm, `<Extension type="pricing"><Price model="CPM" currency="EUR">1.5</Price></Extension>`)
	assert.Contains(t, adm, `<Extension type="advertiser"><Advertiser>brand.com</Advertiser></Extension>`)
}

func TestHook_FillsDurationAndDebugIDsFromBid(t *testing.T) {
	noDuration := `<VAST version="3.0"><Ad><InLine><AdSystem>DSP</AdSystem><Creatives><Creative><Linear>` +
		`<MediaFiles><MediaFile type="video/mp4"><![CDATA[https://m.mp4]]></MediaFile></MediaFiles></Linear></Creative></Creatives></InLine></Ad></VAST>`

	adm, changed := runHook(t, `{"enabled":true,"debug":true}`,
		&openrtb2.Bid{ID: "b1", ImpID: "imp-1", DealID: "deal-1", Price: 1.5, Dur: 30, AdM: noDuration})

	require.True(t, changed)
	assert.Contains(t, adm, `<Linear><Duration>00:00:30</Duration><MediaFiles>`)
	assert.Contains(t, adm, `<ImpID>imp-1</ImpID>`)
	assert.Contains(t, adm, `<DealID>deal-1</DealID>`)
}
