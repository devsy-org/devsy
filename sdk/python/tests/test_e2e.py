from __future__ import annotations

import contextlib
import os
import shutil
from collections.abc import Iterator
from pathlib import Path

import pytest

from devsy_sdk import Client, DevsyError, ErrorCode, ExitError

BINARY = os.environ.get("DEVSY_SDK_E2E_BINARY")
NAME = "sdk-py-e2e"
OTHER = f"{NAME}-untrusted"
IMAGE = '"image":"mcr.microsoft.com/devcontainers/base:ubuntu"'


@pytest.fixture
def client() -> Iterator[Client]:
    assert BINARY
    client = Client(binary=BINARY)
    yield client
    for name in (NAME, OTHER):
        with contextlib.suppress(DevsyError):
            client.delete(name, force=True)


def project(root: Path, extra: str = "") -> str:
    root.mkdir()
    (root / ".devcontainer.json").write_text(f"{{{IMAGE}{extra}}}")
    return str(root)


@pytest.mark.skipif(not BINARY, reason="DEVSY_SDK_E2E_BINARY is not set")
def test_workspace_lifecycle(client: Client, tmp_path: Path) -> None:
    with pytest.raises(DevsyError) as missing:
        client.status(NAME)
    assert missing.value.code == ErrorCode.WORKSPACE_NOT_FOUND
    source = project(tmp_path / "project")
    workspace = client.create(NAME, source)
    with pytest.raises(DevsyError) as taken:
        client.create(NAME, source)
    assert taken.value.code == ErrorCode.WORKSPACE_EXISTS

    untrusted = project(tmp_path / "untrusted", ',"initializeCommand":"touch ran"')
    with pytest.raises(DevsyError) as refused:
        client.create(OTHER, untrusted)
    assert refused.value.code == ErrorCode.WORKSPACE_UNTRUSTED
    assert not Path(untrusted, "ran").exists()
    client.create(OTHER, untrusted, trust_source=True)
    assert Path(untrusted, "ran").exists()

    assert client.output(NAME, ["id", "-un"]).decode().strip() == workspace.user

    stdout, stderr = bytearray(), bytearray()
    with pytest.raises(ExitError) as failed:
        client.exec(
            NAME,
            ["sh", "-c", 'cat; echo "$GREETING $PWD" >&2; exit 3'],
            cwd="/tmp",
            env={"GREETING": "it's me"},
            stdin=b"a\0b",
            stdout=stdout.extend,
            stderr=stderr.extend,
        )
    assert failed.value.code == 3
    assert bytes(stdout) == b"a\0b"
    assert bytes(stderr) == b"it's me /tmp\n"

    files = tmp_path / "source"
    (files / "sub").mkdir(parents=True)
    (files / "sub" / "a b.txt").write_text("hello")
    big = (b"devsy" * (1 << 20))[: 5 << 20]
    (files / "big").write_bytes(big)

    client.copy_to(NAME, files, "/tmp/copied dir")
    back = tmp_path / "back"
    client.copy_from(NAME, "/tmp/copied dir", back)
    assert (back / "sub" / "a b.txt").read_text() == "hello"
    assert (back / "big").read_bytes() == big

    client.copy_to(NAME, files / "big", "one")
    single = tmp_path / "one"
    client.copy_from(NAME, "one", single)
    assert single.read_bytes() == big
    with pytest.raises(ExitError):
        client.copy_from(NAME, "/does/not/exist", single)
    assert single.read_bytes() == big
    assert not list(tmp_path.glob(".devsy-copy-*"))

    assert [each.name for each in client.list()].count(NAME) == 1
    client.stop(NAME)
    with pytest.raises(DevsyError) as stopped:
        client.exec(NAME, ["true"])
    assert stopped.value.code == ErrorCode.WORKSPACE_NOT_RUNNING
    client.start(NAME)
    assert client.status(NAME) == "Running"

    with pytest.raises(TimeoutError):
        client.exec(NAME, ["sleep", "60"], timeout=2)
    client.delete(NAME)
    shutil.rmtree(back)
