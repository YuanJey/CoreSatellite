package domain

type Candle struct {
	OpenTime  int64   `json:"openTime"`
	Open      float64 `json:"open"`
	High      float64 `json:"high"`
	Low       float64 `json:"low"`
	Close     float64 `json:"close"`
	Volume    float64 `json:"volume"`
	CloseTime int64   `json:"closeTime"`
}

type CandleDataset struct {
	Symbol     string   `json:"symbol"`
	Interval   string   `json:"interval"`
	Exchange   string   `json:"exchange"`
	Downloaded string   `json:"downloadedAt"`
	Candles    []Candle `json:"candles"`
}

type Tick struct {
	ID         int64   `json:"id"`
	Timestamp  int64   `json:"timestamp"`
	Price      float64 `json:"price"`
	Quantity   float64 `json:"quantity"`
	BuyerMaker bool    `json:"buyerMaker"`
}
