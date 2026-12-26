const byId = id => document.getElementById(id);
const form = byId('settings');
const pctFields = new Set(['base', 'target', 'step']);
const priceFormat = new Intl.NumberFormat('en-US', { maximumFractionDigits: 12 });
const percentFormat = new Intl.NumberFormat('en-US', { maximumFractionDigits: 4 });
const fmt = value => value == null ? '—' : priceFormat.format(value);
const contractID = value => {
  const code = String(value).trim().toUpperCase();
  return /^[A-Z0-9]+$/.test(code) ? code + '-USDT-SWAP' : code;
};
const side = value => value > 0 ? '多' : value < 0 ? '空' : '无共振';
const pending = { open: '底仓成交确认', add: '加仓成交确认', close: '平仓成交确认' };
const addGates = {
  pending: '等待委托对账', paused: '策略已暂停', reconcile: '等待持仓及保护单对账',
  direction: '日线方向与持仓未共振', ema: 'EMA14 模式暂停加仓', grid: '等待触及下一档网格',
  cooldown: '加仓冷却中', protection: '价格已触及保护价', quote: '报价已变化，等待下一次检查',
  quote_grid: '逐笔成交触及网格，买卖报价仍未到位', size: '预计加仓张数无效或低于最小下单量',
  exchange_capacity: 'OKX 保证金或仓位额度不足，等待重试',
};
let socket, latest, connected = false, dirty = false, saving = false, commanding = false, errorMessage = '';
let reconnectDelay = 1000;
let lastEvent = 0;
let recommendation, recommending = false, recommendationMessage = '';
let symbolScan, scanning = false, scanMessage = '';
let shownScan, shownEditable;

function renderRows(id, values) {
  byId(id).replaceChildren(...values.map(([label, value]) => {
    const row = document.createElement('div');
    const title = document.createElement('dt');
    const detail = document.createElement('dd');
    title.textContent = label;
    detail.textContent = value;
    row.append(title, detail);
    return row;
  }));
}

function render() {
  const s = latest;
  const editable = connected && Boolean(s?.canEdit) && !saving && !commanding;
  byId('fields').disabled = !editable;
  byId('save').disabled = !editable || !dirty;
  byId('enable').disabled = !connected || !s || s.enabled || Boolean(s.halted) || saving || dirty || commanding;
  byId('pause').disabled = !connected || !s?.enabled || commanding;
  byId('connection').textContent = connected ? 'WS 已连接' : 'WS 重连中';
  byId('connection').classList.toggle('ok', connected);
  byId('lock').textContent = !connected ? '等待 WebSocket 状态' : saving ? '正在保存' :
    !s?.canEdit ? '暂停开仓并完成空仓对账后可修改' : dirty ? '有未保存的更改' : '参数已保存';
  const message = errorMessage || s?.halted || s?.message || '';
  byId('notice').hidden = !message;
  byId('notice').textContent = message;
  renderRecommendation(s, editable);
  renderSymbolScan(s, editable);
  if (!s) return;
  byId('market').textContent = s.symbol + ' · ' + (s.mode === 'demo' ? '模拟盘' : '实盘');
  renderRows('metrics', [
    ['最新价格', fmt(s.price || null)], ['日线方向', side(s.direction)],
    ['平仓权益 / USDT', fmt(s.equity || null)], ['权益峰值 / USDT', fmt(s.peak || null)],
  ]);
  renderRows('positions', [
    ['策略状态', s.enabled ? (s.ready ? '已启用' : '等待对账') : '已暂停'],
    ['持仓方向 / 张数', s.position ? side(s.position.side) + ' / ' + fmt(s.position.size) : '空仓'],
    ['持仓均价', fmt(s.position?.average)], ['已加仓次数', s.position?.layer ?? '—'],
    ['本组网格间距', s.position ? percentFormat.format((s.position.step ?? s.settings.step) * 100) + '%' : '—'],
    ['本组底仓 / 张', fmt(s.position?.base)], ['全仓杠杆', s.leverage ? s.leverage + '×' : '建新仓前自动设置'],
    ['下一档加仓价', fmt(s.gridPrice)], ['加仓状态', addGates[s.addGate] || (s.position ? '等待行情检查' : '—')],
    [targetLabel(s), fmt(s.target || null)], ['有效止损', fmt(s.position?.stop)],
    ['保护单', s.protection || '—'],
    ['待确认委托', pending[s.pending?.Kind] || '—'],
    ['EMA14', fmt(s.ema14 || null)],
    ['MA14 High / Low', fmt(s.ma14High || null) + ' / ' + fmt(s.ma14Low || null)],
    ['首仓追价范围', s.chaseLimited ? fmt(s.entryFloor ?? 0) + ' / ' + fmt(s.entryCeiling) : '—'],
  ]);
}

