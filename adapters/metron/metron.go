package metron

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/prebid/openrtb/v20/openrtb2"
	"github.com/prebid/prebid-server/v4/adapters"
	"github.com/prebid/prebid-server/v4/config"
	"github.com/prebid/prebid-server/v4/errortypes"
	"github.com/prebid/prebid-server/v4/openrtb_ext"
	"github.com/prebid/prebid-server/v4/util/jsonutil"
)

type adapter struct {
	endpoint string
}

// Builder builds a Metron adapter.
func Builder(_ openrtb_ext.BidderName, cfg config.Adapter, _ config.Server) (adapters.Bidder, error) {
	if strings.TrimSpace(cfg.Endpoint) == "" {
		return nil, fmt.Errorf("metron: endpoint is required")
	}
	return &adapter{endpoint: cfg.Endpoint}, nil
}

// MakeRequests forwards one OpenRTB request to the Metron endpoint.
//
// The Metron site id is written to ext.metron.siteId. Page site and app objects
// are left in place. placementId, when present, is written to imp.tagid and
// imp.ext.placementId. Host-only imp.ext.prebid, imp.ext.bidder, and
// request.ext.prebid are removed. user.buyeruid, eids, consent, schain, and
// floors stay on the request. Host PBS fills buyeruid from the Metron cookie
// sync; this server-to-server call cannot attach the browser cookie. The
// Metron endpoint treats that buyeruid as its exchange user id.
func (a *adapter) MakeRequests(request *openrtb2.BidRequest, _ *adapters.ExtraRequestInfo) ([]*adapters.RequestData, []error) {
	if request == nil || len(request.Imp) == 0 {
		return nil, []error{badInput("metron: request has no impressions")}
	}
	if request.Site == nil && request.App == nil {
		return nil, []error{badInput("metron: request requires a site or app object")}
	}

	var errs []error
	imps := make([]openrtb2.Imp, 0, len(request.Imp))
	var siteID string

	for i := range request.Imp {
		params, err := parseImpParams(&request.Imp[i])
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if siteID == "" {
			siteID = params.SiteID
		} else if params.SiteID != siteID {
			errs = append(errs, badInput(fmt.Sprintf("metron: siteId mismatch: imp %q has %q, request uses %q", request.Imp[i].ID, params.SiteID, siteID)))
			continue
		}

		imp, err := stampImp(request.Imp[i], params.PlacementID)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		imps = append(imps, imp)
	}
	if len(imps) == 0 {
		return nil, errs
	}

	outbound, err := buildOutbound(request, imps, siteID)
	if err != nil {
		errs = append(errs, err)
		return nil, errs
	}
	body, err := jsonutil.Marshal(outbound)
	if err != nil {
		errs = append(errs, err)
		return nil, errs
	}

	headers := http.Header{}
	headers.Set("Content-Type", "application/json;charset=utf-8")
	headers.Set("Accept", "application/json")
	headers.Set("x-openrtb-version", "2.6")

	return []*adapters.RequestData{{
		Method:  http.MethodPost,
		Uri:     a.endpoint,
		Body:    body,
		Headers: headers,
		ImpIDs:  openrtb_ext.GetImpIDs(outbound.Imp),
	}}, errs
}

// MakeBids converts the Metron OpenRTB seatbid response into PBS bids.
// nurl, burl, and lurl are copied so the host auction can fire win, billing,
// and loss notices.
func (a *adapter) MakeBids(request *openrtb2.BidRequest, _ *adapters.RequestData, responseData *adapters.ResponseData) (*adapters.BidderResponse, []error) {
	if adapters.IsResponseStatusCodeNoContent(responseData) {
		return nil, nil
	}
	if err := adapters.CheckResponseStatusCodeForErrors(responseData); err != nil {
		return nil, []error{err}
	}

	var bidResp openrtb2.BidResponse
	if err := jsonutil.Unmarshal(responseData.Body, &bidResp); err != nil {
		return nil, []error{&errortypes.BadServerResponse{Message: "metron: failed to parse response: " + err.Error()}}
	}

	out := adapters.NewBidderResponseWithBidsCapacity(len(request.Imp))
	if bidResp.Cur != "" {
		out.Currency = bidResp.Cur
	}

	var errs []error
	for _, seatBid := range bidResp.SeatBid {
		for i := range seatBid.Bid {
			bid := seatBid.Bid[i]
			if bid.Price <= 0 {
				continue
			}
			if strings.TrimSpace(bid.ImpID) == "" {
				errs = append(errs, &errortypes.BadServerResponse{Message: "metron: bid is missing impid"})
				continue
			}
			bidType, err := metronBidType(bid, request.Imp)
			if err != nil {
				errs = append(errs, &errortypes.BadServerResponse{Message: err.Error()})
				continue
			}
			typed := &adapters.TypedBid{
				Bid:     &bid,
				BidType: bidType,
				BidMeta: metronBidMeta(bid, seatBid.Seat),
			}
			if bidType == openrtb_ext.BidTypeVideo {
				typed.BidVideo = metronBidVideo(bid)
			}
			out.Bids = append(out.Bids, typed)
		}
	}
	return out, errs
}

