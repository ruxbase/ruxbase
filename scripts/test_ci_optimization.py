#!/usr/bin/env python3
"""Unit and negative-control tests for CI sharding, aggregation, and workflow safety."""

from __future__ import annotations

import json
import os
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

from check_ci_aggregate import verify_results
from ci_test_shards import assign_shards, build_regex, parse_test_list, verify_jsonl_coverage, verify_partition

ROOT = Path(__file__).resolve().parent.parent
AGG_SCRIPT = ROOT / "scripts/check_ci_aggregate.py"
CI_YML = ROOT / ".github/workflows/ci.yml"


class AggregateCheckTests(unittest.TestCase):
    REQUIRED = ["test-std-apis", "test-std-other", "test-strict", "test-extra"]

    def test_all_success_passes(self):
        self.assertEqual(verify_results(self.REQUIRED, {k: "success" for k in self.REQUIRED}), [])

    def test_negative_controls_fail_closed(self):
        for bad in ("failure", "cancelled", "skipped", "timed_out", "", "unknown"):
            with self.subTest(bad=bad):
                results = {k: "success" for k in self.REQUIRED}
                results["test-strict"] = bad
                problems = verify_results(self.REQUIRED, results)
                self.assertTrue(problems, f"expected failure for {bad!r}")

    def test_missing_child_job_fails_closed(self):
        results = {k: "success" for k in self.REQUIRED[:-1]}
        problems = verify_results(self.REQUIRED, results)
        self.assertEqual(len(problems), 1)
        self.assertIn("missing", problems[0])

    def test_cli_rejects_bad_or_empty_env(self):
        for payload in ("", "[]", "{", json.dumps({"test-std-apis": "failure"})):
            with self.subTest(payload=payload):
                env = {**os.environ, "CHILD_RESULTS_JSON": payload}
                proc = subprocess.run([sys.executable, str(AGG_SCRIPT), *self.REQUIRED],
                                      env=env, capture_output=True, text=True)
                self.assertNotEqual(proc.returncode, 0)

    def test_cli_passes_when_all_success(self):
        env = {**os.environ, "CHILD_RESULTS_JSON": json.dumps({k: "success" for k in self.REQUIRED})}
        proc = subprocess.run([sys.executable, str(AGG_SCRIPT), *self.REQUIRED],
                              env=env, capture_output=True, text=True)
        self.assertEqual(proc.returncode, 0, proc.stderr)


class TestShardingTests(unittest.TestCase):
    def test_parse_ignores_non_test_lines_and_benchmarks(self):
        raw = "\n".join([
            "TestAlpha",
            "BenchmarkFoo",
            "TestBeta",
            "ok  github.com/AbdullahZaher/ruxbase/apis 0.01s",
        ])
        self.assertEqual(parse_test_list(raw), ["TestAlpha", "TestBeta"])

    def test_parse_rejects_duplicates_and_empty(self):
        with self.assertRaises(ValueError):
            parse_test_list("TestA\nTestA\n")
        with self.assertRaises(ValueError):
            parse_test_list("BenchmarkOnly\n")

    def test_lpt_sharding_deterministic_and_balanced(self):
        tests = ["TestFast1", "TestFast2", "TestBig", "TestMed", "TestNew"]
        timings = {"TestBig": 60.0, "TestMed": 30.0, "TestFast1": 5.0, "TestFast2": 5.0}
        s1 = assign_shards(tests, 2, timings)
        s2 = assign_shards(tests, 2, timings)
        self.assertEqual(s1, s2)
        verify_partition(tests, s1)
        self.assertIn("TestBig", s1[0])
        self.assertIn("TestMed", s1[1])
        self.assertTrue(build_regex(s1[0]).startswith("^(") and build_regex(s1[0]).endswith(")$"))

    def test_verify_partition_detects_missing_and_duplicate(self):
        with self.assertRaisesRegex(ValueError, "missing"):
            verify_partition(["TestA", "TestB"], [["TestA"]])
        with self.assertRaisesRegex(ValueError, "duplicate"):
            verify_partition(["TestA", "TestB"], [["TestA", "TestB"], ["TestB"]])

    def test_verify_jsonl_coverage_checks_exact_execution(self):
        pkg = "github.com/AbdullahZaher/ruxbase/apis"
        with tempfile.TemporaryDirectory() as tmp:
            p1 = Path(tmp) / "s1.jsonl"
            p2 = Path(tmp) / "s2.jsonl"
            p1.write_text("\n".join([
                json.dumps({"Package": pkg, "Test": "TestA", "Action": "pass"}),
                json.dumps({"Package": pkg, "Test": "TestA/sub", "Action": "fail"}),  # subtest ignored here
            ]))
            p2.write_text(json.dumps({"Package": pkg, "Test": "TestB", "Action": "skip"}))
            stats = verify_jsonl_coverage(["TestA", "TestB"], pkg, [p1, p2])
            self.assertEqual(stats, {"expected": 2, "passed": 1, "skipped": 1})
            # Missing test fails
            with self.assertRaisesRegex(ValueError, "missing"):
                verify_jsonl_coverage(["TestA", "TestB", "TestC"], pkg, [p1, p2])
            # Duplicate execution fails
            p2.write_text("\n".join([
                json.dumps({"Package": pkg, "Test": "TestB", "Action": "pass"}),
                json.dumps({"Package": pkg, "Test": "TestB", "Action": "pass"}),
            ]))
            with self.assertRaisesRegex(ValueError, "duplicate"):
                verify_jsonl_coverage(["TestA", "TestB"], pkg, [p1, p2])
            # Failed top-level test fails
            p2.write_text(json.dumps({"Package": pkg, "Test": "TestB", "Action": "fail"}))
            with self.assertRaisesRegex(ValueError, "failed"):
                verify_jsonl_coverage(["TestA", "TestB"], pkg, [p1, p2])

    def test_repo_apis_timings_file_valid(self):
        timings = json.loads((ROOT / "scripts/ci-apis-timings.json").read_text(encoding="utf-8"))
        self.assertGreater(len(timings), 400)
        self.assertTrue(all(isinstance(v, (int, float)) and v >= 0 for v in timings.values()))


class WorkflowSafetyTests(unittest.TestCase):
    def test_ci_workflow_preserves_required_checks_and_safety(self):
        text = CI_YML.read_text(encoding="utf-8")
        # Concurrency cancels only pull_request runs, never main/wave pushes.
        self.assertIn("concurrency:", text)
        self.assertIn("cancel-in-progress: ${{ github.event_name == 'pull_request' }}", text)
        # Never weaken required checks with continue-on-error.
        self.assertNotIn("continue-on-error: true", text)
        # Preserve exact required check names and fail-closed aggregator.
        self.assertIn("name: test (${{ matrix.postgres }})", text)
        self.assertIn("check_ci_aggregate.py test-std-apis test-std-other test-strict test-extra", text)
        self.assertIn("tests/cmd/parity", text)
        self.assertIn("RUXBASE_RLS_STRICT: 'true'", text)

    def test_release_and_cert_workflows_not_pr_cancelled(self):
        for rel in (".github/workflows/release.yaml", ".github/workflows/release-qualification.yml"):
            text = (ROOT / rel).read_text(encoding="utf-8")
            self.assertNotIn("cancel-in-progress: true", text)
            self.assertNotIn("cancel-in-progress: ${{", text)


if __name__ == "__main__":
    unittest.main()
