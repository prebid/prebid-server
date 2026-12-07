package azberry

import (
	"fmt"
	"net/http"
	"net/url"
	"text/template"

	"github.com/prebid/openrtb/v20/openrtb2"
	"github.com/prebid/prebid-server/v4/adapters"
	"github.com/prebid/prebid-server/v4/config"
	"github.com/prebid/prebid-server/v4/errortypes"
	"github.com/prebid/prebid-server/v4/macros"
	"github.com/prebid/prebid-server/v4/openrtb_ext"
	"github.com/prebid/prebid-server/v4/util/jsonutil"
)

type adapter struct {
	endpointTemplate *template.Template
}

// Builder builds a new instance of the Azberry adapter for the given bidder with the given config.
func Builder(_ openrtb_ext.BidderName, cfg config.Adapter, _ config.Server) (adapters.Bidder, error) {
	endpointTemplate, err := template.New("endpointTemplate").Parse(cfg.Endpoint)
	if err != nil {
		return nil, fmt.Errorf("unable to parse endpoint url template: %v", err)
	}
	return &adapter{endpointTemplate: endpointTemplate}, nil
}

func (a *adapter) MakeRequests(request *openrtb2.BidRequest, _ *adapters.ExtraRequestInfo) ([]*adapters.RequestData, []error) {
	// Every ad unit of a publisher carries the same sid, so the first imp's sid
	// stands for the whole request.
	sid, err := readSid(&request.Imp[0])
	if err != nil {
		return nil, []error{err}
	}

	uri, err := macros.ResolveMacros(a.endpointTemplate, macros.EndpointTemplateParams{SourceId: url.QueryEscape(sid)})
	if err != nil {
		return nil, []error{err}
	}

	body, err := jsonutil.Marshal(request)
	if err != nil {
		return nil, []error{err}
	}

	return []*adapters.RequestData{{
		Method:  http.MethodPost,
		Uri:     uri,
		Body:    body,
		Headers: buildHeaders(request.Device),
		ImpIDs:  openrtb_ext.GetImpIDs(request.Imp),
	}}, nil
}

func readSid(imp *openrtb2.Imp) (string, error) {
	var ext adapters.ExtImpBidder
	if err := jsonutil.Unmarshal(imp.Ext, &ext); err != nil {
		return "", &errortypes.BadInput{Message: fmt.Sprintf("imp %s: cannot read imp.ext: %v", imp.ID, err)}
	}

	var params openrtb_ext.ExtImpAzberry
	if err := jsonutil.Unmarshal(ext.Bidder, &params); err != nil {
		return "", &errortypes.BadInput{Message: fmt.Sprintf("imp %s: cannot read imp.ext.bidder: %v", imp.ID, err)}
	}
	return params.SID, nil
}

// buildHeaders passes the user agent and IP on, since the endpoint uses them for
// geo and device lookup.
func buildHeaders(device *openrtb2.Device) http.Header {
	headers := http.Header{}
	headers.Set("Content-Type", "application/json;charset=utf-8")
	headers.Set("Accept", "application/json")
	headers.Set("X-Openrtb-Version", "2.5")

	if device == nil {
		return headers
	}
	if device.UA != "" {
		headers.Set("User-Agent", device.UA)
	}
	for _, ip := range []string{device.IP, device.IPv6} {
		if ip != "" {
			headers.Add("X-Forwarded-For", ip)
		}
	}
	return headers
}

func (a *adapter) MakeBids(request *openrtb2.BidRequest, _ *adapters.RequestData, responseData *adapters.ResponseData) (*adapters.BidderResponse, []error) {
	if adapters.IsResponseStatusCodeNoContent(responseData) {
		return nil, nil
	}
	if err := adapters.CheckResponseStatusCodeForErrors(responseData); err != nil {
		return nil, []error{err}
	}

	var response openrtb2.BidResponse
	if err := jsonutil.Unmarshal(responseData.Body, &response); err != nil {
		return nil, []error{&errortypes.BadServerResponse{Message: err.Error()}}
	}

	impsByID := make(map[string]*openrtb2.Imp, len(request.Imp))
	for i := range request.Imp {
		impsByID[request.Imp[i].ID] = &request.Imp[i]
	}

	bidderResponse := adapters.NewBidderResponseWithBidsCapacity(len(request.Imp))
	if response.Cur != "" {
		bidderResponse.Currency = response.Cur
	}

	var errs []error
	for _, seatBid := range response.SeatBid {
		for i := range seatBid.Bid {
			bid := &seatBid.Bid[i]
			bidType, err := resolveBidType(bid, impsByID[bid.ImpID])
			if err != nil {
				errs = append(errs, err)
				continue
			}
			bidderResponse.Bids = append(bidderResponse.Bids, &adapters.TypedBid{Bid: bid, BidType: bidType})
		}
	}
	return bidderResponse, errs
}

// resolveBidType trusts mtype when it is set. OpenRTB 2.5 responses have no
// mtype, so the bid then takes the type of its imp, as long as the imp asked
// for a single type.
func resolveBidType(bid *openrtb2.Bid, imp *openrtb2.Imp) (openrtb_ext.BidType, error) {
	switch bid.MType {
	case openrtb2.MarkupBanner:
		return openrtb_ext.BidTypeBanner, nil
	case openrtb2.MarkupVideo:
		return openrtb_ext.BidTypeVideo, nil
	case openrtb2.MarkupNative:
		return openrtb_ext.BidTypeNative, nil
	case openrtb2.MarkupAudio:
		// audio is never requested, so falling back to the imp would mislabel it
		return "", &errortypes.BadServerResponse{
			Message: fmt.Sprintf("bid %s on imp %s: audio is not supported", bid.ID, bid.ImpID),
		}
	}

	if imp == nil {
		return "", &errortypes.BadServerResponse{
			Message: fmt.Sprintf("bid %s: no imp with id %s in the request", bid.ID, bid.ImpID),
		}
	}

	var types []openrtb_ext.BidType
	if imp.Banner != nil {
		types = append(types, openrtb_ext.BidTypeBanner)
	}
	if imp.Video != nil {
		types = append(types, openrtb_ext.BidTypeVideo)
	}
	if imp.Native != nil {
		types = append(types, openrtb_ext.BidTypeNative)
	}
	if len(types) != 1 {
		return "", &errortypes.BadServerResponse{
			Message: fmt.Sprintf("bid %s on imp %s: mtype is required when the imp has more than one media type", bid.ID, bid.ImpID),
		}
	}
	return types[0], nil
}
