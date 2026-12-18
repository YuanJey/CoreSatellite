package live

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"

	"coresatellite/backend/internal/machannel"
)

type GridSettings struct {
	EMAMode            machannel.GridEMAMode `json:"emaMode"`
	EntryChaseMultiple float64               `json:"entryChaseMultiple"`
	Symbol             string                `json:"symbol"`
	Mode               string                `json:"mode"`
	Base               float64               `json:"base"`
	Target             float64               `json:"target"`
	Step               float64               `json:"step"`
	ATRMultiplier      float64               `json:"atrMultiplier"`
	Multiplier         float64               `json:"multiplier"`
	FeeBps             float64               `json:"feeBps"`
	CooldownSeconds    int                   `json:"cooldownSeconds"`
}

type gridPositionState struct {
	BreakEven bool    `json:"breakEven,omitempty"`
	Step      float64 `json:"step,omitempty"`
	Side      int     `json:"side"`
	Size      float64 `json:"size"`
	Average   float64 `json:"average"`
	Base      float64 `json:"base"`
	Stop      float64 `json:"stop"`
	Layer     int     `json:"layer"`
	LastFill  int64   `json:"lastFill"`
}

type gridIntent struct {
	ID, Kind, Reason  string
	Side              int
	Size, Stop, Limit float64
	Step              float64 `json:"step,omitempty"`
	ATRDistance       float64 `json:"atrDistance,omitempty"`
	SentAt            int64
}

type gridState struct {
	Settings                     *GridSettings `json:"settings,omitempty"`
	Account, Mode, Symbol, Owner string
	Equity, Peak                 float64
	Position                     *gridPositionState
	Pending                      *gridIntent
	CloseReason                  string
	Protection                   string
	ProtectionSentAt             int64
	StoppedDay                   int64
	Halted                       string
}

func gridOwned(owner, id string) bool {
	return owner != "" && strings.HasPrefix(id, owner)
}

func gridSide(side int) string {
	if side > 0 {
		return "long"
	}
	return "short"
}

func gridFinite(x float64) bool   { return !math.IsNaN(x) && !math.IsInf(x, 0) }
func gridFraction(x float64) bool { return positive(x) && x < 1 }

func (s GridSettings) validate() error {
	base, ok := strings.CutSuffix(s.Symbol, "-USDT-SWAP")
	if !ok || base == "" || strings.IndexFunc(base, func(r rune) bool { return (r < 'A' || r > 'Z') && (r < '0' || r > '9') }) >= 0 {
		return errors.New("需要 USDT 永续合约标识")
	}
	if s.Mode != "demo" && s.Mode != "live" {
		return errors.New("交易环境必须为 demo 或 live")
	}
	if !s.EMAMode.Valid() {
		return errors.New("EMA14 模式无效")
	}
	if (!positive(s.Base) || s.Base > 1) || !gridFraction(s.Target) || !gridFraction(s.Step) ||
		!gridFinite(s.EntryChaseMultiple) || s.EntryChaseMultiple < 0 || !gridFinite(s.Multiplier) || s.Multiplier < 1 ||
		!gridFinite(s.ATRMultiplier) || s.ATRMultiplier < 0 ||
		!gridFinite(s.FeeBps) || s.FeeBps < 0 || s.FeeBps >= 10000 ||
		s.CooldownSeconds < 0 || int64(s.CooldownSeconds) > math.MaxInt64/1000 {
		return errors.New("高频网格参数无效")
	}
	return nil
}

func readGridState(path string, cfg GridSettings) (gridState, error) {
	var state gridState
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return gridState{Symbol: cfg.Symbol, Mode: cfg.Mode, Owner: "cg" + rand.Text()[:8]}, nil
	}
	if err != nil {
		return state, err
	}
	if err = json.Unmarshal(data, &state); err != nil {
		return state, err
	}
	symbol := cfg.Symbol
	if state.Settings != nil {
		// Older saved settings inherit the new default while retaining explicit zeroes.
		var raw struct {
			Settings json.RawMessage `json:"settings"`
		}
		if err := json.Unmarshal(data, &raw); err != nil {
			return state, err
		}
		saved := cfg
		if err := json.Unmarshal(raw.Settings, &saved); err != nil {
			return state, err
		}
		state.Settings = &saved
		if err := state.Settings.validate(); err != nil {
			return state, err
		}
		if state.Settings.Mode != cfg.Mode {
			return state, errors.New("保存的设置与交易环境不匹配")
		}
		symbol = state.Settings.Symbol
	}
	if state.Owner == "" || state.Mode != cfg.Mode || state.Symbol != symbol {
		return state, errors.New("状态文件与交易环境或合约不匹配")
	}
	return state, nil
}

func writeGridState(path string, state gridState) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".grid-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	err = json.NewEncoder(file).Encode(state)
	if err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err != nil || closeErr != nil {
		return errors.Join(err, closeErr)
	}
	if err = os.Rename(file.Name(), path); err != nil {
		return err
	}
	parent, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer parent.Close()
	return parent.Sync()
}
