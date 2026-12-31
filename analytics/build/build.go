package build

import (
	"encoding/json"

	"github.com/benbjohnson/clock"
	"github.com/prebid/prebid-server/v4/logger"
	"github.com/prebid/prebid-server/v4/openrtb_ext"
	"github.com/prebid/prebid-server/v4/ortb"
	"github.com/prebid/prebid-server/v4/privacy"

	"github.com/prebid/prebid-server/v4/analytics"
	"github.com/prebid/prebid-server/v4/analytics/analyticsdeps"
	"github.com/prebid/prebid-server/v4/analytics/clients"
)

//go:generate go run ../generator/buildergen.go

// runtimeNames lists the modules whose runtime name differs from their config key. Activity controls
// and ext.prebid.analytics refer to modules by runtime name, so existing names must not change.
var runtimeNames = map[string]string{
	"file": "filelogger",
}

// NewBuilder returns a new analytics module builder.
func NewBuilder() AnalyticsModuleBuilders {
	return builders()
}

type AnalyticsModuleBuilders map[string]AnalyticsModuleBuilderFn

type AnalyticsModuleBuilderFn func(cfg json.RawMessage, deps analyticsdeps.Deps) (analytics.Module, error)

func New(cfg map[string]interface{}) analytics.Runner {
	modules := make(EnabledAnalytics)

	deps := analyticsdeps.Deps{
		HTTPClient: clients.GetDefaultHttpInstance(),
		Clock:      clock.New(),
	}

	for moduleName, buildFn := range NewBuilder() {
		moduleCfg := cfg[moduleName]
		jsonCfg, err := json.Marshal(moduleCfg)
		if err != nil {
			logger.Errorf("Could not parse analytics module %s config: %v", moduleName, err)
			continue
		}
		m, err := buildFn(jsonCfg, deps)
		if err != nil {
			// a log file which cannot be opened has always stopped the server from starting
			if moduleName == "file" {
				logger.Fatalf("Could not initialize analytics module %s: %v", moduleName, err)
			}
			logger.Errorf("Could not initialize analytics module %s: %v", moduleName, err)
			continue
		}
		if m == nil {
			continue
		}
		if name, ok := runtimeNames[moduleName]; ok {
			moduleName = name
		}
		modules[moduleName] = m
	}
	return modules
}

// Collection of all the correctly configured analytics modules - implements the PBSAnalyticsModule interface
type EnabledAnalytics map[string]analytics.Module

func (ea EnabledAnalytics) LogAuctionObject(ao *analytics.AuctionObject, ac privacy.ActivityControl) {
	for name, module := range ea {
		if !enabledByAccount(ao.Account, name) {
			continue
		}
		if isAllowed, cloneBidderReq := evaluateActivities(ao.RequestWrapper, ac, name); isAllowed {
			if cloneBidderReq != nil {
				ao.RequestWrapper = cloneBidderReq
			}
			cloneReq := updateReqWrapperForAnalytics(ao.RequestWrapper, name, cloneBidderReq != nil)
			current := ao.RequestWrapper
			request, err := withAccountConfig(current, ao.Account, name)
			if err != nil {
				logger.Warnf("Could not apply account config of analytics module %s: %v", name, err)
			}
			ao.RequestWrapper = request
			module.LogAuctionObject(ao)
			ao.RequestWrapper = current
			if cloneReq != nil {
				ao.RequestWrapper = cloneReq
			}
		}
	}
}

func (ea EnabledAnalytics) LogVideoObject(vo *analytics.VideoObject, ac privacy.ActivityControl) {
	for name, module := range ea {
		if !enabledByAccount(vo.Account, name) {
			continue
		}
		if isAllowed, cloneBidderReq := evaluateActivities(vo.RequestWrapper, ac, name); isAllowed {
			if cloneBidderReq != nil {
				vo.RequestWrapper = cloneBidderReq
			}
			cloneReq := updateReqWrapperForAnalytics(vo.RequestWrapper, name, cloneBidderReq != nil)
			current := vo.RequestWrapper
			request, err := withAccountConfig(current, vo.Account, name)
			if err != nil {
				logger.Warnf("Could not apply account config of analytics module %s: %v", name, err)
			}
			vo.RequestWrapper = request
			module.LogVideoObject(vo)
			vo.RequestWrapper = current
			if cloneReq != nil {
				vo.RequestWrapper = cloneReq
			}
		}

	}
}

func (ea EnabledAnalytics) LogCookieSyncObject(cso *analytics.CookieSyncObject) {
	for name, module := range ea {
		if !enabledByAccount(cso.Account, name) {
			continue
		}
		module.LogCookieSyncObject(cso)
	}
}

func (ea EnabledAnalytics) LogSetUIDObject(so *analytics.SetUIDObject) {
	for name, module := range ea {
		if !enabledByAccount(so.Account, name) {
			continue
		}
		module.LogSetUIDObject(so)
	}
}

