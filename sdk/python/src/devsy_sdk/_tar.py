from __future__ import annotations

import contextlib
import os
import stat
import tarfile
import tempfile
from collections.abc import Callable
from typing import IO, cast

from ._process import Stdout

_CHUNK = 64 * 1024
_NOFOLLOW = getattr(os, "O_NOFOLLOW", 0)
_BINARY = getattr(os, "O_BINARY", 0)


def pack(root: str, out: IO[bytes]) -> None:
    with tarfile.open(mode="w|", fileobj=out, format=tarfile.PAX_FORMAT) as archive:
        _pack(archive, root, "")


def _pack(archive: tarfile.TarFile, root: str, at: str) -> None:
    for name in sorted(os.listdir(os.path.join(root, at))):
        inside = f"{at}/{name}" if at else name
        path = os.path.join(root, inside)
        info = os.lstat(path)
        entry = tarfile.TarInfo(inside)
        entry.mode = stat.S_IMODE(info.st_mode) & 0o777
        entry.mtime = int(info.st_mtime)
        if stat.S_ISDIR(info.st_mode):
            entry.type = tarfile.DIRTYPE
            archive.addfile(entry)
            _pack(archive, root, inside)
        elif stat.S_ISLNK(info.st_mode):
            entry.type = tarfile.SYMTYPE
            entry.linkname = os.readlink(path)
            archive.addfile(entry)
        elif stat.S_ISREG(info.st_mode):
            entry.size = info.st_size
            with open(path, "rb") as source:
                archive.addfile(entry, source)


class Received:
    def __init__(self) -> None:
        self._temp: str | None = None
        self._path = ""

    def receive(self, source: Stdout, host_path: str) -> None:
        kind = source.read(1)
        if kind == b"d":
            unpack(source, host_path)
        elif kind == b"f":
            self._path = host_path
            handle, self._temp = tempfile.mkstemp(
                prefix=".devsy-copy-", dir=os.path.dirname(host_path) or "."
            )
            with os.fdopen(handle, "wb") as out:
                _copy(source.read, out.write)
            os.chmod(self._temp, 0o644)
        else:
            raise OSError("the copy from the workspace ended early")
        while source.read(_CHUNK):
            pass

    def commit(self) -> None:
        if self._temp:
            os.replace(self._temp, self._path)
            self._temp = None

    def discard(self) -> None:
        if self._temp:
            with contextlib.suppress(FileNotFoundError):
                os.remove(self._temp)


def _copy(read: Callable[[int], bytes], write: Callable[[bytes], object]) -> int:
    total = 0
    while chunk := read(_CHUNK):
        write(chunk)
        total += len(chunk)
    return total


def unpack(source: Stdout | IO[bytes], directory: str) -> None:
    os.makedirs(directory, mode=0o750, exist_ok=True)
    try:
        with tarfile.open(mode="r|", fileobj=cast("IO[bytes]", source)) as archive:
            for member in archive:
                _extract(archive, directory, member)
    except tarfile.TarError as error:
        raise OSError("the copy from the workspace is damaged") from error


def local_parts(name: str) -> list[str]:
    parts = [part for part in name.split("/") if part not in ("", ".")]
    windows = os.name == "nt"
    if name.startswith("/") or any(
        part == ".." or (windows and ("\\" in part or ":" in part)) for part in parts
    ):
        raise OSError(f'copy "{name}": path leaves the destination folder')
    return parts


def _in_git_folder(parts: list[str]) -> bool:
    return any(part.rstrip(" .").lower() in (".git", "git~1") for part in parts)


def _refuse_links(directory: str, parts: list[str]) -> None:
    path = directory
    for part in parts:
        path = os.path.join(path, part)
        try:
            info = os.lstat(path)
        except FileNotFoundError:
            return
        junction = getattr(stat, "IO_REPARSE_TAG_MOUNT_POINT", -1)
        if stat.S_ISLNK(info.st_mode) or getattr(info, "st_reparse_tag", 0) == junction:
            raise OSError(f'copy to "{path}": it is a link on this computer')


def _extract(archive: tarfile.TarFile, directory: str, member: tarfile.TarInfo) -> None:
    parts = local_parts(member.name)
    wanted = member.type in (tarfile.REGTYPE, tarfile.AREGTYPE, tarfile.DIRTYPE)
    if not wanted or not parts or _in_git_folder(parts):
        return
    _refuse_links(directory, parts)
    path = os.path.join(directory, *parts)
    mode = member.mode & 0o777
    if member.isdir():
        os.makedirs(path, mode=mode | 0o700, exist_ok=True)
        return
    os.makedirs(os.path.dirname(path), mode=0o750, exist_ok=True)
    contents = archive.extractfile(member)
    assert contents is not None
    with contextlib.suppress(FileNotFoundError):
        if os.lstat(path).st_nlink > 1:
            os.unlink(path)
    flags = os.O_WRONLY | os.O_CREAT | os.O_TRUNC | _NOFOLLOW | _BINARY
    with os.fdopen(os.open(path, flags, mode), "wb") as out:
        if _copy(contents.read, out.write) != member.size:
            raise OSError("the copy from the workspace ended early")
