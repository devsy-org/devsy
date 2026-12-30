import json
import os
from dataclasses import asdict
from pathlib import Path
from typing import Any

import pytest
from test_conformance import check, fake

from devsy_sdk import Client

CASES = json.loads(
    (Path(__file__).parents[2] / "conformance" / "goal-ref-cases.json").read_text()
)
FLAGS = [
    "--result-format=json",
    "--no-status",
    "--log-format=json",
    "--log-level=error",
    "--no-host-credentials=true",
]


@pytest.mark.skipif(os.name == "nt", reason="the fake CLI is a shell wrapper")
@pytest.mark.parametrize("case", CASES, ids=[case["name"] for case in CASES])
def test_verify_goal_ref(case: dict[str, Any], tmp_path: Path) -> None:
    (tmp_path / "replies.json").write_text(json.dumps([case.get("reply", {})]))
    client = Client(
        binary=fake(tmp_path), env={**os.environ, "FAKE_DEVSY_DIR": str(tmp_path)}
    )
    given = case["input"]
    try:
        verdict = client.verify_goal_ref(
            given["repository"],
            given["goalId"],
            require_commit=given.get("requireCommit", ""),
            require_delivered=given.get("requireDelivered", False),
        )
    except Exception as error:
        check(error, case["error"])
    else:
        result = asdict(verdict)
        result["requirementsMet"] = result.pop("requirements_met")
        assert result == case["result"]
    calls = tmp_path / "calls"
    made = calls.read_text().splitlines() if calls.exists() else []
    expected = [] if case["args"] is None else [[*FLAGS, *case["args"]]]
    assert [json.loads(line) for line in made] == expected
