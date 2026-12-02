"""Reuse a successful main-branch check only for the exact release commit."""

import json
import os
from pathlib import Path
import re
import sys
import time
from urllib.error import HTTPError, URLError
from urllib.parse import urlencode
from urllib.request import Request, urlopen

CHECK_MARKER = "Confirm checked commit"  # 与 Check.yml 的步骤名一致
ACTIVE = {"queued", "in_progress", "requested", "waiting", "pending"}
POLL_SECONDS = 10
WAIT_SECONDS = 7 * 60


def _ensure_utf8_stdio():
    for stream in (sys.stdout, sys.stderr):
        if hasattr(stream, "reconfigure"):
            try:
                stream.reconfigure(encoding="utf-8", errors="replace")
            except (OSError, ValueError):
                pass


def _print(message, *, file=None, flush=False):
    stream = sys.stdout if file is None else file
    try:
        print(message, file=stream, flush=flush)
    except UnicodeEncodeError:
        encoding = getattr(stream, "encoding", None) or "ascii"
        safe = str(message).encode(encoding, errors="replace").decode(encoding, errors="replace")
        print(safe, file=stream, flush=flush)


_ensure_utf8_stdio()


class GateError(Exception):
    pass


def api_records(path, key, *, missing_ok=False):
    base = os.environ["GITHUB_API_URL"].rstrip("/")
    repo = os.environ["GITHUB_REPOSITORY"]
    request = Request(f"{base}/repos/{repo}/{path}", headers={
        "Accept": "application/vnd.github+json",
        "Authorization": "Bearer " + os.environ["GH_TOKEN"],
    })
    try:
        with urlopen(request, timeout=10) as response:
            data = json.load(response)
    except HTTPError as error:
        if missing_ok and error.code == 404:
            return []
        raise GateError(f"查询 GitHub 检查结果失败（HTTP {error.code}），停止发布。") from error
    except (URLError, TimeoutError, ValueError) as error:
        raise GateError("无法读取 GitHub 检查结果，停止发布。") from error
    records = data.get(key) if isinstance(data, dict) else None
    if not isinstance(records, list) or not all(isinstance(item, dict) for item in records):
        raise GateError("GitHub 检查记录格式异常，停止发布。")
    return records


def can_reuse(sha):
    if not re.fullmatch(r"[0-9a-f]{40}", sha):
        raise GateError("发布提交无效。")
    query = urlencode({"branch": "main", "event": "push", "head_sha": sha, "per_page": 1})
    deadline = time.monotonic() + WAIT_SECONDS
    waited, found = False, False
    while True:
        runs = api_records(f"actions/workflows/Check.yml/runs?{query}", "workflow_runs", missing_ok=True)
        if not runs:
            # 改名后重发旧提交时，检查记录可能仍归在旧工作流下。
            runs = api_records(f"actions/workflows/check.yml/runs?{query}", "workflow_runs", missing_ok=True)
        if not runs:
            if found:
                raise GateError("已找到的主分支检查记录不再可用，停止发布。")
            if waited:
                _print(f"{sha} 没有主分支检查记录，将补跑完整门禁。")
                return False
            # 分支和标签同时推送时，给 GitHub 一点时间登记 check。
            time.sleep(POLL_SECONDS)
            waited = True
            continue

        run = runs[0]
        run_id, attempt = run.get("id"), run.get("run_attempt")
        if (run.get("head_sha"), run.get("head_branch"), run.get("event")) != (sha, "main", "push") or not all(
                type(value) is int and value > 0 for value in (run_id, attempt)):
            raise GateError("主分支检查记录与发布提交不匹配，停止发布。")
        run_url = f"{os.environ['GITHUB_SERVER_URL']}/{os.environ['GITHUB_REPOSITORY']}/actions/runs/{run_id}"
        status = run.get("status")
        if status == "completed":
            if run.get("conclusion") == "cancelled":
                _print(f"主分支检查已取消，将对发布提交补跑完整门禁：{run_url}")
                return False
            if run.get("conclusion") != "success":
                raise GateError(f"主分支检查未通过（{run.get('conclusion')}）：{run_url}。请先修复或重跑检查。")
            break
        if status not in ACTIVE:
            raise GateError(f"主分支检查状态异常：{run_url}。")
        if not found:
            _print(f"等待同一提交的主分支检查：{run_url}", flush=True)
            found = True
        remaining = deadline - time.monotonic()
        if remaining <= 0:
            raise GateError(f"等待主分支检查超时：{run_url}。检查通过后可重跑发布。")
        time.sleep(min(POLL_SECONDS, remaining))

    # 查询这一次运行批次，避免把重跑前的检查步骤误当成本次记录。
    jobs = api_records(f"actions/runs/{run_id}/attempts/{attempt}/jobs", "jobs")
    for job in jobs:
        if job.get("name") in ("Check", "check") and job.get("head_sha") == sha and job.get("conclusion") == "success":
            if any(step.get("name") == CHECK_MARKER and step.get("conclusion") == "success"
                   for step in job.get("steps", [])):
                _print(f"复用已完整检查的提交 {sha}：{run_url}")
                return True
    _print(f"主分支记录未确认实际检查的提交，将补跑完整门禁：{run_url}")
    return False


def main():
    try:
        reuse = can_reuse(os.environ["TARGET_SHA"])
        with Path(os.environ["GITHUB_OUTPUT"]).open("a", encoding="utf-8") as output:
            output.write(f"reuse_check={str(reuse).lower()}\n")
    except GateError as error:
        _print(f"::error::{error}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
