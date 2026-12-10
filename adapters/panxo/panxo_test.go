package panxo

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/prebid/openrtb/v20/openrtb2"
	"github.com/prebid/prebid-server/v4/adapters"
	"github.com/prebid/prebid-server/v4/adapters/adapterstest"
	"github.com/prebid/prebid-server/v4/config"
	"github.com/prebid/prebid-server/v4/errortypes"
	"github.com/prebid/prebid-server/v4/openrtb_ext"
	"github.com/stretchr/testify/assert"
)

func TestJsonSamples(t *testing.T) {
	bidder, buildErr := Builder(
		openrtb_ext.BidderPanxo,
		config.Adapter{Endpoint: "https://panxo-sys.com/openrtb/2.6/bid"},
		config.Server{ExternalUrl: "http://hosturl.com", GvlID: 1, DataCenter: "2"},
	)

	if buildErr != nil {
		t.Fatalf("Builder returned unexpected error: %v", buildErr)
	}

	adapterstest.RunJSONBidderTest(t, "panxotest", bidder)
}

func TestMakeRequestsGroupsPropertyKeysWithoutMutatingInput(t *testing.T) {
	bidder, err := Builder(
		openrtb_ext.BidderPanxo,
		config.Adapter{Endpoint: "https://panxo-sys.com/openrtb/2.6/bid"},
		config.Server{},
	)
	if err != nil {
		t.Fatalf("Builder returned unexpected error: %v", err)
	}

	originalExt := json.RawMessage(`{"bidder":{"propertyKey":"property one"},"gpid":"slot-1"}`)
	request := &openrtb2.BidRequest{
		ID: "mixed-properties",
		Imp: []openrtb2.Imp{
			{ID: "imp-1", Ext: originalExt},
			{ID: "imp-2", Ext: json.RawMessage(`{"bidder":{"propertyKey":"property-two"},"tid":"transaction-2"}`)},
			{ID: "imp-3", Ext: json.RawMessage(`{"bidder":{"propertyKey":"property one"},"gpid":"slot-3"}`)},
		},
	}

	requests, makeRequestErrs := bidder.MakeRequests(request, nil)
	if len(makeRequestErrs) != 0 {
		t.Fatalf("MakeRequests returned unexpected errors: %v", makeRequestErrs)
	}
	if len(requests) != 2 {
		t.Fatalf("expected 2 grouped requests, got %d", len(requests))
	}

	if requests[0].Uri != "https://panxo-sys.com/openrtb/2.6/bid?key=property+one&source=prebid-server" {
		t.Errorf("unexpected first URI: %s", requests[0].Uri)
	}
	if strings.Join(requests[0].ImpIDs, ",") != "imp-1,imp-3" {
		t.Errorf("unexpected first request imp IDs: %v", requests[0].ImpIDs)
	}
	if requests[1].Uri != "https://panxo-sys.com/openrtb/2.6/bid?key=property-two&source=prebid-server" {
		t.Errorf("unexpected second URI: %s", requests[1].Uri)
	}
	if strings.Join(requests[1].ImpIDs, ",") != "imp-2" {
		t.Errorf("unexpected second request imp IDs: %v", requests[1].ImpIDs)
	}

	expectedImpExts := [][]string{
		{`{"gpid":"slot-1","propertyKey":"property one"}`, `{"gpid":"slot-3","propertyKey":"property one"}`},
		{`{"propertyKey":"property-two","tid":"transaction-2"}`},
	}
	for group, outbound := range requests {
		var body openrtb2.BidRequest
		if err := json.Unmarshal(outbound.Body, &body); err != nil {
			t.Fatalf("could not decode request %d: %v", group, err)
		}
		if len(body.Imp) != len(expectedImpExts[group]) {
			t.Fatalf("request %d was not grouped: %s", group, outbound.Body)
		}
		for i, imp := range body.Imp {
			assert.JSONEq(t, expectedImpExts[group][i], string(imp.Ext), "request %d imp %d extension", group, i)
		}
	}
	if string(request.Imp[0].Ext) != string(originalExt) {
		t.Errorf("MakeRequests mutated the input extension: %s", request.Imp[0].Ext)
	}
}

