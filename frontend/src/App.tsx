import { useCallback, useEffect, useMemo, useState } from 'react';
import { MarketChart } from './components/MarketChart';
import { getSetup } from './lib/indicators';
import { listDatasets, loadDataset, runCapitalBacktest, runMonthlyBacktest, runTrailingBacktest } from './services/api';
import type { GridEMAMode } from './services/api';
import type { BacktestResult, CandleDataset, CapitalBacktestResult, DatasetInfo, EntryMode, IndicatorConfig, IndicatorKind, MonthlyBacktestResult, PriceSource, TrendMode } from './types';
import './styles.css';

const COLORS = ['#f3b85b', '#6f8cff', '#39d9ac', '#dd73ff', '#ff7588', '#55c7ff'];
const DEFAULT_INDICATORS: IndicatorConfig[] = [
  { id: 'st-7-1272', kind: 'supertrend', period: 7, multiplier: 1.272, source: 'close', color: '#55c7ff', showSignals: false },
  { id: 'st-7-1618', kind: 'supertrend', period: 7, multiplier: 1.618, source: 'close', color: '#6f8cff', showSignals: false },
  { id: 'st-7-2618', kind: 'supertrend', period: 7, multiplier: 2.618, source: 'close', color: '#39d9ac', showSignals: false },
  { id: 'st-7-3272', kind: 'supertrend', period: 7, multiplier: 3.272, source: 'close', color: '#dd73ff', showSignals: false },
];

const utcDate = (timestamp: number) => new Date(timestamp).toISOString().slice(0, 10);
const dateTime = (timestamp?: number) => timestamp ? new Date(timestamp).toLocaleString('zh-CN', { hour12: false }) : '—';
const number = (value?: number) => value === undefined ? '—' : value.toLocaleString('en-US', { maximumFractionDigits: 5 });
const signed = (value: number) => `${value >= 0 ? '+' : ''}${value.toFixed(2)}R`;
const signedMoney = (value: number) => `${value >= 0 ? '+' : ''}${value.toLocaleString('en-US', { minimumFractionDigits: 2, maximumFractionDigits: 2 })}`;
const indicatorLabel = (indicator: IndicatorConfig) => indicator.kind === 'rolling_breakout'
  ? `SUPERTREND 2 (${indicator.period})`
  : `${indicator.kind.toUpperCase()} ${indicator.period}${indicator.kind === 'supertrend' ? ` × ${indicator.multiplier}` : ` · ${indicator.source}`}`;
const trendLabel = (mode: TrendMode) => ({
  rolling_breakout: 'Supertrend 2',
  ma14_tick_grid: 'MA14 共振 · 高频网格',
  ma7_high_low: 'MA7 High / Low',
  ma7_high_low_opposite_fib: '日线 MA7 High / Low · 斐波那契止盈',
  ma8_high_low: 'MA8 High / Low',
  ema7_high_low_opposite: '日线 EMA7 High / Low · 对侧止损',
  ema7_high_low_smoothed_stop: '日线 EMA7 High / Low · 平滑线止损',
  ema7_smoothed_multi_all_in: '日线 EMA7 High / Low · 平滑线止损 (多币种全仓)',
  ema7_high_low_smoothed_slope: '日线 EMA7 High / Low · 平滑斜率同向',
  ema7_smoothed_intraday_tick: 'EMA7 平滑线止损 · 盘中突破逐笔',
  ema7_smoothed_close_tick: 'EMA7 平滑线止损 · 收盘确认逐笔',
  ema64_4h_high_low: '4 小时 EMA64 High / Low · 对侧止损',
  ma7_supertrend: 'MA7 + Supertrend 多空挂单',
  supertrend_resonance: 'Supertrend 共振',
  supertrend_reversal: 'Supertrend 逐级反转',
  supertrend_reversal_first_only: 'Supertrend 快线反转 · 只开首仓',
  supertrend_dynamic_stop: 'Supertrend · 动态移动止损',
  supertrend: 'Supertrend',
}[mode]);
const trendOptions: TrendMode[] = [
  'ma14_tick_grid', 'ma7_supertrend', 'ma7_high_low', 'ma7_high_low_opposite_fib', 'ma8_high_low', 'ema7_high_low_opposite', 'ema7_high_low_smoothed_stop', 'ema7_smoothed_multi_all_in', 'ema7_high_low_smoothed_slope',
  'ema7_smoothed_intraday_tick', 'ema7_smoothed_close_tick', 'ema64_4h_high_low',
  'supertrend_resonance', 'supertrend_reversal', 'supertrend_reversal_first_only', 'rolling_breakout', 'supertrend_dynamic_stop', 'supertrend',
];
const MULTI_ASSET_COMMON_START = Date.UTC(2023, 0, 1, 0, 0, 0, 0);
const MULTI_ASSET_COMMON_END = Date.UTC(2026, 10, 30, 0, 0, 0, 0) - 1;
const maChannelPeriod = (mode: TrendMode) => mode === 'ma8_high_low' ? 8 : mode === 'ma7_high_low' ? 7 : undefined;
const isMA7FibMode = (mode: TrendMode) => mode === 'ma7_high_low_opposite_fib';
const isMultiAssetEMA7 = (mode: TrendMode) => mode === 'ema7_smoothed_multi_all_in';
const isEMA7TickReplay = (mode: TrendMode) => mode === 'ema7_smoothed_intraday_tick' || mode === 'ema7_smoothed_close_tick';
const isEMA7Mode = (mode: TrendMode) => mode === 'ema7_high_low_opposite' || mode === 'ema7_high_low_smoothed_stop' || mode === 'ema7_high_low_smoothed_slope' || isEMA7TickReplay(mode);
const isChannelMode = (mode: TrendMode) => maChannelPeriod(mode) !== undefined || isMA7FibMode(mode) || isMultiAssetEMA7(mode) || isEMA7Mode(mode) || mode === 'ema64_4h_high_low';
const channelStopLabel = (mode: TrendMode) => {
  if (isMA7FibMode(mode)) return 'MA7 对侧';
  if (mode === 'ema7_high_low_opposite') return 'EMA7 对侧';
  if (mode === 'ema7_high_low_smoothed_stop' || mode === 'ema7_high_low_smoothed_slope' || isMultiAssetEMA7(mode) || isEMA7TickReplay(mode)) return 'EMA5 / SMA14 平滑线';
  if (mode === 'ema64_4h_high_low') return 'EMA64 对侧';
  return `MA${maChannelPeriod(mode)}`;
};
const exitReasonLabel = (reason: string, mode: TrendMode) => ({
  supertrend_resonance_break: '任意指标反转',
  ma_st_reversal: 'Supertrend 翻向 · 下一根开盘退出',
  ma_st_stop: 'Supertrend 止损',
  ma_st_stop_gap: 'Supertrend 跳空止损',
  ma_st_target: 'MA7 对侧止盈',
  tick_grid_target: '均价止盈',
  tick_grid_break_even: 'EMA14 保本退出',
  tick_grid_stop: 'MA14 止损',
  tick_grid_reverse: '日线共振换向',
  ma_channel_stop: `${channelStopLabel(mode)} 触线止损`,
  ma_channel_stop_gap: `${channelStopLabel(mode)} 跳空止损`,
  ma_fib_trail_stop: '斐波那契阶梯 触线止盈',
  ma_fib_trail_stop_gap: '斐波那契阶梯 跳空止盈',
  st_dynamic_stop: 'Supertrend 触线止损',
  st_dynamic_stop_gap: 'Supertrend 跳空止损',
  btc_sync_stop: 'BTC 平仓同向联动',
  equity_depleted: '全仓资金耗尽',
  fast_supertrend_reversal: '快线反转 · 下一根开盘',
  resonance_break_profit: '共振破坏且浮盈',
  resonance_risk_reversal: 'ST 3.272 反转',
  supertrend_reversal: 'Supertrend 反转',
  rolling_breakout_reversal: 'Supertrend 2 反转',
  end_of_data: '数据结束',
  candle_close: '本 K 收盘',
  stop: '止损',
  target: '止盈',
}[reason] ?? reason);
const addOnReasonLabel = (reason?: string) => reason === 'profit_trend_continuation' ? '浮盈延续' : '浮亏触线';
type BacktestRange = '30d' | '90d' | '1y' | 'all';
type MonthlyCapitalMode = 'decay' | 'peak' | 'r';
const RANGE_OPTIONS: Array<{ value: BacktestRange; label: string; badge: string; days?: number }> = [
  { value: '30d', label: '30天', badge: '30D', days: 30 },
  { value: '90d', label: '90天', badge: '90D', days: 90 },
  { value: '1y', label: '1年', badge: '1Y', days: 365 },
  { value: 'all', label: '全部', badge: 'ALL' },
];

