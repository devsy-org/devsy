from __future__ import annotations

import contextlib
import json
import queue
import subprocess
import threading
import time
from collections.abc import Callable, Iterator, Mapping, Sequence
from dataclasses import dataclass
from typing import IO, Any

from .errors import DevsyError, ExitError, to_error

Sink = Callable[[bytes], object]
Feed = Callable[[IO[bytes]], None]
Input = bytes | str | IO[bytes] | Feed

_MARKER = b'{"kind":"'
_MAX_HELD = 64 * 1024
_MAX_TAIL = 4 * 1024
_CHUNK = 64 * 1024
_WAIT_DELAY = 10.0
_POLL = 0.05
_OUT, _ERR = 0, 1


class EnvelopeFilter:
    def __init__(self, out: Sink | None = None) -> None:
        self._out = out
        self._held = b""
        self._recent = b""

    def write(self, chunk: bytes) -> None:
        self._held += chunk
        keep = _held_from(self._held)
        if len(self._held) - keep > _MAX_HELD:
            keep = len(self._held)
        self._forward(self._held[:keep])
        self._held = self._held[keep:]

    def finish(self) -> dict[str, Any] | None:
        envelope = parse_envelope(self._held)
        kind = envelope.get("kind") if envelope else None
        if kind not in ("error", "result"):
            self._forward(self._held)
        self._held = b""
        return envelope if kind == "error" else None

    def tail(self) -> str:
        return self._recent.decode(errors="replace")

    def _forward(self, chunk: bytes) -> None:
        if not chunk:
            return
        self._recent = (self._recent + chunk)[-_MAX_TAIL:]
        if self._out:
            self._out(chunk)


def _held_from(data: bytes) -> int:
    found = data.rfind(_MARKER)
    if found >= 0:
        return found
    for size in range(min(len(_MARKER) - 1, len(data)), 0, -1):
        if data.endswith(_MARKER[:size]):
            return len(data) - size
    return len(data)


def parse_envelope(line: bytes | str) -> dict[str, Any] | None:
    try:
        value = json.loads(line.strip())
    except ValueError:
        return None
    if isinstance(value, dict) and "kind" in value:
        return value
    return None


def last_envelope(out: bytes, kind: str) -> dict[str, Any] | None:
    for line in reversed(out.split(b"\n")):
        envelope = parse_envelope(line)
        if envelope and envelope.get("kind") == kind:
            return envelope
    return None


class Stdout:
    def __init__(self, chunks: Iterator[bytes]) -> None:
        self._chunks = chunks
        self._rest = b""
        self.ended = False

    def chunks(self) -> Iterator[bytes]:
        if self._rest:
            yield self._rest
            self._rest = b""
        yield from self._chunks
        self.ended = True

    def read(self, size: int = -1) -> bytes:
        parts = []
        while size != 0:
            if not self._rest:
                self._rest = next(self._chunks, b"")
                if not self._rest:
                    self.ended = True
                    break
            part = self._rest if size < 0 else self._rest[:size]
            self._rest = self._rest[len(part) :]
            size -= len(part) if size > 0 else 0
            parts.append(part)
        return b"".join(parts)


class _PipeClosedError(Exception):
    pass


class _Pipe:
    def __init__(self, pipe: IO[bytes]) -> None:
        self._pipe = pipe

    def write(self, data: bytes) -> int:
        try:
            self._pipe.write(data)
        except (OSError, ValueError) as error:
            raise _PipeClosedError from error
        return len(data)


def _feed(pipe: IO[bytes], source: Input, failures: list[BaseException]) -> None:
    target: Any = _Pipe(pipe)
    try:
        if isinstance(source, str):
            target.write(source.encode())
        elif isinstance(source, bytes | bytearray | memoryview):
            target.write(bytes(source))
        elif callable(source):
            source(target)
        else:
            read = getattr(source, "read1", source.read)
            while chunk := read(_CHUNK):
                target.write(chunk)
    except _PipeClosedError:
        pass
    except BaseException as error:
        failures.append(error)
    finally:
        with contextlib.suppress(OSError):
            pipe.close()


