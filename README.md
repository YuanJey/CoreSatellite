# CoreSatellite

K 线粗筛 + 历史 Tick 精放实验台。前端采用与 GammaPlot 相同的 React、TypeScript、Vite、Lightweight Charts 技术栈；后端使用 Go 标准库。

## 当前流程

1. 参数化脚本下载 Binance U 本位永续 K 线。
2. 前端加载本地数据集并叠加 SMA、EMA、RSI、Supertrend 指标。
3. 使用上一根已收盘 K 线的 `Supertrend(10, 3)` 与 `ATR(14)` 标记候选 K 线：
   - 多头：上一根趋势为多，当前 K 线最低价触及上一根 Supertrend 支撑。
   - 空头：上一根趋势为空，当前 K 线最高价触及上一根 Supertrend 压力。
   - 当前 K 线最终是否翻转不参与粗筛，避免未来函数。
4. 点击任意 K 线，后端从 Binance 官方日归档下载该窗口的 `aggTrades` 并缓存。
5. Tick 状态机在触及参考线后激活，跟踪最低/最高价，并按剩余收盘时间动态计算 ATR 反弹阈值；追踪超时或 K 线收盘后取消。

## 可选区间 Supertrend 回测

页面底部可选择最近 30 天、90 天、1 年或当前数据集全部历史。`ST 线挂单`直接使用数据集 OHLC；`插针追踪`需要读取 `ETHUSDT 1h` 的 Binance Tick：

- 候选、方向、参考线和 ATR 都只读取上一根已经收盘的 K 线。
- 可能发生趋势反转的第一根 K 线，盘中仍按上一个趋势处理；只有该根收盘后才确认反转并退出。
- 候选开仓及同一小时内止盈/止损冲突使用 Binance U 本位永续 `aggTrades` 判定先后。
- 默认止损为追踪开仓前的插针极值，止盈为 `3R`，单边手续费为 `5 bps`，不叠加持仓。
- 输出胜率、平均盈亏、盈亏比、Profit Factor、期望值、总 R、按 UTC 日 R 年化的 Sharpe 与最大回撤。
- 退出方式可切换为止盈/止损，或所有仓位统一在开仓所在的 1h K 线收盘退出。
- 也可选择趋势反转退出：持仓期间忽略止盈止损，只在 Supertrend 于 K 线收盘确认反转后按该收盘价平仓。
- “必须在线外”会进一步要求多单实际成交价低于上一根 Supertrend 线、空单实际成交价高于该线，而不只是 K 线影线曾经触及。
- “ST 线挂单”会在每根 K 线开始前按上一根已收盘的 Supertrend 线挂限价单，使用 Tick 确认首次触价，并以当时已知的上一根 ATR 作为 1R 风险标尺。

### Supertrend 2 趋势追踪

`Supertrend 2(N)` 使用当前 K 线之前的 `N` 根已收盘 K 线构造突破区间。当前收盘突破区间最高价才确认多头，跌破区间最低价才确认空头；影线突破不会改变趋势。趋势确认后的下一根开盘建仓，并持有到反向突破 K 线收盘退出，因此反转 K 线始终按旧趋势处理，不读取未来数据。

图表中的趋势线在多头状态只会上移，在空头状态只会下移。趋势追踪回测以入场前一根 `ATR(14)` 作为 R 值的统一计量单位，但不会使用 ATR 止损。

### Supertrend · 动态移动止损

在回测看板选择「Supertrend · 动态移动止损」（`supertrend_dynamic_stop`），可自由配置 `ST ATR 周期` 与 `ST 倍数`，适用于任意周期 OHLC 数据集。策略不设固定止盈，初始与移动止损均严格跟随上一根已收盘确认的 `Supertrend` 线单向推进；当前 K 线触发止损平仓后，按该根 K 线收盘确认的最新 `Supertrend` 方向在下一根 K 线开盘价继续建仓（插针触损但收盘未翻向则同向续开，收盘确认翻向则反手开仓），定仓 `1R` 取初始止损距离与 `ATR(STPeriod)` 中的较大值。

动态反弹距离：

```text
ATR × (base_atr_multiplier + time_weight × sqrt(remaining_ratio))
```

只有 `min_remaining_ratio <= remaining_ratio <= max_remaining_ratio` 时允许开仓。

### 日线 MA7 High / Low · 斐波那契止盈

