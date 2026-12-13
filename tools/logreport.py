#!/usr/bin/env python3
"""Summarize the nginx JSON access log written by deploy/nginx.conf.

Usage: python3 tools/logreport.py access.log     (or pipe the log on stdin)
Prints request count, status split, latency percentiles and each upstream's share.
Standard library only.
"""
import json
import sys
from collections import Counter


def percentile(sorted_vals, p):
    if not sorted_vals:
        return 0.0
    return sorted_vals[min(len(sorted_vals) - 1, int(p * (len(sorted_vals) - 1)))]


def summarize(lines):
    total, bad_lines = 0, 0
    status, upstream, times = Counter(), Counter(), []
    for line in lines:
        line = line.strip()
        if not line:
            continue
        try:
            rec = json.loads(line)
            st, rt = int(rec["status"]), float(rec["rt"])
        except (ValueError, KeyError, TypeError):
            bad_lines += 1
            continue
        total += 1
        status[st] += 1
        times.append(rt)
        # "a:8080, b:8080" means nginx retried on a second server; credit the last one.
        up = str(rec.get("up", "")).split(",")[-1].strip() or "none"
        upstream[up] += 1
    times.sort()
    return {
        "requests": total,
        "skipped_lines": bad_lines,
        "status": dict(sorted(status.items())),
        "p50_ms": round(percentile(times, 0.50) * 1000, 2),
        "p95_ms": round(percentile(times, 0.95) * 1000, 2),
        "p99_ms": round(percentile(times, 0.99) * 1000, 2),
        "upstream": dict(sorted(upstream.items())),
    }


def main(argv):
    src = open(argv[1]) if len(argv) > 1 else sys.stdin
    with src:
        r = summarize(src)
    print(f"requests {r['requests']}  (skipped {r['skipped_lines']} unreadable lines)")
    print("status   " + "  ".join(f"{k}:{v}" for k, v in r["status"].items()))
    print(f"latency  p50 {r['p50_ms']} ms  p95 {r['p95_ms']} ms  p99 {r['p99_ms']} ms")
    for up, n in r["upstream"].items():
        share = 100 * n / r["requests"] if r["requests"] else 0
        print(f"upstream {up}  {n}  ({share:.0f}%)")
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
