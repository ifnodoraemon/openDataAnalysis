#!/usr/bin/env python3
"""Gate a stability baseline on pass^k instead of a single-run pass rate.

Reads the JSON emitted by ``scripts/stability_report.py --json`` and exits
non-zero when the baseline is not trustworthy enough to serve as a regression
gate. Operator-facing output is Simplified Chinese; code comments are English.

Judgement rules:
  - a task whose runs all failed is a hard failure;
  - a task whose pass^k is below --min-pass-k fails;
  - a task with fewer runs than k has no pass^k value and also fails, because an
    uncertified task cannot be admitted as a baseline;
  - --allow-flaky downgrades partially failing tasks to warnings; all-failed
    and uncertified tasks still fail.

Usage:
    python3 scripts/stability_report.py --runs-dir tmp/scenario-runs --k 3 --json \\
        | python3 scripts/stability_gate.py -
    python3 scripts/stability_gate.py tmp/stability.json --min-pass-k 0.6

Exit codes: 0 pass, 1 gate failed, 2 invalid input.
"""

import argparse
import json
import sys
from dataclasses import dataclass
from pathlib import Path


@dataclass(frozen=True)
class TaskStats:
    runs: int
    completed: int
    pass_at_k: float | None

    @property
    def flaky(self) -> bool:
        """Some runs passed and some failed."""
        return 0 < self.completed < self.runs


def load_payload(source: str) -> dict:
    if source == "-":
        raw = sys.stdin.read()
    else:
        raw = Path(source).read_text(encoding="utf-8")
    payload = json.loads(raw)
    if not isinstance(payload, dict) or not payload:
        raise ValueError("报告为空，或不是按任务组织的 JSON 对象")
    return payload


def parse_report(payload: dict) -> dict[str, TaskStats]:
    tasks: dict[str, TaskStats] = {}
    for task, stats in payload.items():
        if not isinstance(stats, dict):
            raise ValueError(f"任务 `{task}` 的结果不是 JSON 对象")
        runs = stats.get("runs")
        completed = stats.get("completed")
        pass_at_k = stats.get("pass_at_k")
        if isinstance(runs, bool) or not isinstance(runs, int) or runs <= 0:
            raise ValueError(f"任务 `{task}` 的 runs 无效：{runs!r}")
        if (
            isinstance(completed, bool)
            or not isinstance(completed, int)
            or not 0 <= completed <= runs
        ):
            raise ValueError(f"任务 `{task}` 的 completed 无效：{completed!r}")
        if pass_at_k is not None and (
            isinstance(pass_at_k, bool)
            or not isinstance(pass_at_k, (int, float))
            or not 0 <= pass_at_k <= 1
        ):
            raise ValueError(f"任务 `{task}` 的 pass_at_k 无效：{pass_at_k!r}")
        tasks[str(task)] = TaskStats(
            runs=runs, completed=completed, pass_at_k=pass_at_k
        )
    return tasks


@dataclass
class GateResult:
    hard_failed: list[tuple[str, TaskStats]]
    below_threshold: list[tuple[str, TaskStats]]
    uncertified: list[tuple[str, TaskStats]]
    tolerated_flaky: list[tuple[str, TaskStats]]
    noted_flaky: list[tuple[str, TaskStats]]
    all_passed: int

    @property
    def failed(self) -> bool:
        return bool(self.hard_failed or self.below_threshold or self.uncertified)


def evaluate(tasks: dict[str, TaskStats], min_pass_k: float, allow_flaky: bool) -> GateResult:
    hard_failed = []
    below_threshold = []
    uncertified = []
    tolerated_flaky = []
    noted_flaky = []
    all_passed = 0

    for task, stats in sorted(tasks.items()):
        if stats.completed == 0:
            hard_failed.append((task, stats))
        elif stats.pass_at_k is None:
            # Fewer runs than k: pass^k cannot be certified, even when every
            # recorded run passed.
            uncertified.append((task, stats))
        elif stats.completed == stats.runs:
            all_passed += 1
        elif stats.pass_at_k < min_pass_k:
            if allow_flaky and stats.flaky:
                tolerated_flaky.append((task, stats))
            else:
                below_threshold.append((task, stats))
        else:
            noted_flaky.append((task, stats))

    return GateResult(
        hard_failed=hard_failed,
        below_threshold=below_threshold,
        uncertified=uncertified,
        tolerated_flaky=tolerated_flaky,
        noted_flaky=noted_flaky,
        all_passed=all_passed,
    )