使用 `1d` 数据集时可选择「日线 MA7 High / Low · 斐波那契止盈」（`ma7_high_low_opposite_fib`）。日线收盘高于 MA7 High 次日开盘做多（初始止损锁定对侧 MA7 Low），低于 MA7 Low 次日开盘做空（初始止损锁定对侧 MA7 High），定仓使用 ATR(7) 与初始止损距离中的较大值。以初始对侧止损为刻度 `0`、开仓价为刻度 `1` 构建纯斐波那契阶梯：未触达 `1.618` 前维持初始止损不变；盘中极值触达 `1.618` 后止损上移至 `1.0`（开仓价），触达 `2.618` 移至 `1.618`，触达 `3.618` 移至 `2.618`，按 `n + 0.618 -> (n - 1) + 0.618` 依次递推锁盈。

### 日线 EMA7 High / Low

使用 `1d` 数据集时可选择「日线 EMA7 High / Low · 对侧止损」。收盘超过 EMA7 High 做多，低于 EMA7 Low 做空，下一根开盘模拟成交。多单止损跟随 EMA7 Low 并只上调，空单止损跟随 EMA7 High 并只下调。定仓使用 ATR(7) 和初始止损距离中的较大值。

「日线 EMA7 High / Low · 平滑线止损」使用相同开仓和定仓规则。多空共用 OHLC4 的 EMA(5) 经 SMA(14) 平滑后的止损线，第 18 根日线收盘后可用。多单止损只上调，空单只下调。

「日线 EMA7 High / Low · 平滑斜率同向」（`ema7_high_low_smoothed_slope`）在平滑线止损基础上引入零超参数斜率确认：仅当收盘突破 EMA7 High 且平滑止损线一阶斜率大于 0 时做多、跌破 EMA7 Low 且平滑止损线一阶斜率小于 0 时做空，第 19 根日线收盘后可开仓，定仓与持仓单向移动止损规则保持一致。

「日线 EMA7 High / Low · 平滑线止损 (多币种全仓)」（`ema7_smoothed_multi_all_in`）自动加载 `BTCUSDT`、`ETHUSDT`、`SOLUSDT` 在 `2023-01-01` 至 `2026-11-29`（`1429` 个完整 UTC 日）对齐的 `15m` 数据集，聚合日线计算各自 EMA7 High / Low、ATR(7) 与平滑止损线，持仓期间按 `15m` K 线推进：三币共用全仓资金池并各均分 `1/3` 总风险比例独立建仓；若 `BTCUSDT` 在某根 `15m` 触发止损离场，则按该根 `15m` 收盘价同步平掉与 BTC 同方向的其他在场币种（反向对冲持仓保留，BTC 空仓时各币种按原策略独立运行与次日重开）。

### 4 小时 EMA64 High / Low

在回测页选择「4 小时 EMA64 High / Low · 对侧止损」。UTC 4 小时收盘高于 EMA64 High 时做多、低于 EMA64 Low 时做空，下一根开盘成交。多单以 EMA64 Low 止损并只上调，空单以 EMA64 High 止损并只下调。定仓距离取入场到止损的距离与最近一根已确认日线 ATR(7) 中的较大值。

使用 15m 数据集时，回测聚合出 4h 信号和日线 ATR，并按 15m K 线检查止损。也可使用 4h 数据集，届时按 4h K 线检查止损。

## 下载 K 线

项目只依赖 Python 标准库：

```bash
python scripts/download_klines.py \
  --symbol BTCUSDT \
  --interval 4h \
  --start 2025-01-01T00:00:00Z \
  --end 2025-03-01T00:00:00Z
```

支持 Binance 原生周期，也支持本地 UTC 对齐的 `3h`。选择 `3h` 时脚本自动下载 `1h` 并合成 `00/03/06/.../21 UTC` K 线：

已有 Hive 分区 Parquet K 线也可以直接导入；当前 15m 数据可严格聚合为 UTC 对齐的 1h、4h 或 1d：

```bash
python3 scripts/import_parquet_klines.py \
  --input /Users/jayyuan/GolandProjects/eth-backtest/symbol=ETH-USDT/timeframe=15m \
  --target-interval 4h
```

`supertrend_limit` 入场直接使用 OHLC 的高低价判断限价线是否触及，因此不需要再次下载 Tick；插针后追踪反弹入场仍需要逐笔成交数据。

