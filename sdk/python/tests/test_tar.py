from __future__ import annotations

import io
import os
import tarfile
from pathlib import Path

import pytest

from devsy_sdk._tar import pack, unpack


def archive(*entries: tuple[str, bytes, str]) -> io.BytesIO:
    out = io.BytesIO()
    with tarfile.open(mode="w", fileobj=out) as tar:
        for name, kind, data in entries:
            info = tarfile.TarInfo(name)
            info.type = kind
            info.mode = 0o644
            if kind == tarfile.SYMTYPE:
                info.linkname = data
                tar.addfile(info)
            else:
                info.size = len(data)
                tar.addfile(info, io.BytesIO(data.encode()))
    out.seek(0)
    return out


def names(root: Path) -> list[str]:
    return sorted(path.relative_to(root).as_posix() for path in root.rglob("*"))


@pytest.mark.parametrize("name", ["../out", "/etc/out", "a/../../out"])
def test_refuses_paths_that_leave_the_folder(name: str, tmp_path: Path) -> None:
    with pytest.raises(OSError, match="leaves the destination"):
        unpack(archive((name, tarfile.REGTYPE, "x")), str(tmp_path / "into"))
    assert names(tmp_path) == ["into"]


def test_skips_links_and_git_folders(tmp_path: Path) -> None:
    source = archive(
        ("link", tarfile.SYMTYPE, "/etc/passwd"),
        (".git/config", tarfile.REGTYPE, "x"),
        ("a/.GIT./hook", tarfile.REGTYPE, "x"),
        ("git~1/hook", tarfile.REGTYPE, "x"),
        ("kept", tarfile.REGTYPE, "x"),
    )
    unpack(source, str(tmp_path))
    assert names(tmp_path) == ["kept"]


@pytest.mark.skipif(os.name == "nt", reason="needs symbolic links")
def test_refuses_to_write_through_a_local_link(tmp_path: Path) -> None:
    outside = tmp_path / "outside"
    outside.mkdir()
    into = tmp_path / "into"
    into.mkdir()
    (into / "sub").symlink_to(outside)
    with pytest.raises(OSError, match="it is a link"):
        unpack(archive(("sub/file", tarfile.REGTYPE, "x")), str(into))
    assert names(outside) == []


@pytest.mark.skipif(os.name == "nt", reason="needs hard links")
def test_replaces_a_hard_link_instead_of_writing_through_it(tmp_path: Path) -> None:
    outside = tmp_path / "outside"
    outside.write_text("keep")
    into = tmp_path / "into"
    into.mkdir()
    os.link(outside, into / "file")
    unpack(archive(("file", tarfile.REGTYPE, "new")), str(into))
    assert outside.read_text() == "keep"
    assert (into / "file").read_text() == "new"


def test_round_trip_with_long_names(tmp_path: Path) -> None:
    source = tmp_path / "source"
    deep = source / ("d" * 120)
    deep.mkdir(parents=True)
    (deep / ("f" * 130)).write_bytes(b"content")
    (source / "empty").write_bytes(b"")
    out = io.BytesIO()
    pack(str(source), out)
    out.seek(0)
    unpack(out, str(tmp_path / "back"))
    assert names(tmp_path / "back") == names(source)
