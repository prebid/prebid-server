package empower

import (
	"fmt"
	"net/http"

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

// Builder builds a new instance of the Empower adapter for the given bidder with the given config.
func Builder(bidderName openrtb_ext.BidderName, config config.Adapter, server config.Server) (adapters.Bidder, error) {
	return &adapter{endpoint: config.Endpoint}, nil
}

// MakeRequests sends all valid imps in one request. Like the Prebid.js adapter,
// imp.tagid carries the zone and imp.ext carries the bidder params.
func (a *adapter) MakeRequests(request *openrtb2.BidRequest, _ *adapters.ExtraRequestInfo) ([]*adapters.RequestData, []error) {
	var errs []error
	imps := make([]openrtb2.Imp, 0, len(request.Imp))

	for _, imp := range request.Imp {
		var bidderExt adapters.ExtImpBidder
		if err := jsonutil.Unmarshal(imp.Ext, &bidderExt); err != nil {
			errs = append(errs, &errortypes.BadInput{Message: fmt.Sprintf("imp %s: invalid ext: %v", imp.ID, err)})
			continue
		}
		var params openrtb_ext.ExtImpEmpower
		if err := jsonutil.Unmarshal(bidderExt.Bidder, &params); err != nil {
			errs = append(errs, &errortypes.BadInput{Message: fmt.Sprintf("imp %s: invalid ext.bidder: %v", imp.ID, err)})
			continue
		}
		imp.TagID = params.Zone.String()
		imp.Ext = bidderExt.Bidder
		imps = append(imps, imp)
	}

	if len(imps) == 0 {
		return nil, errs
	}

	reqCopy := *request
	reqCopy.Imp = imps
	body, err := jsonutil.Marshal(reqCopy)
	if err != nil {
		return nil, append(errs, err)
	}

	headers := http.Header{}
	headers.Add("Content-Type", "application/json;charset=utf-8")
	headers.Add("Accept", "application/json")

	return []*adapters.RequestData{{
		Method:  http.MethodPost,
		Uri:     a.endpoint,
		Body:    body,
		Headers: headers,
		ImpIDs:  openrtb_ext.GetImpIDs(imps),
	}}, errs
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
		return nil, []error{err}
	}

	imps := make(map[string]*openrtb2.Imp, len(request.Imp))
	for i := range request.Imp {
		imps[request.Imp[i].ID] = &request.Imp[i]
	}

	bidResponse := adapters.NewBidderResponseWithBidsCapacity(len(request.Imp))
	if response.Cur != "" {
		bidResponse.Currency = response.Cur
	}
	var errs []error
	for _, seatBid := range response.SeatBid {
		for i := range seatBid.Bid {
			bid := &seatBid.Bid[i]
			imp, ok := imps[bid.ImpID]
			if !ok {
				errs = append(errs, &errortypes.BadServerResponse{Message: fmt.Sprintf("bid %s: unknown impid %s", bid.ID, bid.ImpID)})
				continue
			}
			bidType, err := getBidType(bid, imp)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			bidResponse.Bids = append(bidResponse.Bids, &adapters.TypedBid{Bid: bid, BidType: bidType})
		}
	}
	return bidResponse, errs
}

// getBidType uses bid.mtype when set. Without it, the type is inferred only
// for single-format imps; a multi-format imp is ambiguous and the bid is skipped.
func getBidType(bid *openrtb2.Bid, imp *openrtb2.Imp) (openrtb_ext.BidType, error) {
	switch bid.MType {
	case openrtb2.MarkupBanner:
		return openrtb_ext.BidTypeBanner, nil
	case openrtb2.MarkupVideo:
		return openrtb_ext.BidTypeVideo, nil
	case 0:
		if imp.Banner != nil && imp.Video == nil {
			return openrtb_ext.BidTypeBanner, nil
		}
		if imp.Video != nil && imp.Banner == nil {
			return openrtb_ext.BidTypeVideo, nil
		}
		return "", &errortypes.BadServerResponse{Message: fmt.Sprintf("bid %s: mtype is required for multi-format imp %s", bid.ID, imp.ID)}
	}
	return "", &errortypes.BadServerResponse{Message: fmt.Sprintf("bid %s: unsupported mtype %d", bid.ID, bid.MType)}
}
