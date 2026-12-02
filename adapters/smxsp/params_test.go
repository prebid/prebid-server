package smxsp

import (
	"encoding/json"
	"testing"

	"github.com/prebid/prebid-server/v4/openrtb_ext"
)

func TestValidParams(t *testing.T) {
	validator, err := openrtb_ext.NewBidderParamsValidator("../../static/bidder-params")
	if err != nil {
		t.Fatalf("Failed to fetch the json-schemas. %v", err)
	}

	for _, validParam := range validParams {
		if err := validator.Validate(openrtb_ext.BidderSmxsp, json.RawMessage(validParam)); err != nil {
			t.Errorf("Schema rejected smxsp params: %s \n Error: %s", validParam, err)
		}
	}
}

func TestInvalidParams(t *testing.T) {
	validator, err := openrtb_ext.NewBidderParamsValidator("../../static/bidder-params")
	if err != nil {
		t.Fatalf("Failed to fetch the json-schemas. %v", err)
	}

	for _, invalidParam := range invalidParams {
		if err := validator.Validate(openrtb_ext.BidderSmxsp, json.RawMessage(invalidParam)); err == nil {
			t.Errorf("Schema allowed unexpected params: %s", invalidParam)
		}
	}
}

var validParams = []string{
	`{"accountId":12}`,
	`{"accountId":"12"}`,
	`{"accountId":12,"unit":"home/top"}`,
	`{"accountId":12,"unit":"home/top","kv":{"section":"sport","tags":["a","b"]}}`,
	`{"test":true}`,
	`{"accountId":12,"test":true}`,
}

var invalidParams = []string{
	``,
	`null`,
	`true`,
	`5`,
	`[]`,
	`{}`,
	`{"accountId":0}`,
	`{"accountId":-3}`,
	`{"accountId":"abc"}`,
	`{"accountId":"012"}`,
	`{"accountId":12,"unit":""}`,
	`{"accountId":12,"kv":"section=sport"}`,
	`{"test":false}`,
}
