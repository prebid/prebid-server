package appnerve

import (
	"encoding/json"
	"math"
	"net/http"
	"net/url"
	"strings"

	"github.com/prebid/openrtb/v20/openrtb2"
	"github.com/prebid/prebid-server/v4/adapters"
	"github.com/prebid/prebid-server/v4/config"
	"github.com/prebid/prebid-server/v4/errortypes"
	"github.com/prebid/prebid-server/v4/openrtb_ext"
	"github.com/prebid/prebid-server/v4/util/jsonutil"
)

type adapter struct{ endpoint string }

// Builder builds a new instance of the Appnerve adapter for the given bidder with the given config.
func Builder(_ openrtb_ext.BidderName, cfg config.Adapter, _ config.Server) (adapters.Bidder, error) {
	return &adapter{endpoint: cfg.Endpoint}, nil
}

func (a *adapter) MakeRequests(request *openrtb2.BidRequest, _ *adapters.ExtraRequestInfo) ([]*adapters.RequestData, []error) {
	var requests []*adapters.RequestData
	var errs []error
	headers := requestHeaders(request)
	for _, imp := range request.Imp {
		var fields map[string]json.RawMessage
		if err := jsonutil.Unmarshal(imp.Ext, &fields); err != nil {
			errs = append(errs, &errortypes.BadInput{Message: "invalid impression extension"})
			continue
		}
		var params openrtb_ext.ExtImpAppnerve
		if err := jsonutil.Unmarshal(fields["bidder"], &params); err != nil {
			errs = append(errs, &errortypes.BadInput{Message: "invalid Appnerve parameters"})
			continue
		}
		id := strings.TrimSpace(params.SourceID)
		if id == "" {
			id = strings.TrimSpace(params.PlacementID)
		}
		if id == "" {
			errs = append(errs, &errortypes.BadInput{Message: "sourceId (or placementId) is required"})
			continue
		}
		delete(fields, "bidder")
		ext, err := jsonutil.Marshal(fields)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		imp.Ext = ext
		imp.TagID = id
		copied := *request
		copied.Imp = []openrtb2.Imp{imp}
		body, err := jsonutil.Marshal(copied)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		requests = append(requests, &adapters.RequestData{
			Method:  http.MethodPost,
			Uri:     a.endpoint + "?ssp_id=" + url.QueryEscape(id),
			Body:    body,
			Headers: headers.Clone(),
			ImpIDs:  []string{imp.ID},
		})
	}
	return requests, errs
}

func requestHeaders(request *openrtb2.BidRequest) http.Header {
	headers := http.Header{}
	headers.Set("Content-Type", "application/json")
	headers.Set("Accept", "application/json")
	headers.Set("X-Openrtb-Version", "2.6")
	if request.Device != nil {
		if request.Device.UA != "" {
			headers.Set("User-Agent", request.Device.UA)
		}
		if request.Device.IP != "" {
			headers.Set("X-Forwarded-For", request.Device.IP)
		} else if request.Device.IPv6 != "" {
			headers.Set("X-Forwarded-For", request.Device.IPv6)
		}
	}
	return headers
}

func (a *adapter) MakeBids(request *openrtb2.BidRequest, _ *adapters.RequestData, received *adapters.ResponseData) (*adapters.BidderResponse, []error) {
	if adapters.IsResponseStatusCodeNoContent(received) {
		return nil, nil
	}
	if err := adapters.CheckResponseStatusCodeForErrors(received); err != nil {
		return nil, []error{err}
	}
	var response openrtb2.BidResponse
	if err := jsonutil.Unmarshal(received.Body, &response); err != nil {
		return nil, []error{&errortypes.BadServerResponse{Message: "invalid auction response JSON"}}
	}
	imps := make(map[string]*openrtb2.Imp, len(request.Imp))
	for i := range request.Imp {
		imps[request.Imp[i].ID] = &request.Imp[i]
	}
	result := adapters.NewBidderResponseWithBidsCapacity(1)
	result.Currency = response.Cur
	if result.Currency == "" {
		result.Currency = "USD"
	}
	var errs []error
	for _, seat := range response.SeatBid {
		for _, bid := range seat.Bid {
			imp := imps[bid.ImpID]
			if imp == nil || bid.ID == "" || bid.AdM == "" || bid.Price <= 0 || math.IsNaN(bid.Price) || math.IsInf(bid.Price, 0) {
				errs = append(errs, &errortypes.BadServerResponse{Message: "invalid bid identity, creative or price"})
				continue
			}
			kind, err := bidType(bid, imp)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			copied := bid
			result.Bids = append(result.Bids, &adapters.TypedBid{Bid: &copied, BidType: kind})
		}
	}
	return result, errs
}

func bidType(bid openrtb2.Bid, imp *openrtb2.Imp) (openrtb_ext.BidType, error) {
	var ext struct {
		Prebid struct {
			Type string `json:"type"`
		} `json:"prebid"`
	}
	if len(bid.Ext) > 0 {
		if err := jsonutil.Unmarshal(bid.Ext, &ext); err != nil {
			return "", &errortypes.BadServerResponse{Message: "invalid bid extension"}
		}
	}
	types := map[string]bool{"banner": imp.Banner != nil, "video": imp.Video != nil, "native": imp.Native != nil, "audio": imp.Audio != nil}
	if ext.Prebid.Type != "" {
		if types[ext.Prebid.Type] {
			return openrtb_ext.BidType(ext.Prebid.Type), nil
		}
		return "", &errortypes.BadServerResponse{Message: "unrequested bid media type"}
	}
	var kind string
	count := 0
	for candidate, present := range types {
		if present {
			kind = candidate
			count++
		}
	}
	if count == 1 {
		return openrtb_ext.BidType(kind), nil
	}
	return "", &errortypes.BadServerResponse{Message: "multi-format bid requires ext.prebid.type"}
}
