"""Verify release gate decisions without calling GitHub."""

import importlib.util
import io
import os
from pathlib import Path
import sys
import unittest
from unittest.mock import patch

spec = importlib.util.spec_from_file_location(
    "release_gate", Path(__file__).resolve().parents[1] / ".github/scripts/check-release-gate.py"
)
gate = importlib.util.module_from_spec(spec)
spec.loader.exec_module(gate)


class ReleaseGateTests(unittest.TestCase):
    SHA = "a" * 40

    def setUp(self):
        env = patch.dict(os.environ, {
            "GITHUB_SERVER_URL": "https://github.com",
            "GITHUB_REPOSITORY": "owner/repo",
        })
        env.start()
        self.addCleanup(env.stop)

    def run_record(self, conclusion):
        return {
            "head_sha": self.SHA, "head_branch": "main", "event": "push",
            "status": "completed", "conclusion": conclusion, "id": 1, "run_attempt": 2,
        }

    def test_cancelled_requires_fresh_gate(self):
        with patch.object(gate, "api_records", return_value=[self.run_record("cancelled")]) as api:
            self.assertFalse(gate.can_reuse(self.SHA))
        api.assert_called_once()

    def test_failed_check_still_blocks_release(self):
        with patch.object(gate, "api_records", return_value=[self.run_record("failure")]):
            with self.assertRaises(gate.GateError):
                gate.can_reuse(self.SHA)

    def test_no_check_requires_fresh_gate(self):
        with patch.object(gate, "api_records", return_value=[]), patch.object(gate.time, "sleep"):
            self.assertFalse(gate.can_reuse(self.SHA))

    def test_only_matching_successful_job_and_marker_can_be_reused(self):
        step = {"name": gate.CHECK_MARKER, "conclusion": "success"}
        job = {"name": "Check", "head_sha": self.SHA, "conclusion": "success", "steps": [step]}
        for jobs, reuse in (([job], True), ([dict(job, steps=[])], False), ([dict(job, head_sha="b" * 40)], False)):
            with self.subTest(jobs=jobs), patch.object(
                gate, "api_records", side_effect=[[self.run_record("success")], jobs]
            ) as api:
                self.assertEqual(gate.can_reuse(self.SHA), reuse)
                self.assertIn(f"head_sha={self.SHA}", api.call_args_list[0].args[0])
                api.assert_called_with("actions/runs/1/attempts/2/jobs", "jobs")


    def test_cp1252_stdout_does_not_crash(self):
        buf = io.TextIOWrapper(io.BytesIO(), encoding="cp1252")
        with patch.object(sys, "stdout", buf), patch.object(gate, "api_records", return_value=[self.run_record("cancelled")]):
            self.assertFalse(gate.can_reuse(self.SHA))


if __name__ == "__main__":
    unittest.main()
