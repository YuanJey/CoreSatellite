const get = id => document.getElementById(id);
const form = get('settings');
const button = get('switch');
const strategySelect = form.elements.strategy;
const strategyLabels = {
  ma7_high_low: 'MA7 High / Low',
  ema7_high_low_smoothed_stop: 'EMA7 High / Low · 平滑线止损',
  ema7_high_low_smoothed_slope: 'EMA7 High / Low · 平滑斜率同向',
};
const usesSmoothedEMA7 = strategy =>
  strategy === 'ema7_high_low_smoothed_stop' || strategy === 'ema7_high_low_smoothed_slope';
const fields = ['symbol', 'strategy', 'direction', 'riskPercent', 'baseCapital', 'leverage', 'lossStreakMultiplier', 'lossStreakMaxMultiplier'];
let latest, pendingTest, busy = false, streamReady = false;
const priceFormat = new Intl.NumberFormat('en-US', { maximumFractionDigits: 8 });
const format = value => Number.isFinite(value) ? priceFormat.format(value) : '—';
const priceFormats = [2, 4, 6, 8].map(maximumFractionDigits =>
  new Intl.NumberFormat('en-US', { maximumFractionDigits }));
const price = value => value > 0 && Number.isFinite(value)
  ? priceFormats[value >= 100 ? 0 : value >= 1 ? 1 : value >= .01 ? 2 : 3].format(value)
  : '—';
