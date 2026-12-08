package fwssp

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"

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

type fwsspImpExt struct {
	CustomSiteSectionId string `json:"custom_site_section_id,omitempty"`
	NetworkId           string `json:"network_id,omitempty"`
	ProfileId           string `json:"profile_id,omitempty"`
	TID                 string `json:"tid,omitempty"`
	TIDT                int    `json:"tidt,omitempty"`
}

type fwsspRequestImpExt struct {
	Bidder openrtb_ext.ImpExtFWSSP `json:"bidder"`
	TID    json.RawMessage         `json:"tid,omitempty"`
	TIDT   json.RawMessage         `json:"tidt,omitempty"`
}

func (a *adapter) MakeRequests(request *openrtb2.BidRequest, reqInfo *adapters.ExtraRequestInfo) ([]*adapters.RequestData, []error) {
	for i := 0; i < len(request.Imp); i++ {
		imp := &request.Imp[i]
		var params fwsspRequestImpExt
		if err := jsonutil.Unmarshal(imp.Ext, &params); err != nil {
			return nil, []error{&errortypes.BadInput{
				Message: fmt.Sprintf("Invalid imp.ext for impression index %d. Error Infomation: %s", i, err.Error()),
			}}
		}

		var tid string
		if err := jsonutil.Unmarshal(params.TID, &tid); err != nil {
			tid = ""
		}
		ext, err := jsonutil.Marshal(&fwsspImpExt{
			CustomSiteSectionId: params.Bidder.CustomSiteSectionId,
			NetworkId:           params.Bidder.NetworkId,
			ProfileId:           params.Bidder.ProfileId,
			TID:                 tid,
			TIDT:                parseTIDT(params.TIDT),
		})
		if err != nil {
			return nil, []error{&errortypes.BadInput{
				Message: fmt.Sprintf("Unable to transfer requestImpExt to Json fomat, %s", err.Error()),
			}}
		}
		imp.Ext = ext
	}

	requestJSON, err := jsonutil.Marshal(request)
	if err != nil {
		return nil, []error{&errortypes.BadInput{
			Message: fmt.Sprintf("Unable to transfer request to Json fomat, %s", err.Error()),
		}}
	}

	headers := http.Header{}
	headers.Add("Componentid", "prebid-go")

	requestData := &adapters.RequestData{
		Method:  http.MethodPost,
		Uri:     a.endpoint,
		Body:    requestJSON,
		Headers: headers,
		ImpIDs:  openrtb_ext.GetImpIDs(request.Imp),
	}
	return []*adapters.RequestData{requestData}, nil
}

func parseTIDT(value json.RawMessage) int {
	if len(value) == 0 {
		return 0
	}

	var tidt int
	if err := jsonutil.Unmarshal(value, &tidt); err == nil {
		return tidt
	}

	var tidtString string
	if err := jsonutil.Unmarshal(value, &tidtString); err != nil {
		return 0
	}
	tidt, err := strconv.Atoi(tidtString)
	if err != nil {
		return 0
	}
	return tidt
}

func (a *adapter) MakeBids(internalRequest *openrtb2.BidRequest, externalRequest *adapters.RequestData, response *adapters.ResponseData) (*adapters.BidderResponse, []error) {
	if adapters.IsResponseStatusCodeNoContent(response) ||
		(response.StatusCode == http.StatusOK && len(response.Body) == 0) {
		return nil, nil
	}

	if err := adapters.CheckResponseStatusCodeForErrors(response); err != nil {
		return nil, []error{err}
	}

	var bidResp openrtb2.BidResponse
	if err := jsonutil.Unmarshal(response.Body, &bidResp); err != nil {
		return nil, []error{err}
	}

	bidResponse := adapters.NewBidderResponseWithBidsCapacity(len(internalRequest.Imp))
	bidResponse.Currency = bidResp.Cur

	for _, seatBid := range bidResp.SeatBid {
		for i := range seatBid.Bid {
			bid := seatBid.Bid[i]
			bidVideo := openrtb_ext.ExtBidPrebidVideo{}
			if len(bid.Cat) > 0 {
				bidVideo.PrimaryCategory = bid.Cat[0]
			}
			if bid.Dur > 0 {
				bidVideo.Duration = int(bid.Dur)
			}
			adTypeBid := &adapters.TypedBid{
				Bid:      &bid,
				BidType:  openrtb_ext.BidTypeVideo,
				BidVideo: &bidVideo,
			}
			bidResponse.Bids = append(bidResponse.Bids, adTypeBid)
		}
	}
	return bidResponse, nil
}

func Builder(bidderName openrtb_ext.BidderName, config config.Adapter, server config.Server) (adapters.Bidder, error) {
	bidder := &adapter{
		config.Endpoint,
	}
	return bidder, nil
}
