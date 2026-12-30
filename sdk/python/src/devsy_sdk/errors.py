from __future__ import annotations

import re
from typing import TYPE_CHECKING, Any, Final

if TYPE_CHECKING:
    from .client import CompareCheckResult, CompareMatrixResult, Comparison


class ErrorCode:
    WORKSPACE_NOT_FOUND: Final = "workspace_not_found"
    WORKSPACE_NOT_RUNNING: Final = "workspace_not_running"
    WORKSPACE_EXISTS: Final = "workspace_exists"
    WORKSPACE_UNTRUSTED: Final = "workspace_untrusted"
    BUILD_FAILED_RECOVERABLE: Final = "BUILD_FAILED_RECOVERABLE"
    DOCKER_DAEMON_UNREACHABLE: Final = "docker_daemon_unreachable"
    CLI_TOO_OLD: Final = "cli_too_old"
    UNKNOWN: Final = "UNKNOWN"


class DevsyError(Exception):
    def __init__(
        self, code: str, message: str, hint: str = "", exit_code: int = 0
    ) -> None:
        super().__init__(f"{message} ({hint})" if hint else message)
        self.code = code
        self.hint = hint
        self.exit_code = exit_code
        self.comparison: Comparison | None = None
        self.check_result: CompareCheckResult | None = None
        self.matrix_result: CompareMatrixResult | None = None


class ExitError(Exception):
    def __init__(self, code: int, stderr: str = "") -> None:
        detail = f": {stderr}" if stderr else ""
        super().__init__(f"command exited with status {code}{detail}")
        self.code = code
        self.stderr = stderr
        self.check_result: CompareCheckResult | None = None
        self.matrix_result: CompareMatrixResult | None = None


_COMMAND_EXIT_PREFIX = "SSH command failed with exit code "
_OLD_CLI = re.compile(r"unknown flag: --(no-host-credentials|require-trust|trust)")


def to_error(
    envelope: dict[str, Any] | None, exit_code: int, stderr: str
) -> DevsyError | ExitError:
    report = envelope or {}
    message = str(report.get("message") or "") if envelope else stderr.strip()
    if _OLD_CLI.search(message):
        return DevsyError(
            ErrorCode.CLI_TOO_OLD,
            "the devsy CLI is too old for this SDK",
            "update to devsy 1.33.0 or later",
            exit_code,
        )
    if envelope and message == f"{_COMMAND_EXIT_PREFIX}{exit_code}":
        return ExitError(exit_code)
    return DevsyError(
        str(report.get("code") or ErrorCode.UNKNOWN),
        message or f"devsy exited with status {exit_code}",
        str(report.get("hint") or ""),
        exit_code,
    )