const utc = v => v && !String(v).startsWith('0001-') ? new Date(v).toISOString().replace('T', ' ').slice(0, 19) : '—';
function show(state, setFields = false) {
  const strategyChanged = latest?.settings.strategy !== state.settings.strategy;
  latest = state;
  if (setFields) for (const field of fields) form.elements[field].value = state.settings[field] ?? '';
  else if (strategyChanged) strategySelect.value = state.settings.strategy;
  get('mode').textContent = state.mode === 'live' ? '真实账户' : '模拟盘';
  get('mode').classList.toggle('real', state.mode === 'live');
  button.textContent = state.settings.enabled ? '暂停开仓' : '启用开仓';
  get('entry-wait').hidden = !state.waitingForEntryClose;
  get('notice').classList.toggle('empty', !state.error);
  get('notice').textContent = state.error || '';
  const position = state.position;
  const connection = get('connection-status');
  connection.textContent = state.connected ? 'OKX 已连接' : 'OKX 未连接';
  connection.classList.toggle('online', state.connected);
  const side = get('position-side');
  side.textContent = { long: '多头', short: '空头' }[position?.side] ||
    (state.positionChecked && state.contracts === 0 ? '空仓' : '待对账');
  side.className = 'status-tag' + (position?.side === 'long' ? ' positive' : position?.side === 'short' ? ' negative' : '');
  const stop = get('stop-state');
  const confirmed = Boolean(state.protection && state.protectionPrice > 0);
  stop.textContent = confirmed ? 'OKX 已确认' : state.intent ? '待确认' : '无委托';
  stop.className = 'status-tag' + (confirmed ? ' positive' : state.intent ? ' warning' : '');
  const pnl = get('position-pnl');
  pnl.classList.toggle('positive', position?.unrealizedPnl > 0);
  pnl.classList.toggle('negative', position?.unrealizedPnl < 0);
  const rows = {
    enabled: state.settings.enabled ? '已启用' : '已暂停',
    day: utc(state.confirmedDay).slice(0, 10),
    signal: { long:'做多', short:'做空' }[state.signal] || '无',
    losses: state.consecutiveLosses, riskMultiplier: price(state.nextRiskMultiplier),
    riskEquityPeak: price(state.riskEquityPeak), nextRiskBudget: price(state.nextRiskBudget),
    atr: price(state.atr), contracts: position ? format(position.contracts) : state.positionChecked && state.contracts === 0 ? '0' : '—',
    average: price(position?.averagePrice),
    unrealized: Number.isFinite(position?.unrealizedPnl) ? money(position.unrealizedPnl) : '—',
    stop: price(state.intent?.stop), confirmedStop: confirmed ? price(state.protectionPrice) : '—',
    stopSize: confirmed ? format(state.protectionSize) : '—',
    protection: state.protection || '—', entry: state.intent?.entryId || '—', checked: utc(state.checkedAt),
  };
  for (const node of document.querySelectorAll('[data-key]')) node.textContent = rows[node.dataset.key];
  showEquity(state.equityHistory || []);
  renderMarket();
  toggleButtons();
}
const money = v => new Intl.NumberFormat('en-US', { minimumFractionDigits: 2, maximumFractionDigits: 2 }).format(v);
const percent = v => (v * 100).toFixed(2) + '%';
function showEquity(records) {
  const recent = records.at(-1);
  get('equity-scroll').hidden = !recent;
  get('equity-summary').textContent = recent
    ? '最新权益 ' + money(recent.equity) + ' USDT · 峰值 ' + money(recent.peak) + ' USDT · 当前回撤 ' + percent(recent.drawdown)
    : '暂无已确认平仓记录。';
  const rows = document.createDocumentFragment();
  for (const item of [...records].reverse()) {
    const row = document.createElement('tr');
    const pnl = item.realizedPnl == null ? '—' : money(item.realizedPnl);
    for (const value of [utc(item.recordedAt), item.symbol, {long:'多',short:'空'}[item.side] || '—', pnl, money(item.equity), money(item.peak), percent(item.drawdown)]) {
      const cell = document.createElement('td');
      cell.textContent = value;
      row.append(cell);
    }
    rows.append(row);
  }
  get('equity-history').replaceChildren(rows);
}
function testBlockReason() {
  if (!streamReady || !latest) return '等待服务端推送交易状态。';
  if (latest.mode !== 'demo') return '测试按钮仅用于 OKX 模拟盘。';
  if (latest.settings.enabled) return '请先点「暂停开仓」。';
  if (latest.intent || latest.contracts !== 0) return '已有仓位或开仓委托正在对账，请等到空仓后再测试。';
  if (!latest.connected) return latest.error || 'OKX 尚未连接，等待下一轮对账。';
  return '';
}
function toggleButtons() {
  get('save').disabled = busy || !latest;
  button.disabled = busy || !latest || ((!streamReady || !latest.connected) && !latest.settings.enabled);
  const strategyLocked = latest && (latest.settings.enabled || latest.intent || latest.contracts !== 0);
  strategySelect.disabled = busy || !latest || Boolean(strategyLocked);
  if (strategyLocked) strategySelect.value = latest.settings.strategy;
  const demo = latest?.mode === 'demo';
  const reason = testBlockReason();
  if (reason || (pendingTest && (pendingTest.symbol !== latest.settings.symbol || pendingTest.strategy !== latest.settings.strategy))) pendingTest = null;
  get('test-actions').classList.toggle('empty', !demo);
  get('test-note').classList.toggle('empty', !demo);
  get('test-confirmation').classList.toggle('empty', !pendingTest || busy);
  get('test-note').textContent = reason || (pendingTest
    ? '将用已保存的参数在 OKX 模拟盘市价' + (pendingTest.direction === 'long' ? '开多' : '开空') + '。'
    : '测试按钮替代突破信号，使用已保存策略在确认日线上的止损。');
  if (pendingTest) get('test-confirm').textContent = pendingTest.direction === 'long' ? '确认开多' : '确认开空';
  get('test-long').disabled = get('test-short').disabled = busy || !!reason;
}
const basePath = () => location.pathname.endsWith('/') ? location.pathname : location.pathname + '/';
async function checkAuthOrReload() {
  try {
    const res = await fetch(basePath() + 'api/session', { cache: 'no-store' });
    if (res.status === 401) location.reload();
  } catch {}
}
async function write(settings) {
  busy = true; toggleButtons();
  try {
    const res = await fetch(basePath() + 'api/settings', {method:'PUT',headers:{'Content-Type':'application/json'},body:JSON.stringify(settings)});
    if (res.status === 401) { location.reload(); return; }
    const data = await res.json();
    if (!res.ok) throw new Error(data.error || '保存失败');
    show(data, true);
    get('feedback').textContent = '已保存';
  } catch (error) {
    get('feedback').textContent = error.message;
  } finally {
    busy = false; toggleButtons();
  }
}
form.addEventListener('submit', e => {
  e.preventDefault();
  if (!latest || busy) return;
  const settings = {...latest.settings};
  for (const field of fields) {
    const input = form.elements[field];
    settings[field] = input.type === 'number' ? (input.value === '' ? null : input.valueAsNumber) : input.value;
  }
  write(settings);
});
function chooseTest(direction) {
  if (busy || testBlockReason()) return;
  pendingTest = {direction, symbol: latest.settings.symbol, strategy: latest.settings.strategy};
  toggleButtons();
}
async function testEntry() {
  if (busy || !pendingTest || testBlockReason()) return;
  const {direction} = pendingTest;
  pendingTest = null;
  busy = true; toggleButtons();
  get('feedback').textContent = '正在向 OKX 模拟盘提交测试单…';
  try {
    const response = await fetch(basePath() + 'api/test-entry', {method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({direction})});
    if (response.status === 401) { location.reload(); return; }
    const state = await response.json();
    if (!response.ok) throw new Error(state.error || '测试开仓失败');
    show(state);
    get('feedback').textContent = '测试单已提交，成交和止损等 OKX 对账确认。';
  } catch(error) {
    get('feedback').textContent = error.message;
  } finally { busy = false; toggleButtons(); }
}
get('test-long').addEventListener('click', () => chooseTest('long'));
get('test-short').addEventListener('click', () => chooseTest('short'));
get('test-confirm').addEventListener('click', testEntry);
get('test-cancel').addEventListener('click', () => { pendingTest = null; toggleButtons(); });
button.addEventListener('click', () => {
  if (!latest || busy) return;
  const enabled = !latest.settings.enabled;
  if (enabled && latest.mode === 'live' && !confirm('启用真实账户开仓？')) return;
  write({...latest.settings, enabled});
});

