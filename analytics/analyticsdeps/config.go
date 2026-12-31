package analyticsdeps

import (
	"encoding/json"

	"github.com/mitchellh/mapstructure"
	"github.com/prebid/prebid-server/v3/util/jsonutil"
)

// DecodeConfig decodes the host config of an analytics module into target, matching keys by json tag.
// Types are converted weakly because values set through PBS_ANALYTICS_* environment variables arrive as strings.
func DecodeConfig(cfg json.RawMessage, target interface{}) error {
	if len(cfg) == 0 {
		return nil
	}

	var values map[string]interface{}
	if err := jsonutil.Unmarshal(cfg, &values); err != nil {
		return err
	}

	decoder, err := mapstructure.NewDecoder(&mapstructure.DecoderConfig{
		TagName:          "json",
		WeaklyTypedInput: true,
		Result:           target,
	})
	if err != nil {
		return err
	}
	return decoder.Decode(values)
}