func parseImpParams(imp *openrtb2.Imp) (openrtb_ext.ExtImpMetron, error) {
	var ext adapters.ExtImpBidder
	if err := jsonutil.Unmarshal(imp.Ext, &ext); err != nil {
		return openrtb_ext.ExtImpMetron{}, badInput(fmt.Sprintf("metron: imp %q failed to parse ext: %s", imp.ID, err.Error()))
	}
	var params openrtb_ext.ExtImpMetron
	if err := jsonutil.Unmarshal(ext.Bidder, &params); err != nil {
		return openrtb_ext.ExtImpMetron{}, badInput(fmt.Sprintf("metron: imp %q failed to parse bidder params: %s", imp.ID, err.Error()))
	}
	params.PlacementID = strings.TrimSpace(params.PlacementID)
	params.SiteID = strings.TrimSpace(params.SiteID)
	params.PublisherID = strings.TrimSpace(params.PublisherID)
	if params.SiteID == "" {
		return openrtb_ext.ExtImpMetron{}, badInput(fmt.Sprintf("metron: imp %q requires siteId", imp.ID))
	}
	if params.PlacementID == "" && strings.TrimSpace(imp.TagID) == "" && impressionPlacementID(imp) == "" {
		return openrtb_ext.ExtImpMetron{}, badInput(fmt.Sprintf("metron: imp %q requires placementId or tagid", imp.ID))
	}
	return params, nil
}

func stampImp(imp openrtb2.Imp, placementID string) (openrtb2.Imp, error) {
	if placementID == "" {
		placementID = impressionPlacementID(&imp)
	}
	if placementID == "" {
		placementID = strings.TrimSpace(imp.TagID)
	}
	if placementID == "" {
		return imp, badInput(fmt.Sprintf("metron: imp %q requires placementId or tagid", imp.ID))
	}
	imp.TagID = placementID

	ext := map[string]json.RawMessage{}
	if len(imp.Ext) > 0 && string(imp.Ext) != "null" {
		if err := jsonutil.Unmarshal(imp.Ext, &ext); err != nil {
			return imp, badInput(fmt.Sprintf("metron: imp %q failed to parse ext: %s", imp.ID, err.Error()))
		}
	}
	encoded, err := jsonutil.Marshal(placementID)
	if err != nil {
		return imp, err
	}
	ext["placementId"] = encoded
	delete(ext, "bidder")
	delete(ext, "prebid")
	raw, err := jsonutil.Marshal(ext)
	if err != nil {
		return imp, err
	}
	imp.Ext = raw
	return imp, nil
}

func impressionPlacementID(imp *openrtb2.Imp) string {
	if imp == nil || len(imp.Ext) == 0 {
		return ""
	}
	var ext struct {
		PlacementID string `json:"placementId"`
	}
	if err := jsonutil.Unmarshal(imp.Ext, &ext); err != nil {
		return ""
	}
	return strings.TrimSpace(ext.PlacementID)
}

func buildOutbound(request *openrtb2.BidRequest, imps []openrtb2.Imp, siteID string) (*openrtb2.BidRequest, error) {
	outbound := *request
	outbound.Imp = imps
	if request.Site != nil {
		site := *request.Site
		outbound.Site = &site
	}
	if request.App != nil {
		app := *request.App
		outbound.App = &app
	}

	ext, err := stampMetronExt(request.Ext, siteID)
	if err != nil {
		return nil, badInput("metron: failed to stamp ext.metron: " + err.Error())
	}
	outbound.Ext = ext
	return &outbound, nil
}

