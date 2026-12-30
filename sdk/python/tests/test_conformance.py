from __future__ import annotations

import json
import os
import shlex
import sys
from collections.abc import Callable
from dataclasses import asdict
from datetime import datetime, timedelta
from pathlib import Path
from typing import Any

import pytest

from devsy_sdk import (
    AgentSetupOptions,
    Client,
    Comparison,
    DevsyError,
    ExitError,
    ForkOptions,
    PoolSession,
)
from devsy_sdk.client import AgentTask

HERE = Path(__file__).parent
CONFORMANCE = HERE.parent.parent / "conformance"
OPTIONS = {"shareHostCredentials": "share_host_credentials"}


def fork_cases() -> list[dict[str, Any]]:
    path = json.dumps(os.path.abspath("fork checkout"))
    cases: list[dict[str, Any]] = json.loads(
        (CONFORMANCE / "fork-cases.json")
        .read_text()
        .replace(r"\"@checkout@\"", json.dumps(path)[1:-1])
        .replace("@checkout@", path[1:-1])
    )
    return cases


CASES = [
    *json.loads((CONFORMANCE / "cases.json").read_text()),
    *json.loads((CONFORMANCE / "setup-status.json").read_text()),
    *json.loads((CONFORMANCE / "agent-setup.json").read_text()),
    *json.loads((CONFORMANCE / "inbox-cases.json").read_text()),
    *json.loads((CONFORMANCE / "startup-plan-cases.json").read_text()),
    *json.loads((CONFORMANCE / "discard-cases.json").read_text()),
    *json.loads((CONFORMANCE / "matrix.json").read_text()),
    *fork_cases(),
]

Operation = Callable[[Client, dict[str, Any], bytearray], Any]


def comparison_candidates(comparison: Comparison) -> list[dict[str, str]]:
    return [
        {
            "id": item.id,
            "state": item.state,
            **({"provider": item.provider} if item.provider is not None else {}),
        }
        for item in comparison.candidates
    ]


def fields(task: AgentTask) -> dict[str, str | int]:
    result: dict[str, str | int] = {
        "workspace": task.workspace,
        "name": task.name,
        "status": task.status,
        "branch": task.kept_branch,
        "deliveredTo": task.delivered_to,
    }
    if task.unreachable:
        result["unreachable"] = task.unreachable
    if task.turn is not None:
        result["turn"] = task.turn
    if task.exit_code is not None:
        result["exitCode"] = task.exit_code
    return result


def pool_fields(session: PoolSession) -> dict[str, object]:
    return {
        key: value.isoformat().replace("+00:00", "Z")
        if isinstance(value, datetime)
        else value
        for key, value in asdict(session).items()
        if value is not None
    }


def pool_list(client: Client, given: dict[str, Any], _: bytearray) -> dict[str, object]:
    result = client.pool_list(given["name"])
    return {
        "sessions": [pool_fields(item) for item in result.sessions],
        "truncated": result.truncated,
    }


def create(client: Client, given: dict[str, Any], _: bytearray) -> Any:
    seconds = given.get("expiresAfterSeconds")
    return client.create(
        given["name"],
        given.get("source", ""),
        provider=given.get("provider"),
        devcontainer=given.get("devcontainer"),
        machine_profile=given.get("machineProfile"),
        env=given.get("env"),
        expires_after=timedelta(seconds=seconds) if seconds else None,
        delete_on_expiry=given.get("deleteOnExpiry", False),
        trust_source=given.get("trustSource", False),
    )


def agent_wait(
    client: Client, given: dict[str, Any], _: bytearray
) -> dict[str, object]:
    task = client.agent_wait(given["name"], given.get("taskName", ""))
    return {
        "workspace": task.workspace,
        "name": task.name,
        "status": task.status,
        "question": task.question,
        "questionId": task.question_id,
        "options": list(task.options),
        "error": task.error,
    }


