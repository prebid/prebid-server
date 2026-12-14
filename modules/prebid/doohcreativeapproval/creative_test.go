package doohcreativeapproval

import (
	"testing"

	"github.com/prebid/openrtb/v20/adcom1"
	"github.com/prebid/prebid-server/v4/openrtb_ext"
	"github.com/stretchr/testify/assert"
)

func TestCreativeApprovalID(t *testing.T) {
	bidder := openrtb_ext.BidderName("appnexus")

	id := creativeApprovalID("acct", bidder, "cr-123")

	assert.Equal(t, "v1:a2cc688015cc5588bcfb3d83e9cc5d4c635e019afb5efab8914bc95746f4bb87", id)
	assert.NotEqual(t, id, creativeApprovalID("acct-2", bidder, "cr-123"))
	assert.NotEqual(t, id, creativeApprovalID("acct", openrtb_ext.BidderName("rubicon"), "cr-123"))
	assert.NotEqual(t, id, creativeApprovalID("acct", bidder, "cr-456"))
}

func TestNewCreativeApproval(t *testing.T) {
	bid := testBid("cr-123")
	bid.Bid.CatTax = adcom1.CategoryTaxonomy(6)

	id := creativeApprovalID("acct", "appnexus", bid.Bid.CrID)
	creative := newCreativeApproval(id, "appnexus", bid)

	assert.Equal(t, creativeApprovalID("acct", openrtb_ext.BidderName("appnexus"), "cr-123"), creative.CreativeApprovalID)
	assert.Equal(t, "appnexus", creative.Bidder)
	assert.Equal(t, "cr-123", creative.CreativeID)
	assert.Equal(t, "ad-cr-123", creative.AdID)
	assert.Equal(t, "campaign-cr-123", creative.CampaignID)
	assert.Equal(t, []string{"advertiser.example"}, creative.AdvertiserDomains)
	assert.Equal(t, []string{"IAB1"}, creative.Categories)
	assert.Equal(t, 6, creative.CategoryTaxonomy)
	assert.Equal(t, "video", creative.MediaType)
	assert.EqualValues(t, 1920, creative.Width)
	assert.EqualValues(t, 1080, creative.Height)
	assert.EqualValues(t, 15, creative.Duration)
	assert.Equal(t, "deal-cr-123", creative.DealID)
	assert.Equal(t, "https://example.com/cr-123.jpg", creative.IURL)

	bid.Bid.ADomain[0] = "changed.example"
	bid.Bid.Cat[0] = "IAB2"
	assert.Equal(t, []string{"advertiser.example"}, creative.AdvertiserDomains)
	assert.Equal(t, []string{"IAB1"}, creative.Categories)
}
