package marketdata

import (
	"strings"
	"testing"
)

func TestParseAggTradesCSVFiltersRequestedWindow(t *testing.T) {
	input := strings.NewReader(`agg_trade_id,price,quantity,first_trade_id,last_trade_id,transact_time,is_buyer_maker
1,100.1,2.5,1,1,1000,true
2,100.2,1.0,2,2,2000,false
3,100.3,3.0,3,3,3000,true
`)
	ticks, err := parseAggTradesCSV(input, 1500, 2500)
	if err != nil {
		t.Fatal(err)
	}
	if len(ticks) != 1 || ticks[0].ID != 2 || ticks[0].Timestamp != 2000 {
		t.Fatalf("unexpected ticks: %+v", ticks)
	}
}
