package casai

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/prebid/prebid-server/v4/openrtb_ext"
)

func TestValidParams(t *testing.T) {
	validator, err := openrtb_ext.NewBidderParamsValidator("../../static/bidder-params")
	if err != nil {
		t.Fatalf("Failed to fetch the json schema. %v", err)
	}

	for _, p := range validParams {
		if err := validator.Validate(openrtb_ext.BidderCasai, json.RawMessage(p)); err != nil {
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
		if err := validator.Validate(openrtb_ext.BidderCasai, json.RawMessage(p)); err == nil {
			t.Errorf("Schema allowed invalid params: %s", p)
		}
	}
}

var validParams = []string{
	`{"supplyId": "NID52iOxXk53mKpg7pW4", "region": "us"}`,
	`{"supplyId": "test-supply-id", "region": "eu"}`,
	`{"supplyId": "test_supply_id", "region": "sgp"}`,
}

var invalidParams = []string{
	``,
	`null`,
	`true`,
	`5`,
	`[]`,
	`{}`,
	`{"supplyId": "test-supply-id"}`,
	`{"region": "us"}`,
	`{"supplyId": "", "region": "us"}`,
	`{"supplyId": 42, "region": "us"}`,
	`{"supplyId": null, "region": "us"}`,
	`{"supplyId": "a.b", "region": "us"}`,
	`{"supplyId": "a b", "region": "us"}`,
	`{"supplyId": "a&b=c", "region": "us"}`,
	`{"supplyId": "` + strings.Repeat("a", 64) + `", "region": "us"}`,
	`{"supplyId": "test-supply-id", "region": "asia"}`,
	`{"supplyId": "test-supply-id", "region": "US"}`,
	`{"supplyId": "test-supply-id", "region": ""}`,
	`{"supplyid": "wrong-case", "region": "us"}`,
}