def agent_review(
    client: Client, given: dict[str, Any], _: bytearray
) -> dict[str, object]:
    review = client.agent_review(given["name"], given["taskName"])
    state: dict[str, object] = {
        "name": review.state.name,
        "status": review.state.status,
    }
    if review.state.turn is not None:
        state["turn"] = review.state.turn
    if review.state.exit_code is not None:
        state["exitCode"] = review.state.exit_code
    result: dict[str, object] = {"state": state, "diff": review.diff}
    if review.id is not None:
        result["id"] = review.id
    return result


def setup_status(
    client: Client, given: dict[str, Any], _: bytearray
) -> dict[str, object]:
    verdict = client.setup_status(
        given["name"], given.get("runId", ""), wait_timeout_ms=given.get("timeoutMs", 0)
    )
    return {
        "runId": verdict.run_id,
        "commandState": verdict.command_state,
        "captureState": verdict.capture_state,
        "complete": verdict.complete,
        "passed": verdict.passed,
        "failed": verdict.failed,
        "unresolved": verdict.unresolved,
    }


def agent_inbox(
    client: Client, given: dict[str, Any], _: bytearray
) -> dict[str, object]:
    inbox = client.agent_inbox(
        workspace=given.get("workspace"), group=given.get("group")
    )
    return {
        "items": [
            {
                "questionId" if key == "question_id" else key: value
                for key, value in asdict(item).items()
                if value is not None
            }
            for item in inbox.items
        ],
        "unreachable": inbox.unreachable,
    }


def startup_plan(
    client: Client, given: dict[str, Any], _: bytearray
) -> dict[str, object]:
    plan = client.workspace_startup_plan(
        given.get("folder", ""), config=given.get("config")
    )
    return {
        "source": plan.source,
        "hostRequirements": {
            key: value
            for key, value in asdict(plan.host_requirements).items()
            if value is not None
        },
        "privileged": plan.privileged,
        "capabilities": plan.capabilities,
        "mountKinds": plan.mount_kinds,
        "lifecycle": [
            {
                "name": step.name,
                "location": step.location,
                "declared": step.declared,
                "beforeConnection": step.before_connection,
            }
            for step in plan.lifecycle
        ],
        "waitFor": plan.wait_for,
        "otherAccessDeclared": plan.other_access_declared,
    }


