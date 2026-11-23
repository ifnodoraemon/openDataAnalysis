#!/usr/bin/env python3
"""Attribute scenario run duration to model calls, tool calls and idle gaps.

The runtime emits `llm_request_started` / `llm_request_finished` telemetry, and
every `tool_result` already carries its own duration. This script folds one
recorded run directory (`tmp/scenario-runs/<timestamp>-<id>/events.ndjson`)
into a critical-path table so a timeout can be explained instead of guessed at.

Usage:
    python3 scripts/run_timing_report.py
    python3 scripts/run_timing_report.py --runs-dir tmp/scenario-runs --limit 20
    python3 scripts/run_timing_report.py --json > tmp/timing-report.json

The script is read-only: it never starts a session or calls a model.
"""

import argparse
import json
import pathlib
import statistics
import sys
from collections import Counter, defaultdict

REPO_ROOT = pathlib.Path(__file__).resolve().parent.parent
DEFAULT_RUNS_DIR = REPO_ROOT / "tmp" / "scenario-runs"

TERMINAL_EVENTS = {
    "run_completed": "completed",
    "run_cancelled": "cancelled",
    "user_request_input": "waiting_user_input",
    "error": "error",
    "scenario_timeout": "timeout",
}


def read_events(events_path):
    records = []
    if not events_path.exists():
        return records
    for line in events_path.read_text(encoding="utf-8", errors="ignore").splitlines():
        line = line.strip()
        if not line:
            continue
        try:
            record = json.loads(line)
        except json.JSONDecodeError:
            continue
        event = record.get("event") or {}
        records.append(
            {
                "elapsed_ms": record.get("elapsed_ms") or 0,
                "type": event.get("type") or "",
                "data": event.get("data") or {},
            }
        )
    return records


def scenario_id(run_dir_name):
    parts = run_dir_name.split("-", 2)
    raw = parts[2] if len(parts) == 3 else run_dir_name
    return raw.rsplit("-", 1)[0] if raw.rsplit("-", 1)[-1].isdigit() else raw


def analyze_run(run_dir):
    records = read_events(run_dir / "events.ndjson")
    if not records:
        return None

    outcome = None
    total_ms = 0
    llm_calls = 0
    llm_retries = 0
    llm_ms = 0
    llm_max_ms = 0
    llm_errors = Counter()
    llm_prompt_tokens = 0
    llm_completion_tokens = 0
    tool_calls = 0
    tool_ms = 0
    tool_max_ms = 0
    tool_slowest = ("", 0)
    max_gap_ms = 0
    max_gap_after = ""
    max_gap_before = ""
    started_calls = set()

    previous = None
    for record in records:
        elapsed = record["elapsed_ms"]
        total_ms = max(total_ms, elapsed)
        kind = record["type"]
        data = record["data"]

        if kind in TERMINAL_EVENTS:
            outcome = TERMINAL_EVENTS[kind]

        if previous is not None:
            gap = elapsed - previous["elapsed_ms"]
            if gap > max_gap_ms:
                max_gap_ms = gap
                max_gap_after = previous["type"]
                max_gap_before = kind

        if kind == "llm_request_started":
            call_id = data.get("call_id") or ""
            if call_id:
                started_calls.add(call_id)
        elif kind == "llm_request_finished":
            llm_calls += 1
            attempt = int(data.get("attempt") or 1)
            if attempt > 1:
                llm_retries += 1
            duration = int(data.get("duration_ms") or 0)
            llm_ms += duration
            llm_max_ms = max(llm_max_ms, duration)
            llm_prompt_tokens += int(data.get("prompt_tokens") or 0)
            llm_completion_tokens += int(data.get("completion_tokens") or 0)
            if data.get("status") == "error":
                llm_errors[data.get("error_code") or "unknown"] += 1
        elif kind == "tool_result":
            tool_calls += 1
            # SSE tool results carry milliseconds under "duration"; some older
            # recordings used "duration_ms".
            duration = int(data.get("duration") or data.get("duration_ms") or 0)
            tool_ms += duration
            if duration > tool_max_ms:
                tool_max_ms = duration
                tool_slowest = (data.get("name") or "?", duration)

        previous = record

    return {
        "run": run_dir.name,
        "scenario": scenario_id(run_dir.name),
        "outcome": outcome or "unknown",
        "total_s": round(total_ms / 1000.0, 1),
        "llm_calls": llm_calls,
        "llm_retries": llm_retries,
        "llm_s": round(llm_ms / 1000.0, 1),
        "llm_max_s": round(llm_max_ms / 1000.0, 1),
        "llm_errors": dict(llm_errors),
        "prompt_tokens": llm_prompt_tokens,
        "completion_tokens": llm_completion_tokens,
        "tool_calls": tool_calls,
        "tool_s": round(tool_ms / 1000.0, 1),
        "tool_max_s": round(tool_max_ms / 1000.0, 1),
        "tool_slowest": f"{tool_slowest[0]} {round(tool_slowest[1] / 1000.0, 1)}s"
        if tool_slowest[0]
        else "-",
        "max_gap_s": round(max_gap_ms / 1000.0, 1),
        "gap_after": max_gap_after,
        "gap_before": max_gap_before,
        "unaccounted_s": round(
            max(0.0, total_ms / 1000.0 - (llm_ms + tool_ms) / 1000.0), 1
        ),
    }


