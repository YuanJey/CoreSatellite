import { useEffect, useRef } from 'react';
import {
  CandlestickSeries,
  createChart,
  createSeriesMarkers,
  HistogramSeries,
  LineSeries,
} from 'lightweight-charts';
import type { IPriceLine, ISeriesApi, MouseEventParams, Time } from 'lightweight-charts';
import type { Candle, IndicatorConfig } from '../types';
import { candidateIndexes, indicatorPoints } from '../lib/indicators';

interface Props {
  candles: Candle[];
  indicators: IndicatorConfig[];
  selectedOpenTime?: number;
  onSelect: (openTime: number) => void;
}

export function MarketChart({ candles, indicators, selectedOpenTime, onSelect }: Props) {
  const container = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (!container.current || candles.length === 0) return;
    const chart = createChart(container.current, {
      width: container.current.clientWidth,
      height: 610,
      layout: { background: { color: '#0d1017' }, textColor: '#7d879b', fontFamily: 'Inter, ui-sans-serif, system-ui' },
      grid: { vertLines: { color: '#181d27' }, horzLines: { color: '#181d27' } },
      crosshair: { vertLine: { color: '#50617b' }, horzLine: { color: '#50617b' } },
      rightPriceScale: { borderColor: '#242b39', scaleMargins: { top: 0.08, bottom: 0.25 } },
      timeScale: { borderColor: '#242b39', timeVisible: true, secondsVisible: false },
    });

    const candleSeries = chart.addSeries(CandlestickSeries, {
      upColor: '#16c784', downColor: '#ea5367', wickUpColor: '#16c784', wickDownColor: '#ea5367', borderVisible: false,
    });
    candleSeries.setData(candles.map((candle) => ({
      time: candle.openTime / 1000 as never,
      open: candle.open, high: candle.high, low: candle.low, close: candle.close,
    })));

    const volumeSeries = chart.addSeries(HistogramSeries, { priceScaleId: 'volume', priceFormat: { type: 'volume' } });
    chart.priceScale('volume').applyOptions({ scaleMargins: { top: 0.82, bottom: 0 } });
    volumeSeries.setData(candles.map((candle) => ({
      time: candle.openTime / 1000 as never,
      value: candle.volume,
      color: candle.close >= candle.open ? 'rgba(22,199,132,.22)' : 'rgba(234,83,103,.22)',
    })));

    const indicatorPriceLines: Array<{
      series: ISeriesApi<'Line'>;
      priceLine: IPriceLine;
      latestValue: number;
    }> = [];
    indicators.forEach((indicator) => {
      const isRSI = indicator.kind === 'rsi';
      const title = indicator.kind === 'rolling_breakout'
        ? `SUPERTREND 2 (${indicator.period})`
        : `${indicator.kind.toUpperCase()} ${indicator.period}${indicator.kind === 'supertrend' ? ` × ${indicator.multiplier}` : ` ${indicator.source}`}`;
      const series = chart.addSeries(LineSeries, {
        color: indicator.color,
        lineWidth: 2,
        priceScaleId: isRSI ? `rsi-${indicator.id}` : 'right',
        title: '',
        priceLineVisible: false,
        lastValueVisible: false,
      });
      if (isRSI) chart.priceScale(`rsi-${indicator.id}`).applyOptions({ scaleMargins: { top: 0.76, bottom: 0.04 } });
      const points = indicatorPoints(candles, indicator).map((point) => ({ time: point.time as never, value: point.value }));
      series.setData(points);
      const latest = points.at(-1);
      if (latest) {
        const priceLine = series.createPriceLine({
          price: latest.value,
          color: indicator.color,
          lineVisible: false,
          axisLabelVisible: true,
          title,
        });
        indicatorPriceLines.push({ series, priceLine, latestValue: latest.value });
      }
    });

    const handleCrosshairMove = (parameter: MouseEventParams<Time>) => {
      if (parameter.time === undefined) {
        indicatorPriceLines.forEach(({ priceLine, latestValue }) => {
          priceLine.applyOptions({ price: latestValue, axisLabelVisible: true });
        });
        return;
      }
      indicatorPriceLines.forEach(({ series, priceLine }) => {
        const point = parameter.seriesData.get(series);
        const value = point && 'value' in point ? point.value : undefined;
        priceLine.applyOptions({
          axisLabelVisible: typeof value === 'number',
          ...(typeof value === 'number' ? { price: value } : {}),
        });
      });
    };
    chart.subscribeCrosshairMove(handleCrosshairMove);

    const candidates = new Map<number, 'long' | 'short'>();
    indicators.forEach((indicator) => {
      if (!indicator.showSignals || (indicator.kind !== 'supertrend' && indicator.kind !== 'rolling_breakout')) return;
      const signals = candidateIndexes(
        candles,
        indicator.kind,
        indicator.period,
        indicator.multiplier ?? 3,
        'trend_following',
      );
      signals.forEach((direction, openTime) => candidates.set(openTime, direction));
    });
    const markers: any[] = [];
    candidates.forEach((direction, openTime) => {
      markers.push({
        time: openTime / 1000,
        position: direction === 'long' ? 'belowBar' : 'aboveBar',
        color: direction === 'long' ? '#39d9ac' : '#ff7588',
        shape: direction === 'long' ? 'arrowUp' : 'arrowDown',
        text: direction === 'long' ? 'L' : 'S',
        size: 1,
      });
    });
    if (selectedOpenTime) {
      markers.push({ time: selectedOpenTime / 1000, position: 'aboveBar', color: '#f3b85b', shape: 'circle', text: '已选', size: 1.5 });
    }
    markers.sort((left, right) => left.time - right.time);
    createSeriesMarkers(candleSeries, markers);

    chart.subscribeClick((parameter) => {
      if (typeof parameter.time !== 'number') return;
      onSelect(parameter.time * 1000);
    });
    chart.timeScale().fitContent();

    const resizeObserver = new ResizeObserver(() => {
      if (container.current) chart.applyOptions({ width: container.current.clientWidth });
    });
    resizeObserver.observe(container.current);
    return () => {
      resizeObserver.disconnect();
      chart.unsubscribeCrosshairMove(handleCrosshairMove);
      chart.remove();
    };
  }, [candles, indicators, onSelect, selectedOpenTime]);

  return <div className="market-chart" ref={container} />;
}