def _pump(
    stream: int,
    pipe: IO[bytes],
    chunks: queue.Queue[tuple[int, bytes]],
    stopped: threading.Event,
) -> None:
    read = getattr(pipe, "read1", pipe.read)
    while True:
        try:
            chunk = read(_CHUNK)
        except (OSError, ValueError):
            chunk = b""
        while not stopped.is_set():
            try:
                chunks.put((stream, chunk), timeout=_POLL)
                break
            except queue.Full:
                continue
        if not chunk or stopped.is_set():
            pipe.close()
            return


@dataclass
class Outcome:
    stdout: bytes
    error: DevsyError | ExitError | None


@dataclass
class Invocation:
    args: Sequence[str]
    timeout: float | None = None
    stdin: Input | None = None
    stderr: Sink | None = None
    consume: Callable[[Stdout], None] | None = None


class _Running:
    def __init__(
        self,
        child: subprocess.Popen[bytes],
        invocation: Invocation,
    ) -> None:
        self.child = child
        self.filter = EnvelopeFilter(invocation.stderr)
        self.failures: list[BaseException] = []
        self._timeout = invocation.timeout
        self._deadline = (
            None
            if invocation.timeout is None
            else time.monotonic() + invocation.timeout
        )
        self._stopped = threading.Event()
        self._chunks: queue.Queue[tuple[int, bytes]] = queue.Queue(maxsize=32)
        self._open = 2
        self._writer: threading.Thread | None = None
        for stream, pipe in ((_OUT, child.stdout), (_ERR, child.stderr)):
            assert pipe is not None
            self._start(_pump, stream, pipe, self._chunks, self._stopped)
        if invocation.stdin is not None:
            assert child.stdin is not None
            self._writer = self._start(
                _feed, child.stdin, invocation.stdin, self.failures
            )

    def _start(self, target: Callable[..., None], *args: Any) -> threading.Thread:
        thread = threading.Thread(target=target, args=args, daemon=True)
        thread.start()
        return thread

    def _check_deadline(self) -> None:
        if self._deadline is not None and time.monotonic() > self._deadline:
            raise TimeoutError(f"devsy did not finish within {self._timeout} seconds")

    def stdout(self) -> Iterator[bytes]:
        exited: float | None = None
        while self._open:
            self._check_deadline()
            if self.child.poll() is not None:
                exited = exited or time.monotonic()
                if time.monotonic() - exited > _WAIT_DELAY:
                    return
            try:
                stream, chunk = self._chunks.get(timeout=_POLL)
            except queue.Empty:
                continue
            if not chunk:
                self._open -= 1
            elif stream == _ERR:
                self.filter.write(chunk)
            else:
                yield chunk

    def wait(self) -> int:
        while self.child.poll() is None:
            self._check_deadline()
            time.sleep(_POLL)
        if self._writer:
            self._writer.join(timeout=1.0)
        return self.child.returncode

    def close(self) -> None:
        self._stopped.set()
        if self.child.poll() is None:
            self.child.kill()
            self.child.wait()


def run(binary: str, env: Mapping[str, str] | None, invocation: Invocation) -> Outcome:
    child = subprocess.Popen(
        [binary, *invocation.args],
        env=None if env is None else dict(env),
        stdin=subprocess.DEVNULL if invocation.stdin is None else subprocess.PIPE,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        bufsize=0,
    )
    running = _Running(child, invocation)
    try:
        chunks = running.stdout()
        collected = []
        failure: Exception | None = None
        if invocation.consume:
            reader = Stdout(chunks)
            try:
                invocation.consume(reader)
            except TimeoutError:
                raise
            except Exception as error:
                failure = error
                if not reader.ended:
                    child.kill()
            for _ in chunks:
                pass
        else:
            collected = list(chunks)
        code = running.wait()
        reported = running.filter.finish()
        if running.failures:
            raise running.failures[0]
        out = b"".join(collected)
        problem = None
        if code != 0:
            report = reported or last_envelope(out, "error")
            problem = to_error(report, code, running.filter.tail())
        if failure and (problem is None or code < 0):
            raise failure
        return Outcome(out, problem)
    finally:
        running.close()
