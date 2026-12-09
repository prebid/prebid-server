package anzuprebid

import (
	"fmt"
	"net/http"
	"slices"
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
	endpoint *template.Template
}

// Builder builds a new instance of the Anzu Prebid adapter for the given bidder with the given config.
func Builder(_ openrtb_ext.BidderName, config config.Adapter, _ config.Server) (adapters.Bidder, error) {
	endpoint, err := template.New("endpointTemplate").Parse(config.Endpoint)
	if err != nil {
		return nil, fmt.Errorf("unable to parse endpoint url template: %v", err)
	}
	return &adapter{endpoint: endpoint}, nil
}

// MakeRequests sends one request per anzuId, so imps with the same anzuId share a request.
func (a *adapter) MakeRequests(request *openrtb2.BidRequest, _ *adapters.ExtraRequestInfo) ([]*adapters.RequestData, []error) {
	var errs []error
	var ids []string
	groups := make(map[string][]openrtb2.Imp)

	for _, imp := range request.Imp {
		id, err := getAnzuID(imp)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if _, exists := groups[id]; !exists {
			ids = append(ids, id)
		}
		groups[id] = append(groups[id], imp)
	}

	if len(ids) == 0 {
		return nil, errs
	}

	headers := http.Header{}
	headers.Add("Content-Type", "application/json;charset=utf-8")
	headers.Add("Accept", "application/json")
	if request.Device != nil {
		if request.Device.UA != "" {
			headers.Set("User-Agent", request.Device.UA)
		}
		if request.Device.IPv6 != "" {
			headers.Add("X-Forwarded-For", request.Device.IPv6)
		}
		if request.Device.IP != "" {
			headers.Add("X-Forwarded-For", request.Device.IP)
		}
	}

	requests := make([]*adapters.RequestData, 0, len(ids))
	for _, id := range ids {
		uri, err := macros.ResolveMacros(a.endpoint, macros.EndpointTemplateParams{PlacementID: id})
		if err != nil {
			errs = append(errs, err)
			continue
		}

		requestCopy := *request
		requestCopy.Imp = groups[id]

		body, err := jsonutil.Marshal(requestCopy)
		if err != nil {
			errs = append(errs, err)
			continue
		}

		requests = append(requests, &adapters.RequestData{
			Method:  http.MethodPost,
			Uri:     uri,
			Body:    body,
			Headers: headers,
			ImpIDs:  openrtb_ext.GetImpIDs(requestCopy.Imp),
		})
	}

	return requests, errs
}

func (a *adapter) MakeBids(request *openrtb2.BidRequest, requestData *adapters.RequestData, responseData *adapters.ResponseData) (*adapters.BidderResponse, []error) {
	if adapters.IsResponseStatusCodeNoContent(responseData) {
		return nil, nil
	}
	if err := adapters.CheckResponseStatusCodeForErrors(responseData); err != nil {
		return nil, []error{err}
	}

	var response openrtb2.BidResponse
	if err := jsonutil.Unmarshal(responseData.Body, &response); err != nil {
		return nil, []error{err}
	}

	var errs []error
	bidResponse := adapters.NewBidderResponseWithBidsCapacity(len(requestData.ImpIDs))
	if response.Cur != "" {
		bidResponse.Currency = response.Cur
	}
	for _, seatBid := range response.SeatBid {
		for i := range seatBid.Bid {
			bidType, err := getMediaTypeForBid(request.Imp, seatBid.Bid[i])
			if err != nil {
				errs = append(errs, err)
				continue
			}
			bidResponse.Bids = append(bidResponse.Bids, &adapters.TypedBid{
				Bid:     &seatBid.Bid[i],
				BidType: bidType,
			})
		}
	}
	return bidResponse, errs
}

// getAnzuID reads the imp's anzuId bidder param. Its format is enforced by the bidder-params
// schema before the adapter runs: only URL-safe characters, so it can go into the endpoint's
// query unescaped.
func getAnzuID(imp openrtb2.Imp) (string, error) {
	var bidderExt adapters.ExtImpBidder
	if err := jsonutil.Unmarshal(imp.Ext, &bidderExt); err != nil {
		return "", &errortypes.BadInput{Message: fmt.Sprintf("invalid imp.ext for imp %s: %s", imp.ID, err)}
	}
	var anzuExt openrtb_ext.ExtImpAnzuPrebid
	if err := jsonutil.Unmarshal(bidderExt.Bidder, &anzuExt); err != nil {
		return "", &errortypes.BadInput{Message: fmt.Sprintf("invalid imp.ext.bidder for imp %s: %s", imp.ID, err)}
	}
	return anzuExt.AnzuID, nil
}

// getMediaTypeForBid returns the bid's media type: bid.mtype when Anzu sets it, otherwise the
// format of the bid's imp. Prebid Server trims each imp to a single format before calling the
// adapter (multiformat-supported is false), so the imp has exactly one of banner, video and native.
// A bid for an imp that is not in the request is rejected, with or without mtype.
func getMediaTypeForBid(imps []openrtb2.Imp, bid openrtb2.Bid) (openrtb_ext.BidType, error) {
	i := slices.IndexFunc(imps, func(imp openrtb2.Imp) bool { return imp.ID == bid.ImpID })
	if i < 0 {
		return "", &errortypes.BadServerResponse{
			Message: fmt.Sprintf("unable to find impression %s for bid", bid.ImpID),
		}
	}

	switch bid.MType {
	case openrtb2.MarkupBanner:
		return openrtb_ext.BidTypeBanner, nil
	case openrtb2.MarkupVideo:
		return openrtb_ext.BidTypeVideo, nil
	case openrtb2.MarkupNative:
		return openrtb_ext.BidTypeNative, nil
	case 0:
		// No mtype: use the imp's format, below.
	default:
		return "", &errortypes.BadServerResponse{
			Message: fmt.Sprintf("unsupported bid.mtype %d for impression %s", bid.MType, bid.ImpID),
		}
	}

	imp := imps[i]
	switch {
	case imp.Video != nil:
		return openrtb_ext.BidTypeVideo, nil
	case imp.Native != nil:
		return openrtb_ext.BidTypeNative, nil
	default:
		return openrtb_ext.BidTypeBanner, nil
	}
}