function renderRecommendation(s, editable) {
  const result = recommendation?.symbol === s?.symbol ? recommendation : null;
  byId('recommend').disabled = !connected || !s || recommending;
  byId('recommendation-message').hidden = !recommendationMessage;
  byId('recommendation-message').textContent = recommendationMessage;
  byId('recommendation-result').hidden = !result;
  if (result) renderRows('recommendation-result', [
    ['方向 / 当前报价', side(result.side) + ' / ' + fmt(result.quote)],
    ...(result.entryLimit > 0 ? [[result.side > 0 ? '入场上限' : '入场下限', fmt(result.entryLimit)]] : []),
    [result.quote === result.price ? '测算价' : '边界测算价', fmt(result.price)],
    ['MA14 止损 / 日线 ATR14', fmt(result.stop) + ' / ' + fmt(result.atr14)],
    ['测算底仓名义比例', percentFormat.format(result.base * 100) + '%'],
    ['网格间距', percentFormat.format(result.step * 100) + '%'],
  ]);
}

function renderSymbolScan(s, editable) {
  byId('scan-symbols').disabled = !connected || !s || scanning || recommending;
  byId('symbol-scan-message').textContent = scanMessage;
  if (shownScan === symbolScan && shownEditable === editable) return;
  shownScan = symbolScan;
  shownEditable = editable;
  byId('symbol-candidates').replaceChildren(...(symbolScan?.candidates ?? []).map(candidate => {
    const row = document.createElement('li');
    const summary = document.createElement('div');
    const title = document.createElement('b');
    const details = document.createElement('small');
    title.textContent = candidate.symbol + ' · ' + side(candidate.side);
    details.textContent = '报价 ' + fmt(candidate.quote) + ' · 网格 ' + percentFormat.format(candidate.step * 100) +
      '% · 底仓 ' + percentFormat.format(candidate.base * 100) + '% · 24h 名义成交额约 ' + fmt(Math.round(candidate.turnover)) + ' U';
    summary.append(title, details);
    const button = document.createElement('button');
    button.type = 'button';
    button.textContent = '填入币种';
    button.disabled = !editable;
    button.onclick = () => {
      if (byId('fields').disabled) return;
      form.elements.symbol.value = candidate.symbol;
      dirty = true;
      scanMessage = '已填入 ' + candidate.symbol + '，保存后生效';
      render();
    };
    row.append(summary, button);
    return row;
  }));
}

function acceptStatus(data) {
  if ((recommendation || symbolScan) && latest && JSON.stringify(latest.settings) !== JSON.stringify(data.settings)) {
    recommendation = null;
    recommendationMessage = '';
    symbolScan = null;
    scanMessage = '';
  }
  latest = data;
  if (!dirty && !saving) for (const [key, value] of Object.entries(data.settings)) {
    const input = form.elements.namedItem(key);
    if (input) input.value = pctFields.has(key) ? String(Number((100 * value).toPrecision(12))) : String(value);
  }
  render();
  renderChart();
}

const basePath = () => location.pathname.endsWith('/') ? location.pathname : location.pathname + '/';
async function checkAuthOrReload() {
  try {
    const res = await fetch(basePath() + 'api/session', { cache: 'no-store' });
    if (res.status === 401) location.reload();
  } catch {}
}

function connect() {
  const wsUrl = new URL(basePath() + 'ws', window.location.origin);
  wsUrl.protocol = wsUrl.protocol === 'https:' ? 'wss:' : 'ws:';
  const ws = new WebSocket(wsUrl);
  let opened = false;
  socket = ws;
  ws.onopen = () => {
    opened = true;
    connected = true;
    lastEvent = Date.now();
    reconnectDelay = 1000;
    ws.send(JSON.stringify({ op: 'symbols' }));
    render();
  };
  ws.onmessage = event => {
    lastEvent = Date.now();
    const { type, data } = JSON.parse(event.data);
    if (type === 'status') return acceptStatus(data);
    if (type === 'recommendation' || type === 'recommendation_error') {
      recommending = false;
      recommendation = type === 'recommendation' ? data : null;
      if (type === 'recommendation_error') {
        recommendationMessage = data;
      } else {
        recommendationMessage = [
          data.quote === data.price ? '按当前报价测算' : '当前报价超出追价范围，按边界价测算',
          data.equityKnown ? '' : '实际张数以下单时账户权益为准',
        ].filter(Boolean).join('。');
      }
    }
    if (type === 'symbol_scan' || type === 'symbol_scan_error') {
      scanning = false;
      symbolScan = type === 'symbol_scan' ? data : null;
      scanMessage = symbolScan ? '已检查 ' + data.checked + '/' + data.scanned + ' 个合约 · ' +
        (data.candidates.length ? '展示 ' + data.candidates.length + ' 个候选，按 24h 名义成交额排序' : '当前暂无符合条件的币种') : data;
    }
    if (type === 'chart') {
      marketChart = data;
      return renderChart();
    }
    if (type === 'symbols') byId('symbols').replaceChildren(...data.map(symbol => {
      const option = document.createElement('option');
      option.value = symbol;
      return option;
    }));
    if (type === 'enabled') {
      commanding = false;
      if (latest) latest = { ...latest, enabled: data };
    }
    if (type === 'error' || type === 'catalogue_error') {
      if (type === 'error') commanding = false;
      errorMessage = data;
    }
    render();
  };
  ws.onclose = () => {
    connected = false;
    commanding = false;
    if (!opened) checkAuthOrReload();
    if (recommending) recommendationMessage = '推送已断开，重连后可重新测算';
    if (scanning || symbolScan) scanMessage = '推送已断开，重连后可重新筛选';
    scanning = false;
    symbolScan = null;
    recommending = false;
    render();
    setTimeout(connect, reconnectDelay);
    reconnectDelay = Math.min(reconnectDelay * 2, 15000);
  };
}

