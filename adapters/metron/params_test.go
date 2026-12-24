package metron

import (
	"encoding/json"
	"testing"

	"github.com/prebid/prebid-server/v4/openrtb_ext"
)

// This file tests static/bidder-params/metron.json, which is the external
// contract for imp.ext.prebid.bidder.metron.

func TestValidParams(t *testing.T) {
	validator, err := openrtb_ext.NewBidderParamsValidator("../../static/bidder-params")
	if err != nil {
		t.Fatalf("Failed to fetch the json-schemas. %v", err)
	}

	for _, validParam := range validParams {
		if err := validator.Validate(openrtb_ext.BidderMetron, json.RawMessage(validParam)); err != nil {
			t.Errorf("Schema rejected metron params: %s", validParam)
		}
	}
}

func TestInvalidParams(t *testing.T) {
	validator, err := openrtb_ext.NewBidderParamsValidator("../../static/bidder-params")
	if err != nil {
		t.Fatalf("Failed to fetch the json-schemas. %v", err)
	}

	for _, invalidParam := range invalidParams {
		if err := validator.Validate(openrtb_ext.BidderMetron, json.RawMessage(invalidParam)); err == nil {
			t.Errorf("Schema allowed unexpected params: %s", invalidParam)
		}
	}
}

var validParams = []string{
	`{"siteId":"site-1"}`,
	`{"placementId":"placement-1","siteId":"site-1"}`,
	`{"placementId":"placement-1","siteId":"site-1","publisherId":"pub-1"}`,
}

var invalidParams = []string{
	`null`,
	`true`,
	`[]`,
	`{}`,
	`{"placementId":"placement-1"}`,
	`{"placementId":"","siteId":"site-1"}`,
	`{"placementId":1,"siteId":"site-1"}`,
	`{"siteId":""}`,
}