def render(
    result: GateResult,
    tasks: dict[str, TaskStats],
    min_pass_k: float,
    allow_flaky: bool,
) -> str:
    lines = []
    verdict = "未通过" if result.failed else "通过"
    lines.append(f"稳定性门槛：{verdict}")
    lines.append("")
    lines.append(
        f"任务 {len(tasks)} 个：{result.all_passed} 个全部通过，"
        f"pass^k 阈值 {min_pass_k:.0%}"
        + ("（允许不稳定任务）" if allow_flaky else "")
        + "。"
    )

    if result.hard_failed:
        lines.append("")
        lines.append(f"全部失败（{len(result.hard_failed)} 个）：")
        for task, stats in result.hard_failed:
            lines.append(f"- `{task}`：{stats.runs} 次运行全部未完成")
    if result.below_threshold:
        lines.append("")
        lines.append(f"低于阈值（{len(result.below_threshold)} 个）：")
        for task, stats in result.below_threshold:
            lines.append(
                f"- `{task}`：pass^k={stats.pass_at_k:.1%}，"
                f"{stats.completed}/{stats.runs} 次完成"
            )
    if result.uncertified:
        lines.append("")
        lines.append(f"运行次数不足（{len(result.uncertified)} 个，无法计算 pass^k）：")
        for task, stats in result.uncertified:
            lines.append(f"- `{task}`：只有 {stats.runs} 次运行")
    if result.tolerated_flaky:
        lines.append("")
        lines.append(
            f"已容忍的不稳定任务（{len(result.tolerated_flaky)} 个，仅告警）："
        )
        for task, stats in result.tolerated_flaky:
            lines.append(
                f"- `{task}`：pass^k={stats.pass_at_k:.1%}，"
                f"{stats.completed}/{stats.runs} 次完成"
            )

    if result.failed:
        lines.append("")
        lines.append("结论：基线不满足回归门槛，先定位不稳定来源再重跑。")
    else:
        if result.noted_flaky:
            lines.append("")
            lines.append(
                f"仍有 {len(result.noted_flaky)} 个任务不是每次都通过，"
                "虽已达到阈值，但应继续跟踪："
            )
            for task, stats in result.noted_flaky:
                lines.append(
                    f"- `{task}`：pass^k={stats.pass_at_k:.1%}，"
                    f"{stats.completed}/{stats.runs} 次完成"
                )
        lines.append("")
        lines.append("结论：基线满足回归门槛。")
    return "\n".join(lines)


def main() -> int:
    parser = argparse.ArgumentParser(
        description="按 pass^k 阈值判定稳定性基线（读取 stability_report.py --json 的输出）。",
    )
    parser.add_argument(
        "report",
        nargs="?",
        default="-",
        help="stability_report.py --json 的输出文件；用 - 或省略表示从标准输入读取。",
    )
    parser.add_argument(
        "--min-pass-k",
        type=float,
        default=0.6,
        help="pass^k 最低要求，默认 0.6。",
    )
    parser.add_argument(
        "--allow-flaky",
        action="store_true",
        help="部分失败的任务只告警，不阻断门槛；全部失败与运行次数不足仍然判失败。",
    )
    args = parser.parse_args()

    if not 0 <= args.min_pass_k <= 1:
        parser.error("--min-pass-k 必须在 0 到 1 之间")

    try:
        payload = load_payload(args.report)
        tasks = parse_report(payload)
    except (OSError, json.JSONDecodeError, ValueError) as exc:
        print(f"无法读取稳定性报告：{exc}", file=sys.stderr)
        return 2

    result = evaluate(tasks, args.min_pass_k, args.allow_flaky)
    print(render(result, tasks, args.min_pass_k, args.allow_flaky))
    return 1 if result.failed else 0


if __name__ == "__main__":
    sys.exit(main())
