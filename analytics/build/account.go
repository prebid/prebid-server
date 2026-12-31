package build

import (
	"encoding/json"
	"fmt"

	jsonpatch "gopkg.in/evanphx/json-patch.v5"

	"github.com/prebid/prebid-server/v4/config"
	"github.com/prebid/prebid-server/v4/openrtb_ext"
	"github.com/prebid/prebid-server/v4/ortb"
	"github.com/prebid/prebid-server/v4/util/jsonutil"
)

// enabledByAccount reports whether the account allows the module to receive its traffic.
// The account is nil when a request fails before the account is resolved.
func enabledByAccount(account *config.Account, moduleName string) bool {
	return account == nil || account.Analytics.ModuleEnabled(moduleName)
}

// withAccountConfig returns the request a module should log, which has the account level settings of
// that module merged into ext.prebid.analytics.<module>. Values from the request take precedence.
// The given request is never modified, so the settings reach neither bidders nor other modules.
func withAccountConfig(rw *openrtb_ext.RequestWrapper, account *config.Account, moduleName string) (*openrtb_ext.RequestWrapper, error) {
	if account == nil || rw == nil || rw.BidRequest == nil {
		return rw, nil
	}
	settings := account.Analytics.ModuleSettings(moduleName)
	if len(settings) == 0 {
		return rw, nil
	}

	if err := rw.RebuildRequest(); err != nil {
		return rw, err
	}
	clone := &openrtb_ext.RequestWrapper{BidRequest: ortb.CloneBidRequestPartial(rw.BidRequest)}
	ext, err := clone.GetRequestExt()
	if err != nil {
		return rw, err
	}
	prebid := ext.GetPrebid()
	if prebid == nil {
		prebid = &openrtb_ext.ExtRequestPrebid{}
	}

	merged, err := jsonutil.Marshal(settings)
	if err != nil {
		return rw, fmt.Errorf("invalid account settings: %w", err)
	}
	modules := make(map[string]json.RawMessage, len(prebid.Analytics)+1)
	for name, value := range prebid.Analytics {
		modules[name] = value
	}
	if requested, ok := modules[moduleName]; ok {
		if merged, err = jsonpatch.MergePatch(merged, requested); err != nil {
			return rw, fmt.Errorf("could not merge account settings with the request: %w", err)
		}
	}
	modules[moduleName] = merged

	prebid.Analytics = modules
	ext.SetPrebid(prebid)
	if err := clone.RebuildRequest(); err != nil {
		return rw, err
	}
	return clone, nil
}