func TestMakeRequestsImpressionExtension(t *testing.T) {
	bidder, err := Builder(
		openrtb_ext.BidderPanxo,
		config.Adapter{Endpoint: "https://panxo-sys.com/openrtb/2.6/bid"},
		config.Server{},
	)
	if err != nil {
		t.Fatalf("Builder returned unexpected error: %v", err)
	}

	tests := []struct {
		name           string
		impExt         string
		expectedURI    string
		expectedImpExt string
	}{
		{
			name:           "raw params replace the bidder wrapper",
			impExt:         `{"bidder":{"propertyKey":"p"}}`,
			expectedURI:    "https://panxo-sys.com/openrtb/2.6/bid?key=p&source=prebid-server",
			expectedImpExt: `{"propertyKey":"p"}`,
		},
		{
			name:           "gpid tid data and other fields are kept, prebid is removed",
			impExt:         `{"bidder":{"propertyKey":"p"},"prebid":{"is_rewarded_inventory":1},"gpid":"/slot","tid":"t-1","data":{"pbadslot":"/slot"},"ae":1,"skadn":{"version":"4.0"}}`,
			expectedURI:    "https://panxo-sys.com/openrtb/2.6/bid?key=p&source=prebid-server",
			expectedImpExt: `{"propertyKey":"p","gpid":"/slot","tid":"t-1","data":{"pbadslot":"/slot"},"ae":1,"skadn":{"version":"4.0"}}`,
		},
		{
			name:           "undeclared params are carried as given",
			impExt:         `{"bidder":{"propertyKey":" p ","floor":0.5}}`,
			expectedURI:    "https://panxo-sys.com/openrtb/2.6/bid?key=p&source=prebid-server",
			expectedImpExt: `{"propertyKey":" p ","floor":0.5}`,
		},
		{
			name:           "an impression field wins over a param of the same name",
			impExt:         `{"bidder":{"propertyKey":"p","gpid":"from-params"},"gpid":"/slot"}`,
			expectedURI:    "https://panxo-sys.com/openrtb/2.6/bid?key=p&source=prebid-server",
			expectedImpExt: `{"propertyKey":"p","gpid":"/slot"}`,
		},
		{
			name:           "params named bidder or prebid are not forwarded",
			impExt:         `{"bidder":{"propertyKey":"p","bidder":{"x":1},"prebid":{"y":2}}}`,
			expectedURI:    "https://panxo-sys.com/openrtb/2.6/bid?key=p&source=prebid-server",
			expectedImpExt: `{"propertyKey":"p"}`,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			request := &openrtb2.BidRequest{
				ID:  "request-1",
				Imp: []openrtb2.Imp{{ID: "imp-1", Banner: &openrtb2.Banner{}, Ext: json.RawMessage(test.impExt)}},
			}
			requests, errs := bidder.MakeRequests(request, nil)
			if len(errs) != 0 || len(requests) != 1 {
				t.Fatalf("requests=%d errors=%v", len(requests), errs)
			}
			assert.Equal(t, test.expectedURI, requests[0].Uri)

			var body openrtb2.BidRequest
			if err := json.Unmarshal(requests[0].Body, &body); err != nil {
				t.Fatalf("could not decode request: %v", err)
			}
			assert.JSONEq(t, test.expectedImpExt, string(body.Imp[0].Ext))
			assert.Equal(t, test.impExt, string(request.Imp[0].Ext), "input extension changed")
		})
	}
}

