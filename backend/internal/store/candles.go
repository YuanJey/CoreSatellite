package store

import (
	"encoding/json"
	"errors"
	"fmt"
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

// LoadMultiAsset15m 按币种名称匹配并加载完整覆盖 [minStart, maxEnd] 区间的 15m K 线数据集。
func (store *CandleStore) LoadMultiAsset15m(symbols []string, minStart, maxEnd int64) (map[string]domain.CandleDataset, error) {
	entries, err := os.ReadDir(store.directory)
	if err != nil {
		return nil, err
	}
	result := make(map[string]domain.CandleDataset, len(symbols))
	for _, sym := range symbols {
		upper := strings.ToUpper(sym)
		var best *domain.CandleDataset
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() || filepath.Ext(name) != ".json" {
				continue
			}
			upperName := strings.ToUpper(name)
			if !strings.HasPrefix(upperName, upper+"-") || !strings.Contains(upperName, "15M") {
				continue
			}
			ds, loadErr := store.Load(name)
			if loadErr != nil || strings.ToUpper(ds.Symbol) != upper || ds.Interval != "15m" || len(ds.Candles) == 0 {
				continue
			}
			if ds.Candles[0].OpenTime <= minStart && ds.Candles[len(ds.Candles)-1].CloseTime >= maxEnd {
				candidate := ds
				// 优先选择 Binance 同源且区间最贴合的数据集
				if best == nil || (strings.Contains(strings.ToLower(candidate.Exchange), "binance") && !strings.Contains(strings.ToLower(best.Exchange), "binance")) ||
					len(candidate.Candles) < len(best.Candles) {
					best = &candidate
				}
			}
		}
		if best == nil {
			return nil, fmt.Errorf("未找到覆盖 2023-01-01 至 2026-11-29 完整区间的 %s 15m 数据集", upper)
		}
		result[upper] = *best
	}
	return result, nil
}
