#!/usr/bin/env python3
"""Report long-task stability instead of single-run pass rates.

A single pass rate hides the thing users actually feel: a task that fails one
time in four is "working" in aggregate and still broken in practice. This
script groups the recorded scenario runs by task and reports:

  - runs / passes / pass rate per task
  - pass^k: the probability that k independent runs of the same task all pass
  - tasks that are unstable (0 < passes < runs)

Usage:
    python3 scripts/stability_report.py [--runs-dir tmp/scenario-runs] [--k 3] [--json]
"""

import argparse
import json
import math
import pathlib
import re
import sys
from collections import defaultdict

REPO_ROOT = pathlib.Path(__file__).resolve().parent.parent
DEFAULT_RUNS_DIR = REPO_ROOT / "tmp" / "scenario-runs"

TERMINAL_EVENTS = {
    "run_completed": "completed",
    "run_cancelled": "cancelled",
    "user_request_input": "waiting_user_input",
    "error": "error",
    "scenario_timeout": "timeout",
}


def scenario_id(run_dir_name):
    """20261022-160810-sales_complete-2 -> sales_complete"""
    parts = run_dir_name.split("-", 2)
    raw = parts[2] if len(parts) == 3 else run_dir_name
    return re.sub(r"-\d+$", "", raw)


def run_outcome(events_path):
    outcome = None
    for line in events_path.read_text(encoding="utf-8").splitlines():
        line = line.strip()
        if not line:
            continue
        try:
            record = json.loads(line)
        except json.JSONDecodeError:
            continue
        event = record.get("event") or {}
        kind = event.get("type")
        if kind in TERMINAL_EVENTS:
            outcome = TERMINAL_EVENTS[kind]
    return outcome


def collect(runs_dir):
    per_task = defaultdict(lambda: defaultdict(int))
    for events_path in sorted(runs_dir.glob("*/events.ndjson")):
        task = scenario_id(events_path.parent.name)
        outcome = run_outcome(events_path) or "missing"
        per_task[task][outcome] += 1
        per_task[task]["runs"] += 1
    return per_task


def binomial_exact(n_choose_k):
    return math.comb(n_choose_k[0], n_choose_k[1]) if n_choose_k[0] >= n_choose_k[1] else 0


def pass_at_k(passes, runs, k):
    """Probability that k independent runs all pass, estimated per task.

    Uses the unbiased combinatorial estimator C(c,k)/C(n,k): with c passing runs
    out of n, this is the chance that a k-subset drawn from those runs is all
    passing.
    """
    if runs < k:
        return None
    denominator = math.comb(runs, k)
    if denominator == 0:
        return None
    return math.comb(passes, k) / denominator


def report(per_task, k):
    tasks = sorted(per_task)
    lines = []
    total_runs = sum(stats["runs"] for stats in per_task.values())
    total_passes = sum(stats.get("completed", 0) for stats in per_task.values())

    values = [pass_at_k(per_task[t].get("completed", 0), per_task[t]["runs"], k) for t in tasks]
    scorable = [v for v in values if v is not None]
    aggregate = sum(scorable) / len(scorable) if scorable else 0.0

    lines.append("# 长任务稳定性报告")
    lines.append("")
    lines.append(f"任务 {len(tasks)} 个，运行 {total_runs} 次，完成 {total_passes} 次。")
    lines.append("")
    lines.append(f"**pass^{k}（同一任务连续 {k} 次全过的概率，按任务平均）：{aggregate:.1%}**")
    lines.append("")
    lines.append("> 口径：只有 `run_completed` 计为通过；`waiting_user_input`（场景未回答提问）、`timeout`（超出场景预算）、`error`、`cancelled` 都计为未通过。")
    lines.append("")
    lines.append("| 任务 | 运行 | 完成 | 单次通过率 | pass^k | 不稳定原因 |")
    lines.append("|---|---|---|---|---|---|")

    unstable = []
    for task in sorted(tasks, key=lambda t: (pass_at_k(per_task[t].get("completed", 0), per_task[t]["runs"], k) or 0)):
        stats = per_task[task]
        runs = stats["runs"]
        passes = stats.get("completed", 0)
        rate = passes / runs if runs else 0
        value = pass_at_k(passes, runs, k)
        value_text = f"{value:.1%}" if value is not None else f"n<{k}"
        reasons = ", ".join(
            f"{name}×{count}"
            for name, count in sorted(stats.items())
            if name not in ("runs", "completed")
        )
        lines.append(f"| `{task}` | {runs} | {passes} | {rate:.0%} | {value_text} | {reasons or '-'} |")
        if passes != runs:
            unstable.append((task, runs, passes))

    if unstable:
        lines.append("")
        lines.append(f"## 不稳定的任务（{len(unstable)} 个）")
        lines.append("")
        for task, runs, passes in unstable:
            lines.append(f"- `{task}`：{runs} 次里只过了 {passes} 次")
    return "\n".join(lines) + "\n"


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--runs-dir", default=str(DEFAULT_RUNS_DIR))
    parser.add_argument("--k", type=int, default=3)
    parser.add_argument("--json", action="store_true")
    args = parser.parse_args()

    runs_dir = pathlib.Path(args.runs_dir)
    if not runs_dir.is_dir():
        print(f"runs dir not found: {runs_dir}", file=sys.stderr)
        return 1
    per_task = collect(runs_dir)
    if not per_task:
        print("no scenario runs found", file=sys.stderr)
        return 1

    if args.json:
        payload = {
            task: {
                "runs": stats["runs"],
                "completed": stats.get("completed", 0),
                "pass_at_k": pass_at_k(stats.get("completed", 0), stats["runs"], args.k),
            }
            for task, stats in sorted(per_task.items())
        }
        print(json.dumps(payload, ensure_ascii=False, indent=2))
        return 0

    print(report(per_task, args.k))
    return 0


if __name__ == "__main__":
    sys.exit(main())