func TestMakeRequestsRejectsImpressionWithoutPropertyKey(t *testing.T) {
	bidder, err := Builder(
		openrtb_ext.BidderPanxo,
		config.Adapter{Endpoint: "https://panxo-sys.com/openrtb/2.6/bid"},
		config.Server{},
	)
	if err != nil {
		t.Fatalf("Builder returned unexpected error: %v", err)
	}

	tests := []struct {
		name          string
		impExt        json.RawMessage
		expectedError string
	}{
		{name: "missing ext", impExt: nil, expectedError: "invalid imp.ext for impression index 0: malformed object"},
		{name: "null ext", impExt: json.RawMessage(`null`), expectedError: "invalid imp.ext.bidder for impression index 0: malformed object"},
		{name: "null bidder", impExt: json.RawMessage(`{"bidder":null,"gpid":"/slot"}`), expectedError: "invalid imp.ext.bidder for impression index 0: malformed object"},
		{name: "bidder without propertyKey", impExt: json.RawMessage(`{"bidder":{},"gpid":"/slot"}`), expectedError: "propertyKey is required"},
		{name: "blank propertyKey", impExt: json.RawMessage(`{"bidder":{"propertyKey":"  "}}`), expectedError: "propertyKey is required"},
		{name: "non-string propertyKey", impExt: json.RawMessage(`{"bidder":{"propertyKey":7}}`), expectedError: "invalid imp.ext.bidder for impression index 0: malformed object"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			request := &openrtb2.BidRequest{ID: "request-1", Imp: []openrtb2.Imp{{ID: "imp-1", Banner: &openrtb2.Banner{}, Ext: test.impExt}}}
			requests, errs := bidder.MakeRequests(request, nil)
			assert.Empty(t, requests)
			if assert.Len(t, errs, 1) {
				var badInput *errortypes.BadInput
				assert.ErrorAs(t, errs[0], &badInput)
				assert.EqualError(t, errs[0], test.expectedError)
			}
		})
	}
}

func TestMakeRequestsRemovesDeviceExtPanxo(t *testing.T) {
	bidder, err := Builder(
		openrtb_ext.BidderPanxo,
		config.Adapter{Endpoint: "https://panxo-sys.com/openrtb/2.6/bid"},
		config.Server{},
	)
	if err != nil {
		t.Fatalf("Builder returned unexpected error: %v", err)
	}

	tests := []struct {
		name      string
		deviceExt string
		// An empty expectedDeviceExt means that no device.ext is sent.
		expectedDeviceExt string
	}{
		{
			name:              "panxo is removed and the other fields are kept",
			deviceExt:         `{"panxo":{"uid":"device-uid","v1":"session"},"vpw":1920,"vph":1080,"atts":3}`,
			expectedDeviceExt: `{"vpw":1920,"vph":1080,"atts":3}`,
		},
		{
			name:      "an extension holding only panxo is omitted",
			deviceExt: `{"panxo":{"uid":"device-uid"}}`,
		},
		{
			name:              "a null panxo value is removed",
			deviceExt:         `{"panxo":null,"vpw":1920}`,
			expectedDeviceExt: `{"vpw":1920}`,
		},
		{
			name:              "an extension without panxo is forwarded unchanged",
			deviceExt:         `{"vpw":1920,"future":{"nested":[1,"two",true]}}`,
			expectedDeviceExt: `{"vpw":1920,"future":{"nested":[1,"two",true]}}`,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			// COPPA is set to show that the key is removed whatever the privacy
			// signals; core does not scrub device.ext in any case.
			request := &openrtb2.BidRequest{
				ID: "request-1",
				Imp: []openrtb2.Imp{
					{ID: "imp-1", Banner: &openrtb2.Banner{}, Ext: json.RawMessage(`{"bidder":{"propertyKey":"one"}}`)},
					{ID: "imp-2", Banner: &openrtb2.Banner{}, Ext: json.RawMessage(`{"bidder":{"propertyKey":"two"}}`)},
				},
				Regs:   &openrtb2.Regs{COPPA: 1},
				Device: &openrtb2.Device{UA: "Mozilla/5.0", IP: "198.51.100.0", IFA: "device-ifa", Ext: json.RawMessage(test.deviceExt)},
			}
			requests, errs := bidder.MakeRequests(request, nil)
			if len(errs) != 0 || len(requests) != 2 {
				t.Fatalf("requests=%d errors=%v", len(requests), errs)
			}
			for _, outbound := range requests {
				var body struct {
					Device map[string]json.RawMessage `json:"device"`
				}
				if err := json.Unmarshal(outbound.Body, &body); err != nil {
					t.Fatalf("could not decode request: %v", err)
				}
				ext, hasExt := body.Device["ext"]
				if test.expectedDeviceExt == "" {
					assert.False(t, hasExt, "device.ext sent: %s", ext)
				} else {
					assert.JSONEq(t, test.expectedDeviceExt, string(ext))
				}
				assert.JSONEq(t, `"Mozilla/5.0"`, string(body.Device["ua"]))
				assert.JSONEq(t, `"198.51.100.0"`, string(body.Device["ip"]))
				assert.JSONEq(t, `"device-ifa"`, string(body.Device["ifa"]))
			}
			assert.Equal(t, test.deviceExt, string(request.Device.Ext), "input device changed")
		})
	}
}