let quote;
const marketChart = get('market-chart');
const chartReset = get('chart-reset');
const chartInfo = get('chart-info');
const chartEmpty = get('chart-empty');
const colors = { high: '#edb765', low: '#78adff', smoothed: '#a4dfce', average: '#bdadff', stop: '#ff8490', current: '#55d4a5' };
const LW = window.LightweightCharts;
const chart = LW?.createChart(marketChart, {
  autoSize: true,
  layout: {
    background: { type: 'solid', color: '#111923' },
    textColor: '#a9bacc',
    fontFamily: getComputedStyle(document.documentElement).fontFamily,
    attributionLogo: true,
  },
  grid: { vertLines: { color: '#1a2635' }, horzLines: { color: '#202d3d' } },
  rightPriceScale: { borderColor: '#243142', scaleMargins: { top: .10, bottom: .12 } },
  timeScale: { borderColor: '#243142', rightOffset: 4, minBarSpacing: 3 },
  crosshair: { mode: LW.CrosshairMode.Normal },
  localization: { locale: 'zh-CN', priceFormatter: price },
});
const seriesOptions = { priceLineVisible: false, lastValueVisible: false };
const candles = chart?.addSeries(LW.CandlestickSeries, {
  ...seriesOptions,
  upColor: '#55d4a5', downColor: '#ff7d89',
  wickUpColor: '#55d4a5', wickDownColor: '#ff7d89',
  borderVisible: false,
  priceFormat: { type: 'custom', minMove: 0.00000001, formatter: price },
});
const indicatorOptions = { ...seriesOptions, lineWidth: 1, crosshairMarkerVisible: false };
const highLine = chart?.addSeries(LW.LineSeries, { ...indicatorOptions, color: colors.high, priceFormat: { type: 'custom', minMove: 0.00000001, formatter: price } });
const lowLine = chart?.addSeries(LW.LineSeries, { ...indicatorOptions, color: colors.low, priceFormat: { type: 'custom', minMove: 0.00000001, formatter: price } });
const smoothedLine = chart?.addSeries(LW.LineSeries, { ...indicatorOptions, color: colors.smoothed, priceFormat: { type: 'custom', minMove: 0.00000001, formatter: price } });
const overlays = new Map();
let chartSymbol, snapshotKey, latestBar;
let barsByTime = new Map();

