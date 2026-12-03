// Command echoserver is a fake OpenRTB bidder for the 002_ad_server_deals sample. Prebid Server calls
// it through the echo adapter, whose endpoint the sample config points here, so echoserver runs outside
// Prebid Server like a real bidder. The bidder params of each impression say what to answer, so a
// page can register the echo adapter under several aliases and give each of them a different role:
//
//	{}                                           open market bid, random price
//	{"price": 6}                                 open market bid, fixed price
//	{"price": 4, "dealid": "d1", "deal": {...}}  deal bid; deal is returned as bid.ext.prebid.deal
//	{"nobid": true}                              no bid
package main

import (
	"encoding/json"
	"fmt"
	"html"
	"log"
	"math/rand/v2"
	"net/http"
	"os"
)

type bidRequest struct {
	ID  string `json:"id"`
	Imp []imp  `json:"imp"`
}

type imp struct {
	ID     string `json:"id"`
	Banner *struct {
		Format []struct {
			W int64 `json:"w"`
			H int64 `json:"h"`
		} `json:"format"`
	} `json:"banner"`
	Ext struct {
		Bidder params `json:"bidder"`
	} `json:"ext"`
}

type bid struct {
	ID     string          `json:"id"`
	ImpID  string          `json:"impid"`
	Price  float64         `json:"price"`
	AdM    string          `json:"adm"`
	CrID   string          `json:"crid"`
	W      int64           `json:"w,omitempty"`
	H      int64           `json:"h,omitempty"`
	MType  int             `json:"mtype"`
	DealID string          `json:"dealid,omitempty"`
	Ext    json.RawMessage `json:"ext,omitempty"`
}

// params is imp.ext.bidder: what the page wants echoserver to answer for this impression.
type params struct {
	Price  *float64        `json:"price"`
	DealID string          `json:"dealid"`
	Deal   json.RawMessage `json:"deal"`
	NoBid  bool            `json:"nobid"`
}

func makeBid(imp imp) (bid, bool) {
	p := imp.Ext.Bidder
	if p.NoBid {
		return bid{}, false
	}
	price := 0.5 + rand.Float64()*2
	if p.Price != nil {
		price = *p.Price
	}
	b := bid{
		ID:     fmt.Sprintf("%016x", rand.Uint64()),
		ImpID:  imp.ID,
		Price:  price,
		CrID:   "echoserver",
		DealID: p.DealID,
		MType:  1, // banner
	}
	if imp.Banner != nil && len(imp.Banner.Format) > 0 {
		b.W, b.H = imp.Banner.Format[0].W, imp.Banner.Format[0].H
	}
	label := "open market"
	if p.DealID != "" {
		label = "deal " + html.EscapeString(p.DealID)
	}
	b.AdM = fmt.Sprintf(`<body style="margin:0"><div style="box-sizing:border-box;width:%dpx;height:%dpx;display:flex;flex-direction:column;justify-content:center;align-items:center;gap:6px;background:linear-gradient(135deg,#3b5bdb,#7048e8);color:#fff;font:600 20px sans-serif;text-align:center"><div style="font-size:12px;letter-spacing:2px;opacity:.75">ECHOSERVER</div><div>%s</div><div style="font-size:28px">$%.2f</div></div></body>`, b.W, b.H, label, price)
	if len(p.Deal) > 0 {
		b.Ext = json.RawMessage(`{"prebid":{"deal":` + string(p.Deal) + `}}`)
	}
	return b, true
}

func handleBid(w http.ResponseWriter, r *http.Request) {
	var req bidRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var bids []bid
	for _, imp := range req.Imp {
		if b, ok := makeBid(imp); ok {
			bids = append(bids, b)
		}
	}
	log.Printf("request %s: %d imps, %d bids", req.ID, len(req.Imp), len(bids))
	if len(bids) == 0 {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{
		"id":      req.ID,
		"cur":     "USD",
		"seatbid": []map[string]any{{"bid": bids}},
	})
}

func main() {
	addr := ":8080"
	if port := os.Getenv("PORT"); port != "" {
		addr = ":" + port
	}
	http.HandleFunc("POST /bid", handleBid)
	log.Printf("echoserver listening on %s", addr)
	log.Fatal(http.ListenAndServe(addr, nil))
}