func TestMakeRequestsRejectsMalformedDeviceExt(t *testing.T) {
	bidder, err := Builder(
		openrtb_ext.BidderPanxo,
		config.Adapter{Endpoint: "https://panxo-sys.com/openrtb/2.6/bid"},
		config.Server{},
	)
	if err != nil {
		t.Fatalf("Builder returned unexpected error: %v", err)
	}

	for _, deviceExt := range []string{`["private-device-value"]`, `"panxo"`, `{"panxo":`} {
		t.Run(deviceExt, func(t *testing.T) {
			request := &openrtb2.BidRequest{
				ID:     "request-1",
				Imp:    []openrtb2.Imp{{ID: "imp-1", Banner: &openrtb2.Banner{}, Ext: json.RawMessage(`{"bidder":{"propertyKey":"p"}}`)}},
				Device: &openrtb2.Device{Ext: json.RawMessage(deviceExt)},
			}
			requests, errs := bidder.MakeRequests(request, nil)
			assert.Empty(t, requests)
			if assert.Len(t, errs, 1) {
				var badInput *errortypes.BadInput
				assert.ErrorAs(t, errs[0], &badInput)
				// The message must not echo the extension's contents.
				assert.EqualError(t, errs[0], "invalid device.ext")
			}
		})
	}
}

func TestMakeRequestsRemovesUserDataUnderCOPPA(t *testing.T) {
	bidder, err := Builder(
		openrtb_ext.BidderPanxo,
		config.Adapter{Endpoint: "https://panxo-sys.com/openrtb/2.6/bid"},
		config.Server{},
	)
	if err != nil {
		t.Fatalf("Builder returned unexpected error: %v", err)
	}

	// Each user is one that Prebid Server core can hand the adapter after its
	// COPPA scrub, which removes id, buyeruid, yob and gender and empties the
	// geo but leaves the fields below. consent, the geo and the other extension
	// fields are forwarded.
	tests := []struct {
		name         string
		user         string
		expectedUser string
	}{
		{
			name:         "user.eids",
			user:         `{"consent":"consent-string","geo":{},"eids":[{"source":"uidapi.com","uids":[{"id":"uid2-value","atype":3}]}]}`,
			expectedUser: `{"consent":"consent-string","geo":{}}`,
		},
		{
			name:         "user.ext.eids",
			user:         `{"geo":{},"ext":{"eids":[{"source":"id5-sync.com","uids":[{"id":"id5-value","atype":1}]}],"future":{"nested":[1,"two"]}}}`,
			expectedUser: `{"geo":{},"ext":{"future":{"nested":[1,"two"]}}}`,
		},
		{
			name:         "user.data",
			user:         `{"geo":{},"data":[{"id":"provider","segment":[{"id":"segment"}]}]}`,
			expectedUser: `{"geo":{}}`,
		},
		{
			name:         "user.ext.data",
			user:         `{"geo":{},"ext":{"data":{"section":"games"},"future":{"nested":[1,"two"]}}}`,
			expectedUser: `{"geo":{},"ext":{"future":{"nested":[1,"two"]}}}`,
		},
		{
			name:         "user.keywords",
			user:         `{"geo":{},"keywords":"games,puzzles"}`,
			expectedUser: `{"geo":{}}`,
		},
		{
			name:         "user.kwarray",
			user:         `{"geo":{},"kwarray":["games","puzzles"]}`,
			expectedUser: `{"geo":{}}`,
		},
		{
			name:         "user.customdata",
			user:         `{"geo":{},"customdata":"exchange-cookie-data"}`,
			expectedUser: `{"geo":{}}`,
		},
		{
			name:         "every field, with an extension holding only removed keys omitted",
			user:         `{"consent":"consent-string","geo":{},"keywords":"games","kwarray":["games"],"customdata":"exchange-cookie-data","data":[{"id":"provider"}],"eids":[{"source":"uidapi.com","uids":[{"id":"uid2-value"}]}],"ext":{"eids":[{"source":"id5-sync.com","uids":[{"id":"id5-value"}]}],"data":{"section":"games"}}}`,
			expectedUser: `{"consent":"consent-string","geo":{}}`,
		},
		{
			name:         "null extension values",
			user:         `{"geo":{},"ext":{"eids":null,"data":null,"future":1}}`,
			expectedUser: `{"geo":{},"ext":{"future":1}}`,
		},
		{
			name:         "a user without these fields is forwarded unchanged",
			user:         `{"consent":"consent-string","geo":{},"ext":{"future":{"nested":[1,"two"]}}}`,
			expectedUser: `{"consent":"consent-string","geo":{},"ext":{"future":{"nested":[1,"two"]}}}`,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var user openrtb2.User
			if err := json.Unmarshal([]byte(test.user), &user); err != nil {
				t.Fatal(err)
			}
			request := &openrtb2.BidRequest{
				ID: "request-1",
				Imp: []openrtb2.Imp{
					{ID: "imp-1", Banner: &openrtb2.Banner{}, Ext: json.RawMessage(`{"bidder":{"propertyKey":"one"}}`)},
					{ID: "imp-2", Banner: &openrtb2.Banner{}, Ext: json.RawMessage(`{"bidder":{"propertyKey":"two"}}`)},
				},
				Regs: &openrtb2.Regs{COPPA: 1},
				User: &user,
			}
			before, err := json.Marshal(request)
			if err != nil {
				t.Fatal(err)
			}
			requests, errs := bidder.MakeRequests(request, nil)
			if len(errs) != 0 || len(requests) != 2 {
				t.Fatalf("requests=%d errors=%v", len(requests), errs)
			}
			for _, outbound := range requests {
				var body struct {
					User json.RawMessage `json:"user"`
				}
				if err := json.Unmarshal(outbound.Body, &body); err != nil {
					t.Fatalf("could not decode request: %v", err)
				}
				assert.JSONEq(t, test.expectedUser, string(body.User))
			}
			after, err := json.Marshal(request)
			if err != nil {
				t.Fatal(err)
			}
			assert.Equal(t, string(before), string(after), "input request changed")
		})
	}
}

