import type { Candle, EntryMode, IndicatorConfig, PriceSource, Setup, TrendMode } from '../types';

export interface Point {
  time: number;
  value: number;
}

export interface SupertrendPoint extends Point {
  direction: 1 | -1;
}

export const sourceValue = (candle: Candle, source: PriceSource): number => {
  if (source === 'ohlc4') return (candle.open + candle.high + candle.low + candle.close) / 4;
  return candle[source];
};

export function sma(candles: Candle[], period: number, source: PriceSource): Point[] {
  const result: Point[] = [];
  let rolling = 0;
  candles.forEach((candle, index) => {
    rolling += sourceValue(candle, source);
    if (index >= period) rolling -= sourceValue(candles[index - period], source);
    if (index >= period - 1) result.push({ time: candle.openTime / 1000, value: rolling / period });
  });
  return result;
}

export function ema(candles: Candle[], period: number, source: PriceSource): Point[] {
  const result: Point[] = [];
  if (!candles.length) return result;
  const alpha = 2 / (period + 1);
  let current = sourceValue(candles[0], source);
  candles.forEach((candle, index) => {
    const value = sourceValue(candle, source);
    current = index === 0 ? value : value * alpha + current * (1 - alpha);
    if (index >= period - 1) result.push({ time: candle.openTime / 1000, value: current });
  });
  return result;
}

export function atrValues(candles: Candle[], period: number): number[] {
  const result = new Array<number>(candles.length).fill(Number.NaN);
  if (!candles.length) return result;
  let current = candles[0].high - candles[0].low;
  candles.forEach((candle, index) => {
    const previousClose = index ? candles[index - 1].close : candle.close;
    const trueRange = Math.max(
      candle.high - candle.low,
      Math.abs(candle.high - previousClose),
      Math.abs(candle.low - previousClose),
    );
    current = index === 0 ? trueRange : (current * (period - 1) + trueRange) / period;
    if (index >= period - 1) result[index] = current;
  });
  return result;
}

export function rsi(candles: Candle[], period: number): Point[] {
  const result: Point[] = [];
  let gain = 0;
  let loss = 0;
  for (let index = 1; index < candles.length; index++) {
    const change = candles[index].close - candles[index - 1].close;
    const up = Math.max(change, 0);
    const down = Math.max(-change, 0);
    if (index <= period) {
      gain += up;
      loss += down;
      if (index < period) continue;
      gain /= period;
      loss /= period;
    } else {
      gain = (gain * (period - 1) + up) / period;
      loss = (loss * (period - 1) + down) / period;
    }
    const value = loss === 0 ? 100 : 100 - 100 / (1 + gain / loss);
    result.push({ time: candles[index].openTime / 1000, value });
  }
  return result;
}

export function supertrend(candles: Candle[], period: number, multiplier: number): Array<SupertrendPoint | null> {
  const atr = atrValues(candles, period);
  const result: Array<SupertrendPoint | null> = Array.from({ length: candles.length }, () => null);
  let finalUpper = 0;
  let finalLower = 0;
  let direction: 1 | -1 = 1;

  candles.forEach((candle, index) => {
    if (!Number.isFinite(atr[index])) return;
    const middle = (candle.high + candle.low) / 2;
    const basicUpper = middle + multiplier * atr[index];
    const basicLower = middle - multiplier * atr[index];
    if (!result[index - 1]) {
      finalUpper = basicUpper;
      finalLower = basicLower;
    } else {
      const previous = candles[index - 1];
      finalUpper = basicUpper < finalUpper || previous.close > finalUpper ? basicUpper : finalUpper;
      finalLower = basicLower > finalLower || previous.close < finalLower ? basicLower : finalLower;
      if (direction === -1 && candle.close > finalUpper) direction = 1;
      else if (direction === 1 && candle.close < finalLower) direction = -1;
    }
    result[index] = {
      time: candle.openTime / 1000,
      value: direction === 1 ? finalLower : finalUpper,
      direction,
    };
  });
  return result;
}