byId('recommend').onclick = () => {
  if (socket?.readyState !== WebSocket.OPEN) return;
  recommendation = null;
  recommending = true;
  recommendationMessage = '正在读取 OKX 报价和确认日线…';
  socket.send(JSON.stringify({ op: 'recommend' }));
  render();
};
byId('scan-symbols').onclick = () => {
  if (socket?.readyState !== WebSocket.OPEN) return;
  symbolScan = null;
  scanning = true;
  scanMessage = '正在读取 OKX 行情和确认日线…';
  socket.send(JSON.stringify({ op: 'scan_symbols' }));
  render();
};

function setEnabled(enabled) {
  if (socket?.readyState !== WebSocket.OPEN) return;
  errorMessage = '';
  commanding = true;
  socket.send(JSON.stringify({ op: 'set_enabled', enabled }));
  render();
}

form.oninput = () => { dirty = true; errorMessage = ''; render(); };
form.onsubmit = async event => {
  event.preventDefault();
  if (!connected || !latest?.canEdit || !dirty || saving) return;
  const cfg = {};
  for (const [key, value] of new FormData(form)) {
    if (key === 'symbol') {
      cfg.symbol = contractID(value);
    } else if (key === 'emaMode') {
      cfg.emaMode = value;
    } else {
      cfg[key] = Number(value) / (pctFields.has(key) ? 100 : 1);
    }
  }
  saving = true;
  errorMessage = '';
  render();
  try {
    const response = await fetch(basePath() + 'api/settings', { method: 'PUT', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(cfg) });
    if (response.status === 401) { location.reload(); return; }
    if (!response.ok) throw new Error((await response.text()).trim());
    dirty = false;
    saving = false;
  } catch (error) {
    errorMessage = error.message;
  } finally {
    saving = false;
    render();
  }
};

const chartLib = window.LightweightCharts;
const chart = chartLib?.createChart(byId('chart'), {
  autoSize: true,
  layout: { background: { type: 'solid', color: '#111d24' }, textColor: '#a9bdc8', attributionLogo: true },
  grid: { vertLines: { color: '#20313b' }, horzLines: { color: '#263945' } },
  rightPriceScale: { borderColor: '#31444e', scaleMargins: { top: .10, bottom: .12 } },
  timeScale: { borderColor: '#31444e', rightOffset: 4, minBarSpacing: 3 },
  crosshair: { mode: chartLib.CrosshairMode.Normal },
  localization: { locale: 'zh-CN', priceFormatter: fmt },
});
const seriesOptions = {
  priceLineVisible: false, lastValueVisible: false,
  priceFormat: { type: 'custom', minMove: 1e-12, formatter: fmt },
};
const candles = chart?.addSeries(chartLib.CandlestickSeries, {
  ...seriesOptions, borderVisible: false,
  upColor: '#59d6ab', wickUpColor: '#59d6ab', downColor: '#ff8290', wickDownColor: '#ff8290',
});
const indicators = [
  { key: 'highMA', title: 'MA14 High', color: '#edb765' },
  { key: 'lowMA', title: 'MA14 Low', color: '#78adff' },
  { key: 'ema', title: 'EMA14 · OHLC4', color: '#a4dfce' },
].map(item => ({ ...item, series: chart?.addSeries(chartLib.LineSeries, {
  ...seriesOptions, lineWidth: 1, crosshairMarkerVisible: false, color: item.color,
}) }));
const levels = [
  { key: 'current', title: '现价', color: '#59d6ab', price: s => s.price },
  { key: 'average', title: '持仓均价', color: '#c8b6fa', price: s => s.position?.average },
  { key: 'stop', title: '止损', color: '#ff8290', price: s => s.position?.stop },
  { key: 'target', title: '止盈目标', color: '#61d9e9', price: s => s.target },
  { key: 'grid', title: '下一档加仓价', color: '#f7c779', price: s => s.gridPrice },
];
const priceLines = new Map();
let marketChart, shownMarket, shownSymbol, latestBar, barsByTime = new Map(), hoverTime;
let legendKey;