func TestMakeRequestsRemovesDeviceExtIFVUnderCOPPA(t *testing.T) {
	bidder, err := Builder(
		openrtb_ext.BidderPanxo,
		config.Adapter{Endpoint: "https://panxo-sys.com/openrtb/2.6/bid"},
		config.Server{},
	)
	if err != nil {
		t.Fatalf("Builder returned unexpected error: %v", err)
	}

	tests := []struct {
		name      string
		coppa     int8
		deviceExt string
		// An empty expectedDeviceExt means that no device.ext is sent.
		expectedDeviceExt string
	}{
		{
			name:              "ifv is removed under COPPA and the other fields are kept",
			coppa:             1,
			deviceExt:         `{"ifv":"vendor-id","atts":3,"vpw":1280}`,
			expectedDeviceExt: `{"atts":3,"vpw":1280}`,
		},
		{
			name:      "ifv and panxo are removed under COPPA and an emptied extension is omitted",
			coppa:     1,
			deviceExt: `{"ifv":"vendor-id","panxo":{"uid":"device-uid"}}`,
		},
		{
			name:              "ifv is forwarded outside COPPA",
			coppa:             0,
			deviceExt:         `{"ifv":"vendor-id","atts":3}`,
			expectedDeviceExt: `{"ifv":"vendor-id","atts":3}`,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			request := &openrtb2.BidRequest{
				ID: "request-1",
				Imp: []openrtb2.Imp{
					{ID: "imp-1", Banner: &openrtb2.Banner{}, Ext: json.RawMessage(`{"bidder":{"propertyKey":"one"}}`)},
					{ID: "imp-2", Banner: &openrtb2.Banner{}, Ext: json.RawMessage(`{"bidder":{"propertyKey":"two"}}`)},
				},
				Regs:   &openrtb2.Regs{COPPA: test.coppa},
				Device: &openrtb2.Device{UA: "Mozilla/5.0", IP: "198.51.100.0", Ext: json.RawMessage(test.deviceExt)},
			}
			requests, errs := bidder.MakeRequests(request, nil)
			if len(errs) != 0 || len(requests) != 2 {
				t.Fatalf("requests=%d errors=%v", len(requests), errs)
			}
			for _, outbound := range requests {
				var body struct {
					Device map[string]json.RawMessage `json:"device"`
				}
				if err := json.Unmarshal(outbound.Body, &body); err != nil {
					t.Fatalf("could not decode request: %v", err)
				}
				ext, hasExt := body.Device["ext"]
				if test.expectedDeviceExt == "" {
					assert.False(t, hasExt, "device.ext sent: %s", ext)
				} else {
					assert.JSONEq(t, test.expectedDeviceExt, string(ext))
				}
				assert.JSONEq(t, `"198.51.100.0"`, string(body.Device["ip"]))
			}
			assert.Equal(t, test.deviceExt, string(request.Device.Ext), "input device changed")
		})
	}
}