function App() {
  const [datasets, setDatasets] = useState<DatasetInfo[]>([]);
  const [selectedFile, setSelectedFile] = useState('');
  const [loadedDataset, setLoadedDataset] = useState<{ file: string; data: CandleDataset } | null>(null);
  const dataset = loadedDataset?.file === selectedFile ? loadedDataset.data : null;
  const [selectedOpenTime, setSelectedOpenTime] = useState<number>();
  const [indicators, setIndicators] = useState(DEFAULT_INDICATORS);
  const [indicatorKind, setIndicatorKind] = useState<IndicatorKind>('sma');
  const [indicatorSource, setIndicatorSource] = useState<PriceSource>('close');
  const [indicatorPeriod, setIndicatorPeriod] = useState(20);
  const [indicatorMultiplier, setIndicatorMultiplier] = useState(3);
  const [indicatorColor, setIndicatorColor] = useState(COLORS[5]);
  const [showIndicatorSignals, setShowIndicatorSignals] = useState(true);
  const [baseATR, setBaseATR] = useState(0.5);
  const [timeWeight, setTimeWeight] = useState(0.8);
  const [timeoutSeconds, setTimeoutSeconds] = useState(900);
  const [minRemaining, setMinRemaining] = useState(0.15);
  const [maxRemaining, setMaxRemaining] = useState(0.8);
  const [running, setRunning] = useState(false);
  const [result, setResult] = useState<BacktestResult | null>(null);
  const [monthlyRunning, setMonthlyRunning] = useState(false);
  const [monthlyResult, setMonthlyResult] = useState<MonthlyBacktestResult | null>(null);
  const [backtestRange, setBacktestRange] = useState<BacktestRange>('all');
  const [capitalResult, setCapitalResult] = useState<CapitalBacktestResult | null>(null);
  const [stPeriod, setSTPeriod] = useState(7);
  const [stMultiplier, setSTMultiplier] = useState(2);
  const [trendMode, setTrendMode] = useState<TrendMode>('supertrend_resonance');
  const isMASupertrend = trendMode === 'ma7_supertrend';
  const isSTDynamicStop = trendMode === 'supertrend_dynamic_stop';
  const isTickGrid = trendMode === 'ma14_tick_grid';
  const isEMA7Replay = isEMA7TickReplay(trendMode);
  const usesTickRange = isTickGrid || isEMA7Replay;
  const [gridStart, setGridStart] = useState('');
  const [gridEnd, setGridEnd] = useState('');
  const [gridTakeProfit, setGridTakeProfit] = useState(0.5);
  const [gridEMAMode, setGridEMAMode] = useState<GridEMAMode>('pause_add');
  const [gridStep, setGridStep] = useState(1);
  const [gridATRMultiplier, setGridATRMultiplier] = useState(0);
  const [gridChase, setGridChase] = useState(1);
  const [gridMultiplier, setGridMultiplier] = useState(1.5);
  const [gridCooldown, setGridCooldown] = useState(60);
  const [gridSlippage, setGridSlippage] = useState(1);
  const [gridBase, setGridBase] = useState(5);
  const firstCandle = dataset?.candles.at(0);
  const lastCandle = dataset?.candles.at(-1);
  const gridStartDate = gridStart || (firstCandle && lastCandle ? utcDate(Math.max(firstCandle.openTime, lastCandle.openTime - 86_400_000)) : '');
  const gridEndDate = gridEnd || (lastCandle ? utcDate(lastCandle.openTime) : '');
  const gridRangeInvalid = !gridStartDate || !gridEndDate || gridStartDate > gridEndDate;
  const tickDatasetError = usesTickRange && dataset && (dataset.interval !== '1d' || dataset.exchange.toLowerCase().includes('okx'))
    ? '请选择与 Binance 永续逐笔成交对应的 UTC 日线数据集。'
    : '';
  const isMA7Fib = isMA7FibMode(trendMode);
  const isMultiEMA7 = isMultiAssetEMA7(trendMode);
  const isEMA7 = isEMA7Mode(trendMode);
  const isEMA64 = trendMode === 'ema64_4h_high_low';
  const usesEMAChannel = isEMA7 || isEMA64;
  const usesSmoothedSlope = trendMode === 'ema7_high_low_smoothed_slope';
  const usesSmoothedStop = trendMode === 'ema7_high_low_smoothed_stop' || usesSmoothedSlope;
  const ema7ReplayDescription = trendMode === 'ema7_smoothed_intraday_tick'
    ? '盘中首次穿越上一根已确认日线的 EMA7 High / Low 后市价开仓。'
    : '日线收盘确认突破后，在下一 UTC 日第一笔成交市价开仓。';
  const emaSignalInterval = isEMA7 ? '日线' : '4 小时';
  const channelPeriod = maChannelPeriod(trendMode);
  const isMAChannel = isChannelMode(trendMode);
  const channelDatasetError = (isEMA7 || isMA7Fib) && dataset?.interval !== '1d'
    ? '请在页面顶部选择 1d 日线数据集。'
    : isEMA64 && dataset?.interval !== '15m' && dataset?.interval !== '4h'
      ? '请在页面顶部选择 15m 或 4h 数据集。15m 数据能在每根 4 小时 K 线内检查止损。'
      : '';
  const isReversal = trendMode.startsWith('supertrend_reversal');
  const fixedSupertrend = isReversal || trendMode === 'supertrend_resonance';
  const reversalSummary = trendMode === 'supertrend_reversal'
    ? '快线开平仓 · 慢线逐级加仓 · 风险预算 50% / 25% / 25%'
    : '快线开平仓 · 仅用 50% 风险预算开首仓';
  const [targetR, setTargetR] = useState(3);
  const [feeBps, setFeeBps] = useState(5);
  const [exitMode, setExitMode] = useState<'target_stop' | 'candle_close' | 'trend_reversal'>('trend_reversal');
  const [entryMode, setEntryMode] = useState<EntryMode>('trend_following');
  const [requireEntryBeyondST, setRequireEntryBeyondST] = useState(true);
  const [capitalMode, setCapitalMode] = useState<MonthlyCapitalMode>('decay');
  const [capitalDecayInput, setCapitalDecayInput] = useState('0.5');
  const supportsCapitalDecay = isMAChannel || isSTDynamicStop;
  const activeCapitalMode = capitalMode === 'decay' && !supportsCapitalDecay ? 'peak' : capitalMode;
  const usesMonthlyCapital = isTickGrid || activeCapitalMode !== 'r';
  const usesLossStreakSizing = supportsCapitalDecay && activeCapitalMode === 'peak';
  const capitalDecay = activeCapitalMode === 'decay' && !isTickGrid ? Number(capitalDecayInput) : undefined;
  const capitalDecayInvalid = capitalDecay !== undefined && (
    capitalDecayInput === '' || !Number.isFinite(capitalDecay) || capitalDecay < 0 || capitalDecay > 1
  );
  const [monthlyInitialCapital, setMonthlyInitialCapital] = useState(10000);
  const [monthlyRiskPercent, setMonthlyRiskPercent] = useState(1);
  const [lossStreakMultiplier, setLossStreakMultiplier] = useState(1);
  const [lossStreakMaxMultiplier, setLossStreakMaxMultiplier] = useState('');
  const [initialCapital, setInitialCapital] = useState(10000);
  const [riskPercent, setRiskPercent] = useState(1);
  const [stopATR, setStopATR] = useState(2);
  const [error, setError] = useState('');

  const refreshDatasets = useCallback(async () => {
    try {
      const items = await listDatasets();
      setDatasets(items);
      if (items.length) setSelectedFile((current) => current || items[0].file);
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : String(reason));
    }
  }, []);

  useEffect(() => { void refreshDatasets(); }, [refreshDatasets]);
  useEffect(() => {
    if (!selectedFile) return;
    const controller = new AbortController();
    setError('');
    setResult(null);
    setMonthlyResult(null);
    setCapitalResult(null);
    setGridStart('');
    setGridEnd('');
    loadDataset(selectedFile, controller.signal)
      .then((value) => {
        if (controller.signal.aborted) return;
        setLoadedDataset({ file: selectedFile, data: value });
        setSelectedOpenTime(value.candles.at(-1)?.openTime);
      })
      .catch((reason) => {
        if (!controller.signal.aborted) setError(reason instanceof Error ? reason.message : String(reason));
      });
    return () => controller.abort();
  }, [selectedFile]);

  const selectedIndex = useMemo(() => dataset?.candles.findIndex((candle) => candle.openTime === selectedOpenTime) ?? -1, [dataset, selectedOpenTime]);
  const selectedCandle = selectedIndex >= 0 ? dataset?.candles[selectedIndex] : undefined;
  const setup = useMemo(
    () => dataset && !isMAChannel && !isMASupertrend ? getSetup(dataset.candles, selectedIndex, trendMode, stPeriod, stMultiplier, entryMode) : null,
    [dataset, selectedIndex, trendMode, stPeriod, stMultiplier, entryMode, isMAChannel, isMASupertrend],
  );

  const handleSelect = useCallback((openTime: number) => {
    setSelectedOpenTime(openTime);
    setResult(null);
  }, []);

  const addIndicator = () => {
    const id = `${indicatorKind}-${indicatorSource}-${indicatorPeriod}-${Date.now()}`;
    setIndicators((current) => [...current, {
      id, kind: indicatorKind, period: indicatorPeriod, source: indicatorSource,
      multiplier: indicatorKind === 'supertrend' ? indicatorMultiplier : undefined,
      color: indicatorColor,
      showSignals: indicatorKind === 'supertrend' || indicatorKind === 'rolling_breakout' ? showIndicatorSignals : undefined,
    }]);
    setIndicatorColor(COLORS[(indicators.length + 1) % COLORS.length]);
  };

  const runBacktest = async () => {
    if (!dataset || !selectedCandle || !setup) return;
    setRunning(true);
    setError('');
    setResult(null);
    try {
      const output = await runTrailingBacktest({
        symbol: dataset.symbol,
        direction: setup.direction,
        referencePrice: setup.referencePrice,
        atr: setup.atr,
        baseAtrMultiplier: baseATR,
        timeWeight,
        candleOpenTime: selectedCandle.openTime,
        candleCloseTime: selectedCandle.closeTime,
        timeoutMs: timeoutSeconds * 1000,
        minRemainingRatio: minRemaining,
        maxRemainingRatio: maxRemaining,
      });
      setResult(output);
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : String(reason));
    } finally {
      setRunning(false);
    }
  };

  const runMonth = async () => {
    const first = dataset?.candles.at(0);
    const last = dataset?.candles.at(-1);
    if ((!isMultiEMA7 && (!dataset || !first || !last || !selectedFile)) || capitalDecayInvalid || channelDatasetError || tickDatasetError || (usesTickRange && gridRangeInvalid)) return;
    const rangeDays = RANGE_OPTIONS.find((option) => option.value === backtestRange)?.days;
    const baseStart = isMultiEMA7 ? MULTI_ASSET_COMMON_START : first!.openTime;
    const baseEnd = isMultiEMA7 ? MULTI_ASSET_COMMON_END : last!.closeTime;
    const reportStart = usesTickRange ? Date.parse(gridStartDate + 'T00:00:00Z') : rangeDays
      ? Math.max(baseStart, baseEnd - rangeDays * 24 * 60 * 60 * 1000 + 1)
      : baseStart;
    setMonthlyRunning(true);
    setMonthlyResult(null);
    setError('');
    try {
      const output = await runMonthlyBacktest({
        datasetFile: selectedFile,
        reportStart,
        reportEnd: usesTickRange ? Date.parse(gridEndDate + 'T00:00:00Z') + 86_400_000 - 1 : baseEnd,
        stPeriod,
        stMultiplier,
        atrPeriod: isMAChannel ? 7 : isSTDynamicStop ? stPeriod : 14,
        baseAtrMultiplier: baseATR,
        timeWeight,
        timeoutMs: timeoutSeconds * 1000,
        minRemainingRatio: minRemaining,
        maxRemainingRatio: maxRemaining,
        targetR,
        feeBps,
        exitMode,
        entryMode,
        trendMode,
        requireEntryBeyondST: entryMode === 'trailing' && requireEntryBeyondST,
        usePeakEquitySizing: isTickGrid || activeCapitalMode === 'peak',
        capitalDecay,
        initialCapital: monthlyInitialCapital,
        riskFraction: monthlyRiskPercent / 100,
        tickGrid: isTickGrid ? {
          baseNotionalFraction: gridBase / 100,
          emaMode: gridEMAMode,
          entryChaseMultiple: gridChase,
          takeProfitFraction: gridTakeProfit / 100,
          gridStepFraction: gridStep / 100,
          atrMultiplier: gridATRMultiplier,
          addMultiplier: gridMultiplier,
          cooldownSeconds: gridCooldown,
          slippageBps: gridSlippage,
        } : undefined,
        lossStreakMultiplier: usesLossStreakSizing ? lossStreakMultiplier : undefined,
        lossStreakMaxMultiplier: usesLossStreakSizing && lossStreakMaxMultiplier !== '' ? Number(lossStreakMaxMultiplier) : undefined,
      });
      setMonthlyResult(output);
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : String(reason));
    } finally {
      setMonthlyRunning(false);
    }
  };

  const activeRange = RANGE_OPTIONS.find((option) => option.value === backtestRange) ?? RANGE_OPTIONS.at(-1)!;
  const resultUsesCapital = monthlyResult?.usePeakEquitySizing || monthlyResult?.capitalDecay !== undefined;
  const equityDepleted = resultUsesCapital
    ? monthlyResult?.trades.find((trade) => trade.equityAfter <= 0)
    : undefined;

  const runCapital = async () => {
    const first = dataset?.candles.at(0);
    const last = dataset?.candles.at(-1);
    if (!dataset || !first || !last || !selectedFile) return;
    setMonthlyRunning(true);
    setCapitalResult(null);
    setError('');
    try {
      const output = await runCapitalBacktest({
        datasetFile: selectedFile,
        reportStart: first.openTime,
        reportEnd: last.closeTime,
        stPeriod: 10,
        stMultiplier: 3,
        atrPeriod: 14,
        stopAtrMultiplier: stopATR,
        initialCapital,
        riskFraction: riskPercent / 100,
        feeBps,
      });
      setCapitalResult(output);
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : String(reason));
    } finally {
      setMonthlyRunning(false);
    }
  };

  return (
    <div className="app-shell">
      <header className="topbar">
        <div className="brand"><span className="brand-mark">C/S</span><div><b>CoreSatellite</b><small>COARSE → TICK REPLAY</small></div></div>
        <div className="dataset-picker">
          <label>数据集</label>
          <select value={selectedFile} onChange={(event) => setSelectedFile(event.target.value)}>
            {!datasets.length && <option value="">尚未发现 K 线文件</option>}
            {datasets.map((item) => <option key={item.file} value={item.file}>{item.symbol} · {item.interval} · {item.count} bars</option>)}
          </select>
          <button className="ghost-button" onClick={() => void refreshDatasets()}>刷新</button>
        </div>
        <div className="status-pill"><i /> BINANCE ARCHIVE</div>
      </header>

      <main className="workspace">
        <section className="chart-panel panel">
          <div className="panel-heading">
            <div>
              <span className="eyebrow">MARKET REPLAY</span>
              <h1>{dataset?.symbol ?? '等待 K 线'} <em>{dataset?.interval ?? '—'}</em></h1>
            </div>
            <div className="ohlc-strip">
              <span>O <b>{number(selectedCandle?.open)}</b></span><span>H <b>{number(selectedCandle?.high)}</b></span>
              <span>L <b>{number(selectedCandle?.low)}</b></span><span>C <b>{number(selectedCandle?.close)}</b></span>
            </div>
          </div>
          {dataset?.candles.length ? (
            <MarketChart candles={dataset.candles} indicators={indicators} selectedOpenTime={selectedOpenTime} onSelect={handleSelect} />
          ) : (
            <div className="empty-state">
              <span>01</span><h2>先下载一段 K 线</h2>
              <code>python scripts/download_klines.py --symbol BTCUSDT --interval 4h --start 2025-01-01T00:00:00Z --end 2025-03-01T00:00:00Z</code>
              <p>脚本完成后点击右上角“刷新”。</p>
            </div>
          )}
          <div className="chart-legend"><span><i className="dot long" />多头信号</span><span><i className="dot short" />空头信号</span><span><i className="dot selected" />当前选择</span><small>箭头由指标区的 ↑↓ 开关控制</small></div>
        </section>

        <aside className="control-column">
          <section className="panel setup-panel">
            <div className="section-title"><span>01</span><div><b>选中 K 线</b><small>由回测所选趋势指标粗筛</small></div></div>
            <div className="setup-time">{dateTime(selectedCandle?.openTime)}</div>
            {setup ? <>
              <div className={`candidate-badge ${setup.candidate ? 'valid' : 'muted'}`}>{setup.candidate ? '命中候选窗口' : '非候选 K 线'} · {setup.direction === 'long' ? '多头' : '空头'}</div>
              <div className="metric-grid">
                <div><span>参考线</span><b>{number(setup.referencePrice)}</b></div>
                <div><span>ATR(14)</span><b>{number(setup.atr)}</b></div>
                <div><span>趋势方向</span><b>{setup.supertrendDirection === 1 ? 'LONG' : 'SHORT'}</b></div>
                <div><span>收盘时间</span><b>{selectedCandle ? new Date(selectedCandle.closeTime).toLocaleTimeString('zh-CN', { hour12: false }) : '—'}</b></div>
              </div>
            </> : <p className="muted-copy">{trendMode === 'supertrend_resonance' ? '当前 K 线前一根尚未形成四线同向共振。' : (usesEMAChannel || isMA7Fib) ? `策略使用 UTC ${isMA7Fib ? '日线' : emaSignalInterval}收盘确认信号。` : (isMAChannel || isMASupertrend) ? `MA${channelPeriod ?? 7} 策略使用所选数据的周期。` : '指标预热不足，请选择更靠后的 K 线。'}</p>}
          </section>

          <section className="panel parameter-panel">
            <div className="section-title"><span>02</span><div><b>追踪参数</b><small>触线激活，超时自动取消</small></div></div>
            <div className="form-grid">
              <label>基础反弹 ATR<input type="number" step="0.1" min="0.1" value={baseATR} onChange={(e) => setBaseATR(Number(e.target.value))} /></label>
              <label>时间权重<input type="number" step="0.1" min="0" value={timeWeight} onChange={(e) => setTimeWeight(Number(e.target.value))} /></label>
              <label>追踪超时 / 秒<input type="number" step="60" min="1" value={timeoutSeconds} onChange={(e) => setTimeoutSeconds(Number(e.target.value))} /></label>
              <label>剩余时间窗口<input value={`${Math.round(minRemaining * 100)}% — ${Math.round(maxRemaining * 100)}%`} readOnly /></label>
            </div>
            <div className="range-row"><input type="range" min="0" max="0.4" step="0.05" value={minRemaining} onChange={(e) => setMinRemaining(Number(e.target.value))} /><input type="range" min="0.6" max="1" step="0.05" value={maxRemaining} onChange={(e) => setMaxRemaining(Number(e.target.value))} /></div>
            <div className="formula">触发距离 = ATR × ({baseATR.toFixed(2)} + {timeWeight.toFixed(2)} × √剩余比例)</div>
            <button className="primary-button" disabled={!setup || !selectedCandle || running} onClick={() => void runBacktest()}>{running ? '正在下载 Tick 并回放…' : '下载 Tick 并开始精放'}</button>
          </section>

          <section className="panel result-panel">
            <div className="section-title"><span>03</span><div><b>回测结果</b><small>逐笔成交级状态机</small></div></div>
            {result ? <>
              <div className={`result-status ${result.status}`}>{result.status === 'triggered' ? '已触发开仓' : result.status === 'timeout' ? '追踪超时' : result.status === 'not_activated' ? '未触及参考线' : '无 Tick 数据'}</div>
              <div className="metric-grid result-metrics">
                <div><span>开仓价格</span><b>{number(result.entryPrice)}</b></div><div><span>极值</span><b>{number(result.extremePrice)}</b></div>
                <div><span>扫描 Tick</span><b>{result.ticksScanned.toLocaleString()}</b></div><div><span>计算耗时</span><b>{result.elapsedMs} ms</b></div>
              </div>
              <div className="event-list">{result.events.slice(-6).map((event, index) => <div key={`${event.timestamp}-${index}`}><time>{new Date(event.timestamp).toLocaleTimeString('zh-CN', { hour12: false })}</time><span>{event.type}</span><b>{number(event.price)}</b></div>)}</div>
            </> : <p className="muted-copy">选择 K 线并启动回放后，这里展示激活、极值更新、触发或超时事件。</p>}
          </section>
        </aside>

        <section className="indicator-panel panel">
          <div className="section-title"><span>IND</span><div><b>指标图层</b><small>Supertrend 2 仅使用前 N 根已收盘 K 线</small></div></div>
          <div className="indicator-list">{indicators.map((indicator) => {
            const supportsSignals = indicator.kind === 'supertrend' || indicator.kind === 'rolling_breakout';
            return <div className="indicator-chip" key={indicator.id}>
              <label className="indicator-color-swatch" title={`修改${indicatorLabel(indicator)}颜色`}>
                <input type="color" aria-label={`修改${indicatorLabel(indicator)}颜色`} value={indicator.color} onChange={(event) => setIndicators((items) => items.map((item) => item.id === indicator.id ? { ...item, color: event.target.value } : item))} />
                <i style={{ background: indicator.color }} />
              </label>
              <span>{indicatorLabel(indicator)}</span>
              {supportsSignals && <button type="button" className={`signal-toggle ${indicator.showSignals ? 'active' : ''}`} aria-label={`${indicatorLabel(indicator)}信号箭头`} title={indicator.showSignals ? '隐藏信号箭头' : '显示信号箭头'} onClick={() => setIndicators((items) => items.map((item) => item.id === indicator.id ? { ...item, showSignals: !item.showSignals } : item))}>↑↓</button>}
              <button type="button" className="indicator-remove" aria-label={`删除${indicatorLabel(indicator)}`} title="删除指标" onClick={() => setIndicators((items) => items.filter((item) => item.id !== indicator.id))}>×</button>
            </div>;
          })}</div>
          <div className="indicator-builder">
            <select value={indicatorKind} onChange={(e) => setIndicatorKind(e.target.value as IndicatorKind)}><option value="rolling_breakout">Supertrend 2</option><option value="supertrend">Supertrend</option><option value="sma">SMA</option><option value="ema">EMA</option><option value="rsi">RSI</option></select>
            <select value={indicatorSource} disabled={indicatorKind === 'rsi' || indicatorKind === 'supertrend' || indicatorKind === 'rolling_breakout'} onChange={(e) => setIndicatorSource(e.target.value as PriceSource)}><option value="close">Close</option><option value="high">High</option><option value="low">Low</option><option value="ohlc4">OHLC4</option></select>
            <label className="compact-field"><span>{indicatorKind === 'supertrend' ? 'ATR 周期' : indicatorKind === 'rolling_breakout' ? '突破窗口' : '周期'}</span><input aria-label={indicatorKind === 'supertrend' ? 'Supertrend ATR 周期' : indicatorKind === 'rolling_breakout' ? 'Supertrend 2 突破窗口' : '指标周期'} type="number" min="2" max="200" value={indicatorPeriod} onChange={(e) => setIndicatorPeriod(Number(e.target.value))} /></label>
            {indicatorKind === 'supertrend' && <label className="compact-field"><span>倍数</span><input aria-label="Supertrend 倍数" type="number" min="0.1" max="20" step="0.1" value={indicatorMultiplier} onChange={(e) => setIndicatorMultiplier(Number(e.target.value))} /></label>}
            <label className="compact-field color-field"><span>颜色</span><input type="color" aria-label="新指标颜色" value={indicatorColor} onChange={(event) => setIndicatorColor(event.target.value)} /></label>
            {(indicatorKind === 'supertrend' || indicatorKind === 'rolling_breakout') && <label className="compact-field signal-field"><span>信号箭头</span><span><input type="checkbox" checked={showIndicatorSignals} onChange={(event) => setShowIndicatorSignals(event.target.checked)} /> 显示</span></label>}
            <button onClick={addIndicator}>+ 添加指标</button>
          </div>
        </section>

        <section className="monthly-panel panel">
          <div className="monthly-head">
            <div className="section-title"><span>{usesTickRange ? 'TICK' : activeRange.badge}</span><div><b>{isMultiEMA7 ? 'BTC + ETH + SOL 永续 · ' : dataset?.symbol ? `${dataset.symbol} 永续 · ` : ''}{trendLabel(trendMode)} 趋势回测</b><small>{monthlyResult ? `${dateTime(monthlyResult.reportStart)} → ${dateTime(monthlyResult.reportEnd)}` : isMultiEMA7 ? 'BTC + ETH + SOL (1429 天) · UTC 日线信号 + 15m 日内对齐精放 · BTC 止损同向联动 · 三币均分总风险' : isSTDynamicStop ? `Supertrend(${stPeriod}, ${stMultiplier}) 动态移动止损 · 无固定止盈 · 止损后下一根开盘价继续开仓` : isEMA7Replay ? ema7ReplayDescription : isTickGrid ? '三线日线定方向 · 逐笔回放网格' : isMASupertrend ? 'ST(10,3) 定方向 · MA7 Low 挂多 / High 挂空 · 动态止盈止损' : isMA7Fib ? '日线收盘确认 · 对侧 MA7 锁定初始止损 · 1.618 / 2.618 / 3.618… 阶梯上移止盈 · 日线 ATR(7) 定仓下限' : usesEMAChannel ? `${emaSignalInterval}收盘确认 · ${usesSmoothedSlope ? '平滑线斜率同向确认 · EMA(5, OHLC4) 经 SMA(14) 平滑止损' : usesSmoothedStop ? 'EMA(5, OHLC4) 经 SMA(14) 平滑止损' : '对侧 EMA 移动止损'} · 日线 ATR(7) 定仓下限` : isMAChannel ? `收盘越线 · 下一根开盘建仓 · 同侧 MA${channelPeriod} 移动止损 · 定仓距离最小 ATR(7)` : isReversal ? reversalSummary : trendMode === 'supertrend_resonance' ? '首仓 50% · 浮亏触线或浮盈四线延续时补齐 50% · ST 3.272 反转止损' : '收盘确认突破 · 下一根开盘建仓 · 反向突破收盘退出'}</small></div></div>
            <div className="monthly-controls">
              {usesTickRange ? <>
                <label>开始日期 / UTC<input type="date" value={gridStartDate} min={firstCandle && utcDate(firstCandle.openTime)} max={gridEndDate} onChange={(event) => { setGridStart(event.target.value); setMonthlyResult(null); }} /></label>
                <label>结束日期 / UTC<input type="date" value={gridEndDate} min={gridStartDate} max={lastCandle && utcDate(lastCandle.openTime)} onChange={(event) => { setGridEnd(event.target.value); setMonthlyResult(null); }} /></label>
              </> : <div className="range-control"><span>回测区间</span><div>{RANGE_OPTIONS.map((option) => <button type="button" className={backtestRange === option.value ? 'active' : ''} key={option.value} onClick={() => { setBacktestRange(option.value); setMonthlyResult(null); }}>{option.label}</button>)}</div></div>}
              <label>趋势指标
                <select value={trendMode} onChange={(event) => {
                  const mode = event.target.value as TrendMode;
                  setTrendMode(mode);
                  if (mode === 'ma14_tick_grid' || mode === 'supertrend_dynamic_stop') {
                    setEntryMode('trend_following');
                    setExitMode('trend_reversal');
                  } else if (mode === 'ma7_supertrend') {
                    setEntryMode('supertrend_limit');
                    setExitMode('target_stop');
                  } else if (isChannelMode(mode) || mode === 'supertrend_resonance' || mode.startsWith('supertrend_reversal')) {
                    setSTPeriod(7);
                    setEntryMode('trend_following');
                    setExitMode('trend_reversal');
                  }
                  setMonthlyResult(null);
                }}>
                  {trendOptions.map((mode) => <option key={mode} value={mode}>{trendLabel(mode)}</option>)}
                </select>
              </label>
              {!fixedSupertrend && !isMAChannel && !isMASupertrend && !isTickGrid && <label>{trendMode === 'rolling_breakout' ? '突破窗口' : 'ST ATR 周期'}<input type="number" min="2" max="100" value={stPeriod} onChange={(event) => setSTPeriod(Number(event.target.value))} /></label>}
              {fixedSupertrend && <div className="resonance-spec"><span>固定参数</span><b>7 × 1.272 / 1.618 / 2.618 / 3.272</b></div>}
              {trendMode === 'supertrend_resonance' && <div className="resonance-spec"><span>分批风险</span><b>首仓 50% + 条件加仓 50%</b></div>}
              {fixedSupertrend && <div className="resonance-spec"><span>风险定距</span><b>{isReversal ? '成交价距 ST 3.272，最小 ATR(7)' : '成交价 ↔ ST 3.272'}</b></div>}
              {(trendMode === 'supertrend' || isSTDynamicStop) && <label>ST 倍数<input type="number" min="0.1" max="20" step="0.1" value={stMultiplier} onChange={(event) => setSTMultiplier(Number(event.target.value))} /></label>}
              {!isMAChannel && !isMASupertrend && !isTickGrid && !isSTDynamicStop && <label>止盈<input type="number" min="0.1" max="20" step="0.5" value={targetR} disabled={exitMode !== 'target_stop'} onChange={(event) => setTargetR(Number(event.target.value))} /></label>}
              <label>单边费率 / bps<input type="number" min="0" max="100" step="0.5" value={feeBps} onChange={(event) => setFeeBps(Number(event.target.value))} /></label>
              {!isMAChannel && !isMASupertrend && !isTickGrid && !isSTDynamicStop && <label>退出方式<select value={exitMode} disabled={entryMode === 'trend_following'} onChange={(event) => setExitMode(event.target.value as 'target_stop' | 'candle_close' | 'trend_reversal')}><option value="trend_reversal">{isReversal ? '快线反转后下一根开盘' : '趋势反转收盘'}</option><option value="candle_close">本 K 收盘</option><option value="target_stop">止盈 / 止损</option></select></label>}
              {!isMAChannel && !isMASupertrend && !isTickGrid && !isSTDynamicStop && <label>入场方式<select value={entryMode} disabled={fixedSupertrend} onChange={(event) => { const mode = event.target.value as EntryMode; setEntryMode(mode); if (mode === 'trend_following') setExitMode('trend_reversal'); }}><option value="trend_following">趋势确认追踪</option><option value="supertrend_limit">趋势线挂单</option><option value="trailing">插针追踪</option></select></label>}
              {!isTickGrid && entryMode === 'trailing' && <label className="check-field"><span>开仓位置</span><span><input type="checkbox" checked={requireEntryBeyondST} onChange={(event) => setRequireEntryBeyondST(event.target.checked)} /> 必须在线外</span></label>}
              {!isTickGrid && <label>资金模式<select value={activeCapitalMode} onChange={(event) => { setCapitalMode(event.target.value as MonthlyCapitalMode); setMonthlyResult(null); }}>
                {supportsCapitalDecay && <option value="decay">资金衰减定仓</option>}
                <option value="peak">历史峰值定仓</option>
                <option value="r">按 R 统计</option>
              </select></label>}
              {capitalDecay !== undefined && <label title="0 使用全部盈利复利，0.5 使用一半盈利，1 按初始资金定仓。资金低于初始资金时按当前资金定仓。">资金衰减系数<input type="number" min="0" max="1" step="any" aria-invalid={capitalDecayInvalid} value={capitalDecayInput} onChange={(event) => { setCapitalDecayInput(event.target.value); setMonthlyResult(null); }} /></label>}
              {usesMonthlyCapital && <label>初始资金<input type="number" min="100" step="1000" value={monthlyInitialCapital} onChange={(event) => setMonthlyInitialCapital(Number(event.target.value))} /></label>}
              {!isTickGrid && usesMonthlyCapital && <label>{isMultiEMA7 ? '三币总风险 / % (各1/3)' : capitalDecay !== undefined ? '每笔基础风险 / %' : trendMode === 'supertrend_resonance' ? '单笔总风险 / %' : '每笔峰值风险 / %'}<input type="number" min="0.1" max="20" step="0.1" value={monthlyRiskPercent} onChange={(event) => setMonthlyRiskPercent(Number(event.target.value))} /></label>}
              {usesLossStreakSizing && <label title="按扣费后的单笔盈亏计算。亏损后累乘，盈利或保本后重置为 1 倍。">连亏仓位乘数<input type="number" min="1" step="any" value={lossStreakMultiplier || ''} onChange={(event) => { setLossStreakMultiplier(Number(event.target.value)); setMonthlyResult(null); }} /></label>}
              {usesLossStreakSizing && <label>连亏仓位上限<input type="number" min="1" step="any" placeholder="不设上限" value={lossStreakMaxMultiplier} onChange={(event) => { setLossStreakMaxMultiplier(event.target.value); setMonthlyResult(null); }} /></label>}
              {isTickGrid && <>
                <label>初始名义仓位 / %<input type="number" min="0.01" max="100" step="0.1" value={gridBase} onChange={(event) => setGridBase(Number(event.target.value))} /></label>
                <label>EMA14 逆向处理<select value={gridEMAMode} onChange={(event) => { setGridEMAMode(event.target.value as GridEMAMode); setMonthlyResult(null); }}>
                  <option value="pause_add">暂停加仓</option>
                  <option value="break_even">继续加仓 · 保本退出</option>
                </select></label>
                <label>均价止盈 / %<input type="number" min="0.01" max="99" step="0.01" value={gridTakeProfit} onChange={(event) => setGridTakeProfit(Number(event.target.value))} /></label>
                <label>最低网格间距 / %<input type="number" min="0.01" max="99" step="0.01" value={gridStep} onChange={(event) => { setGridStep(Number(event.target.value)); setMonthlyResult(null); }} /></label>
                <label title="0 为固定百分比；按首仓成交价换算并固定整组间距">日线 ATR14 倍数<input type="number" min="0" step="any" value={gridATRMultiplier} onChange={(event) => { setGridATRMultiplier(Number(event.target.value)); setMonthlyResult(null); }} /></label>
                <label>首仓追价上限 / 通道倍数<input type="number" min="0" step="any" title="0 为关闭，止盈重开也检查" value={gridChase} onChange={(event) => setGridChase(Number(event.target.value))} /></label>
                <label>每层加仓倍率<input type="number" min="1" step="0.1" value={gridMultiplier} onChange={(event) => setGridMultiplier(Number(event.target.value))} /></label>
                <label>最短加仓间隔 / 秒<input type="number" min="0" step="1" value={gridCooldown} onChange={(event) => setGridCooldown(Number(event.target.value))} /></label>
                <label>市价滑点 / bps<input type="number" min="0" step="0.1" value={gridSlippage} onChange={(event) => setGridSlippage(Number(event.target.value))} /></label>
              </>}
              <button className="primary-button monthly-run" disabled={(!isMultiEMA7 && !dataset) || capitalDecayInvalid || Boolean(channelDatasetError || tickDatasetError) || (usesTickRange && gridRangeInvalid) || (!usesTickRange && !isMultiEMA7 && dataset?.interval !== '1h' && entryMode === 'trailing') || (usesLossStreakSizing && (lossStreakMultiplier < 1 || (lossStreakMaxMultiplier !== '' && Number(lossStreakMaxMultiplier) < 1))) || monthlyRunning} onClick={() => void runMonth()}>{monthlyRunning ? '正在读取行情并回测…' : usesTickRange ? '运行逐笔回测' : `运行${activeRange.label}回测`}</button>
            </div>
          </div>
          {monthlyResult ? <>
            <div className="monthly-metrics">
              <div><span>交易 / 加仓</span><b>{monthlyResult.metrics.tradeCount} / {monthlyResult.metrics.addOnCount}</b><small>{monthlyResult.metrics.winCount} 胜 · {monthlyResult.metrics.lossCount} 负 · {monthlyResult.trendMode === 'ma14_tick_grid' ? `${monthlyResult.metrics.rejectedEntryLocation ?? 0} 次首仓追价拦截` : `${monthlyResult.metrics.candidateCount} 候选`}</small></div>
              <div><span>胜率</span><b>{(monthlyResult.metrics.winRate * 100).toFixed(2)}%</b><small>有效开仓口径</small></div>
              <div><span>平均盈亏</span><b>{monthlyResult.metrics.avgWinR.toFixed(2)} / {Math.abs(monthlyResult.metrics.avgLossR).toFixed(2)}R</b><small>平均盈利 / 平均亏损</small></div>
              <div><span>盈亏比</span><b>{monthlyResult.metrics.payoffRatio.toFixed(2)}</b><small>Profit Factor {monthlyResult.metrics.profitFactor.toFixed(2)}</small></div>
              {resultUsesCapital
                ? <div><span>最终资金 / 净收益</span>{equityDepleted
                  ? <><b className="negative">资金耗尽</b><small>{dateTime(equityDepleted.exitTime)} · 首次平仓权益 ≤ 0</small></>
                  : <><b>{number(monthlyResult.metrics.finalEquity)}</b><small>{signedMoney(monthlyResult.metrics.netProfit)} USDT · {(monthlyResult.metrics.returnPct * 100).toFixed(2)}%</small></>}</div>
                : <div><span>总收益 / 期望</span><b>{signed(monthlyResult.metrics.totalR)}</b><small>{signed(monthlyResult.metrics.expectancyR)} / 笔</small></div>}
              <div><span>年化 Sharpe</span><b>{monthlyResult.metrics.sharpe.toFixed(2)}</b><small>UTC 日 R · √365</small></div>
              {resultUsesCapital
                ? <div><span>最大资金回撤</span><b>{number(monthlyResult.metrics.maxDrawdown)}</b><small>{(monthlyResult.metrics.maxDrawdownPct * 100).toFixed(2)}% · 峰值 {number(monthlyResult.metrics.peakEquity)}</small></div>
                : <div><span>最大回撤</span><b>{monthlyResult.metrics.maxDrawdownR.toFixed(2)}R</b><small>R 曲线 · {monthlyResult.exitMode === 'ma_channel_stop' ? '1R = 止损价差与 ATR(7) 中的较大值' : monthlyResult.exitMode === 'supertrend_dynamic_stop' ? `1R = 止损价差与 ATR(${monthlyResult.stPeriod}) 中的较大值` : '1R = 入场 ATR'}</small></div>}
              <div><span>耗时</span><b>{(monthlyResult.elapsedMs / 1000).toFixed(1)}s</b><small>{isMultiAssetEMA7(monthlyResult.trendMode) ? '三币 15m 日内精放 · BTC 同向联动' : monthlyResult.trendMode === 'supertrend_dynamic_stop' ? `ST(${monthlyResult.stPeriod}, ${monthlyResult.stMultiplier}) 动态移损 · 次根续开` : isEMA7TickReplay(monthlyResult.trendMode) ? `Binance 逐笔回放 · 单边滑点 ${monthlyResult.slippageBps} bps` : monthlyResult.trendMode === 'ma14_tick_grid' ? 'UTC 日线信号 · Binance 逐笔回放' : monthlyResult.trendMode === 'ema64_4h_high_low' ? `4h 收盘信号 · ${monthlyResult.interval} 模拟成交` : monthlyResult.exitMode === 'ma_channel_stop' ? '收盘突破 · 移动止损' : <>{monthlyResult.trendMode === 'ma7_supertrend' ? 'MA7 限价入场' : monthlyResult.entryMode === 'trend_following' ? '趋势确认追踪' : monthlyResult.entryMode === 'supertrend_limit' ? '趋势线挂单' : '插针追踪'} · {monthlyResult.exitMode === 'candle_close' ? '本 K 收盘' : monthlyResult.exitMode === 'trend_reversal' ? '趋势反转' : '止盈止损'}</>}</small></div>
            </div>
            <div className="trade-table">
              <div className="trade-row trade-header"><span>{isEMA7TickReplay(monthlyResult.trendMode) ? '入场时间' : '候选 K 线'} · {monthlyResult.trades.length} 笔</span><span>方向</span><span>首仓 / 加仓</span><span>退出</span><span>原因</span><span>收益</span></div>
              {monthlyResult.trades.slice().reverse().map((trade) => <div className="trade-row" key={`${trade.symbol ?? ''}-${trade.gridFills?.[0]?.tickId ?? trade.entryTime}-${trade.direction}`}>
                <time>{dateTime(isEMA7TickReplay(monthlyResult.trendMode) ? trade.entryTime : trade.candleOpenTime)}</time><span className={trade.direction}>{trade.symbol ? `${trade.symbol.replace('USDT', '')} · ` : ''}{trade.direction.toUpperCase()}</span><b title={trade.gridStep ? `本组网格间距 ${number(100 * trade.gridStep)}%` : undefined}>{number(trade.entryPrice)}{trade.gridFills ? trade.gridFills.slice(1).map((fill) => ` + ${number(fill.price)}`) : trade.reversalAddOns ? trade.reversalAddOns.map((fill) => ` + ${number(fill.price)} (ST ${fill.multiplier})`).join('') : trade.fillCount > 1 ? ` + ${number(trade.addOnPrice)} (${addOnReasonLabel(trade.addOnReason)})` : ''}</b><b>{number(trade.exitPrice)}</b><span>{exitReasonLabel(trade.exitReason, monthlyResult.trendMode)}</span><strong title={resultUsesCapital ? `${trade.gridFills ? '首仓预计止损金额' : '本笔风险预算'} ${number(trade.riskBudget)}` : undefined} className={trade.pnlR >= 0 ? 'positive' : 'negative'}>{signed(trade.pnlR)}{resultUsesCapital ? ` · ${signedMoney(trade.pnl)}` : ''}</strong>
              </div>)}
            </div>
          </> : <div className="monthly-empty">{isMultiEMA7 ? '自动加载 BTCUSDT、ETHUSDT、SOLUSDT 2023-01-01 至 2026-11-29（1429 天）对齐的 15m 数据集：聚合 UTC 日线生成 EMA7 High / Low 与平滑止损线，盘中按 15m 粒度推进；各币独立开仓并均分 1/3 总风险预算，当 BTC 在某根 15m 触发止损时，按该 15m 收盘价同步平掉与 BTC 同方向的在场持仓。' : isSTDynamicStop ? `使用自定义 Supertrend(${stPeriod}, ${stMultiplier})，不设固定止盈，止损随每根收盘确认的 Supertrend 线单向移动。当前 K 线盘中触发止损后，按该根 K 线收盘确认的最新趋势方向在下一根 K 线开盘价继续开仓（插针未翻向则同向续开，收盘翻向则顺新趋势反手开仓）。` : isEMA7Replay ? (tickDatasetError || `${ema7ReplayDescription} 平滑止损在日线收盘确认后单向更新，当日止损后暂停开仓，市价成交单边模拟滑点 1 bps。`) : isTickGrid ? (tickDatasetError || (gridEMAMode === 'break_even' ? '逆向触及确认日线 EMA14 后继续按网格评估加仓，整组止盈改为含双边手续费和模拟滑点的保本价。' : '逆向触及确认日线 EMA14 时暂停加仓，整组按持仓均价止盈。')) : isMASupertrend ? '每根 K 线使用上一根确认的指标价挂单。持仓每根收盘更新 Supertrend 止损和对侧 MA7 止盈，下一根生效。Supertrend 翻向后下一根开盘退出，同根双触发时止损优先。' : isMA7Fib ? (channelDatasetError || '日线收盘突破 MA7 High 次日开盘做多（初始止损锁定 MA7 Low），跌破 MA7 Low 次日开盘做空（初始止损锁定 MA7 High）。以初始对侧止损为 0、开仓价为 1 构建斐波那契坐标：触达 1.618 移止损至 1.0 保本，触达 2.618 移至 1.618，触达 3.618 移至 2.618，逐级上移止盈。') : usesEMAChannel ? (channelDatasetError || (usesSmoothedSlope ? '日线收盘突破 EMA7 High 且平滑止损线上行时做多，跌破 EMA7 Low 且平滑止损线下行时做空，过滤逆斜率粘连期假突破。多空共用 OHLC4 的 EMA(5) 经 SMA(14) 平滑后的止损线，第 19 根日线收盘后可开仓，下一根开盘成交，止损只向保护方向移动。' : usesSmoothedStop ? '日线收盘突破 EMA7 High 做多，跌破 EMA7 Low 做空。两边共用 OHLC4 的 EMA(5) 经 SMA(14) 平滑后的止损线。下一根开盘成交，止损只向保护方向移动。' : `${emaSignalInterval}收盘突破 High 做多，止损跟随 Low。跌破 Low 做空，止损跟随 High。下一根开盘成交，止损只向保护方向移动。`)) : isMAChannel ? `收盘高于 MA${channelPeriod} High 做多，低于 MA${channelPeriod} Low 做空。下一根开盘成交，盘中先检查原止损，收盘后多单只上调、空单只下调。` : isReversal ? 'ST 1.272 翻转开仓或平仓，ST 1.618、2.618 按顺序确认加仓。信号用收盘确认，成交用下一根开盘。' : trendMode === 'supertrend_resonance' ? '四线同向后下一根开盘使用一半风险建仓。剩余一半有两种互斥触发：浮亏触及上一根 ST(7,2.618)，或上一根收盘浮盈且四条趋势线继续同向上移/下移后在下一根开盘加仓；整笔最多 1% 风险。两层分别按成交价到已确认 ST(7,3.272) 的距离定仓。' : 'Supertrend 2 使用前 N 根 K 线极值。突破在收盘确认，新趋势从下一根开盘开始；反转 K 线仍按旧趋势持仓到收盘。'}</div>}
        </section>

        <section className="monthly-panel panel capital-panel">
          <div className="monthly-head">
            <div className="section-title"><span>CAP</span><div><b>4h · Supertrend 浮盈金字塔</b><small>Supertrend(10,3) 新线位挂单 · 每层峰值风险 {riskPercent}% · 趋势反转收盘</small></div></div>
            <div className="monthly-controls">
              <label>初始资金<input type="number" min="100" step="1000" value={initialCapital} onChange={(event) => setInitialCapital(Number(event.target.value))} /></label>
              <label>每层峰值风险 / %<input type="number" min="0.1" max="20" step="0.1" value={riskPercent} onChange={(event) => setRiskPercent(Number(event.target.value))} /></label>
              <label>定仓距离 ATR<input type="number" min="0.1" max="20" step="0.5" value={stopATR} onChange={(event) => setStopATR(Number(event.target.value))} /></label>
              <button className="primary-button monthly-run" disabled={!dataset || dataset.interval !== '4h' || monthlyRunning} onClick={() => void runCapital()}>{monthlyRunning ? '正在计算资金曲线…' : '运行完整历史资金回测'}</button>
            </div>
          </div>
          {capitalResult ? <>
            <div className="monthly-metrics">
              <div><span>最终资金</span><b>{number(capitalResult.metrics.finalEquity)}</b><small>初始 {number(capitalResult.metrics.initialCapital)}</small></div>
              <div><span>净收益</span><b>{capitalResult.metrics.returnPct >= 0 ? '+' : ''}{(capitalResult.metrics.returnPct * 100).toFixed(2)}%</b><small>{capitalResult.metrics.netProfit >= 0 ? '+' : ''}{number(capitalResult.metrics.netProfit)} USDT</small></div>
              <div><span>趋势交易</span><b>{capitalResult.metrics.tradeCount}</b><small>{capitalResult.metrics.reversalCount} 反转 · {capitalResult.metrics.breakevenCount} 保本</small></div>
              <div><span>成交层数</span><b>{capitalResult.metrics.fillCount}</b><small>{capitalResult.metrics.addOnCount} 次浮盈加仓</small></div>
              <div><span>胜率</span><b>{(capitalResult.metrics.winRate * 100).toFixed(2)}%</b><small>{capitalResult.metrics.winCount} 胜 · {capitalResult.metrics.lossCount} 负</small></div>
              <div><span>盈亏比</span><b>{capitalResult.metrics.payoffRatio.toFixed(2)}</b><small>PF {capitalResult.metrics.profitFactor.toFixed(2)}</small></div>
              <div><span>夏普</span><b>{capitalResult.metrics.sharpeRatio.toFixed(2)}</b><small>已实现权益 · 4h 年化</small></div>
              <div><span>历史最高资金</span><b>{number(capitalResult.metrics.peakEquity)}</b><small>下一笔风险 {(capitalResult.metrics.peakEquity * capitalResult.riskFraction).toFixed(2)}</small></div>
              <div><span>最大回撤</span><b>{(capitalResult.metrics.maxDrawdownPct * 100).toFixed(2)}%</b><small>{number(capitalResult.metrics.maxDrawdown)} USDT</small></div>
              <div><span>{capitalResult.metrics.halted ? '停止交易' : '数据范围'}</span><b>{capitalResult.metrics.halted ? dateTime(capitalResult.metrics.haltTime) : `${capitalResult.candleCount.toLocaleString()} bars`}</b><small>{capitalResult.metrics.halted ? '风险预算超过可用权益' : `${dateTime(capitalResult.reportStart)} → ${dateTime(capitalResult.reportEnd)}`}</small></div>
            </div>
            <div className="trade-table">
              <div className="trade-row trade-header"><span>首次开仓 · {capitalResult.trades.length} 笔</span><span>方向</span><span>层数 / 总风险</span><span>盈亏</span><span>退出</span><span>权益</span></div>
              {capitalResult.trades.slice().reverse().map((trade) => <div className="trade-row" key={`${trade.entryTime}-${trade.direction}`}>
                <time>{dateTime(trade.entryTime)}</time><span className={trade.direction}>{trade.direction.toUpperCase()}</span><b>{trade.fillCount} / {number(trade.riskBudget)}</b><b className={trade.pnl >= 0 ? 'positive' : 'negative'}>{trade.pnl >= 0 ? '+' : ''}{number(trade.pnl)}</b><span>{trade.exitReason}</span><strong>{number(trade.equityAfter)}</strong>
              </div>)}
            </div>
          </> : <div className="monthly-empty">使用 4h 与 Supertrend(10,3)。单层持仓收盘浮盈后，下一根开始启用含手续费的保本损；若已浮盈加仓，则整篮子继续持有到趋势反转收盘。</div>}
        </section>
      </main>
      {error && <div className="error-toast" onClick={() => setError('')}>{error}<span>×</span></div>}
    </div>
  );
}

export default App;

