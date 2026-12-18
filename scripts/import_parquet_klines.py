#!/usr/bin/env python3
"""Import partitioned Parquet OHLCV files into CoreSatellite JSON datasets."""

from __future__ import annotations

import argparse
import json
from datetime import datetime, timezone
from pathlib import Path

import pyarrow.parquet as parquet


INTERVAL_MS = {
    "15m": 15 * 60 * 1000,
    "1h": 60 * 60 * 1000,
    "4h": 4 * 60 * 60 * 1000,
    "1d": 24 * 60 * 60 * 1000,
}


def utc_millis(value: str | None) -> int | None:
    if not value:
        return None
    parsed = datetime.fromisoformat(value.replace("Z", "+00:00"))
    if parsed.tzinfo is None:
        parsed = parsed.replace(tzinfo=timezone.utc)
    return int(parsed.timestamp() * 1000)


def load_candles(root: Path, start_ms: int | None, end_ms: int | None) -> list[dict[str, float | int]]:
    candles: list[dict[str, float | int]] = []
    columns = ["open_time_ms", "open", "high", "low", "close", "volume", "state"]
    for filename in sorted(root.glob("year=*/month=*/*.parquet")):
        table = parquet.read_table(filename, columns=columns)
        for row in table.to_pylist():
            timestamp = int(row["open_time_ms"])
            if row["state"] != "closed" or (start_ms is not None and timestamp < start_ms) or (end_ms is not None and timestamp > end_ms):
                continue
            candles.append({
                "openTime": timestamp,
                "open": float(row["open"]),
                "high": float(row["high"]),
                "low": float(row["low"]),
                "close": float(row["close"]),
                "volume": float(row["volume"]),
                "closeTime": timestamp + INTERVAL_MS["15m"] - 1,
            })
    candles.sort(key=lambda candle: int(candle["openTime"]))
    for previous, current in zip(candles, candles[1:]):
        delta = int(current["openTime"]) - int(previous["openTime"])
        if delta != INTERVAL_MS["15m"]:
            raise ValueError(f"15m sequence gap or duplicate near {current['openTime']}: delta={delta}")
    return candles


def aggregate(candles: list[dict[str, float | int]], target_interval: str) -> list[dict[str, float | int]]:
    buckets: dict[int, list[dict[str, float | int]]] = {}
    target_ms = INTERVAL_MS[target_interval]
    expected_rows = target_ms // INTERVAL_MS["15m"]
    for candle in candles:
        bucket = int(candle["openTime"]) // target_ms * target_ms
        buckets.setdefault(bucket, []).append(candle)
    result: list[dict[str, float | int]] = []
    for bucket, rows in sorted(buckets.items()):
        if len(rows) != expected_rows or int(rows[0]["openTime"]) != bucket:
            continue
        result.append({
            "openTime": bucket,
            "open": rows[0]["open"],
            "high": max(float(row["high"]) for row in rows),
            "low": min(float(row["low"]) for row in rows),
            "close": rows[-1]["close"],
            "volume": sum(float(row["volume"]) for row in rows),
            "closeTime": bucket + target_ms - 1,
        })
    return result


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--input", required=True, help="Hive-partitioned Parquet root")
    parser.add_argument("--target-interval", choices=INTERVAL_MS, default="15m")
    parser.add_argument("--start", help="Optional inclusive UTC ISO timestamp")
    parser.add_argument("--end", help="Optional inclusive UTC ISO timestamp")
    parser.add_argument("--symbol", default="ETHUSDT", help="Symbol to store in the output dataset")
    parser.add_argument("--exchange", default="local-eth-backtest-parquet", help="Source label to store in the output dataset")
    parser.add_argument("--output", help="Output JSON path")
    args = parser.parse_args()

    root = Path(args.input).expanduser().resolve()
    candles = load_candles(root, utc_millis(args.start), utc_millis(args.end))
    if args.target_interval != "15m":
        candles = aggregate(candles, args.target_interval)
    if not candles:
        parser.error("no closed candles matched the requested range")

    project = Path(__file__).resolve().parents[1]
    default_name = f"{args.symbol}-{args.target_interval}-{candles[0]['openTime']}-{candles[-1]['closeTime']}.json"
    output = Path(args.output) if args.output else project / "data" / "klines" / default_name
    output.parent.mkdir(parents=True, exist_ok=True)
    payload = {
        "symbol": args.symbol,
        "interval": args.target_interval,
        "exchange": args.exchange,
        "downloadedAt": datetime.now(timezone.utc).isoformat(),
        "candles": candles,
    }
    output.write_text(json.dumps(payload, separators=(",", ":")), encoding="utf-8")
    print(f"saved {len(candles)} {args.target_interval} candles to {output}")


if __name__ == "__main__":
    main()
