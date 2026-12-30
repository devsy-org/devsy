from __future__ import annotations

import json
from dataclasses import dataclass
from typing import TypeGuard


@dataclass(frozen=True)
class SetupVerdict:
    run_id: str
    command_state: str
    capture_state: str
    complete: bool
    passed: bool
    failed: list[str]
    unresolved: list[str]


def setup_status_args(name: str, run_id: str, timeout_ms: int) -> list[str]:
    if not run_id.strip() or run_id == "latest":
        raise ValueError("an exact run ID is required")
    if type(timeout_ms) is not int or timeout_ms < 0:
        raise ValueError("wait timeout must be a nonnegative number of milliseconds")
    args = ["workspace", "setup-status", f"--run={run_id}"]
    if timeout_ms:
        args.append(f"--timeout={timeout_ms}ms")
    return [*args, "--", name]


def parse_setup_verdict(out: bytes, run_id: str) -> SetupVerdict | None:
    try:
        item = json.loads(out)
    except ValueError:
        return None
    if not isinstance(item, dict) or item.get("runId") != run_id:
        return None
    command, capture = item.get("commandState"), item.get("captureState")
    if not isinstance(command, str) or not command:
        return None
    if not isinstance(capture, str) or not capture:
        return None
    complete, passed = item.get("complete"), item.get("passed")
    if not isinstance(complete, bool) or not isinstance(passed, bool):
        return None
    failed, unresolved = item.get("failed"), item.get("unresolved")
    if not _valid_ids(failed) or not _valid_ids(unresolved):
        return None
    if complete and capture != "complete":
        return None
    should_pass = complete and command == "succeeded" and not failed and not unresolved
    if passed != should_pass:
        return None
    return SetupVerdict(run_id, command, capture, complete, passed, failed, unresolved)


def _valid_ids(value: object) -> TypeGuard[list[str]]:
    return isinstance(value, list) and all(
        isinstance(id_, str) and id_ for id_ in value
    )