资金回测接口 `/api/backtests/one-per-trend` 使用 4h K 线与 Supertrend(10,3)。首次触线开仓；趋势线向有利方向移动后，只在未成交过的新线位挂单，并且仅在已有仓位浮盈时加仓。每层按历史已实现权益峰值的 1% 风险预算与 2 ATR 参考距离反推仓位。未加仓的单层持仓在 4h 收盘确认扣费后浮盈时，从下一根开始启用覆盖双边手续费的保本损；已加仓的篮子仍在趋势反转收盘平仓。

```bash
python scripts/download_klines.py --symbol ETHUSDT --interval 3h \
  --start 2025-01-01T00:00:00Z --end 2025-03-01T00:00:00Z
```

如需单独下载一个 Tick 时间窗：

```bash
python scripts/download_ticks.py --symbol BTCUSDT \
  --start 2025-01-01T00:00:00Z --end 2025-01-01T04:00:00Z
```

## 启动

终端一：

```bash
cd backend
go run ./cmd/server --data ../data
```

终端二：

```bash
cd frontend
npm install
npm run dev
```

打开 `http://localhost:5173`。Vite 会将 `/api` 代理至 `http://localhost:8080`。

## 验证

```bash
cd backend && go test ./...
cd frontend && npm run build
```

历史行情不保证未来表现。历史回测服务与下方的 OKX 交易进程独立运行。


## OKX 交易控制台

交易进程与历史回测服务分别运行。Ubuntu 服务器需安装 Docker Engine 和 Compose 插件。Compose 默认构建并运行 `linux/amd64` 镜像，ARM64 Ubuntu 在 `.env.live` 中设置 `CORE_LIVE_PLATFORM=linux/arm64`。容器默认时区为 `Asia/Shanghai`，策略仍以 OKX UTC 日线生成信号。

交易控制台在 <http://127.0.0.1:8081/>，默认 OKX 模拟盘，初次部署时开仓处于暂停状态。

```bash
cp .env.live.example .env.live
chmod 600 .env.live
# 在 .env.live 里设置管理密码，并填写 OKX 模拟盘的三项 API 凭据
docker compose --env-file .env.live -f compose.live.yaml up -d --build
docker compose --env-file .env.live -f compose.live.yaml logs -f live
```

Ubuntu x86_64 也可以直接运行发布镜像。将 `.env.live.example` 复制为 `.env.live` 并填写凭据后执行：

```bash
docker run -d --name coresatellite --restart unless-stopped \
  --env-file .env.live \
  -p 127.0.0.1:8081:8081 \
  -v coresatellite-live-state:/var/lib/coresatellite \
  yuanjay/coresatellite:v1.0.12
```

若镜像先在 Mac 上构建，可打包后传到 Ubuntu：

```bash
docker buildx build --platform linux/amd64 --load -f Dockerfile.live -t coresatellite-live:local .
docker save -o coresatellite-live-ubuntu.tar coresatellite-live:local
```

把归档和部署配置传到 Ubuntu，配置好 `.env.live` 后执行：

```bash
docker load -i coresatellite-live-ubuntu.tar
docker compose --env-file .env.live -f compose.live.yaml up -d --no-build --pull never
```

