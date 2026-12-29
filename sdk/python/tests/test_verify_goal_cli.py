import json
import os
import shutil
from pathlib import Path

import pytest

from devsy_sdk import Client, DevsyError, GoalVerification

BINARY = os.environ.get("DEVSY_SDK_E2E_BINARY")
FIXTURE = Path(__file__).resolve().parents[2] / "conformance/testdata/goal-evidence"
EVIDENCE_ID = "sdk-evidence-example"
EVIDENCE_FILE = "check output.txt"
RECORD_FILE = "record.json"
pytestmark = pytest.mark.skipif(not BINARY, reason="DEVSY_SDK_E2E_BINARY is not set")


@pytest.fixture
def client(tmp_path: Path) -> Client:
    assert BINARY
    home = str(tmp_path)
    return Client(
        binary=BINARY,
        home=home,
        env={"HOME": home, "USERPROFILE": home, "DEVSY_DISABLE_TELEMETRY": "true"},
    )


@pytest.fixture
def evidence(tmp_path: Path) -> Path:
    return shutil.copytree(FIXTURE, tmp_path / "goal evidence")


def test_verify_delivered(client: Client, evidence: Path) -> None:
    assert client.verify_goal(evidence) == GoalVerification(
        id=EVIDENCE_ID, outcome="delivered", matches=True, problems=[]
    )


def test_verify_rejected(client: Client, evidence: Path) -> None:
    path = evidence / RECORD_FILE
    record = json.loads(path.read_text(encoding="utf-8"))
    record["id"] = "sdk-rejected-example"
    record["outcome"] = "rejected"
    path.write_text(json.dumps(record), encoding="utf-8")
    assert client.verify_goal(evidence) == GoalVerification(
        id="sdk-rejected-example", outcome="rejected", matches=True, problems=[]
    )


@pytest.mark.parametrize(
    ("replacement", "problem"),
    [
        pytest.param(
            b"changed",
            "local check: evidence check output.txt was changed after the check",
            id="changed",
        ),
        pytest.param(
            None, "local check: evidence check output.txt is missing", id="missing"
        ),
    ],
)
def test_verify_mismatch(
    client: Client, evidence: Path, replacement: bytes | None, problem: str
) -> None:
    replace_file(evidence / EVIDENCE_FILE, replacement)
    assert client.verify_goal(evidence) == GoalVerification(
        id=EVIDENCE_ID, outcome="delivered", matches=False, problems=[problem]
    )


@pytest.mark.parametrize(
    ("replacement", "diagnostic"),
    [
        pytest.param(None, r"record\.json", id="missing"),
        pytest.param(b"!", "invalid character", id="malformed"),
    ],
)
def test_verify_operational_error(
    client: Client, evidence: Path, replacement: bytes | None, diagnostic: str
) -> None:
    replace_file(evidence / RECORD_FILE, replacement)
    with pytest.raises(DevsyError, match=diagnostic) as failure:
        client.verify_goal(evidence)
    assert failure.value.exit_code == 1


def replace_file(path: Path, replacement: bytes | None) -> None:
    if replacement is None:
        path.unlink()
    else:
        path.write_bytes(replacement)
