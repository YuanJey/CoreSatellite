package marketdata

import (
	"archive/zip"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"coresatellite/backend/internal/domain"
)

type Client struct {
	HTTP     *http.Client
	CacheDir string
}

func NewClient(cacheDir string) *Client {
	return &Client{
		HTTP:     &http.Client{Timeout: 10 * time.Minute},
		CacheDir: cacheDir,
	}
}

func (client *Client) LoadAggTrades(ctx context.Context, symbol string, startMS, endMS int64) ([]domain.Tick, error) {
	if startMS <= 0 || endMS <= startMS {
		return nil, errors.New("invalid tick time range")
	}
	symbol = strings.ToUpper(symbol)
	if !validSymbol(symbol) {
		return nil, errors.New("symbol may contain only A-Z and 0-9")
	}

	startDay := time.UnixMilli(startMS).UTC().Truncate(24 * time.Hour)
	endDay := time.UnixMilli(endMS).UTC().Truncate(24 * time.Hour)
	allTicks := make([]domain.Tick, 0, 50_000)
	for day := startDay; !day.After(endDay); day = day.AddDate(0, 0, 1) {
		ticks, err := client.loadRange(ctx, symbol, day, startMS, endMS)
		if err != nil {
			return nil, fmt.Errorf("load %s aggTrades for %s: %w", symbol, day.Format("2006-01-02"), err)
		}
		allTicks = append(allTicks, ticks...)
	}
	return allTicks, nil
}

func (client *Client) loadRange(ctx context.Context, symbol string, day time.Time, startMS, endMS int64) ([]domain.Tick, error) {
	archiveFile := filepath.Join(client.CacheDir, symbol, day.Format("2006-01-02")+".zip")
	if err := client.ensureArchive(ctx, symbol, day, archiveFile); err != nil {
		return nil, err
	}
	return parseArchive(archiveFile, startMS, endMS)
}

func (client *Client) ensureArchive(ctx context.Context, symbol string, day time.Time, archiveFile string) error {
	if info, err := os.Stat(archiveFile); err == nil && info.Size() > 0 {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(archiveFile), 0o755); err != nil {
		return err
	}
	url := fmt.Sprintf("https://data.binance.vision/data/futures/um/daily/aggTrades/%s/%s-aggTrades-%s.zip", symbol, symbol, day.Format("2006-01-02"))
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	response, err := client.HTTP.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("archive returned %s", response.Status)
	}

	temporary, err := os.CreateTemp(filepath.Dir(archiveFile), ".aggtrades-*.zip")
	if err != nil {
		return err
	}
	temporaryName := temporary.Name()
	defer os.Remove(temporaryName)
	if _, err = io.Copy(temporary, response.Body); err != nil {
		temporary.Close()
		return err
	}
	if err = temporary.Close(); err != nil {
		return err
	}
	return os.Rename(temporaryName, archiveFile)
}

func parseArchive(filename string, startMS, endMS int64) ([]domain.Tick, error) {
	reader, err := zip.OpenReader(filename)
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	if len(reader.File) == 0 {
		return nil, errors.New("empty archive")
	}
	content, err := reader.File[0].Open()
	if err != nil {
		return nil, err
	}
	defer content.Close()

	return parseAggTradesCSV(content, startMS, endMS)
}

func parseAggTradesCSV(reader io.Reader, startMS, endMS int64) ([]domain.Tick, error) {
	records := csv.NewReader(reader)
	records.ReuseRecord = true
	ticks := make([]domain.Tick, 0, 100_000)
	for {
		record, err := records.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		if len(record) < 7 || strings.EqualFold(record[0], "agg_trade_id") {
			continue
		}
		id, errID := strconv.ParseInt(record[0], 10, 64)
		price, errPrice := strconv.ParseFloat(record[1], 64)
		quantity, errQuantity := strconv.ParseFloat(record[2], 64)
		timestamp, errTimestamp := strconv.ParseInt(record[5], 10, 64)
		buyerMaker, errMaker := strconv.ParseBool(strings.ToLower(record[6]))
		if err := errors.Join(errID, errPrice, errQuantity, errTimestamp, errMaker); err != nil {
			return nil, fmt.Errorf("parse aggTrades row: %w", err)
		}
		if timestamp >= startMS && timestamp <= endMS {
			ticks = append(ticks, domain.Tick{ID: id, Timestamp: timestamp, Price: price, Quantity: quantity, BuyerMaker: buyerMaker})
		}
		if timestamp > endMS {
			break
		}
	}
	return ticks, nil
}

func validSymbol(symbol string) bool {
	if symbol == "" {
		return false
	}
	for _, character := range symbol {
		if (character < 'A' || character > 'Z') && (character < '0' || character > '9') {
			return false
		}
	}
	return true
}
