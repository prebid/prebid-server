package ortb

import (
	"github.com/prebid/prebid-server/v4/config"
	"github.com/prebid/prebid-server/v4/openrtb_ext"
	"github.com/prebid/prebid-server/v4/util/ptrutil"
)

const (
	DefaultPriceGranularityPrecision  = 2
	DefaultTargetingIncludeWinners    = true
	DefaultTargetingIncludeBidderKeys = true
	DefaultSecure                     = int8(1)
)

// SetDefaults applies the server defaults when no account targeting is available.
func SetDefaults(r *openrtb_ext.RequestWrapper, defaultTmax int) error {
	if err := SetTargetingDefaults(r, nil); err != nil {
		return err
	}
	SetImpAndTMaxDefaults(r, defaultTmax)
	return nil
}

// SetImpAndTMaxDefaults sets imp.secure and tmax before AMP uses the timeout for account lookup.
func SetImpAndTMaxDefaults(r *openrtb_ext.RequestWrapper, defaultTmax int) {
	imps := r.GetImp()
	if len(imps) > 0 {
		modified := setDefaultsImp(imps)

		if modified {
			r.SetImp(imps)
		}
	}

	if r.TMax == 0 {
		r.TMax = int64(defaultTmax)
	}
}

// SetTargetingDefaults fills missing fields from the account before applying server defaults.
func SetTargetingDefaults(r *openrtb_ext.RequestWrapper, defaults *config.AccountTargeting) error {
	ext, err := r.GetRequestExt()
	if err != nil {
		return err
	}

	prebid := ext.GetPrebid()
	modified := false
	if defaults != nil && *defaults != (config.AccountTargeting{}) {
		if prebid == nil {
			prebid = &openrtb_ext.ExtRequestPrebid{}
		}
		if prebid.Targeting == nil {
			prebid.Targeting = &openrtb_ext.ExtRequestTargeting{}
		}
		t := prebid.Targeting
		for _, field := range []struct {
			request **bool
			account *bool
		}{
			{&t.IncludeWinners, defaults.IncludeWinners},
			{&t.IncludeBidderKeys, defaults.IncludeBidderKeys},
			{&t.IncludeFormat, defaults.IncludeFormat},
			{&t.PreferDeals, defaults.PreferDeals},
			{&t.AlwaysIncludeDeals, defaults.AlwaysIncludeDeals},
		} {
			if *field.request == nil && field.account != nil {
				*field.request = ptrutil.Clone(field.account)
				modified = true
			}
		}
	}
	if prebid == nil {
		return nil
	}
	if setDefaultsTargeting(prebid.Targeting) {
		modified = true
	}
	if modified {
		ext.SetPrebid(prebid)
	}
	return nil
}

func setDefaultsTargeting(targeting *openrtb_ext.ExtRequestTargeting) bool {
	if targeting == nil {
		return false
	}

	modified := false

	if newPG, updated := setDefaultsPriceGranularity(targeting.PriceGranularity); updated {
		modified = true
		targeting.PriceGranularity = newPG
	}

	// If price granularity is not specified in request then default one should be set.
	// Default price granularity can be overwritten for video, banner or native bid type
	// only in case targeting.MediaTypePriceGranularity.Video|Banner|Native != nil.

	if targeting.MediaTypePriceGranularity != nil {
		if targeting.MediaTypePriceGranularity.Video != nil {
			if newVideoPG, updated := setDefaultsPriceGranularity(targeting.MediaTypePriceGranularity.Video); updated {
				modified = true
				targeting.MediaTypePriceGranularity.Video = newVideoPG
			}
		}
		if targeting.MediaTypePriceGranularity.Banner != nil {
			if newBannerPG, updated := setDefaultsPriceGranularity(targeting.MediaTypePriceGranularity.Banner); updated {
				modified = true
				targeting.MediaTypePriceGranularity.Banner = newBannerPG
			}
		}
		if targeting.MediaTypePriceGranularity.Native != nil {
			if newNativePG, updated := setDefaultsPriceGranularity(targeting.MediaTypePriceGranularity.Native); updated {
				modified = true
				targeting.MediaTypePriceGranularity.Native = newNativePG
			}
		}
	}

	if targeting.IncludeWinners == nil {
		targeting.IncludeWinners = ptrutil.ToPtr(DefaultTargetingIncludeWinners)
		modified = true
	}

	if targeting.IncludeBidderKeys == nil {
		targeting.IncludeBidderKeys = ptrutil.ToPtr(DefaultTargetingIncludeBidderKeys)
		modified = true
	}

	return modified
}

func setDefaultsPriceGranularity(pg *openrtb_ext.PriceGranularity) (*openrtb_ext.PriceGranularity, bool) {
	if pg == nil || len(pg.Ranges) == 0 {
		pg = ptrutil.ToPtr(openrtb_ext.NewPriceGranularityDefault())
		return pg, true
	}

	modified := false

	if pg.Precision == nil {
		pg.Precision = ptrutil.ToPtr(DefaultPriceGranularityPrecision)
		modified = true
	}

	if setDefaultsPriceGranularityRange(pg.Ranges) {
		modified = true
	}

	return pg, modified
}

func setDefaultsPriceGranularityRange(ranges []openrtb_ext.GranularityRange) bool {
	modified := false

	var prevMax float64 = 0
	for i, r := range ranges {
		if ranges[i].Min != prevMax {
			ranges[i].Min = prevMax
			modified = true
		}
		prevMax = r.Max
	}

	return modified
}

func setDefaultsImp(imps []*openrtb_ext.ImpWrapper) bool {
	modified := false

	for _, i := range imps {
		if i != nil && i.Imp != nil && i.Secure == nil {
			i.Secure = ptrutil.ToPtr(DefaultSecure)
			modified = true
		}
	}

	return modified
}