const targetLabel = status => status?.position?.breakEven ? '保本目标' : '止盈目标';

function showCandle(bar) {
  byId('chart-info').textContent = bar
    ? new Date(bar.time).toISOString().slice(0, 10) + (bar.confirmed ? '' : ' · 未收盘') +
      ' · 开 ' + fmt(bar.open) + ' · 高 ' + fmt(bar.high) + ' · 低 ' + fmt(bar.low) + ' · 收 ' + fmt(bar.close)
    : '—';
}

function setPriceLevel({ key, title, color }, price) {
  const previous = priceLines.get(key);
  if (!(price > 0)) {
    if (previous) candles.removePriceLine(previous.line);
    priceLines.delete(key);
  } else if (previous) {
    if (previous.price !== price || previous.title !== title) {
      previous.line.applyOptions({ price, title });
      previous.price = price;
      previous.title = title;
    }
  } else {
    const line = candles.createPriceLine({
      price, title, color, lineWidth: 1, axisLabelVisible: true,
      lineStyle: key === 'current' ? chartLib.LineStyle.Dotted : chartLib.LineStyle.Dashed,
    });
    priceLines.set(key, { line, price, title });
  }
}

function renderChart() {
  const symbol = latest?.symbol || marketChart?.symbol;
  const market = marketChart?.symbol === symbol ? marketChart : null;
  const bars = market?.bars || [];
  byId('chart-title').textContent = (symbol || 'OKX 永续') + ' · 日线 UTC';
  byId('chart-empty').hidden = Boolean(chart && bars.length);
  byId('chart-empty').textContent = !chart ? '图表组件读取失败' :
    market?.chartError ? '日线行情暂不可用' : '正在读取 OKX 日线…';
  byId('chart-reset').disabled = !chart || !bars.length;
  if (!chart) return;
  if (market !== shownMarket || symbol !== shownSymbol) {
    const fit = bars.length && (!latestBar || symbol !== shownSymbol || (bars.length > 1 && barsByTime.size === 1));
    if (symbol !== shownSymbol) hoverTime = undefined;
    shownMarket = market;
    shownSymbol = symbol;
    latestBar = bars.at(-1);
    barsByTime = new Map(bars.map(bar => [bar.time / 1000, bar]));
    candles.setData(bars.map(bar => ({
      time: bar.time / 1000, open: bar.open, high: bar.high, low: bar.low, close: bar.close,
      ...(bar.confirmed ? {} : bar.close >= bar.open
        ? { color: '#3c8570', wickColor: '#3c8570' }
        : { color: '#995564', wickColor: '#995564' }),
    })));
    for (const { key, series } of indicators) {
      series.setData(bars.map(bar => bar[key] > 0 ? { time: bar.time / 1000, value: bar[key] } : { time: bar.time / 1000 }));
    }
    if (fit) chart.timeScale().fitContent();
    showCandle(barsByTime.get(hoverTime) || latestBar);
  }
  const legend = [...indicators];
  for (const definition of levels) {
    const level = definition.key === 'target' ? { ...definition, title: targetLabel(latest) } : definition;
    const price = latest ? level.price(latest) : undefined;
    setPriceLevel(level, price);
    if (price > 0) legend.push(level);
  }
  const key = legend.map(item => item.title).join(',');
  if (key !== legendKey) {
    legendKey = key;
    byId('chart-legend').replaceChildren(...legend.map(item => {
      const label = document.createElement('span');
      label.style.setProperty('--series', item.color);
      label.textContent = item.title;
      return label;
    }));
  }
}

chart?.subscribeCrosshairMove(({ time }) => {
  hoverTime = time;
  showCandle(barsByTime.get(time) || latestBar);
});
byId('chart-reset').onclick = () => chart?.timeScale().fitContent();

byId('enable').onclick = () => setEnabled(true);
byId('pause').onclick = () => setEnabled(false);
byId('logout-btn')?.addEventListener('click', async () => {
  try { await fetch(basePath() + 'api/logout', { method: 'POST' }); } catch {}
  location.reload();
});
setInterval(() => { if (connected && Date.now() - lastEvent > 40000) socket.close(); }, 5000);
render();
renderChart();
connect();