func (ea EnabledAnalytics) LogAmpObject(ao *analytics.AmpObject, ac privacy.ActivityControl) {
	for name, module := range ea {
		if !enabledByAccount(ao.Account, name) {
			continue
		}
		if isAllowed, cloneBidderReq := evaluateActivities(ao.RequestWrapper, ac, name); isAllowed {
			if cloneBidderReq != nil {
				ao.RequestWrapper = cloneBidderReq
			}
			cloneReq := updateReqWrapperForAnalytics(ao.RequestWrapper, name, cloneBidderReq != nil)
			current := ao.RequestWrapper
			request, err := withAccountConfig(current, ao.Account, name)
			if err != nil {
				logger.Warnf("Could not apply account config of analytics module %s: %v", name, err)
			}
			ao.RequestWrapper = request
			module.LogAmpObject(ao)
			ao.RequestWrapper = current
			if cloneReq != nil {
				ao.RequestWrapper = cloneReq
			}
		}
	}
}

func (ea EnabledAnalytics) LogNotificationEventObject(ne *analytics.NotificationEvent, ac privacy.ActivityControl) {
	for name, module := range ea {
		if !enabledByAccount(ne.Account, name) {
			continue
		}
		component := privacy.Component{Type: privacy.ComponentTypeAnalytics, Name: name}
		if ac.Allow(privacy.ActivityReportAnalytics, component, privacy.ActivityRequest{}) {
			module.LogNotificationEventObject(ne)
		}
	}
}

// Shutdown - correctly shutdown all analytics modules and wait for them to finish
func (ea EnabledAnalytics) Shutdown() {
	for _, module := range ea {
		module.Shutdown()
	}
}

func evaluateActivities(rw *openrtb_ext.RequestWrapper, ac privacy.ActivityControl, componentName string) (bool, *openrtb_ext.RequestWrapper) {
	// returned nil request wrapper means that request wrapper was not modified by activities and doesn't have to be changed in analytics object
	// it is needed in order to use one function for all analytics objects with RequestWrapper
	component := privacy.Component{Type: privacy.ComponentTypeAnalytics, Name: componentName}
	if !ac.Allow(privacy.ActivityReportAnalytics, component, privacy.ActivityRequest{}) {
		return false, nil
	}
	blockUserFPD := !ac.Allow(privacy.ActivityTransmitUserFPD, component, privacy.ActivityRequest{})
	blockPreciseGeo := !ac.Allow(privacy.ActivityTransmitPreciseGeo, component, privacy.ActivityRequest{})

	if !blockUserFPD && !blockPreciseGeo {
		return true, nil
	}

	cloneReq := &openrtb_ext.RequestWrapper{
		BidRequest: ortb.CloneBidRequestPartial(rw.BidRequest),
	}

	if blockUserFPD {
		privacy.ScrubUserFPD(cloneReq)
	}
	if blockPreciseGeo {
		ipConf := privacy.IPConf{IPV6: ac.IPv6Config, IPV4: ac.IPv4Config}
		privacy.ScrubGeoAndDeviceIP(cloneReq, ipConf)
	}

	cloneReq.RebuildRequest()
	return true, cloneReq
}

func updateReqWrapperForAnalytics(rw *openrtb_ext.RequestWrapper, adapterName string, isCloned bool) *openrtb_ext.RequestWrapper {
	if rw == nil {
		return nil
	}
	reqExt, _ := rw.GetRequestExt()
	reqExtPrebid := reqExt.GetPrebid()
	if reqExtPrebid == nil {
		return nil
	}

	var cloneReq *openrtb_ext.RequestWrapper
	if !isCloned {
		cloneReq = &openrtb_ext.RequestWrapper{BidRequest: ortb.CloneBidRequestPartial(rw.BidRequest)}
	} else {
		cloneReq = nil
	}

	if len(reqExtPrebid.Analytics) == 0 {
		return cloneReq
	}

	// Remove the entire analytics object if the adapter module is not present
	if _, ok := reqExtPrebid.Analytics[adapterName]; !ok {
		reqExtPrebid.Analytics = nil
	} else {
		reqExtPrebid.Analytics = updatePrebidAnalyticsMap(reqExtPrebid.Analytics, adapterName)
	}
	reqExt.SetPrebid(reqExtPrebid)
	rw.RebuildRequest()

	if cloneReq != nil {
		cloneReq.RebuildRequest()
	}

	return cloneReq
}

func updatePrebidAnalyticsMap(extPrebidAnalytics map[string]json.RawMessage, adapterName string) map[string]json.RawMessage {
	newMap := make(map[string]json.RawMessage)
	if val, ok := extPrebidAnalytics[adapterName]; ok {
		newMap[adapterName] = val
	}
	return newMap
}
