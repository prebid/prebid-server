package modules

import (
	fiftyonedegreesDevicedetection "github.com/prebid/prebid-server/v4/modules/fiftyonedegrees/devicedetection"
	prebidCtv_vast_enrichment "github.com/prebid/prebid-server/v4/modules/prebid/ctv_vast_enrichment"
	prebidOrtb2blocking "github.com/prebid/prebid-server/v4/modules/prebid/ortb2blocking"
	prebidRulesengine "github.com/prebid/prebid-server/v4/modules/prebid/rulesengine"
	scientiamobileWurfl_devicedetection "github.com/prebid/prebid-server/v4/modules/scientiamobile/wurfl_devicedetection"
	scope3Rtd "github.com/prebid/prebid-server/v4/modules/scope3/rtd"
)

// builders returns mapping between module name and its builder
// vendor and module names are chosen based on the module directory name
func builders() ModuleBuilders {
	return ModuleBuilders{
		"fiftyonedegrees": {
			"devicedetection": fiftyonedegreesDevicedetection.Builder,
		},
		"prebid": {
			"ctv_vast_enrichment": prebidCtv_vast_enrichment.Builder,
			"ortb2blocking":       prebidOrtb2blocking.Builder,
			"rulesengine":         prebidRulesengine.Builder,
		},
		"scientiamobile": {
			"wurfl_devicedetection": scientiamobileWurfl_devicedetection.Builder,
		},
		"scope3": {
			"rtd": scope3Rtd.Builder,
		},
	}
}