export function rollingBreakout(candles: Candle[], period: number): Array<SupertrendPoint | null> {
  const result: Array<SupertrendPoint | null> = Array.from({ length: candles.length }, () => null);
  let direction: 1 | -1 | 0 = 0;
  let line = Number.NaN;
  for (let index = period; index < candles.length; index++) {
    let upper = Number.NEGATIVE_INFINITY;
    let lower = Number.POSITIVE_INFINITY;
    for (let lookback = index - period; lookback < index; lookback++) {
      upper = Math.max(upper, candles[lookback].high);
      lower = Math.min(lower, candles[lookback].low);
    }
    const previousDirection: 1 | -1 | 0 = direction;
    const breaksUpper = candles[index].high > upper;
    const breaksLower = candles[index].low < lower;
    if (breaksUpper && !breaksLower) direction = 1;
    else if (breaksLower && !breaksUpper) direction = -1;
    if (direction === 0) continue;
    if (direction !== previousDirection || !Number.isFinite(line)) line = direction === 1 ? lower : upper;
    else line = direction === 1 ? Math.max(line, lower) : Math.min(line, upper);
    result[index] = { time: candles[index].openTime / 1000, value: line, direction };
  }
  return result;
}

const RESONANCE_MULTIPLIERS = [1.272, 1.618, 2.618, 3.272] as const;
const RESONANCE_PERIOD = 7;

export function supertrendResonance(candles: Candle[]): Array<SupertrendPoint | null> {
  const series = RESONANCE_MULTIPLIERS.map((multiplier) => supertrend(candles, RESONANCE_PERIOD, multiplier));
  return candles.map((candle, index) => {
    const points = series.map((values) => values[index]);
    const first = points[0];
    if (!first || points.some((point) => !point || point.direction !== first.direction)) return null;
    return {
      time: candle.openTime / 1000,
      value: points.reduce((sum, point) => sum + point!.value, 0) / points.length,
      direction: first.direction,
    };
  });
}

const trendValues = (candles: Candle[], mode: TrendMode, period: number, multiplier: number) =>
  mode === 'rolling_breakout'
    ? rollingBreakout(candles, period)
    : mode === 'supertrend_resonance'
      ? supertrendResonance(candles)
      : mode.startsWith('supertrend_reversal')
        ? supertrend(candles, 7, 1.272)
        : supertrend(candles, period, multiplier);

export function getSetup(
  candles: Candle[],
  selectedIndex: number,
  mode: TrendMode,
  period: number,
  multiplier: number,
  entryMode: EntryMode,
): Setup | null {
  if (selectedIndex < 1) return null;
  const trend = trendValues(candles, mode, period, multiplier);
  const atr = atrValues(candles, 14);
  const previousTrend = trend[selectedIndex - 1];
  const previousATR = atr[selectedIndex - 1];
  if (!previousTrend || !Number.isFinite(previousATR)) return null;
  const candle = candles[selectedIndex];
  const direction = previousTrend.direction === 1 ? 'long' : 'short';
  const priorDirection = trend[selectedIndex - 2]?.direction ?? 0;
  const candidate = entryMode === 'trend_following'
    ? previousTrend.direction !== priorDirection
    : direction === 'long'
      ? candle.low <= previousTrend.value
      : candle.high >= previousTrend.value;
  return {
    direction,
    referencePrice: previousTrend.value,
    atr: previousATR,
    candidate,
    supertrendDirection: previousTrend.direction,
  };
}

export function indicatorPoints(candles: Candle[], config: IndicatorConfig): Point[] {
  if (config.kind === 'sma') return sma(candles, config.period, config.source);
  if (config.kind === 'ema') return ema(candles, config.period, config.source);
  if (config.kind === 'rsi') return rsi(candles, config.period);
  if (config.kind === 'rolling_breakout') return rollingBreakout(candles, config.period).filter((point): point is SupertrendPoint => point !== null);
  return supertrend(candles, config.period, config.multiplier ?? 3).filter((point): point is SupertrendPoint => point !== null);
}

export function candidateIndexes(
  candles: Candle[],
  mode: TrendMode,
  period: number,
  multiplier: number,
  entryMode: EntryMode,
): Map<number, 'long' | 'short'> {
  const candidates = new Map<number, 'long' | 'short'>();
  const trend = trendValues(candles, mode, period, multiplier);
  for (let index = 1; index < candles.length; index++) {
    const previous = trend[index - 1];
    if (!previous) continue;
    if (entryMode === 'trend_following') {
      const priorDirection = trend[index - 2]?.direction ?? 0;
      if (previous.direction !== priorDirection) {
        candidates.set(candles[index].openTime, previous.direction === 1 ? 'long' : 'short');
      }
      continue;
    }
    if (previous.direction === 1 && candles[index].low <= previous.value) candidates.set(candles[index].openTime, 'long');
    if (previous.direction === -1 && candles[index].high >= previous.value) candidates.set(candles[index].openTime, 'short');
  }
  return candidates;
}

