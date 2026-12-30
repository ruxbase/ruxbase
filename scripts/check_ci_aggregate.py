#!/usr/bin/env python3
"""Fail-closed aggregate checker for required CI status check jobs.

Every declared mandatory child job result must be literally ``success``.
Failed, cancelled, skipped, missing, empty, or unknown outcomes fail closed.
"""

from __future__ import annotations

import json
import os
import sys


def verify_results(required: list[str], results: dict[str, str]) -> list[str]:
    if not required:
        raise ValueError("required job list must not be empty")
    problems: list[str] = []
    for name in required:
        outcome = results.get(name)
        if outcome is None:
            problems.append(f"{name}: missing")
        elif outcome != "success":
            problems.append(f"{name}: {outcome!r} (expected 'success')")
    return problems


def main(argv: list[str] | None = None) -> int:
    args = argv if argv is not None else sys.argv[1:]
    raw = os.environ.get("CHILD_RESULTS_JSON", "")
    try:
        if not args:
            raise ValueError("specify at least one mandatory child job name")
        results = json.loads(raw)
        if not isinstance(results, dict):
            raise ValueError("CHILD_RESULTS_JSON must be a JSON object")
        problems = verify_results(args, results)
    except (ValueError, json.JSONDecodeError) as exc:
        print(f"CI aggregate check: FAIL ({exc})", file=sys.stderr)
        return 1
    if problems:
        print("CI aggregate check: FAIL (" + "; ".join(problems) + ")", file=sys.stderr)
        return 1
    print(json.dumps({"status": "PASS", "verified": args}))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