def collect(runs_dir):
    runs = []
    for run_dir in sorted(runs_dir.iterdir()):
        if not run_dir.is_dir():
            continue
        analyzed = analyze_run(run_dir)
        if analyzed is not None:
            runs.append(analyzed)
    return runs


def summarize(runs):
    outcomes = Counter(run["outcome"] for run in runs)
    completed = [run["total_s"] for run in runs if run["outcome"] == "completed"]
    summary = {
        "runs": len(runs),
        "outcomes": dict(outcomes),
        "completed_median_s": round(statistics.median(completed), 1)
        if completed
        else None,
        "completed_p95_s": round(
            statistics.quantiles(completed, n=20)[-1], 1
        )
        if len(completed) >= 20
        else (max(completed) if completed else None),
        "timeout_runs": [
            {
                "run": run["run"],
                "scenario": run["scenario"],
                "total_s": run["total_s"],
                "llm_s": run["llm_s"],
                "llm_max_s": run["llm_max_s"],
                "llm_retries": run["llm_retries"],
                "max_gap_s": run["max_gap_s"],
                "gap_after": run["gap_after"],
                "gap_before": run["gap_before"],
            }
            for run in runs
            if run["outcome"] == "timeout"
        ],
        "llm_error_codes": dict(
            Counter(
                code
                for run in runs
                for code, count in run["llm_errors"].items()
                for _ in range(count)
            )
        ),
    }
    return summary


def print_markdown(runs, summary, limit):
    print("# 运行时长归因报告\n")
    print(f"运行总数：{summary['runs']}，结果分布：{summary['outcomes']}\n")
    if summary["completed_median_s"] is not None:
        print(
            f"完成 run 的中位时长：{summary['completed_median_s']}s；"
            f"p95：{summary['completed_p95_s']}s\n"
        )
    if summary["llm_error_codes"]:
        print(f"LLM 错误码分布：{summary['llm_error_codes']}\n")

    print("## 单次运行\n")
    print(
        "| 场景 | 结果 | 总时长 | LLM 次数 | LLM 耗时 | LLM 最长 | 重试 | 工具次数 | 工具耗时 | 最大空档 | 空档区间 | 未归因 |"
    )
    print(
        "|---|---|---|---|---|---|---|---|---|---|---|---|"
    )
    ordered = sorted(runs, key=lambda run: run["total_s"], reverse=True)[:limit]
    for run in ordered:
        gap = f"{run['gap_after']}→{run['gap_before']}"
        print(
            f"| {run['scenario']} | {run['outcome']} | {run['total_s']}s | "
            f"{run['llm_calls']} | {run['llm_s']}s | {run['llm_max_s']}s | "
            f"{run['llm_retries']} | {run['tool_calls']} | {run['tool_s']}s | "
            f"{run['max_gap_s']}s | {gap} | {run['unaccounted_s']}s |"
        )

    if summary["timeout_runs"]:
        print("\n## 超时归因\n")
        for run in summary["timeout_runs"]:
            print(
                f"- `{run['scenario']}`：总 {run['total_s']}s，LLM 合计 {run['llm_s']}s"
                f"（最长单次 {run['llm_max_s']}s，重试 {run['llm_retries']} 次），"
                f"最大空档 {run['max_gap_s']}s（{run['gap_after']}→{run['gap_before']}）"
            )

    print(
        "\n> 说明：未归因 = 总时长 − LLM 耗时 − 工具耗时，包含报告渲染、"
        "截图捕获、事件持久化与调度开销。LLM 事件缺失时该列会偏大，"
        "说明运行没有遥测数据，而不是没有耗时。"
    )


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--runs-dir", default=str(DEFAULT_RUNS_DIR))
    parser.add_argument("--limit", type=int, default=20)
    parser.add_argument("--json", action="store_true")
    args = parser.parse_args()

    runs_dir = pathlib.Path(args.runs_dir)
    if not runs_dir.is_dir():
        print(f"runs dir not found: {runs_dir}", file=sys.stderr)
        return 2

    runs = collect(runs_dir)
    summary = summarize(runs)
    if args.json:
        print(json.dumps({"summary": summary, "runs": runs}, ensure_ascii=False, indent=2))
        return 0
    print_markdown(runs, summary, args.limit)
    return 0


if __name__ == "__main__":
    sys.exit(main())
