import type { BacktestResult, CandleDataset, CapitalBacktestResult, DatasetInfo, EntryMode, MonthlyBacktestResult, TrendMode } from '../types';

async function request<T>(input: RequestInfo, init?: RequestInit): Promise<T> {
  const response = await fetch(input, init);
  const payload = await response.json();
  if (!response.ok) {
    throw new Error(payload.error ?? `请求失败 (${response.status})`);
  }
  return payload as T;
}

export const listDatasets = () => request<DatasetInfo[]>('/api/candle-datasets');

export const loadDataset = (file: string, signal?: AbortSignal) =>
  request<CandleDataset>(`/api/candles?file=${encodeURIComponent(file)}`, { signal });

export interface BacktestRequest {
  symbol: string;
  direction: 'long' | 'short';
  referencePrice: number;
  atr: number;
  baseAtrMultiplier: number;
  timeWeight: number;
  candleOpenTime: number;
  candleCloseTime: number;
  timeoutMs: number;
  minRemainingRatio: number;
  maxRemainingRatio: number;
}

export const runTrailingBacktest = (payload: BacktestRequest) =>
  request<BacktestResult>('/api/backtests/trailing-entry', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(payload),
  });

export type GridEMAMode = 'pause_add' | 'break_even';

export interface TickGridParameters {
  baseNotionalFraction?: number;
  emaMode?: GridEMAMode;
  entryChaseMultiple: number;
  takeProfitFraction: number;
  gridStepFraction: number;
  atrMultiplier?: number;
  addMultiplier: number;
  cooldownSeconds: number;
  slippageBps: number;
}

export interface MonthlyBacktestRequest {
  tickGrid?: TickGridParameters;
  datasetFile: string;
  reportStart: number;
  reportEnd: number;
  stPeriod: number;
  stMultiplier: number;
  atrPeriod: number;
  baseAtrMultiplier: number;
  timeWeight: number;
  timeoutMs: number;
  minRemainingRatio: number;
  maxRemainingRatio: number;
  targetR: number;
  feeBps: number;
  exitMode: 'target_stop' | 'candle_close' | 'trend_reversal';
  entryMode: EntryMode;
  trendMode: TrendMode;
  requireEntryBeyondST: boolean;
  usePeakEquitySizing: boolean;
  capitalDecay?: number;
  initialCapital: number;
  riskFraction: number;
  lossStreakMultiplier?: number;
  lossStreakMaxMultiplier?: number;
}

export const runMonthlyBacktest = (payload: MonthlyBacktestRequest) =>
  request<MonthlyBacktestResult>('/api/backtests/monthly-supertrend', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(payload),
  });

export interface CapitalBacktestRequest {
  datasetFile: string;
  reportStart: number;
  reportEnd: number;
  stPeriod: number;
  stMultiplier: number;
  atrPeriod: number;
  stopAtrMultiplier: number;
  initialCapital: number;
  riskFraction: number;
  feeBps: number;
}

export const runCapitalBacktest = (payload: CapitalBacktestRequest) =>
  request<CapitalBacktestResult>('/api/backtests/one-per-trend', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(payload),
  });

