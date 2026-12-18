#!/usr/bin/env python3
"""Download Binance USD-M futures klines into CoreSatellite's data format."""

from __future__ import annotations

import argparse
import json
import time
import urllib.parse
import urllib.request
from datetime import datetime, timezone
from pathlib import Path


API_URL = "https://fapi.binance.com/fapi/v1/klines"


def utc_millis(value: str) -> int:
    normalized = value.replace("Z", "+00:00")
    parsed = datetime.fromisoformat(normalized)
    if parsed.tzinfo is None:
        parsed = parsed.replace(tzinfo=timezone.utc)
    return int(parsed.timestamp() * 1000)


def request_json(parameters: dict[str, str | int]) -> list[list[object]]:
    url = f"{API_URL}?{urllib.parse.urlencode(parameters)}"
    request = urllib.request.Request(url, headers={"User-Agent": "CoreSatellite/0.1"})
    with urllib.request.urlopen(request, timeout=30) as response:
        return json.load(response)


def download(symbol: str, interval: str, start_ms: int, end_ms: int) -> list[dict[str, object]]:
    candles: list[dict[str, object]] = []
    cursor = start_ms
    while cursor <= end_ms:
        rows = request_json({
            "symbol": symbol,
            "interval": interval,
            "startTime": cursor,
            "endTime": end_ms,
            "limit": 1500,
        })
        if not rows:
            break
        for row in rows:
            candles.append({
                "openTime": int(row[0]),
                "open": float(row[1]),
                "high": float(row[2]),
                "low": float(row[3]),
                "close": float(row[4]),
                "volume": float(row[5]),
                "closeTime": int(row[6]),
            })
        next_cursor = int(rows[-1][6]) + 1
        if next_cursor <= cursor:
            break
        cursor = next_cursor
        time.sleep(0.08)
    return candles


def aggregate_3h(candles: list[dict[str, object]]) -> list[dict[str, object]]:
    """Aggregate UTC-aligned 1h candles into complete 3h candles."""
    buckets: dict[int, list[dict[str, object]]] = {}
    three_hours_ms = 3 * 60 * 60 * 1000
    for candle in candles:
        bucket = int(candle["openTime"]) // three_hours_ms * three_hours_ms
        buckets.setdefault(bucket, []).append(candle)

    result: list[dict[str, object]] = []
    for bucket, rows in sorted(buckets.items()):
        rows.sort(key=lambda row: int(row["openTime"]))
        if len(rows) != 3 or int(rows[0]["openTime"]) != bucket:
            continue
        result.append({
            "openTime": bucket,
            "open": rows[0]["open"],
            "high": max(float(row["high"]) for row in rows),
            "low": min(float(row["low"]) for row in rows),
            "close": rows[-1]["close"],
            "volume": sum(float(row["volume"]) for row in rows),
            "closeTime": int(rows[-1]["closeTime"]),
        })
    return result


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--symbol", default="BTCUSDT", help="USD-M futures symbol")
    parser.add_argument("--interval", default="1m", help="Binance interval, e.g. 1m, 5m, 1h")
    parser.add_argument("--start", required=True, help="UTC ISO time, e.g. 2025-01-01T00:00:00Z")
    parser.add_argument("--end", required=True, help="UTC ISO time")
    parser.add_argument("--output", help="Output JSON file; defaults to data/klines/<symbol>-<interval>-<start>-<end>.json")
    args = parser.parse_args()

    symbol = args.symbol.upper()
    start_ms = utc_millis(args.start)
    end_ms = utc_millis(args.end)
    if end_ms <= start_ms:
        parser.error("--end must be after --start")

    source_interval = "1h" if args.interval == "3h" else args.interval
    candles = download(symbol, source_interval, start_ms, end_ms)
    if args.interval == "3h":
        candles = aggregate_3h(candles)
    root = Path(__file__).resolve().parents[1]
    default_name = f"{symbol}-{args.interval}-{start_ms}-{end_ms}.json"
    output = Path(args.output) if args.output else root / "data" / "klines" / default_name
    output.parent.mkdir(parents=True, exist_ok=True)
    payload = {
        "symbol": symbol,
        "interval": args.interval,
        "exchange": "binance-um-futures",
        "downloadedAt": datetime.now(timezone.utc).isoformat(),
        "candles": candles,
    }
    output.write_text(json.dumps(payload, separators=(",", ":")), encoding="utf-8")
    print(f"saved {len(candles)} candles to {output}")


if __name__ == "__main__":
    main()