- 使用 `CORE_ADMIN_USER` 和 `CORE_ADMIN_PASSWORD` 登录。服务默认只绑定宿主机回环地址，远程访问使用 SSH 隧道或 HTTPS 反向代理。
- 模拟盘使用 `CORE_LIVE_MODE=demo`，真实账户使用 `CORE_LIVE_MODE=live`。两种模式的仓位意图和参数分开保存。OKX 凭据只通过 `OKX_API_KEY`、`OKX_SECRET_KEY` 和 `OKX_PASSPHRASE` 注入。模拟盘可以留空全部 OKX 凭据查看控制台。
- 使用专用子账户和单向持仓模式。交易线性 USDT 永续，使用全仓模式，开仓前设置并核对控制台配置的 OKX 杠杆。控制台可设置标的、方向、基础资金、基础风险比例、连亏仓位乘数、连亏仓位上限和 OKX 杠杆。
- 「交易参数 → 策略」可选择 MA7 High / Low、EMA7 High / Low 平滑线止损或 EMA7 High / Low 平滑斜率同向。默认和升级后的旧配置均使用 MA7。切换前先暂停开仓，等待空仓和策略委托对账完成。EMA7 模式在 UTC 确认日线突破 EMA7 High / Low 时判断方向，多空共用 OHLC4 的 EMA(5) 经 SMA(14) 平滑后的止损线（平滑线止损至少需要 18 根确认日线；平滑斜率同向进一步要求平滑止损线一阶斜率与突破方向严格同向，至少需要 19 根确认日线）。
- 只接受 OKX UTC 确认日线。启动服务或重新启用自动开仓后，只处理在该时点之后收盘的日线信号。以实时买卖盘参考价到止损的距离与 ATR(7) 的较大值估算仓位，按照交易所合约面值、步长和最小数量下单。市价成交与估算价格之间可能有差异。风险预算以基础资金和既有平仓权益峰值中的较大值为基数，乘以基础风险比例和连亏仓位乘数的连亏次数次方，实际乘数受可选上限约束。完全平仓并确认权益后才更新峰值。启用新版本时，沿用原状态卷的平仓权益记录。连亏仓位乘数默认 `1`，上限留空表示不设上限。杠杆只用于 OKX 保证金设置。
- 市价开仓附带交易所托管的市价止损。持仓期间每轮对账核验保护单，收盘后只向保护方向移动止损。暂停开仓后仍维护现有持仓。服务停止后，交易所已生效的止损仍可触发，移动止损需要服务运行。
- 从 v1.0.0 升级时，沿用原有状态卷。旧配置自动暂停开仓，有持仓时继续管理保护单。设置基础资金和杠杆后，再启用开仓。
- 模拟盘暂停自动开仓、空仓且无待处理委托时，可以使用「开多测试」「开空测试」。手动指定方向替代突破信号，复用所选策略的止损、ATR(7) 定仓、市价下单和保护单对账。一笔测试单结束后可继续测试另一个方向。
- 控制台使用 TradingView Lightweight Charts 显示最近 90 根 UTC 日线以及所选策略的均线。EMA7 模式会显示平滑线，与 OKX 已确认的止损触发价分开。持仓均价、张数、未实现盈亏和止损单分别显示。服务端订阅 OKX 的 UTC 日线和盘口成交价。日线确认推送会唤醒策略校验 REST 历史数据，断线时继续使用 REST 轮询。浏览器通过同源 `/ws` 接收价格、图表、权益、持仓和止损快照，自动心跳和退避重连。权益、持仓及委托状态由服务端继续通过 REST 对账。若通过反向代理访问，需转发 WebSocket Upgrade 并保留原 Host。
- 控制台的平仓权益记录使用 OKX 返回的子账户 USDT 权益。每笔完全平仓只保存一次，显示对账时间、平仓净盈亏、权益、已记录平仓权益峰值及回撤。配置的基础资金建立初始定仓基准，充值、转出和其他交易会影响后续记录的账户权益。
- 连亏按合约统计，以 OKX 仓位历史的已实现盈亏为准，单笔净盈亏大于或等于零时归零。缺少已实现盈亏的记录划定统计起点。连亏仓位乘数大于 `1` 时，程序等待平仓盈亏对账完成后再处理新开仓。
- 持久卷保存参数和交易状态。容器重启后继续按原订单 ID 对账。若订单提交结果不明，先查 OKX 成交和委托记录，保留状态卷供核对。健康检查只说明控制台进程在线，交易状态以控制台最近对账和错误提示为准。
- 正式账户启用之前，用模拟盘确认开仓、附带止损、止损改单、重启恢复和部分成交保护。实盘入场和止损均用市价。

## 变更日志

- **2026-12-21**：回测看板新增优化策略「日线 EMA7 High / Low · 平滑斜率同向」（`ema7_high_low_smoothed_slope`）。
  - **变更内容**：`SmoothedStopWindow` 增量维护平滑止损线一阶差分斜率（`Slope()`）；回测通道状态机增加方向准入门控；前端看板趋势指标下拉列表、退出标签及规则说明接入该策略并补充多空对称单元测试。
  - **影响范围**：`backend/internal/machannel/ema.go`、`backend/internal/backtest/ma_channel.go`、`backend/internal/backtest/ema_channel.go`、`backend/internal/backtest/ema_channel_test.go`、`backend/internal/backtest/monthly.go`、`backend/cmd/server/main.go`、`frontend/src/types.ts`、`frontend/src/App.tsx`；仅扩展历史回测看板可选策略，不影响既有回测模式与 OKX 实盘引擎行为。
