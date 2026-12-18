package live

import (
	"math"
	"testing"

	"coresatellite/backend/internal/domain"
	"coresatellite/backend/internal/machannel"
	"github.com/YuanJey/nexus/pkg/models"
)

func TestGridChartMatchesGridSignalAtDailyClose(t *testing.T) {
	var rows []models.Candle
	var candles []domain.Candle
	for i := int64(1); i <= 17; i++ {
		price := 100 + float64(i)
		row := models.Candle{Ts: i * dayMS, Open: price, High: price + 3, Low: price - 1, Close: price + 2, Confirm: 1}
		rows = append(rows, row)
		candles = append(candles, domain.Candle{OpenTime: row.Ts, CloseTime: row.Ts + dayMS - 1, Open: row.Open, High: row.High, Low: row.Low, Close: row.Close})
	}
	provisional := models.Candle{Ts: 18 * dayMS, Open: 120, High: 160, Low: 100, Close: 150}
	rows = append(rows, provisional)
	bars, err := gridChartBars(rows)
	if err != nil {
		t.Fatal(err)
	}
	signals, err := machannel.ConfirmedGridSignals(candles)
	if err != nil {
		t.Fatal(err)
	}
	signal := signals[provisional.Ts]
	last, open := bars[16], bars[17]
	if bars[12].HighMA != 0 || bars[13].HighMA == 0 || last.HighMA != signal.High || last.LowMA != signal.Low || last.EMA != signal.EMA ||
		open.Confirmed || open.Close != 150 || open.HighMA != 0 || open.LowMA != 0 || open.EMA != 0 {
		t.Fatalf("confirmed bar %+v, signal %+v, provisional bar %+v", last, signal, open)
	}
}

func TestChartIndicatorsUseOnlyConfirmedCandles(t *testing.T) {
	var rows []models.Candle
	for day := 8; day >= 1; day-- {
		row := models.Candle{
			Ts: int64(day) * dayMS, Open: 100, Close: 102, High: 103, Low: 99, Confirm: 1,
		}
		if day == 8 {
			row.High, row.Confirm = 170, 0
		}
		rows = append(rows, row)
	}
	bars, err := chartBars(rows)
	if err != nil {
		t.Fatal(err)
	}
	if len(bars) != 8 || bars[5].HighMA != 0 || bars[6].HighMA != 103 || bars[6].LowMA != 99 ||
		bars[7].Confirmed || bars[7].High != 170 || bars[7].HighMA != 0 || bars[7].LowMA != 0 {
		t.Fatalf("unexpected chart bars: %+v", bars)
	}
}

func TestChartEMA7SmoothedStopIsPublishedAtConfirmedClose(t *testing.T) {
	rows := make([]models.Candle, 19)
	for i := range rows {
		rows[i] = models.Candle{Ts: int64(i+1) * dayMS, Open: 100, High: 102, Low: 98, Close: 100, Confirm: 1}
	}
	rows[17].High, rows[17].Close = 112, 110
	rows[18].High, rows[18].Confirm = 170, 0
	bars, err := chartBars(rows)
	if err != nil {
		t.Fatal(err)
	}
	const stop = 100.0 + 5.0/42.0
	if bars[16].SmoothedStop != 0 || math.Abs(bars[17].SmoothedStop-stop) > 1e-9 ||
		bars[17].HighEMA != 104.5 || bars[17].LowEMA != 98 || bars[18].HighEMA != 0 || bars[18].SmoothedStop != 0 {
		t.Fatal("EMA7 lines or smoothed stop used unconfirmed or insufficient history")
	}
}
