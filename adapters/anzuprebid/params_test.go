package anzuprebid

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
		if err := validator.Validate(openrtb_ext.BidderAnzuPrebid, json.RawMessage(p)); err != nil {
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
		if err := validator.Validate(openrtb_ext.BidderAnzuPrebid, json.RawMessage(p)); err == nil {
			t.Errorf("Schema allowed invalid params: %s", p)
		}
	}
}

var validParams = []string{
	`{"anzuId":"anzu-pub-1"}`,
	`{"anzuId":"a"}`,
	`{"anzuId":"pub_2.test~x"}`,
	`{"anzuId":"0123456789"}`,
	`{"anzuId":"anzu-pub-1","extra":"ignored"}`,
	`{"anzuId":"` + strings.Repeat("a", 64) + `"}`,
}

var invalidParams = []string{
	``,
	`null`,
	`{}`,
	`[]`,
	`{"anzuId":""}`,
	`{"anzuId":123}`,
	`{"anzuId":null}`,
	`{"AnzuId":"anzu-pub-1"}`,
	`{"anzuId":"Anzu-Pub-1"}`,
	`{"anzuId":"a&b=c"}`,
	`{"anzuId":"a#b"}`,
	`{"anzuId":"a?b"}`,
	`{"anzuId":"a b"}`,
	`{"anzuId":"a=b"}`,
	`{"anzuId":"a/b"}`,
	`{"anzuId":"a%20b"}`,
	`{"anzuId":"` + strings.Repeat("a", 65) + `"}`,
}
