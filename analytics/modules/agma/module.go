package agma

import (
	"encoding/json"

	"github.com/prebid/prebid-server/v4/analytics"
	"github.com/prebid/prebid-server/v4/analytics/analyticsdeps"
)

func Builder(cfg json.RawMessage, deps analyticsdeps.Deps) (analytics.Module, error) {
	if deps.HTTPClient == nil || deps.Clock == nil {
		return nil, nil
	}

	var c Config
	if err := analyticsdeps.DecodeConfig(cfg, &c); err != nil {
		return nil, err
	}

	if !c.Enabled || c.Endpoint.Url == "" {
		return nil, nil
	}

	return NewModule(deps.HTTPClient, c, deps.Clock)
}
