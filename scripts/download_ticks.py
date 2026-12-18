#!/usr/bin/env python3
"""Download and filter Binance USD-M futures aggTrades for a time range."""

from __future__ import annotations

import argparse
import csv
import io
import json
import urllib.request
import zipfile
from datetime import datetime, timedelta, timezone
from pathlib import Path

from download_klines import utc_millis


def days_between(start_ms: int, end_ms: int):
    current = datetime.fromtimestamp(start_ms / 1000, timezone.utc).date()
    final = datetime.fromtimestamp(end_ms / 1000, timezone.utc).date()
    while current <= final:
        yield current
        current += timedelta(days=1)


def download_day(symbol: str, day) -> bytes:
    name = f"{symbol}-aggTrades-{day.isoformat()}.zip"
    url = f"https://data.binance.vision/data/futures/um/daily/aggTrades/{symbol}/{name}"
    request = urllib.request.Request(url, headers={"User-Agent": "CoreSatellite/0.1"})
    with urllib.request.urlopen(request, timeout=90) as response:
        return response.read()


def parse_archive(content: bytes, start_ms: int, end_ms: int):
    with zipfile.ZipFile(io.BytesIO(content)) as archive:
        csv_name = archive.namelist()[0]
        with archive.open(csv_name) as raw:
            reader = csv.reader(io.TextIOWrapper(raw, encoding="utf-8"))
            for row in reader:
                if len(row) < 7 or row[0].lower() == "agg_trade_id":
                    continue
                timestamp = int(row[5])
                if start_ms <= timestamp <= end_ms:
                    yield {
                        "id": int(row[0]),
                        "timestamp": timestamp,
                        "price": float(row[1]),
                        "quantity": float(row[2]),
                        "buyerMaker": row[6].lower() == "true",
                    }


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--symbol", default="BTCUSDT")
    parser.add_argument("--start", required=True, help="UTC ISO time")
    parser.add_argument("--end", required=True, help="UTC ISO time")
    parser.add_argument("--output", help="Output JSONL file")
    args = parser.parse_args()

    symbol = args.symbol.upper()
    start_ms = utc_millis(args.start)
    end_ms = utc_millis(args.end)
    if end_ms <= start_ms:
        parser.error("--end must be after --start")

    root = Path(__file__).resolve().parents[1]
    output = Path(args.output) if args.output else root / "data" / "ticks" / symbol / f"{start_ms}-{end_ms}.jsonl"
    output.parent.mkdir(parents=True, exist_ok=True)
    count = 0
    with output.open("w", encoding="utf-8") as target:
        for day in days_between(start_ms, end_ms):
            for tick in parse_archive(download_day(symbol, day), start_ms, end_ms):
                target.write(json.dumps(tick, separators=(",", ":")) + "\n")
                count += 1
    print(f"saved {count} ticks to {output}")


if __name__ == "__main__":
    main()

