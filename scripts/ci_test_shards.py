#!/usr/bin/env python3
"""Deterministic LPT test sharding and completeness verification for CI packages.

Discovers every top-level test dynamically from ``go test -list '^Test' <pkg>``
so newly added tests are always included without editing the workflow.
"""

from __future__ import annotations

import argparse
import json
import re
import sys
from pathlib import Path

DEFAULT_WEIGHT_SECONDS = 2.0
TEST_NAME_RE = re.compile(r"^Test[A-Za-z0-9_]+$")


def parse_test_list(text: str) -> list[str]:
    """Return sorted unique top-level Test* names from `go test -list` output."""
    names: list[str] = []
    seen: set[str] = set()
    for raw in text.splitlines():
        line = raw.strip()
        if not line or line.startswith(("ok ", "?", "PASS", "FAIL")):
            continue
        if not TEST_NAME_RE.fullmatch(line):
            continue
        if line in seen:
            raise ValueError(f"duplicate test name in list: {line}")
        seen.add(line)
        names.append(line)
    if not names:
        raise ValueError("no top-level Test* functions discovered")
    return sorted(names)


def assign_shards(
    tests: list[str],
    shard_count: int,
    timings: dict[str, float] | None = None,
    initial_loads: list[float] | None = None,
) -> list[list[str]]:
    """Assign tests across ``shard_count`` shards via deterministic LPT packing."""
    if shard_count < 1:
        raise ValueError("shard_count must be >= 1")
    if not tests:
        raise ValueError("tests must not be empty")
    if len(tests) != len(set(tests)):
        raise ValueError("tests contains duplicates")
    if initial_loads is not None:
        if len(initial_loads) != shard_count:
            raise ValueError("initial_loads length must equal shard_count")
        loads = [float(x) for x in initial_loads]
    else:
        loads = [0.0] * shard_count
    weights = timings or {}
    shards: list[list[str]] = [[] for _ in range(shard_count)]
    # Longest processing time first; deterministic alphabetical tie-breaker.
    ordered = sorted(tests, key=lambda name: (-float(weights.get(name, DEFAULT_WEIGHT_SECONDS)), name))
    for name in ordered:
        idx = min(range(shard_count), key=lambda i: (loads[i], i))
        shards[idx].append(name)
        loads[idx] += float(weights.get(name, DEFAULT_WEIGHT_SECONDS))
    return [sorted(s) for s in shards]


def build_regex(tests: list[str]) -> str:
    """Return an anchored Go regexp matching the exact set of top-level tests."""
    if not tests:
        raise ValueError("cannot build regex for empty shard")
    for name in tests:
        if not TEST_NAME_RE.fullmatch(name):
            raise ValueError(f"invalid Go test name: {name!r}")
    return "^(" + "|".join(tests) + ")$"


def verify_partition(all_tests: list[str], shard_lists: list[list[str]]) -> None:
    """Fail closed if any test is missing, duplicated, or unexpected."""
    expected = set(all_tests)
    seen: set[str] = set()
    for idx, shard in enumerate(shard_lists, 1):
        for name in shard:
            if name in seen:
                raise ValueError(f"duplicate test {name!r} across shards (shard {idx})")
            seen.add(name)
    missing = sorted(expected - seen)
    extra = sorted(seen - expected)
    if missing:
        raise ValueError(f"missing tests across shards ({len(missing)}): {missing[:10]}")
    if extra:
        raise ValueError(f"unexpected tests across shards ({len(extra)}): {extra[:10]}")


def verify_jsonl_coverage(expected_tests: list[str], package: str, jsonl_paths: list[Path]) -> dict[str, int]:
    """Verify every expected top-level test emitted pass/skip (zero fail, zero missing, zero dup)."""
    expected = set(expected_tests)
    passed: set[str] = set()
    skipped: set[str] = set()
    failed: set[str] = set()
    duplicates: list[str] = []
    for path in jsonl_paths:
        for line in path.read_text(encoding="utf-8").splitlines():
            if not line.strip():
                continue
            ev = json.loads(line)
            if ev.get("Package") != package:
                continue
            test = ev.get("Test")
            if not test or "/" in test:
                continue
            action = ev.get("Action")
            if action not in ("pass", "skip", "fail"):
                continue
            if action == "fail":
                failed.add(test)
            elif action == "pass":
                if test in passed or test in skipped:
                    duplicates.append(test)
                passed.add(test)
            elif action == "skip":
                if test in passed or test in skipped:
                    duplicates.append(test)
                skipped.add(test)
    if failed:
        raise ValueError(f"failed tests in {package}: {sorted(failed)[:10]}")
    if duplicates:
        raise ValueError(f"duplicate test executions in {package}: {sorted(set(duplicates))[:10]}")
    seen = passed | skipped
    missing = sorted(expected - seen)
    extra = sorted(seen - expected)
    if missing:
        raise ValueError(f"missing test executions in {package} ({len(missing)}): {missing[:10]}")
    if extra:
        raise ValueError(f"unexpected test executions in {package} ({len(extra)}): {extra[:10]}")
    return {"expected": len(expected), "passed": len(passed), "skipped": len(skipped)}


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    sub = parser.add_subparsers(dest="cmd", required=True)

    p_emit = sub.add_parser("emit", help="Print the anchored -run regex for one shard")
    p_emit.add_argument("--list-file", type=Path, required=True)
    p_emit.add_argument("--timings", type=Path)
    p_emit.add_argument("--shards", type=int, required=True)
    p_emit.add_argument("--index", type=int, required=True, help="1-indexed shard number")
    p_emit.add_argument("--initial-loads", help="Comma-separated initial load weights in seconds")
    p_emit.add_argument("--write-manifest", type=Path, help="Write JSON list of tests assigned to this shard")

    p_ver = sub.add_parser("verify", help="Verify shard JSONL files cover all discovered tests exactly once")
    p_ver.add_argument("--list-file", type=Path, required=True)
    p_ver.add_argument("--package", required=True)
    p_ver.add_argument("jsonl", nargs="+", type=Path)

    args = parser.parse_args(argv)
    try:
        all_tests = parse_test_list(args.list_file.read_text(encoding="utf-8"))
        if args.cmd == "emit":
            if not (1 <= args.index <= args.shards):
                raise ValueError(f"shard index must be in 1..{args.shards}")
            timings = json.loads(args.timings.read_text(encoding="utf-8")) if args.timings and args.timings.is_file() else {}
            init_loads = [float(x) for x in args.initial_loads.split(",")] if args.initial_loads else None
            shards = assign_shards(all_tests, args.shards, timings, init_loads)
            verify_partition(all_tests, shards)
            chosen = shards[args.index - 1]
            if args.write_manifest:
                args.write_manifest.write_text(json.dumps(chosen, indent=2) + "\n", encoding="utf-8")
            print(build_regex(chosen))
        else:
            stats = verify_jsonl_coverage(all_tests, args.package, args.jsonl)
            print(json.dumps({"status": "PASS", "package": args.package, **stats}))
    except (ValueError, OSError, json.JSONDecodeError) as exc:
        print(f"ci_test_shards: FAIL ({exc})", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
