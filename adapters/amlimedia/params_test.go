package amlimedia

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
		if err := validator.Validate(openrtb_ext.BidderAmlimedia, json.RawMessage(validParam)); err != nil {
			t.Errorf("Schema rejected valid params: %s", validParam)
		}
	}
}

func TestInvalidParams(t *testing.T) {
	validator, err := openrtb_ext.NewBidderParamsValidator("../../static/bidder-params")
	if err != nil {
		t.Fatalf("Failed to fetch the json-schemas. %v", err)
	}

	for _, invalidParam := range invalidParams {
		if err := validator.Validate(openrtb_ext.BidderAmlimedia, json.RawMessage(invalidParam)); err == nil {
			t.Errorf("Schema allowed unexpected params: %s", invalidParam)
		}
	}
}

var validParams = []string{
	`{"pid":"08c476532174a3c7589d20875988078e"}`,
	`{"pid":"08c476532174a3c7589d20875988078e","test":1}`,
	`{"pid":"08c476532174a3c7589d20875988078e","test":0,"bidfloor":0.5}`,
	`{"pid":123456}`,
}

var invalidParams = []string{
	`{}`,
	`{"pid":""}`,
	`{"pid":true}`,
	`{"pid":"08c476532174a3c7589d20875988078e","test":2}`,
	`{"pid":"08c476532174a3c7589d20875988078e","bidfloor":-1}`,
}
