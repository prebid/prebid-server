package empower

import (
	"encoding/json"
	"testing"

	"github.com/prebid/prebid-server/v4/openrtb_ext"
)

func TestValidParams(t *testing.T) {
	validator, err := openrtb_ext.NewBidderParamsValidator("../../static/bidder-params")
	if err != nil {
		t.Fatalf("Failed to fetch the json schema. %v", err)
	}
	for _, p := range validParams {
		if err := validator.Validate(openrtb_ext.BidderEmpower, json.RawMessage(p)); err != nil {
			t.Errorf("Schema rejected valid params: %s", p)
		}
	}
}

func TestInvalidParams(t *testing.T) {
	validator, err := openrtb_ext.NewBidderParamsValidator("../../static/bidder-params")
	if err != nil {
		t.Fatalf("Failed to fetch the json schema. %v", err)
	}
	for _, p := range invalidParams {
		if err := validator.Validate(openrtb_ext.BidderEmpower, json.RawMessage(p)); err == nil {
			t.Errorf("Schema allowed invalid params: %s", p)
		}
	}
}

var validParams = []string{
	`{"zone": 123}`,
	`{"zone": "123"}`,
	`{"zone": 123, "site": "example"}`,
}

var invalidParams = []string{
	``,
	`null`,
	`{}`,
	`{"zone": 0}`,
	`{"zone": ""}`,
	`{"zone": "abc"}`,
	`{"zone": true}`,
	`{"zone": 123, "site": 1}`,
	`{"site": "example"}`,
}
