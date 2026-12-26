export interface Candle {
  openTime: number;
  open: number;
  high: number;
  low: number;
  close: number;
  volume: number;
  closeTime: number;
}

export interface CandleDataset {
  symbol: string;
  interval: string;
  exchange: string;
  downloadedAt: string;
  candles: Candle[];
}

export interface DatasetInfo {
  file: string;
  symbol: string;
  interval: string;
  exchange: string;
  downloadedAt: string;
  count: number;
  startTime: number;
  endTime: number;
}

export type IndicatorKind = 'sma' | 'ema' | 'rsi' | 'supertrend' | 'rolling_breakout';
export type TrendMode = 'ma14_tick_grid' | 'supertrend' | 'supertrend_dynamic_stop' | 'rolling_breakout' | 'supertrend_resonance' | 'supertrend_reversal' | 'supertrend_reversal_first_only' | 'ma7_high_low' | 'ma7_high_low_opposite_fib' | 'ma8_high_low' | 'ma7_supertrend' | 'ema7_high_low_opposite' | 'ema7_high_low_smoothed_stop' | 'ema7_smoothed_multi_all_in' | 'ema7_high_low_smoothed_slope' | 'ema7_smoothed_intraday_tick' | 'ema7_smoothed_close_tick' | 'ema64_4h_high_low';
export type EntryMode = 'trailing' | 'supertrend_limit' | 'trend_following';
export type PriceSource = 'close' | 'high' | 'low' | 'ohlc4';

export interface IndicatorConfig {
  id: string;
  kind: IndicatorKind;
  period: number;
  multiplier?: number;
  source: PriceSource;
  color: string;
  showSignals?: boolean;
}

export interface Setup {
  direction: 'long' | 'short';
  referencePrice: number;
  atr: number;
  candidate: boolean;
  supertrendDirection: 1 | -1;
}

export interface BacktestEvent {
  timestamp: number;
  price: number;
  type: string;
}

export interface BacktestResult {
  status: 'triggered' | 'timeout' | 'not_activated' | 'no_data';
  symbol: string;
  direction: 'long' | 'short';
  startTime: number;
  activatedAt?: number;
  deadline: number;
  entryTime?: number;
  entryPrice?: number;
  extremePrice?: number;
  triggerPrice?: number;
  threshold?: number;
  remainingRatio?: number;
  ticksScanned: number;
  tickCount: number;
  tickSource: string;
  elapsedMs: number;
  events: BacktestEvent[];
}

export interface MonthlyTrade {
  symbol?: string;
  gridStep?: number;
  gridFills?: Array<{ tickId: number; time: number; price: number; quantity: number }>;
  candleOpenTime: number;
  direction: 'long' | 'short';
  entryTime: number;
  entryPrice: number;
  extremePrice: number;
  stopPrice: number;
  targetPrice: number;
  exitTime: number;
  exitPrice: number;
  exitReason: string;
  pnlR: number;
  riskBudget: number;
  pnl: number;
  equityAfter: number;
  peakAfter: number;
  fillCount: number;
  reversalAddOns?: { time: number; price: number; multiplier: number; pnlR: number }[];
  addOnTime?: number;
  addOnPrice?: number;
  addOnReason?: 'loss_2618_touch' | 'profit_trend_continuation';
}

export interface MonthlyMetrics {
  candidateCount: number;
  activatedCount: number;
  triggeredCount: number;
  timeoutCount: number;
  notActivatedCount: number;
  noDataCount: number;
  skippedOverlap: number;
  rejectedEntryLocation: number;
  addOnCount: number;
  tradeCount: number;
  winCount: number;
  lossCount: number;
  winRate: number;
  avgWinR: number;
  avgLossR: number;
  payoffRatio: number;
  profitFactor: number;
  expectancyR: number;
  totalR: number;
  sharpe: number;
  maxDrawdownR: number;
  tradingDays: number;
  initialCapital: number;
  finalEquity: number;
  peakEquity: number;
  netProfit: number;
  returnPct: number;
  maxDrawdown: number;
  maxDrawdownPct: number;
}

export interface MonthlyBacktestResult {
  symbol: string;
  interval: string;
  reportStart: number;
  reportEnd: number;
  stPeriod: number;
  stMultiplier: number;
  atrPeriod: number;
  targetR: number;
  feeBps: number;
  slippageBps?: number;
  exitMode: 'target_stop' | 'candle_close' | 'trend_reversal' | 'ma_channel_stop' | 'supertrend_dynamic_stop' | 'ma_st_bracket' | 'tick_grid';
  entryMode: EntryMode | 'ma_limit' | 'tick_grid';
  trendMode: TrendMode;
  requireEntryBeyondST: boolean;
  usePeakEquitySizing: boolean;
  capitalDecay?: number;
  initialCapital: number;
  riskFraction: number;
  metrics: MonthlyMetrics;
  trades: MonthlyTrade[];
  candleCount: number;
  tickSource: string;
  elapsedMs: number;
}

export interface CapitalTrade {
  direction: 'long' | 'short';
  entryTime: number;
  entryPrice: number;
  stopPrice: number;
  exitTime: number;
  exitPrice: number;
  exitReason: string;
  quantity: number;
  riskBudget: number;
  pnl: number;
  pnlR: number;
  equityAfter: number;
  peakAfter: number;
  fillCount: number;
  fills: Array<{
    entryTime: number;
    entryPrice: number;
    riskReference: number;
    quantity: number;
    riskBudget: number;
  }>;
}

export interface CapitalBacktestResult {
  symbol: string;
  interval: string;
  reportStart: number;
  reportEnd: number;
  stPeriod: number;
  stMultiplier: number;
  atrPeriod: number;
  stopAtrMultiplier: number;
  riskFraction: number;
  feeBps: number;
  metrics: {
    tradeCount: number;
    fillCount: number;
    addOnCount: number;
    winCount: number;
    lossCount: number;
    winRate: number;
    averageWin: number;
    averageLoss: number;
    payoffRatio: number;
    profitFactor: number;
    sharpeRatio: number;
    initialCapital: number;
    finalEquity: number;
    peakEquity: number;
    netProfit: number;
    returnPct: number;
    maxDrawdown: number;
    maxDrawdownPct: number;
    stoppedCount: number;
    reversalCount: number;
    endOfDataCount: number;
    breakevenCount: number;
    halted: boolean;
    haltReason?: string;
    haltTime?: number;
  };
  trades: CapitalTrade[];
  candleCount: number;
  elapsedMs: number;
}

