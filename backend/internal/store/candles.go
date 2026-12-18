package store

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"coresatellite/backend/internal/domain"
)

type DatasetInfo struct {
	File       string `json:"file"`
	Symbol     string `json:"symbol"`
	Interval   string `json:"interval"`
	Exchange   string `json:"exchange"`
	Downloaded string `json:"downloadedAt"`
	Count      int    `json:"count"`
	StartTime  int64  `json:"startTime"`
	EndTime    int64  `json:"endTime"`
}

type CandleStore struct {
	directory string
}

func NewCandleStore(directory string) *CandleStore {
	return &CandleStore{directory: directory}
}

func (store *CandleStore) List() ([]DatasetInfo, error) {
	entries, err := os.ReadDir(store.directory)
	if errors.Is(err, os.ErrNotExist) {
		return []DatasetInfo{}, nil
	}
	if err != nil {
		return nil, err
	}
	result := make([]DatasetInfo, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		dataset, err := store.Load(entry.Name())
		if err != nil {
			continue
		}
		info := DatasetInfo{
			File: entry.Name(), Symbol: dataset.Symbol, Interval: dataset.Interval,
			Exchange: dataset.Exchange, Downloaded: dataset.Downloaded, Count: len(dataset.Candles),
		}
		if len(dataset.Candles) > 0 {
			info.StartTime = dataset.Candles[0].OpenTime
			info.EndTime = dataset.Candles[len(dataset.Candles)-1].CloseTime
		}
		result = append(result, info)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Downloaded > result[j].Downloaded })
	return result, nil
}

func (store *CandleStore) Load(filename string) (domain.CandleDataset, error) {
	if filename == "" || filepath.Base(filename) != filename || strings.ContainsAny(filename, `/\\`) {
		return domain.CandleDataset{}, errors.New("invalid dataset filename")
	}
	content, err := os.ReadFile(filepath.Join(store.directory, filename))
	if err != nil {
		return domain.CandleDataset{}, err
	}
	var dataset domain.CandleDataset
	if err = json.Unmarshal(content, &dataset); err != nil {
		return domain.CandleDataset{}, err
	}
	return dataset, nil
}
