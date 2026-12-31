package build

import (
	"encoding/json"
	"testing"

	"github.com/prebid/openrtb/v20/openrtb2"
	"github.com/stretchr/testify/assert"

	"github.com/prebid/prebid-server/v4/analytics"
	"github.com/prebid/prebid-server/v4/config"
	"github.com/prebid/prebid-server/v4/openrtb_ext"
	"github.com/prebid/prebid-server/v4/privacy"
)

// recordingModule records which objects were logged and the request.ext it has seen.
type recordingModule struct {
	calls []string
	exts  []string
}

func (m *recordingModule) record(call string, rw *openrtb_ext.RequestWrapper) {
	m.calls = append(m.calls, call)
	if rw != nil && rw.BidRequest != nil {
		m.exts = append(m.exts, string(rw.Ext))
	}
}

func (m *recordingModule) LogAuctionObject(o *analytics.AuctionObject) {
	m.record("auction", o.RequestWrapper)
}
func (m *recordingModule) LogVideoObject(o *analytics.VideoObject) {
	m.record("video", o.RequestWrapper)
}
func (m *recordingModule) LogAmpObject(o *analytics.AmpObject) { m.record("amp", o.RequestWrapper) }
func (m *recordingModule) LogCookieSyncObject(*analytics.CookieSyncObject) {
	m.record("cookie_sync", nil)
}
func (m *recordingModule) LogSetUIDObject(*analytics.SetUIDObject) { m.record("setuid", nil) }
func (m *recordingModule) LogNotificationEventObject(*analytics.NotificationEvent) {
	m.record("event", nil)
}
func (m *recordingModule) Shutdown() {}

func newRequest(ext string) *openrtb_ext.RequestWrapper {
	request := &openrtb2.BidRequest{ID: "request-id"}
	if ext != "" {
		request.Ext = json.RawMessage(ext)
	}
	return &openrtb_ext.RequestWrapper{BidRequest: request}
}

func newAccount(modules map[string]map[string]interface{}) *config.Account {
	return &config.Account{Analytics: config.AccountAnalytics{Modules: modules}}
}

func logEverything(runner analytics.Runner, account *config.Account) {
	runner.LogAuctionObject(&analytics.AuctionObject{Account: account, RequestWrapper: newRequest("")}, privacy.ActivityControl{})
	runner.LogVideoObject(&analytics.VideoObject{Account: account, RequestWrapper: newRequest("")}, privacy.ActivityControl{})
	runner.LogAmpObject(&analytics.AmpObject{Account: account, RequestWrapper: newRequest("")}, privacy.ActivityControl{})
	runner.LogCookieSyncObject(&analytics.CookieSyncObject{Account: account})
	runner.LogSetUIDObject(&analytics.SetUIDObject{Account: account})
	runner.LogNotificationEventObject(&analytics.NotificationEvent{Account: account}, privacy.ActivityControl{})
}

func TestAccountOptOut(t *testing.T) {
	allCalls := []string{"auction", "video", "amp", "cookie_sync", "setuid", "event"}

	testCases := []struct {
		description string
		account     *config.Account
		expected    []string
	}{
		{description: "no account", expected: allCalls},
		{description: "account without analytics config", account: &config.Account{}, expected: allCalls},
		{
			description: "module settings without enabled",
			account:     newAccount(map[string]map[string]interface{}{"first": {"id": "1"}}),
			expected:    allCalls,
		},
		{
			description: "module enabled",
			account:     newAccount(map[string]map[string]interface{}{"first": {"enabled": true}}),
			expected:    allCalls,
		},
		{
			description: "module disabled",
			account:     newAccount(map[string]map[string]interface{}{"first": {"enabled": false}}),
		},
		{
			description: "module disabled with a string",
			account:     newAccount(map[string]map[string]interface{}{"first": {"enabled": "false"}}),
		},
	}

	for _, test := range testCases {
		t.Run(test.description, func(t *testing.T) {
			first, second := &recordingModule{}, &recordingModule{}

			logEverything(EnabledAnalytics{"first": first, "second": second}, test.account)

			assert.Equal(t, test.expected, first.calls)
			assert.Equal(t, allCalls, second.calls, "other modules are not affected")
		})
	}
}

func TestAccountSettingsInRequest(t *testing.T) {
	testCases := []struct {
		description string
		requestExt  string
		settings    map[string]interface{}
		expectedExt string
	}{
		{
			description: "added to a request without ext",
			settings:    map[string]interface{}{"enabled": true, "id": "account-id"},
			expectedExt: `{"prebid":{"analytics":{"first":{"id":"account-id"}}}}`,
		},
		{
			description: "request takes precedence",
			requestExt:  `{"prebid":{"analytics":{"first":{"id":"request-id","options":{"a":1}}}}}`,
			settings:    map[string]interface{}{"id": "account-id", "sampling": 0.5, "options": map[string]interface{}{"b": 2}},
			expectedExt: `{"prebid":{"analytics":{"first":{"id":"request-id","options":{"a":1,"b":2},"sampling":0.5}}}}`,
		},
		{
			description: "only enabled leaves the request as it is",
			requestExt:  `{"prebid":{"debug":true}}`,
			settings:    map[string]interface{}{"enabled": true},
			expectedExt: `{"prebid":{"debug":true}}`,
		},
	}

	for _, test := range testCases {
		t.Run(test.description, func(t *testing.T) {
			first, second := &recordingModule{}, &recordingModule{}
			ao := &analytics.AuctionObject{
				Account:        newAccount(map[string]map[string]interface{}{"first": test.settings}),
				RequestWrapper: newRequest(test.requestExt),
			}

			EnabledAnalytics{"first": first}.LogAuctionObject(ao, privacy.ActivityControl{})

			assert.Len(t, first.exts, 1)
			assert.JSONEq(t, test.expectedExt, first.exts[0])
			assert.Equal(t, test.requestExt, string(ao.RequestWrapper.Ext), "account settings are not left in the request")

			EnabledAnalytics{"second": second}.LogAuctionObject(ao, privacy.ActivityControl{})
			assert.NotContains(t, second.exts[0], "account-id", "settings do not reach other modules")
		})
	}
}