func TestMakeRequestsForwardsUserAndDeviceOutsideCOPPA(t *testing.T) {
	bidder, err := Builder(
		openrtb_ext.BidderPanxo,
		config.Adapter{Endpoint: "https://panxo-sys.com/openrtb/2.6/bid"},
		config.Server{},
	)
	if err != nil {
		t.Fatalf("Builder returned unexpected error: %v", err)
	}

	const user = `{"buyeruid":"panxo-uid","keywords":"games","kwarray":["games"],"customdata":"exchange-cookie-data","data":[{"id":"provider","segment":[{"id":"segment"}]}],"eids":[{"source":"uidapi.com","uids":[{"id":"uid2-value","atype":3}]}],"ext":{"eids":[{"source":"id5-sync.com","uids":[{"id":"id5-value"}]}],"data":{"section":"games"}}}`
	const deviceExt = `{"ifv":"vendor-id","atts":3}`
	gdprApplies := int8(1)
	for name, regs := range map[string]*openrtb2.Regs{
		"no regs": nil,
		"coppa 0": {COPPA: 0},
		"gdpr 1":  {GDPR: &gdprApplies},
	} {
		t.Run(name, func(t *testing.T) {
			var inputUser openrtb2.User
			if err := json.Unmarshal([]byte(user), &inputUser); err != nil {
				t.Fatal(err)
			}
			request := &openrtb2.BidRequest{
				ID:     "request-1",
				Imp:    []openrtb2.Imp{{ID: "imp-1", Banner: &openrtb2.Banner{}, Ext: json.RawMessage(`{"bidder":{"propertyKey":"p"}}`)}},
				Regs:   regs,
				User:   &inputUser,
				Device: &openrtb2.Device{Ext: json.RawMessage(deviceExt)},
			}
			requests, errs := bidder.MakeRequests(request, nil)
			if len(errs) != 0 || len(requests) != 1 {
				t.Fatalf("requests=%d errors=%v", len(requests), errs)
			}
			var body struct {
				User   json.RawMessage `json:"user"`
				Device struct {
					Ext json.RawMessage `json:"ext"`
				} `json:"device"`
			}
			if err := json.Unmarshal(requests[0].Body, &body); err != nil {
				t.Fatalf("could not decode request: %v", err)
			}
			assert.JSONEq(t, user, string(body.User))
			assert.JSONEq(t, deviceExt, string(body.Device.Ext))
		})
	}
}

func TestMakeRequestsRejectsMalformedUserExtUnderCOPPA(t *testing.T) {
	bidder, err := Builder(
		openrtb_ext.BidderPanxo,
		config.Adapter{Endpoint: "https://panxo-sys.com/openrtb/2.6/bid"},
		config.Server{},
	)
	if err != nil {
		t.Fatalf("Builder returned unexpected error: %v", err)
	}

	for _, userExt := range []string{`["private-user-value"]`, `"eids"`, `{"eids":`} {
		t.Run(userExt, func(t *testing.T) {
			request := &openrtb2.BidRequest{
				ID:   "request-1",
				Imp:  []openrtb2.Imp{{ID: "imp-1", Banner: &openrtb2.Banner{}, Ext: json.RawMessage(`{"bidder":{"propertyKey":"p"}}`)}},
				Regs: &openrtb2.Regs{COPPA: 1},
				User: &openrtb2.User{Ext: json.RawMessage(userExt)},
			}
			requests, errs := bidder.MakeRequests(request, nil)
			assert.Empty(t, requests)
			if assert.Len(t, errs, 1) {
				var badInput *errortypes.BadInput
				assert.ErrorAs(t, errs[0], &badInput)
				// The message must not echo the extension's contents.
				assert.EqualError(t, errs[0], "invalid user.ext")
			}
		})
	}
}