- **2026-12-22**：OKX 实盘引擎与交易控制台接入优化策略「EMA7 High / Low · 平滑斜率同向」（`ema7_high_low_smoothed_slope`）。
  - **变更内容**：实盘引擎 `live.Engine` 注册 `StrategyEMA7SmoothedSlope`，在 `daily()` 对账中校验至少 19 根确认日线并对逆斜率/零斜率突破信号执行空仓门控，同时在 `Status` 快照中暴露 `smoothedSlope`；实盘内嵌控制台（`index.html` 与 `dashboard.js`）新增该策略选项并同步联动 `EMA7 High / Low` 与 `平滑线止损` 图表图层；补充多空双向实盘生命周期单元测试。
  - **影响范围**：`backend/internal/live/engine.go`、`backend/internal/live/engine_test.go`、`backend/cmd/live/index.html`、`backend/cmd/live/assets/dashboard.js`；保持既有默认策略 `ma7_high_low` 与存量状态卷 100% 向后兼容。
- **2026-12-23**：历史回测看板新增「日线 MA7 High / Low · 斐波那契止盈」（`ma7_high_low_opposite_fib`）。
  - **变更内容**：`machannel` 新增 `FibonacciLadderStop`（`0->1` 标准斐波那契坐标纯阶梯移动止损计算）；`backtest` 新增 `runMA7OppositeFib` 无未来函数日线状态机并拆分初始止损与阶梯止盈退出原因，补充多空双向阶梯推进及同根回撤单测；前端回测看板接入策略选项、数据集校验、说明文案与退出明细标签。
  - **影响范围**：`backend/internal/machannel/rules.go`、`backend/internal/backtest/ma_channel.go`、`backend/internal/backtest/ma_channel_test.go`、`backend/internal/backtest/monthly.go`、`backend/cmd/server/main.go`、`frontend/src/types.ts`、`frontend/src/App.tsx`；仅扩展历史回测看板，不影响实盘引擎。
- **2026-12-24**：历史回测看板新增「日线 EMA7 High / Low · 平滑线止损 (多币种全仓)」（`ema7_smoothed_multi_all_in`）。
  - **变更内容**：补齐 `ETHUSDT` `2023-01-01 → 2026-11-29` 同源 `15m` 数据集；新增 `RunMultiAssetEMA7Smoothed` 实现 `BTCUSDT + ETHUSDT + SOLUSDT` 三币 `1429` 天（`137,184` 根 `15m` K 线）日内同步精放、BTC 止损同向联动平仓（`btc_sync_stop`）与全仓共享净值 `1/3` 风险均分结算；`CandleStore` 支持多币种 `15m` 数据集自动匹配加载；前端看板接入多币种回测入口、分币种明细标签与联动退出标识，并补充联动与定仓单元测试。
  - **影响范围**：`backend/internal/backtest/ema_channel_multi.go`、`backend/internal/backtest/ema_channel_multi_test.go`、`backend/internal/backtest/monthly.go`、`backend/internal/store/candles.go`、`backend/cmd/server/main.go`、`frontend/src/types.ts`、`frontend/src/App.tsx`、`data/klines/ETHUSDT-15m-2023-01-01-2026-11-29.json`；仅扩展历史回测看板，不影响实盘引擎。
- **2026-12-24（增量 2）**：历史回测看板新增全周期策略「Supertrend · 动态移动止损」（`supertrend_dynamic_stop`）。
  - **变更内容**：新增 `runSupertrendDynamicStop` 状态机，支持自定义 `ST ATR 周期` 与 `ST 倍数`，不设固定止盈、止损随确认 `Supertrend` 线单向移动，止损当根收盘后按最新确认趋势方向在下一根 K 线开盘价继续建仓，并开放资金衰减定仓与连亏乘数；前端看板接入该策略、参数表单联动与止损标签，补充多空移损及同向/翻向续开单元测试。
  - **影响范围**：`backend/internal/backtest/supertrend_stop.go`、`backend/internal/backtest/supertrend_stop_test.go`、`backend/internal/backtest/monthly.go`、`backend/cmd/server/main.go`、`frontend/src/types.ts`、`frontend/src/App.tsx`；仅扩展历史回测看板，不影响实盘引擎。
