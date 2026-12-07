package seedtag

import (
	"net/http"
	"net/url"
	"testing"

	"github.com/prebid/prebid-server/v4/adapters"
	"github.com/prebid/prebid-server/v4/adapters/adapterstest"
	"github.com/prebid/prebid-server/v4/config"
	"github.com/prebid/prebid-server/v4/openrtb_ext"
	"github.com/stretchr/testify/assert"
)

func TestJsonSamples(t *testing.T) {
	bidder, buildErr := Builder(openrtb_ext.BidderSeedtag, config.Adapter{
		Endpoint: "http://url.seedtag.com"}, config.Server{ExternalUrl: "http://hosturl.com", GvlID: 1, DataCenter: "2"})

	if buildErr != nil {
		t.Fatalf("builder returned unexpected error %v", buildErr)
	}

	adapterstest.RunJSONBidderTest(t, "seedtagtest", bidder)
}

func TestMakeTimeoutNotification(t *testing.T) {
	bidder := newTestBidder(t)
	tb, ok := bidder.(adapters.TimeoutBidder)
	if !ok {
		t.Fatal("seedtag adapter is not a TimeoutBidder")
	}

	tests := []struct {
		name      string
		body      string
		wantQuery url.Values
		wantErr   bool
	}{
		{
			name: "app request uses source.tid and bundle",
			body: `{
				"tmax": 322,
				"source": {"tid": "7dd3945e-08e8-4daf-975a-55eae32ee248"},
				"app": {"bundle": "com.iphonedroid.marca"},
				"imp": [{
					"id": "imp-1",
					"ext": {
						"tid": "6248ccc4-cbfe-4559-a44d-73dd627edf28",
						"bidder": {"publisherId": "5a0998f2f2c89807005d53c3", "integrationType": "ronId"}
					}
				}]
			}`,
			wantQuery: url.Values{
				"source":         {"PrebidServer"},
				"publisherToken": {"5a0998f2f2c89807005d53c3"},
				"bundle":         {"com.iphonedroid.marca"},
				"tid":            {"7dd3945e-08e8-4daf-975a-55eae32ee248"},
				"timeout":        {"322"},
			},
		},
		{
			name: "site request sends domain and not bundle",
			body: `{
				"tmax": 750,
				"source": {"tid": "auction-tid"},
				"site": {"domain": "example.com", "page": "https://example.com/article"},
				"imp": [{
					"ext": {"bidder": {"publisherId": "pub-1", "integrationType": "ronId"}}
				}]
			}`,
			wantQuery: url.Values{
				"source":         {"PrebidServer"},
				"publisherToken": {"pub-1"},
				"domain":         {"example.com"},
				"tid":            {"auction-tid"},
				"timeout":        {"750"},
			},
		},
		{
			name: "missing source.tid omits tid",
			body: `{
				"tmax": 500,
				"app": {"bundle": "com.example.app"},
				"imp": [{
					"ext": {
						"tid": "only-imp-tid",
						"bidder": {"publisherId": "pub-1", "integrationType": "ronId"}
					}
				}]
			}`,
			wantQuery: url.Values{
				"source":         {"PrebidServer"},
				"publisherToken": {"pub-1"},
				"bundle":         {"com.example.app"},
				"timeout":        {"500"},
			},
		},
		{
			name: "multiple imps use the first publisherId and omit imp ids",
			body: `{
				"source": {"tid": "auction-tid"},
				"app": {"bundle": "com.example.app"},
				"imp": [
					{"id": "imp-1", "ext": {"bidder": {"publisherId": "first-pub", "integrationType": "ronId"}}},
					{"id": "imp-2", "ext": {"bidder": {"publisherId": "second-pub", "integrationType": "ronId"}}}
				]
			}`,
			wantQuery: url.Values{
				"source":         {"PrebidServer"},
				"publisherToken": {"first-pub"},
				"bundle":         {"com.example.app"},
				"tid":            {"auction-tid"},
			},
		},
		{
			name: "ad unit id is forwarded",
			body: `{
				"site": {"domain": "example.com"},
				"imp": [{
					"ext": {"bidder": {"publisherId": "pub-1", "adUnitId": "unit-9"}}
				}]
			}`,
			wantQuery: url.Values{
				"source":         {"PrebidServer"},
				"publisherToken": {"pub-1"},
				"domain":         {"example.com"},
				"adUnitId":       {"unit-9"},
			},
		},
		{
			name: "missing publisherId still notifies with ad unit and inventory",
			body: `{"app":{"bundle":"com.example.app"},"imp":[{"ext":{"bidder":{"adUnitId":"unit-9"}}}]}`,
			wantQuery: url.Values{
				"source":   {"PrebidServer"},
				"bundle":   {"com.example.app"},
				"adUnitId": {"unit-9"},
			},
		},
		{
			name:    "invalid json",
			body:    `{"imp":[`,
			wantErr: true,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := tb.MakeTimeoutNotification(&adapters.RequestData{Body: []byte(test.body)})
			if test.wantErr {
				assert.Error(t, err)
				if got != nil {
					assert.Empty(t, got.Uri)
				}
				return
			}

			assert.NoError(t, err)
			assert.Equal(t, http.MethodGet, got.Method)

			parsed, parseErr := url.Parse(got.Uri)
			assert.NoError(t, parseErr)
			assert.Equal(t, "https", parsed.Scheme)
			assert.Equal(t, "s.seedtag.com", parsed.Host)
			assert.Equal(t, "/se/hb/timeout", parsed.Path)
			assert.Equal(t, test.wantQuery, parsed.Query())
		})
	}
}

func newTestBidder(t *testing.T) adapters.Bidder {
	t.Helper()
	bidder, err := Builder(openrtb_ext.BidderSeedtag, config.Adapter{
		Endpoint: "http://bid.example/c/openrtb",
	}, config.Server{})
	if err != nil {
		t.Fatalf("builder returned unexpected error %v", err)
	}
	return bidder
}