func stampMetronExt(existing json.RawMessage, siteID string) (json.RawMessage, error) {
	root := map[string]json.RawMessage{}
	if len(existing) > 0 && string(existing) != "null" {
		if err := jsonutil.Unmarshal(existing, &root); err != nil {
			return nil, err
		}
	}
	metronExt := map[string]json.RawMessage{}
	if raw := root["metron"]; len(raw) > 0 && string(raw) != "null" {
		if err := jsonutil.Unmarshal(raw, &metronExt); err != nil {
			return nil, err
		}
	}
	siteRaw, err := jsonutil.Marshal(siteID)
	if err != nil {
		return nil, err
	}
	metronExt["siteId"] = siteRaw
	metronExt["entry"] = json.RawMessage(`"s2s"`)
	metronExt["adapter"] = json.RawMessage(`"metron"`)
	metronRaw, err := jsonutil.Marshal(metronExt)
	if err != nil {
		return nil, err
	}
	root["metron"] = metronRaw
	delete(root, "prebid")
	return jsonutil.Marshal(root)
}

func metronBidMeta(bid openrtb2.Bid, seat string) *openrtb_ext.ExtBidPrebidMeta {
	seat = strings.TrimSpace(seat)
	meta := prebidMeta(bid.Ext)
	if meta == nil {
		if len(bid.ADomain) == 0 && seat == "" {
			return nil
		}
		meta = &openrtb_ext.ExtBidPrebidMeta{}
		if len(bid.ADomain) > 0 {
			meta.AdvertiserDomains = bid.ADomain
		}
	}
	if seat != "" {
		if meta.DemandSource == "" {
			meta.DemandSource = seat
		}
		if meta.Seat == "" {
			meta.Seat = seat
		}
	}
	return meta
}

func metronBidVideo(bid openrtb2.Bid) *openrtb_ext.ExtBidPrebidVideo {
	return &openrtb_ext.ExtBidPrebidVideo{Duration: int(bid.Dur)}
}

func prebidMeta(ext json.RawMessage) *openrtb_ext.ExtBidPrebidMeta {
	if len(ext) == 0 {
		return nil
	}
	var parsed struct {
		Prebid struct {
			Meta *openrtb_ext.ExtBidPrebidMeta `json:"meta"`
		} `json:"prebid"`
	}
	if err := jsonutil.Unmarshal(ext, &parsed); err != nil {
		return nil
	}
	return parsed.Prebid.Meta
}

func metronBidType(bid openrtb2.Bid, imps []openrtb2.Imp) (openrtb_ext.BidType, error) {
	switch bid.MType {
	case openrtb2.MarkupBanner:
		return openrtb_ext.BidTypeBanner, nil
	case openrtb2.MarkupVideo:
		return openrtb_ext.BidTypeVideo, nil
	case openrtb2.MarkupNative:
		return openrtb_ext.BidTypeNative, nil
	case openrtb2.MarkupAudio:
		return openrtb_ext.BidTypeAudio, nil
	case 0:
		// Fall through to ext.prebid.type or the request impression.
	default:
		return "", fmt.Errorf("metron: unsupported mediaType %q for bid %s", bid.MType, bid.ImpID)
	}
	if media := prebidMediaType(bid.Ext); media != "" {
		switch media {
		case string(openrtb_ext.BidTypeBanner), string(openrtb_ext.BidTypeVideo), string(openrtb_ext.BidTypeNative), string(openrtb_ext.BidTypeAudio):
			return openrtb_ext.BidType(media), nil
		default:
			return "", fmt.Errorf("metron: unsupported mediaType %q for bid %s", media, bid.ImpID)
		}
	}
	for _, imp := range imps {
		if imp.ID != bid.ImpID {
			continue
		}
		if imp.Video != nil && imp.Banner == nil && imp.Native == nil {
			return openrtb_ext.BidTypeVideo, nil
		}
		if imp.Native != nil && imp.Banner == nil && imp.Video == nil {
			return openrtb_ext.BidTypeNative, nil
		}
		if imp.Audio != nil && imp.Banner == nil && imp.Video == nil && imp.Native == nil {
			return openrtb_ext.BidTypeAudio, nil
		}
		return openrtb_ext.BidTypeBanner, nil
	}
	return openrtb_ext.BidTypeBanner, nil
}

func prebidMediaType(ext json.RawMessage) string {
	if len(ext) == 0 {
		return ""
	}
	var parsed struct {
		Prebid struct {
			Type string `json:"type"`
		} `json:"prebid"`
	}
	if err := jsonutil.Unmarshal(ext, &parsed); err != nil {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(parsed.Prebid.Type))
}

func badInput(message string) error {
	return &errortypes.BadInput{Message: message}
}