function priceLine(key, value, title) {
  if (!candles) return;
  const current = overlays.get(key);
  if (!(value > 0)) {
    if (current) candles.removePriceLine(current.line);
    overlays.delete(key);
    return;
  }
  if (current) {
    if (current.value !== value) current.line.applyOptions({ price: value });
    current.value = value;
    return;
  }
  const line = candles.createPriceLine({
    price: value,
    color: colors[key],
    lineWidth: 1,
    lineStyle: key === 'current' ? LW.LineStyle.Dotted : LW.LineStyle.Dashed,
    axisLabelVisible: true,
    title,
  });
  overlays.set(key, { line, value });
}

function showBar(bar) {
  if (!bar) {
    chartInfo.textContent = '—';
    return;
  }
  const day = new Date(bar.time).toISOString().slice(0, 10);
  chartInfo.textContent = day + (bar.confirmed ? '' : ' · 未收盘') +
    ' · 开 ' + price(bar.open) + ' · 高 ' + price(bar.high) + ' · 低 ' + price(bar.low) + ' · 收 ' + price(bar.close);
}

function updateSeries(symbol, bars, smoothed) {
  const symbolChanged = chartSymbol !== symbol;
  const key = JSON.stringify([smoothed, bars]);
  if (key === snapshotKey && !symbolChanged) return;
  const firstData = !latestBar && bars.length > 0;
  chartSymbol = symbol;
  snapshotKey = key;
  latestBar = bars.at(-1);
  barsByTime = new Map(bars.map(bar => [bar.time / 1000, bar]));
  const indicator = key => bars.map(bar => bar[key] > 0
    ? { time: bar.time / 1000, value: bar[key] }
    : { time: bar.time / 1000 });
  candles?.setData(bars.map(bar => ({
    time: bar.time / 1000,
    open: bar.open, high: bar.high, low: bar.low, close: bar.close,
    ...(bar.confirmed ? {} : bar.close >= bar.open
      ? { color: '#387d68', wickColor: '#387d68' }
      : { color: '#8b4956', wickColor: '#8b4956' }),
  })));
  highLine?.setData(indicator(smoothed ? 'highEMA' : 'highMA'));
  lowLine?.setData(indicator(smoothed ? 'lowEMA' : 'lowMA'));
  smoothedLine?.setData(smoothed ? indicator('smoothedStop') : []);
  if (bars.length > 0 && (symbolChanged || firstData)) chart?.timeScale().fitContent();
  showBar(latestBar);
}