func TestMakeBidsTypesBannerVideoAndNative(t *testing.T) {
	bidder, err := Builder(
		openrtb_ext.BidderPanxo,
		config.Adapter{Endpoint: "https://panxo-sys.com/openrtb/2.6/bid"},
		config.Server{},
	)
	if err != nil {
		t.Fatalf("Builder returned unexpected error: %v", err)
	}

	banner := &openrtb2.Banner{}
	video := &openrtb2.Video{}
	native := &openrtb2.Native{Request: `{"assets":[{"id":1}]}`}
	tests := []struct {
		name        string
		imp         openrtb2.Imp
		mtype       openrtb2.MarkupType
		expected    openrtb_ext.BidType
		expectError bool
	}{
		{name: "explicit banner", imp: openrtb2.Imp{ID: "imp-1", Banner: banner}, mtype: openrtb2.MarkupBanner, expected: openrtb_ext.BidTypeBanner},
		{name: "explicit video", imp: openrtb2.Imp{ID: "imp-1", Video: video}, mtype: openrtb2.MarkupVideo, expected: openrtb_ext.BidTypeVideo},
		{name: "explicit native", imp: openrtb2.Imp{ID: "imp-1", Native: native}, mtype: openrtb2.MarkupNative, expected: openrtb_ext.BidTypeNative},
		{name: "infer banner", imp: openrtb2.Imp{ID: "imp-1", Banner: banner}, expected: openrtb_ext.BidTypeBanner},
		{name: "infer video", imp: openrtb2.Imp{ID: "imp-1", Video: video}, expected: openrtb_ext.BidTypeVideo},
		{name: "infer native", imp: openrtb2.Imp{ID: "imp-1", Native: native}, expected: openrtb_ext.BidTypeNative},
		{name: "reject ambiguous omitted mtype", imp: openrtb2.Imp{ID: "imp-1", Banner: banner, Video: video}, expectError: true},
		{name: "reject mismatched type", imp: openrtb2.Imp{ID: "imp-1", Banner: banner}, mtype: openrtb2.MarkupVideo, expectError: true},
		{name: "reject audio", imp: openrtb2.Imp{ID: "imp-1", Banner: banner}, mtype: openrtb2.MarkupAudio, expectError: true},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			responseBody, marshalErr := json.Marshal(openrtb2.BidResponse{
				ID:  "request-1",
				Cur: "EUR",
				SeatBid: []openrtb2.SeatBid{{
					Bid: []openrtb2.Bid{{
						ID:    "bid-1",
						ImpID: "imp-1",
						Price: 1.5,
						MType: test.mtype,
					}},
				}},
			})
			if marshalErr != nil {
				t.Fatalf("could not encode response: %v", marshalErr)
			}

			bidResponse, responseErrs := bidder.MakeBids(
				&openrtb2.BidRequest{ID: "request-1", Imp: []openrtb2.Imp{test.imp}},
				&adapters.RequestData{ImpIDs: []string{"imp-1"}},
				&adapters.ResponseData{StatusCode: http.StatusOK, Body: responseBody},
			)

			if test.expectError {
				if len(responseErrs) != 1 {
					t.Fatalf("expected one response error, got %v", responseErrs)
				}
				if bidResponse == nil || len(bidResponse.Bids) != 0 {
					t.Fatalf("expected the invalid bid to be dropped, got %#v", bidResponse)
				}
				return
			}

			if len(responseErrs) != 0 {
				t.Fatalf("unexpected response errors: %v", responseErrs)
			}
			if bidResponse == nil || len(bidResponse.Bids) != 1 {
				t.Fatalf("expected one bid, got %#v", bidResponse)
			}
			if bidResponse.Bids[0].BidType != test.expected {
				t.Errorf("expected bid type %s, got %s", test.expected, bidResponse.Bids[0].BidType)
			}
			if bidResponse.Currency != "EUR" {
				t.Errorf("expected response currency EUR, got %s", bidResponse.Currency)
			}
		})
	}
}