OPERATIONS: dict[str, Operation] = {
    "workspaceStartupPlan": startup_plan,
    "agentInbox": agent_inbox,
    "compareMatrix": lambda c, i, _: asdict(
        c.compare_matrix(
            i["name"],
            i["candidate"],
            require_tree=i.get("requireTree", ""),
            providers=i["providers"],
            test_command=i["testCommand"],
            parallel=i.get("parallel", 0),
            check_timeout_ms=i.get("timeoutMs", 0),
        )
    ),
    "status": lambda c, i, _: c.status(i["name"]),
    "setupStatus": setup_status,
    "list": lambda c, i, _: [
        {"name": each.name, "provider": each.provider} for each in c.list()
    ],
    "stop": lambda c, i, _: c.stop(i["name"]),
    "delete": lambda c, i, _: c.delete(i["name"], force=i.get("force", False)),
    "create": create,
    "fork": lambda c, i, _: asdict(c.fork(ForkOptions(**i))),
    "start": lambda c, i, _: c.start(
        i["name"], trust_source=i.get("trustSource", False)
    ),
    "exec": lambda c, i, err: c.exec(
        i["name"],
        i.get("args", []),
        cwd=i.get("cwd"),
        env=i.get("env"),
        stderr=err.extend,
    ),
    "poolList": pool_list,
    "poolStatus": lambda c, i, _: pool_fields(c.pool_status(i["name"], i["session"])),
    "poolStatusByRequest": lambda c, i, _: pool_fields(
        c.pool_status_by_request(i["name"], i["requestId"])
    ),
    "poolWait": lambda c, i, _: pool_fields(
        c.pool_wait(
            i["name"], i.get("session", ""), wait_timeout_ms=i.get("timeoutMs", 0)
        )
    ),
    "poolWaitByRequest": lambda c, i, _: pool_fields(
        c.pool_wait_by_request(
            i["name"], i.get("requestId", ""), wait_timeout_ms=i.get("timeoutMs", 0)
        )
    ),
    "agentStart": lambda c, i, _: fields(
        c.agent_start(
            i["name"],
            i.get("task", ""),
            i.get("agent", ""),
            setup=AgentSetupOptions(
                run_id=i["setup"].get("runId", ""),
                timeout_ms=i["setup"].get("timeoutMs", 0),
            )
            if "setup" in i
            else None,
        )
    ),
    "agentStatus": lambda c, i, _: [fields(each) for each in c.agent_status(i["name"])],
    "agentAnswer": lambda c, i, _: fields(
        c.agent_answer(i["name"], i.get("answer", ""))
    ),
    "agentDiff": lambda c, i, _: c.agent_diff(i["name"]),
    "verifyGoal": lambda c, i, _: asdict(c.verify_goal(i["directory"])),
    "agentReview": agent_review,
    "agentKeep": lambda c, i, _: fields(
        c.agent_keep(i["name"], branch=i.get("branch"), source=i.get("source"))
    ),
    "agentKeepReviewed": lambda c, i, _: fields(
        c.agent_keep_reviewed(
            i["name"],
            i["taskName"],
            review_id=i.get("reviewId", ""),
            branch=i.get("branch"),
            source=i.get("source"),
        )
    ),
    "agentDiscardReviewed": lambda c, i, _: asdict(
        c.agent_discard_reviewed(
            i["name"], i.get("taskName", ""), review_id=i.get("reviewId", "")
        )
    ),
    "agentWait": agent_wait,
    "compare": lambda c, i, _: comparison_candidates(
        c.compare(
            i["name"],
            i.get("source", ""),
            i.get("task", ""),
            i.get("agents", []),
            tries=i.get("tries"),
            test_command=i.get("testCommand"),
            trust_source=i.get("trustSource", False),
            provider=i.get("provider"),
            candidate_providers=i.get("candidateProviders"),
        )
    ),
    "compareStatus": lambda c, i, _: comparison_candidates(c.compare_status(i["name"])),
    "compareDiff": lambda c, i, _: c.compare_diff(
        i["name"], i.get("candidate", ""), i.get("other")
    ),
    "compareCheck": lambda c, i, _: asdict(
        c.compare_check(
            i["name"],
            i.get("candidate", ""),
            provider=i.get("provider", ""),
            test_command=i.get("testCommand", ""),
            check_timeout_ms=i.get("timeoutMs", 0),
        )
    ),
    "compareKeep": lambda c, i, _: c.compare_keep(
        i["name"], i.get("candidate", ""), i.get("branch")
    ),
    "compareDelete": lambda c, i, _: c.compare_delete(
        i["name"], force=i.get("force", False)
    ),
}


def fake(folder: Path) -> str:
    script = HERE / "fake_devsy.py"
    wrapper = folder / "devsy"
    wrapper.write_text(
        f"#!/bin/sh\nexec {shlex.quote(sys.executable)} "
        f'{shlex.quote(str(script))} "$@"\n'
    )
    wrapper.chmod(0o755)
    return str(wrapper)


@pytest.mark.skipif(os.name == "nt", reason="the fake CLI is a shell wrapper")
def test_setup_status_preserves_client_timeout(tmp_path: Path) -> None:
    (tmp_path / "replies.json").write_text(json.dumps([{"delay": 5}]))
    env = {**os.environ, "FAKE_DEVSY_DIR": str(tmp_path)}
    client = Client(binary=fake(tmp_path), env=env)
    with pytest.raises(TimeoutError):
        client.setup_status("ws", "run-one", wait_timeout_ms=1500, timeout=0.05)


@pytest.mark.skipif(os.name == "nt", reason="the fake CLI is a shell wrapper")
def test_agent_wait_preserves_timeout(tmp_path: Path) -> None:
    task = {"workspace": "ws", "name": "fix", "status": "done"}
    (tmp_path / "replies.json").write_text(json.dumps([{"stdout": json.dumps(task)}]))
    env = {**os.environ, "FAKE_DEVSY_DIR": str(tmp_path)}
    client = Client(binary=fake(tmp_path), env=env)
    with pytest.raises(TimeoutError):
        client.agent_wait("ws", "fix", timeout=0)