function renderMarket() {
  const symbol = latest?.settings.symbol || quote?.symbol || 'ETH-USDT-SWAP';
  const market = quote?.symbol === symbol ? quote : null;
  const bars = (market?.bars || []).slice(-90);
  const confirmed = [...bars].reverse().find(bar => bar.confirmed);
  const average = latest?.position?.averagePrice;
  const stop = latest?.protection ? latest.protectionPrice : null;
  const strategy = latest?.settings.strategy;
  const smoothed = usesSmoothedEMA7(strategy);
  const channelName = smoothed ? 'EMA7' : 'MA7';
  get('market-title').textContent = symbol;
  get('active-strategy').textContent = strategyLabels[strategy] || strategyLabels.ma7_high_low;
  get('live-price').textContent = price(market?.price);
  get('price-time').textContent = market?.priceTime ? utc(market.priceTime) + ' UTC' : '等待最新成交价';
  get('live-equity').textContent = quote?.equity == null ? '—' : money(quote.equity);
  get('equity-time').textContent = quote?.equityTime ? utc(quote.equityTime) + ' UTC' : '等待 OKX 权益';
  get('chart-high').textContent = channelName + ' High ' + price(smoothed ? confirmed?.highEMA : confirmed?.highMA);
  get('chart-low').textContent = channelName + ' Low ' + price(smoothed ? confirmed?.lowEMA : confirmed?.lowMA);
  const smoothLegend = get('chart-smoothed');
  smoothLegend.hidden = !smoothed;
  smoothLegend.textContent = '平滑线止损 ' + price(confirmed?.smoothedStop ?? latest?.smoothedStop);
  get('chart-average').textContent = '持仓均价 ' + price(average);
  get('chart-average').hidden = !(average > 0);
  get('chart-stop').textContent = '止损 ' + price(stop);
  get('chart-stop').hidden = !(stop > 0);
  chartEmpty.hidden = Boolean(chart && bars.length);
  chartEmpty.textContent = !chart ? '图表组件读取失败' : market?.chartError ? '日线行情暂不可用' : '正在读取 OKX 日线行情…';
  get('telemetry-error').textContent = [market?.marketError, market?.chartError, quote?.equityError].filter(Boolean).join(' · ');
  chartReset.disabled = !chart || !bars.length;
  updateSeries(symbol, bars, smoothed);
  priceLine('current', market?.price, '现价');
  priceLine('average', average, '均价');
  priceLine('stop', stop, '止损');
}

const streamIndicator = get('stream-status');
let socket, rejoinTimer, lastMessageAt = 0, retryDelay = 1000;

function streamState(connected, label) {
  streamReady = connected;
  streamIndicator.textContent = label;
  streamIndicator.classList.toggle('online', connected);
  toggleButtons();
}

function connectStream() {
  const url = new URL(basePath() + 'ws', window.location.origin);
  url.protocol = url.protocol === 'https:' ? 'wss:' : 'ws:';
  const candidate = new WebSocket(url);
  let opened = false;
  socket = candidate;
  lastMessageAt = Date.now();
  streamState(false, '推送连接中');
  candidate.addEventListener('open', () => { opened = true; });
  candidate.addEventListener('message', event => {
    if (socket !== candidate) return;
    let message;
    try { message = JSON.parse(event.data); } catch { return; }
    lastMessageAt = Date.now();
    if (message.type === 'status') {
      retryDelay = 1000;
      if (!streamReady) streamState(true, '实时推送');
      if (!busy) show(message.data, !latest);
    } else if (message.type === 'telemetry') {
      quote = message.data;
      renderMarket();
    }
  });
  candidate.addEventListener('close', () => {
    if (socket !== candidate) return;
    socket = null;
    streamState(false, '推送重连中');
    if (!opened) checkAuthOrReload();
    const wait = retryDelay + Math.random() * retryDelay * .25;
    retryDelay = Math.min(retryDelay * 2, 30000);
    rejoinTimer = setTimeout(connectStream, wait);
  });
}

get('logout-btn')?.addEventListener('click', async () => {
  try { await fetch(basePath() + 'api/logout', { method: 'POST' }); } catch {}
  location.reload();
});

window.addEventListener('online', () => {
  if (socket) return;
  clearTimeout(rejoinTimer);
  connectStream();
});
setInterval(() => {
  if (socket && Date.now() - lastMessageAt > 40000) socket.close();
}, 5000);

chart?.subscribeCrosshairMove(event => showBar(barsByTime.get(event.time) || latestBar));
chartReset.addEventListener('click', () => chart?.timeScale().fitContent());
renderMarket();
connectStream();