func TestMakeBidsRejectsImpressionOutsideGroupedRequest(t *testing.T) {
	bidder, err := Builder(
		openrtb_ext.BidderPanxo,
		config.Adapter{Endpoint: "https://panxo-sys.com/openrtb/2.6/bid"},
		config.Server{},
	)
	if err != nil {
		t.Fatalf("Builder returned unexpected error: %v", err)
	}

	responseBody := []byte(`{"id":"request-1","seatbid":[{"bid":[{"id":"bid-2","impid":"imp-2","price":1.5,"mtype":1}]}]}`)
	bidResponse, responseErrs := bidder.MakeBids(
		&openrtb2.BidRequest{ID: "request-1", Imp: []openrtb2.Imp{
			{ID: "imp-1", Banner: &openrtb2.Banner{}},
			{ID: "imp-2", Banner: &openrtb2.Banner{}},
		}},
		&adapters.RequestData{ImpIDs: []string{"imp-1"}},
		&adapters.ResponseData{StatusCode: http.StatusOK, Body: responseBody},
	)

	if len(responseErrs) != 1 {
		t.Fatalf("expected one response error, got %v", responseErrs)
	}
	if bidResponse == nil || len(bidResponse.Bids) != 0 {
		t.Fatalf("expected the out-of-group bid to be dropped, got %#v", bidResponse)
	}
}

func TestMakeBidsPreservesOpenRTBResponseMetadata(t *testing.T) {
	bidder, err := Builder(
		openrtb_ext.BidderPanxo,
		config.Adapter{Endpoint: "https://panxo-sys.com/openrtb/2.6/bid"},
		config.Server{},
	)
	if err != nil {
		t.Fatalf("Builder returned unexpected error: %v", err)
	}

	responseBody := []byte(`{
		"id":"request-1",
		"cur":"USD",
		"seatbid":[{"bid":[{
			"id":"bid-1",
			"impid":"imp-1",
			"price":2.5,
			"mtype":1,
			"ext":{
				"prebid":{"meta":{"networkId":85,"networkName":"Index Exchange","futureField":{"enabled":true}}},
				"dsa":{"behalf":"buyer","paid":"buyer","adrender":1},
				"futureExtension":{"version":2}
			}
		}]}]
	}`)
	bidResponse, responseErrs := bidder.MakeBids(
		&openrtb2.BidRequest{ID: "request-1", Imp: []openrtb2.Imp{{ID: "imp-1", Banner: &openrtb2.Banner{}}}},
		&adapters.RequestData{ImpIDs: []string{"imp-1"}},
		&adapters.ResponseData{StatusCode: http.StatusOK, Body: responseBody},
	)

	if len(responseErrs) != 0 {
		t.Fatalf("unexpected response errors: %v", responseErrs)
	}
	if bidResponse == nil || len(bidResponse.Bids) != 1 {
		t.Fatalf("expected one bid, got %#v", bidResponse)
	}

	var bidExt map[string]any
	if err := json.Unmarshal(bidResponse.Bids[0].Bid.Ext, &bidExt); err != nil {
		t.Fatalf("could not decode preserved bid extension: %v", err)
	}
	prebidExt, ok := bidExt["prebid"].(map[string]any)
	if !ok {
		t.Fatalf("missing preserved ext.prebid metadata: %#v", bidExt)
	}
	meta, ok := prebidExt["meta"].(map[string]any)
	if !ok || meta["networkName"] != "Index Exchange" {
		t.Errorf("unexpected preserved metadata: %#v", prebidExt)
	}
	if _, ok := bidExt["dsa"].(map[string]any); !ok {
		t.Errorf("missing preserved DSA extension: %#v", bidExt)
	}
	if _, ok := bidExt["futureExtension"].(map[string]any); !ok {
		t.Errorf("missing future response extension: %#v", bidExt)
	}
}