@pytest.mark.skipif(os.name == "nt", reason="the fake CLI is a shell wrapper")
def test_compare_matrix_preserves_timeout(tmp_path: Path) -> None:
    (tmp_path / "replies.json").write_text(json.dumps([{"delay": 5}]))
    client = Client(
        binary=fake(tmp_path), env={**os.environ, "FAKE_DEVSY_DIR": str(tmp_path)}
    )
    with pytest.raises(TimeoutError, match="devsy did not finish"):
        client.compare_matrix(
            "demo",
            "a",
            require_tree="a" * 40,
            providers=["incus"],
            test_command="make test",
            timeout=0.05,
        )


def check(failure: BaseException, want: dict[str, Any]) -> None:
    if want.get("invalid"):
        assert isinstance(failure, ValueError | RuntimeError), failure
    elif want.get("commandExit"):
        assert isinstance(failure, ExitError), failure
        assert failure.code == want["commandExit"]
    else:
        assert isinstance(failure, DevsyError), failure
        assert failure.code == want["code"]
        assert failure.exit_code == want.get("exitCode", 0)
        assert want.get("message", "") in str(failure)


def test_agent_task_accepts_legacy_positional_arguments() -> None:
    task = AgentTask(
        "ws",
        "fix",
        "failed",
        "codex",
        "fix it",
        "which way?",
        "output",
        "error",
        1,
        2,
        3,
        True,
        "fix-branch",
        "commit",
        "local",
        "offline",
        "question-1",
        ("yes", "no"),
    )
    assert task.last_output == "output"
    assert task.error == "error"
    assert task.unreachable == "offline"
    assert task.question_id == "question-1"
    assert task.options == ("yes", "no")
    assert task.turn is None
    assert task.exit_code is None


@pytest.mark.skipif(os.name == "nt", reason="the fake CLI is a shell wrapper")
def test_pool_wait_preserves_client_timeout(tmp_path: Path) -> None:
    (tmp_path / "replies.json").write_text(json.dumps([{"delay": 5}]))
    env = {**os.environ, "FAKE_DEVSY_DIR": str(tmp_path)}
    client = Client(binary=fake(tmp_path), env=env)
    with pytest.raises(TimeoutError, match="devsy did not finish"):
        client.pool_wait_by_request(
            "builds", "request", wait_timeout_ms=1500, timeout=0.05
        )


@pytest.mark.skipif(os.name == "nt", reason="the fake CLI is a shell wrapper")
@pytest.mark.parametrize("case", CASES, ids=[case["name"] for case in CASES])
def test_case(case: dict[str, Any], tmp_path: Path) -> None:
    (tmp_path / "replies.json").write_text(json.dumps(case["replies"]))
    given = {OPTIONS.get(k, k): v for k, v in case.get("client", {}).items()}
    env = {**os.environ, "FAKE_DEVSY_DIR": str(tmp_path)}
    client = Client(binary=fake(tmp_path), env=env, **given)
    stderr = bytearray()
    result: Any = None
    failure: Exception | None = None
    try:
        result = OPERATIONS[case["operation"]](client, case["input"], stderr)
    except Exception as error:
        failure = error
        if isinstance(error, DevsyError) and error.comparison:
            result = comparison_candidates(error.comparison)
        elif isinstance(error, DevsyError | ExitError) and error.check_result:
            result = asdict(error.check_result)
        elif isinstance(error, DevsyError | ExitError) and error.matrix_result:
            result = asdict(error.matrix_result)

    if "error" in case:
        assert failure is not None
        check(failure, case["error"])
    elif failure:
        raise failure
    calls = tmp_path / "calls"
    made = calls.read_text().splitlines() if calls.exists() else []
    assert [json.loads(line) for line in made] == case["calls"]
    if "stderr" in case:
        assert stderr.decode() == case["stderr"]
    if "result" in case:
        if case["operation"] in ("create", "start"):
            result = {
                "name": result.name,
                "containerId": result.container_id,
                "user": result.user,
                "folder": result.folder,
                **({"runId": result.run_id} if result.run_id is not None else {}),
            }
        assert result == case["result"]
