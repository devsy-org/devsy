from __future__ import annotations

import contextlib
import json
import os
import re
import stat
from collections.abc import Callable, Mapping, Sequence
from dataclasses import dataclass, field
from datetime import datetime, timedelta
from functools import partial
from typing import IO, Any, Literal, NoReturn

from ._inbox import AgentInboxGroup, AgentInboxResult, inbox_args, parse_agent_inbox
from ._process import Input, Invocation, Outcome, Sink, Stdout, last_envelope, run
from ._setup import SetupVerdict, parse_setup_verdict, setup_status_args
from ._startup_plan import StartupPlan, parse_startup_plan, startup_plan_args
from ._tar import Received, pack
from .errors import DevsyError, ErrorCode, ExitError

State = Literal["Running", "Stopped", "Busy", "NotFound", "Provisioning", "Failed"]


@dataclass(frozen=True)
class Workspace:
    name: str
    container_id: str
    user: str
    folder: str
    run_id: str | None = None


@dataclass(frozen=True)
class ForkOptions:
    source: str
    id: str
    provider: str
    folder: str | os.PathLike[str]
    commit: str


@dataclass(frozen=True)
class ForkResult:
    id: str
    provider: str
    folder: str
    commit: str


@dataclass(frozen=True)
class Summary:
    name: str
    provider: str
    created: datetime
    last_used: datetime


@dataclass(frozen=True)
class GoalVerification:
    id: str
    outcome: str
    matches: bool
    problems: list[str]


@dataclass(frozen=True)
class GoalRefVerification(GoalVerification):
    requirements_met: bool


@dataclass(frozen=True)
class PoolSession:
    id: str
    pool: str
    state: str
    created: datetime
    updated: datetime
    reason: str | None = None
    end_reason: str | None = None
    ended_at: datetime | None = None
    exit_code: int | None = None


@dataclass(frozen=True)
class PoolSessionList:
    sessions: list[PoolSession]
    truncated: bool


@dataclass(frozen=True)
class AgentTask:
    workspace: str
    name: str
    status: str
    agent: str = ""
    task: str = ""
    question: str = ""
    last_output: str = ""
    error: str = ""
    files: int = 0
    added: int = 0
    removed: int = 0
    kept: bool = False
    kept_branch: str = ""
    kept_commit: str = ""
    delivered_to: str = ""
    unreachable: str = ""
    question_id: str = ""
    options: tuple[str, ...] = ()
    turn: int | None = None
    exit_code: int | None = None


@dataclass(frozen=True)
class AgentSetupOptions:
    run_id: str
    timeout_ms: int = 0


@dataclass(frozen=True)
class AgentDiscardReceipt:
    workspace: str
    name: str
    discarded: bool


@dataclass(frozen=True)
class AgentReviewState:
    name: str
    status: str
    turn: int | None = None
    exit_code: int | None = None


@dataclass(frozen=True)
class AgentReview:
    state: AgentReviewState
    diff: str
    id: str | None = None


@dataclass(frozen=True)
class Candidate:
    id: str
    agent: str
    state: str
    tests: str | None = None
    error: str | None = None
    last_output: str | None = None
    branch: str | None = None
    files: int | None = None
    insertions: int | None = None
    deletions: int | None = None
    unsaved: bool | None = None
    provider: str | None = None


@dataclass(frozen=True)
class FileChange:
    path: str
    status: str
    added: int = 0
    removed: int = 0
    binary: bool = False
    only: bool = False


@dataclass(frozen=True)
class CandidateReview:
    id: str
    files: list[FileChange] = field(default_factory=list)
    watch: list[str] = field(default_factory=list)


@dataclass(frozen=True)
class Comparison:
    name: str
    candidates: list[Candidate]
    review: list[CandidateReview] = field(default_factory=list)


@dataclass(frozen=True)
class CompareCheckResult:
    comparison: str
    candidate: str
    tree: str
    provider: str
    passed: bool


@dataclass(frozen=True)
class CompareMatrixTarget:
    provider: str
    ran: bool
    passed: bool


@dataclass(frozen=True)
class CompareMatrixResult:
    comparison: str
    candidate: str
    tree: str
    passed: bool
    targets: list[CompareMatrixTarget]


@dataclass(frozen=True)
class TerminalCommand:
    command: str
    args: list[str]
    env: dict[str, str] | None = None


_Summaries = list[Summary]
_AgentTasks = list[AgentTask]
_Args = list[str]

_EVIDENCE_MISMATCH = 2
_GOAL_NOT_DELIVERED = 3
_NON_DONE_WAIT_STATES = ("waiting", "failed", "no_login", "stopped", "interrupted")
_WORKSPACE_NAME = re.compile(r"[a-z0-9][a-z0-9-]*")
_CHECK_PROVIDER = re.compile(r"[a-z0-9-]{1,32}")
_CHECK_TREE = re.compile(r"[0-9a-f]{40}(?:[0-9a-f]{24})?")
_ENV_NAME = re.compile(r"[A-Za-z_][A-Za-z0-9_]*")
_TYPED_SOURCE = re.compile(r"(git|image|local|container|snapshot):")

_PUT_FILE = 'mkdir -p -- "$(dirname -- "$1")" && cat > "$1" && chmod "$2" "$1"'
_PUT_DIR = 'mkdir -p -- "$1" && tar -xf - -C "$1"'
_GET_PATH = (
    'if [ -d "$1" ]; then printf d && tar -cf - -C "$1" .; '
    'else printf f && cat -- "$1"; fi'
)


class Client:
    def __init__(
        self,
        *,
        binary: str = "devsy",
        home: str | None = None,
        context: str | None = None,
        env: Mapping[str, str] | None = None,
        share_host_credentials: bool = False,
    ) -> None:
        self._binary = binary
        self._home = home
        self._context = context
        self._env = None if env is None else dict(env)
        self._share = share_host_credentials

    def version(self, *, timeout: float | None = None) -> str:
        outcome = run(self._binary, self._env, Invocation(["--version"], timeout))
        if outcome.error:
            raise outcome.error
        return outcome.stdout.decode().strip()

    def create(
        self,
        name: str,
        source: str,
        *,
        provider: str | None = None,
        devcontainer: str | None = None,
        machine_profile: str | None = None,
        env: Mapping[str, str] | None = None,
        expires_after: timedelta | None = None,
        delete_on_expiry: bool = False,
        trust_source: bool = False,
        log: Sink | None = None,
        timeout: float | None = None,
    ) -> Workspace:
        _check_name(name)
        if not source:
            raise ValueError(
                "a source is required: a repository URL, a folder or image:<ref>"
            )
        args = [
            f"--id={name}",
            *_flag("--devcontainer", devcontainer),
            *_flag("--machine-profile", machine_profile),
            *(
                f"--workspace-env={key}={value}"
                for key, value in sorted((env or {}).items())
            ),
            *_flag("--expires-after", _duration(expires_after)),
            *(["--on-expiry=delete"] if delete_on_expiry else []),
            _trust_flag(trust_source),
            *_source_args(source),
        ]
        self._check_absent(name, timeout)
        try:
            return self._up(name, args, log, timeout, provider)
        except DevsyError as error:
            if error.code == ErrorCode.WORKSPACE_UNTRUSTED:
                with contextlib.suppress(Exception):
                    self.delete(name, force=True)
            raise

    def fork(self, options: ForkOptions, *, timeout: float | None = None) -> ForkResult:
        expected = _fork_destination(options)
        args = [
            "workspace",
            "fork",
            f"--id={expected.id}",
            f"--to={expected.provider}",
            f"--workspace-folder={expected.folder}",
            f"--require-commit={expected.commit}",
            "--",
            options.source,
        ]
        got = json.loads(self._call(args, timeout))
        if not _matches_fork(got, expected):
            raise RuntimeError("devsy: workspace fork returned an unexpected result")
        return expected

    def start(
        self,
        name: str,
        *,
        trust_source: bool = False,
        log: Sink | None = None,
        timeout: float | None = None,
    ) -> Workspace:
        self.status(name, timeout=timeout)
        args = [_trust_flag(trust_source), "--", name]
        return self._up(name, args, log, timeout)

    def status(self, name: str, *, timeout: float | None = None) -> State:
        _check_name(name)
        out = self._call(["workspace", "status", name], timeout)
        state: State = json.loads(out)["state"]
        return state

    def workspace_startup_plan(
        self, folder: str, *, config: str | None = None, timeout: float | None = None
    ) -> StartupPlan:
        out = self._call(startup_plan_args(folder, config), timeout)
        return parse_startup_plan(out)

    def setup_status(
        self,
        name: str,
        run_id: str,
        *,
        wait_timeout_ms: int = 0,
        timeout: float | None = None,
    ) -> SetupVerdict:
        _check_name(name)
        args = setup_status_args(name, run_id, wait_timeout_ms)
        outcome = self._invoke(Invocation(args, timeout))
        error = outcome.error
        not_passing = isinstance(error, DevsyError) and error.exit_code == 1
        if error and not not_passing:
            raise error
        verdict = parse_setup_verdict(outcome.stdout, run_id)
        if verdict and verdict.passed != not_passing:
            return verdict
        if error:
            raise error
        raise RuntimeError("devsy: invalid setup verdict for the requested run")

    def list(self, *, timeout: float | None = None) -> _Summaries:
        out = self._call(["workspace", "list", "--skip-platform"], timeout)
        return [
            Summary(
                name=entry["id"],
                provider=entry["provider"]["name"],
                created=_time(entry["creationTimestamp"]),
                last_used=_time(entry["lastUsed"]),
            )
            for entry in json.loads(out)
        ]

    def stop(self, name: str, *, timeout: float | None = None) -> None:
        _check_name(name)
        self._call(["workspace", "stop", name], timeout)

    def delete(
        self, name: str, *, force: bool = False, timeout: float | None = None
    ) -> None:
        _check_name(name)
        flags = ["--force"] if force else []
        self._call(["workspace", "delete", name, *flags], timeout)

    def verify_goal(
        self,
        evidence_dir: str | os.PathLike[str],
        *,
        timeout: float | None = None,
    ) -> GoalVerification:
        path = os.fspath(evidence_dir)
        if not path:
            raise ValueError("an evidence folder is required")
        args = ["agent", "verify", "--", path]
        outcome = self._invoke(Invocation(args, timeout))
        error = outcome.error
        mismatch = (
            isinstance(error, DevsyError) and error.exit_code == _EVIDENCE_MISMATCH
        )
        if error and not mismatch:
            raise error
        verdict = _parse_verification(outcome.stdout)
        if verdict and verdict.matches != mismatch:
            return verdict
        if error:
            raise error
        raise RuntimeError(
            "devsy: read the verification (needs devsy 1.39.0 or later): "
            f"unexpected output {outcome.stdout!r}"
        )

    def verify_goal_ref(
        self,
        repository: str | os.PathLike[str],
        goal_id: str,
        *,
        require_commit: str = "",
        require_delivered: bool = False,
        timeout: float | None = None,
    ) -> GoalRefVerification:
        path = os.fspath(repository)
        if not path or not goal_id:
            raise ValueError("a local repository and a goal ID are required")
        args = ["agent", "verify", f"--from-git={goal_id}"]
        if require_commit:
            args.append(f"--require-commit={require_commit}")
        if require_delivered:
            args.append("--require-delivered")
        outcome = self._invoke(Invocation([*args, "--", path], timeout))
        return _goal_ref_result(outcome, goal_id, require_commit, require_delivered)

    def pool_list(self, pool: str, *, timeout: float | None = None) -> PoolSessionList:
        result = json.loads(self._call(["pool", "list", "--", pool], timeout))
        return PoolSessionList(
            sessions=[_pool_session(item) for item in result["sessions"]],
            truncated=result["truncated"],
        )

    def pool_status(
        self, pool: str, session: str, *, timeout: float | None = None
    ) -> PoolSession:
        return self._read_pool_session(["status", "--", pool, session], timeout)

    def pool_status_by_request(
        self, pool: str, request_id: str, *, timeout: float | None = None
    ) -> PoolSession:
        if not request_id:
            raise ValueError("a request ID is required")
        args = ["status", f"--request-id={request_id}", "--", pool]
        return self._read_pool_session(args, timeout)

    def pool_wait(
        self,
        pool: str,
        session: str,
        *,
        wait_timeout_ms: int = 0,
        timeout: float | None = None,
    ) -> PoolSession:
        if not pool or not session:
            raise ValueError("a pool name and session ID are required")
        args = [*_pool_wait_args(wait_timeout_ms), "--", pool, session]
        return self._read_pool_session(args, timeout)

    def pool_wait_by_request(
        self,
        pool: str,
        request_id: str,
        *,
        wait_timeout_ms: int = 0,
        timeout: float | None = None,
    ) -> PoolSession:
        if not pool or not request_id:
            raise ValueError("a pool name and request ID are required")
        args = [
            *_pool_wait_args(wait_timeout_ms),
            f"--request-id={request_id}",
            "--",
            pool,
        ]
        return self._read_pool_session(args, timeout)

    def _read_pool_session(
        self, args: Sequence[str], timeout: float | None
    ) -> PoolSession:
        out = self._call(["pool", *args], timeout)
        return _pool_session(json.loads(out))

    def agent_start(
        self,
        workspace: str,
        task: str,
        agent: str,
        *,
        name: str | None = None,
        pass_env: Sequence[str] = (),
        timeout_after: timedelta | None = None,
        replace: bool = False,
        waiting_exit: int | None = None,
        login_exit: int | None = None,
        log: Sink | None = None,
        timeout: float | None = None,
        setup: AgentSetupOptions | None = None,
    ) -> AgentTask:
        _check_task(workspace, name)
        if not task or not agent:
            raise ValueError("a task and an agent are required")
        flags = [
            f"--task={task}",
            f"--agent={agent}",
            *(f"--pass-env={each}" for each in pass_env),
            *_flag("--name", name),
            *_flag("--waiting-exit", str(waiting_exit) if waiting_exit else None),
            *_flag("--login-exit", str(login_exit) if login_exit else None),
            *_flag("--timeout", _duration(timeout_after)),
            *(["--replace"] if replace else []),
            *_agent_setup_flags(setup),
        ]
        args = ["agent", "start", *flags, "--", workspace]
        return self._agent_task(Invocation(args, timeout, stderr=log))

    def agent_status(
        self,
        workspace: str | None = None,
        name: str | None = None,
        *,
        timeout: float | None = None,
    ) -> _AgentTasks:
        target: list[str] = []
        if workspace or name:
            _check_task(workspace or "", name)
            target = _task_target(workspace or "", name)
        out = self._call(["agent", "status", *target], timeout)
        return [_agent_task(item) for item in json.loads(out)]

    def agent_inbox(
        self,
        *,
        workspace: str | None = None,
        group: AgentInboxGroup | None = None,
        timeout: float | None = None,
    ) -> AgentInboxResult:
        out = self._call(inbox_args(workspace, group), timeout)
        return parse_agent_inbox(out)

    def agent_wait(
        self, workspace: str, name: str, *, timeout: float | None = None
    ) -> AgentTask:
        _check_name(workspace)
        _check_name(name)
        args = ["agent", "wait", "--", workspace, name]
        outcome = self._invoke(Invocation(args, timeout))
        error = outcome.error
        if error and not (isinstance(error, DevsyError) and error.exit_code == 1):
            raise error
        task = _read_wait_task(outcome.stdout, workspace, name, error is not None)
        if task is not None:
            return task
        if error:
            raise error
        raise RuntimeError(
            "devsy: agent wait returned no matching final task; "
            "use a CLI that supports JSON agent wait"
        )

    def agent_answer(
        self,
        workspace: str,
        answer: str,
        *,
        name: str | None = None,
        question_id: str | None = None,
        pass_env: Sequence[str] = (),
        timeout: float | None = None,
    ) -> AgentTask:
        _check_task(workspace, name)
        if not answer:
            raise ValueError("an answer is required")
        flags = [
            *(f"--pass-env={each}" for each in pass_env),
            *_flag("--question-id", question_id),
            *_flag("--name", name),
        ]
        args = ["agent", "answer", *flags, "--", workspace, answer]
        return self._agent_task(Invocation(args, timeout))

    def agent_diff(
        self, workspace: str, name: str | None = None, *, timeout: float | None = None
    ) -> str:
        _check_task(workspace, name)
        args = ["agent", "diff", *_task_target(workspace, name)]
        return self._call(args, timeout).decode()

    def agent_review(
        self, workspace: str, name: str, *, timeout: float | None = None
    ) -> AgentReview:
        _check_name(workspace)
        _check_name(name)
        args = ["agent", "review", "--", workspace, name]
        return _agent_review(json.loads(self._call(args, timeout)), name)

    def agent_keep(
        self,
        workspace: str,
        *,
        name: str | None = None,
        branch: str | None = None,
        source: str | None = None,
        timeout: float | None = None,
    ) -> AgentTask:
        _check_task(workspace, name)
        args = ["agent", "keep", *_keep_target(workspace, name, branch, source)]
        return self._agent_task(Invocation(args, timeout))

    def agent_keep_reviewed(
        self,
        workspace: str,
        name: str,
        *,
        review_id: str,
        branch: str | None = None,
        source: str | None = None,
        timeout: float | None = None,
    ) -> AgentTask:
        _check_name(workspace)
        _check_name(name)
        if not isinstance(review_id, str) or not review_id:
            raise ValueError("a review ID is required")
        args = [
            "agent",
            "keep",
            f"--review-id={review_id}",
            *_keep_target(workspace, name, branch, source),
        ]
        return self._agent_task(Invocation(args, timeout))

    def agent_discard_reviewed(
        self, workspace: str, name: str, *, review_id: str, timeout: float | None = None
    ) -> AgentDiscardReceipt:
        _check_name(workspace)
        _check_name(name)
        if not isinstance(review_id, str) or not review_id.strip():
            raise ValueError("a review ID is required")
        args = ["agent", "discard", f"--review-id={review_id}", "--", workspace, name]
        reply = json.loads(self._call(args, timeout))
        if (
            not isinstance(reply, list)
            or len(reply) != 1
            or not isinstance(reply[0], dict)
            or reply[0].get("workspace") != workspace
            or reply[0].get("name") != name
            or reply[0].get("discarded") is not True
        ):
            raise ValueError(
                "devsy: invalid discard receipt for the requested agent task"
            )
        return AgentDiscardReceipt(workspace=workspace, name=name, discarded=True)

    def _agent_task(self, invocation: Invocation) -> AgentTask:
        outcome = self._invoke(invocation)
        if outcome.error:
            raise outcome.error
        return _agent_task(json.loads(outcome.stdout))

    def compare(
        self,
        name: str,
        source: str,
        task: str,
        agents: Sequence[str],
        *,
        tries: int | None = None,
        waiting_exit: int | None = None,
        login_exit: int | None = None,
        test_command: str | None = None,
        setup_command: str | None = None,
        pass_env: Sequence[str] = (),
        secrets: Sequence[str] = (),
        parallel: int | None = None,
        candidate_timeout: timedelta | None = None,
        include_uncommitted: bool = False,
        trust_source: bool = False,
        provider: str | None = None,
        candidate_providers: Mapping[str, str] | None = None,
        log: Sink | None = None,
        timeout: float | None = None,
    ) -> Comparison:
        _check_name(name)
        if not source or not task or not agents:
            raise ValueError(
                "a source folder, a task and at least one agent are required"
            )
        optional = (
            ("--tries", tries),
            ("--waiting-exit", waiting_exit),
            ("--login-exit", login_exit),
            ("--test-cmd", test_command),
            ("--setup-cmd", setup_command),
            ("--parallel", parallel),
            ("--timeout", _seconds(candidate_timeout)),
        )
        args = [
            "agent",
            "compare",
            "run",
            name,
            f"--source={source}",
            f"--task={task}",
            *(f"--agent={value}" for value in agents),
            *(f"--pass-env={value}" for value in pass_env),
            *(f"--secret={value}" for value in secrets),
            *(f"{flag}={value}" for flag, value in optional if value),
            *(["--include-uncommitted"] if include_uncommitted else []),
            *(["--trust-repository"] if trust_source else []),
            *_candidate_provider_flags(candidate_providers),
        ]
        return self._comparison(Invocation(args, timeout, stderr=log), provider)

    def compare_status(self, name: str, *, timeout: float | None = None) -> Comparison:
        _check_name(name)
        return self._comparison(
            Invocation(["agent", "compare", "status", name], timeout)
        )

    def compare_answer(
        self,
        name: str,
        candidate: str,
        answer: str,
        *,
        timeout: float | None = None,
    ) -> Comparison:
        _check_name(name)
        _check_name(candidate)
        args = ["agent", "compare", "answer", "--", name, candidate, answer]
        return self._comparison(Invocation(args, timeout))

    def compare_diff(
        self,
        name: str,
        candidate: str,
        other: str | None = None,
        *,
        timeout: float | None = None,
    ) -> str:
        names = [name, candidate, *([other] if other else [])]
        for each in names:
            _check_name(each)
        return self._call(["agent", "compare", "diff", *names], timeout).decode()

    def compare_check(
        self,
        name: str,
        candidate: str,
        *,
        provider: str,
        test_command: str,
        check_timeout_ms: int = 0,
        log: Sink | None = None,
        timeout: float | None = None,
    ) -> CompareCheckResult:
        _check_name(name)
        _check_name(candidate)
        if not _CHECK_PROVIDER.fullmatch(provider):
            raise ValueError("a valid provider is required for the comparison check")
        if not test_command.strip():
            raise ValueError("a test command is required for the comparison check")
        if type(check_timeout_ms) is not int or check_timeout_ms < 0:
            raise ValueError(
                "check timeout must be a nonnegative number of milliseconds"
            )
        test_flag = f"--test-cmd={test_command}"
        args = ["agent", "compare", "check", name, candidate, test_flag]
        if check_timeout_ms:
            args.append(f"--timeout={check_timeout_ms}ms")
        outcome = self._invoke(Invocation(args, timeout, stderr=log), provider)
        result = _parse_compare_check(outcome.stdout, name, candidate, provider)
        if outcome.error:
            if result and not result.passed:
                outcome.error.check_result = result
            raise outcome.error
        if not result or not result.passed:
            raise RuntimeError("devsy: invalid comparison check result")
        return result

    def compare_matrix(
        self,
        name: str,
        candidate: str,
        *,
        require_tree: str,
        providers: Sequence[str],
        test_command: str,
        parallel: int = 0,
        check_timeout_ms: int = 0,
        timeout: float | None = None,
    ) -> CompareMatrixResult:
        _check_name(name)
        _check_name(candidate)
        if not _CHECK_TREE.fullmatch(require_tree) or not test_command.strip():
            raise ValueError("a full reviewed tree and test command are required")
        if isinstance(providers, str) or not 1 <= len(providers) <= 16:
            raise ValueError("specify between 1 and 16 target providers")
        targets = tuple(providers)
        if type(parallel) is not int or not 0 <= parallel <= 16:
            raise ValueError("parallelism must be between 1 and 16, or zero")
        ms = check_timeout_ms
        if type(ms) is not int or not 0 <= ms <= 9_223_372_036_854:
            raise ValueError("invalid per-target timeout in milliseconds")
        args = ["agent", "compare", "matrix", name, candidate]
        args += [f"--require-tree={require_tree}", f"--test-cmd={test_command}"]
        args.extend(f"--target-provider={p}" for p in targets)
        args += _flag("--parallel", str(parallel) if parallel else None)
        args += _flag("--timeout", f"{ms}ms" if ms else None)
        outcome = self._invoke(Invocation(args, timeout))
        result = _parse_matrix(outcome.stdout, (name, candidate, require_tree), targets)
        if outcome.error:
            if result and not result.passed:
                outcome.error.matrix_result = result
            raise outcome.error
        if not result or not result.passed:
            raise RuntimeError("devsy: invalid comparison matrix result")
        return result

    def compare_keep(
        self,
        name: str,
        candidate: str,
        branch: str | None = None,
        *,
        timeout: float | None = None,
    ) -> None:
        _check_name(name)
        _check_name(candidate)
        flags = _flag("--branch", branch)
        self._call(["agent", "compare", "keep", name, candidate, *flags], timeout)

    def compare_delete(
        self, name: str, *, force: bool = False, timeout: float | None = None
    ) -> None:
        _check_name(name)
        flags = ["--force"] if force else []
        self._call(["agent", "compare", "delete", name, *flags], timeout)

    def exec(
        self,
        name: str,
        command: Sequence[str],
        *,
        cwd: str | None = None,
        env: Mapping[str, str] | None = None,
        stdin: bytes | str | IO[bytes] | None = None,
        stdout: Sink | None = None,
        stderr: Sink | None = None,
        timeout: float | None = None,
    ) -> None:
        def consume(out: Stdout) -> None:
            for chunk in out.chunks():
                if stdout:
                    stdout(chunk)

        script = _shell_script(command, cwd, env)
        self._ssh(name, script, consume, stdin, stderr, timeout)

    def output(
        self,
        name: str,
        command: Sequence[str],
        *,
        cwd: str | None = None,
        env: Mapping[str, str] | None = None,
        stdin: bytes | str | IO[bytes] | None = None,
        timeout: float | None = None,
    ) -> bytes:
        out, err = bytearray(), bytearray()
        try:
            self.exec(
                name,
                command,
                cwd=cwd,
                env=env,
                stdin=stdin,
                stdout=out.extend,
                stderr=err.extend,
                timeout=timeout,
            )
        except ExitError as error:
            detail = err.decode(errors="replace").strip()
            raise ExitError(error.code, detail) from None
        return bytes(out)

    def terminal(self, name: str) -> TerminalCommand:
        _check_name(name)
        args = [self._credentials_flag()]
        if self._context:
            args.insert(0, f"--context={self._context}")
        if self._home:
            args.insert(0, f"--home={self._home}")
        env = None if self._env is None else dict(self._env)
        return TerminalCommand(self._binary, [*args, *self._ssh_args(name)], env)

    def copy_to(
        self,
        name: str,
        host_path: str | os.PathLike[str],
        workspace_path: str,
        *,
        timeout: float | None = None,
    ) -> None:
        path = os.fspath(host_path)
        info = os.stat(path)
        if stat.S_ISDIR(info.st_mode):
            command = ["sh", "-c", _PUT_DIR, "sh", workspace_path]
            script = _shell_script(command)
            self._ssh(name, script, None, partial(pack, path), None, timeout)
            return
        mode = format(stat.S_IMODE(info.st_mode) & 0o777, "o")
        command = ["sh", "-c", _PUT_FILE, "sh", workspace_path, mode]
        with open(path, "rb") as source:
            self._ssh(name, _shell_script(command), None, source, None, timeout)

    def copy_from(
        self,
        name: str,
        workspace_path: str,
        host_path: str | os.PathLike[str],
        *,
        timeout: float | None = None,
    ) -> None:
        script = _shell_script(["sh", "-c", _GET_PATH, "sh", workspace_path])
        received = Received()
        consume = partial(received.receive, host_path=os.fspath(host_path))
        try:
            self._ssh(name, script, consume, None, None, timeout)
            received.commit()
        finally:
            received.discard()

    def _ssh(
        self,
        name: str,
        script: str,
        consume: Callable[[Stdout], None] | None,
        stdin: Input | None,
        stderr: Sink | None,
        timeout: float | None,
    ) -> None:
        _check_name(name)
        invocation = Invocation(
            self._ssh_args(name, f"--command={script}"),
            timeout,
            stdin=stdin,
            stderr=stderr or _ignore,
            consume=consume,
        )
        outcome = self._invoke(invocation)
        if outcome.error:
            raise outcome.error

    def _ssh_args(self, name: str, *extra: str) -> _Args:
        isolation = (
            []
            if self._share
            else ["--agent-forwarding=false", "--start-services=false"]
        )
        return ["workspace", "ssh", name, "--no-start", *isolation, *extra]

    def _check_absent(self, name: str, timeout: float | None) -> None:
        try:
            self.status(name, timeout=timeout)
        except DevsyError as error:
            if error.code == ErrorCode.WORKSPACE_NOT_FOUND:
                return
            raise
        raise DevsyError(
            ErrorCode.WORKSPACE_EXISTS,
            f'workspace "{name}" already exists',
            "use start, or delete it first",
        )

    def _up(
        self,
        name: str,
        args: Sequence[str],
        log: Sink | None,
        timeout: float | None,
        provider: str | None = None,
    ) -> Workspace:
        up = ["workspace", "up", "--ide=none", "--ssh-configure=false", *args]
        outcome = self._invoke(Invocation(up, timeout, stderr=log), provider)
        if outcome.error:
            raise outcome.error
        result = last_envelope(outcome.stdout, "result")
        if not result:
            raise RuntimeError("devsy: workspace up returned no result")
        return Workspace(
            name=name,
            container_id=result.get("containerId", ""),
            user=result.get("remoteUser", ""),
            folder=result.get("remoteWorkspaceFolder", ""),
            run_id=result.get("runId") or None,
        )

    def _comparison(
        self, invocation: Invocation, provider: str | None = None
    ) -> Comparison:
        outcome = self._invoke(invocation, provider)
        comparison = _parse_comparison(outcome.stdout)
        if outcome.error:
            if isinstance(outcome.error, DevsyError):
                outcome.error.comparison = comparison
            raise outcome.error
        if not comparison:
            raise RuntimeError("devsy: compare returned no result")
        return comparison

    def _call(self, args: Sequence[str], timeout: float | None) -> bytes:
        outcome = self._invoke(Invocation(args, timeout))
        if outcome.error:
            raise outcome.error
        return outcome.stdout

    def _invoke(self, invocation: Invocation, provider: str | None = None) -> Outcome:
        args = ["--result-format=json", "--no-status", "--log-format=json"]
        if not invocation.stderr:
            args.append("--log-level=error")
        if self._context:
            args.append(f"--context={self._context}")
        if self._home:
            args.append(f"--home={self._home}")
        if provider:
            args.append(f"--provider={provider}")
        args.append(self._credentials_flag())
        invocation.args = [*args, *invocation.args]
        return run(self._binary, self._env, invocation)

    def _credentials_flag(self) -> str:
        return f"--no-host-credentials={'false' if self._share else 'true'}"


def _ignore(_: bytes) -> None:
    return None


def _fork_destination(options: ForkOptions) -> ForkResult:
    _check_fork_name(options.source, 48, "source workspace ID")
    _check_fork_name(options.id, 48, "new workspace ID")
    _check_fork_name(options.provider, 32, "target provider")
    if options.id == options.source:
        raise ValueError("a different workspace ID is required")
    if not re.fullmatch(r"(?:[0-9a-f]{40}|[0-9a-f]{64})", options.commit):
        raise ValueError("a full lowercase Git commit ID is required")
    folder = os.fspath(options.folder)
    if not folder.strip() or "\0" in folder:
        raise ValueError("a new checkout folder is required")
    absolute = os.path.abspath(folder)
    if os.name == "posix" and absolute.startswith("//"):
        absolute = "/" + absolute.lstrip("/")
    return ForkResult(options.id, options.provider, absolute, options.commit)


def _matches_fork(got: object, expected: ForkResult) -> bool:
    if not isinstance(got, dict):
        return False
    return (
        got.get("id") == expected.id
        and got.get("provider") == expected.provider
        and got.get("folder") == expected.folder
        and got.get("commit") == expected.commit
    )


def _check_fork_name(value: str, max_length: int, label: str) -> None:
    if len(value) > max_length or not re.fullmatch(r"[a-z0-9-]+", value):
        raise ValueError(f"a valid {label} is required")


def _check_name(name: str) -> None:
    if not _WORKSPACE_NAME.fullmatch(name):
        raise ValueError(
            f'invalid workspace name "{name}": use lowercase letters, digits and dashes'
        )


def _agent_setup_flags(setup: AgentSetupOptions | None) -> list[str]:
    if setup is None:
        return []
    if (
        not isinstance(setup.run_id, str)
        or not setup.run_id.strip()
        or setup.run_id.strip() == "latest"
        or isinstance(setup.timeout_ms, bool)
        or not isinstance(setup.timeout_ms, int)
        or not 0 <= setup.timeout_ms <= 9223372036854
    ):
        raise ValueError(
            "an exact setup run ID and nonnegative bounded timeout are required"
        )
    flags = [f"--require-setup={setup.run_id}"]
    if setup.timeout_ms:
        flags.append(f"--setup-timeout={setup.timeout_ms}ms")
    return flags


def _check_task(workspace: str, name: str | None) -> None:
    _check_name(workspace)
    if name:
        _check_name(name)


def _task_target(workspace: str, name: str | None) -> list[str]:
    return ["--", workspace, *([name] if name else [])]


def _keep_target(
    workspace: str, name: str | None, branch: str | None, source: str | None
) -> list[str]:
    return [
        *_flag("--branch", branch),
        *_flag("--source", source),
        *_task_target(workspace, name),
    ]


def _pool_wait_args(millis: int) -> list[str]:
    if isinstance(millis, bool) or not isinstance(millis, int) or millis < 0:
        raise ValueError("wait timeout must be a nonnegative number of milliseconds")
    return ["wait", f"--timeout={millis}ms"] if millis else ["wait"]


def _pool_session(item: Mapping[str, Any]) -> PoolSession:
    return PoolSession(
        id=item["id"],
        pool=item["pool"],
        state=item["state"],
        created=_time(item["created"]),
        updated=_time(item["updated"]),
        reason=item.get("reason"),
        end_reason=item.get("end_reason"),
        ended_at=_time(item["ended_at"]) if item.get("ended_at") else None,
        exit_code=item.get("exit_code"),
    )


def _agent_review(item: object, name: str) -> AgentReview:
    invalid = "devsy: invalid review for the requested agent task"
    if not isinstance(item, dict):
        raise RuntimeError(invalid)
    state, diff, review_id = item.get("state"), item.get("diff"), item.get("id")
    if not isinstance(state, dict) or state.get("name") != name:
        raise RuntimeError(invalid)
    status = state.get("status")
    if not isinstance(status, str) or not status or not isinstance(diff, str):
        raise RuntimeError(invalid)
    if "id" in item and (not isinstance(review_id, str) or not review_id):
        raise RuntimeError(invalid)
    return AgentReview(
        state=AgentReviewState(name, status, state.get("turn"), state.get("exitCode")),
        diff=diff,
        id=review_id,
    )


def _agent_task(item: Mapping[str, Any]) -> AgentTask:
    return AgentTask(
        workspace=item["workspace"],
        name=item.get("name", ""),
        status=item.get("status", ""),
        agent=item.get("agent", ""),
        task=item.get("task", ""),
        question=item.get("question", ""),
        question_id=item.get("questionId", ""),
        options=tuple(item.get("options") or ()),
        last_output=item.get("lastOutput", ""),
        error=item.get("error", ""),
        files=item.get("files", 0),
        added=item.get("added", 0),
        removed=item.get("removed", 0),
        kept=item.get("kept", False),
        kept_branch=item.get("keptBranch", ""),
        kept_commit=item.get("keptCommit", ""),
        delivered_to=item.get("deliveredTo", ""),
        unreachable=item.get("unreachable", ""),
        turn=item.get("turn"),
        exit_code=item.get("exitCode"),
    )


def _read_wait_task(
    out: bytes, workspace: str, name: str, not_done: bool
) -> AgentTask | None:
    try:
        item = json.loads(out, parse_constant=_invalid_json_constant)
    except ValueError:
        return None
    if not isinstance(item, dict) or not _valid_wait_fields(item):
        return None
    if item.get("workspace") != workspace or item.get("name") != name:
        return None
    status = item.get("status")
    matches = status in _NON_DONE_WAIT_STATES if not_done else status == "done"
    return _agent_task(item) if matches and not item.get("unreachable") else None


def _invalid_json_constant(value: str) -> NoReturn:
    raise ValueError(f"invalid JSON constant: {value}")


def _valid_wait_fields(item: Mapping[str, object]) -> bool:
    strings = (
        "agent",
        "task",
        "question",
        "questionId",
        "lastOutput",
        "error",
        "keptBranch",
        "keptCommit",
        "deliveredTo",
        "unreachable",
    )
    options = item.get("options", [])
    return (
        all(isinstance(item.get(key, ""), str) for key in strings)
        and all(type(item.get(key, 0)) is int for key in ("files", "added", "removed"))
        and isinstance(item.get("kept", False), bool)
        and isinstance(options, list)
        and all(isinstance(option, str) for option in options)
    )


def _trust_flag(trusted: bool) -> str:
    return "--trust" if trusted else "--require-trust"


def _source_args(source: str) -> list[str]:
    if _TYPED_SOURCE.match(source):
        return [f"--source={source}"]
    return ["--", source]


def _flag(name: str, value: str | None) -> list[str]:
    return [f"{name}={value}"] if value else []


def _seconds(value: timedelta | None) -> str | None:
    return f"{int(value.total_seconds())}s" if value else None


def _duration(value: timedelta | None) -> str | None:
    if value is None or value <= timedelta(0):
        return None
    if value.microseconds:
        raise ValueError("expires_after must be a whole number of seconds")
    hours, rest = divmod(int(value.total_seconds()), 3600)
    minutes, seconds = divmod(rest, 60)
    if hours:
        return f"{hours}h{minutes}m{seconds}s"
    return f"{minutes}m{seconds}s" if minutes else f"{seconds}s"


def _quote(arg: str) -> str:
    return "'" + arg.replace("'", "'\\''") + "'"


def _shell_script(
    command: Sequence[str],
    cwd: str | None = None,
    env: Mapping[str, str] | None = None,
) -> str:
    if isinstance(command, str):
        raise TypeError("command must be a list of arguments, not a string")
    if not command:
        raise ValueError("a command is required")
    pairs = sorted((env or {}).items())
    for key, _ in pairs:
        if not _ENV_NAME.fullmatch(key):
            raise ValueError(f'invalid environment variable name "{key}"')
    return " ".join(
        [
            *([f"cd -- {_quote(cwd)} &&"] if cwd else []),
            "exec",
            *(["env"] if pairs else []),
            *(_quote(f"{key}={value}") for key, value in pairs),
            *map(_quote, command),
        ]
    )


def _time(value: str) -> datetime:
    value = re.sub(r"(\.\d{6})\d+", r"\1", value.replace("Z", "+00:00"))
    value = re.sub(r"\.(\d{1,5})(?=[+-])", lambda m: f".{m[1]:0<6}", value)
    return datetime.fromisoformat(value)


def _parse_verification(out: bytes) -> GoalVerification | None:
    try:
        parsed = json.loads(out)
        verdict = GoalVerification(
            id=parsed["id"],
            outcome=parsed["outcome"],
            matches=parsed["matches"],
            problems=parsed["problems"],
        )
    except (ValueError, KeyError, TypeError):
        return None
    valid = (
        isinstance(verdict.id, str)
        and verdict.id != ""
        and isinstance(verdict.outcome, str)
        and isinstance(verdict.matches, bool)
        and isinstance(verdict.problems, list)
        and all(isinstance(problem, str) for problem in verdict.problems)
    )
    return verdict if valid else None


def _goal_ref_result(
    outcome: Outcome, goal_id: str, require_commit: str, require_delivered: bool
) -> GoalRefVerification:
    error = outcome.error
    code = error.exit_code if isinstance(error, DevsyError) else 0
    if error and code not in (_EVIDENCE_MISMATCH, _GOAL_NOT_DELIVERED):
        raise error
    verdict = _parse_verification(outcome.stdout)
    if (
        verdict
        and verdict.id == goal_id
        and _valid_goal_ref_verdict(
            verdict, code, bool(require_commit), require_delivered
        )
    ):
        return GoalRefVerification(
            verdict.id, verdict.outcome, verdict.matches, verdict.problems, code == 0
        )
    if error:
        raise error
    raise RuntimeError(
        "devsy: local Git evidence verification returned an invalid verdict"
    )


def _valid_goal_ref_verdict(
    verdict: GoalVerification, code: int, commit_required: bool, delivery_required: bool
) -> bool:
    if not verdict.outcome or verdict.matches == bool(verdict.problems):
        return False
    if not verdict.matches:
        return code == _EVIDENCE_MISMATCH
    if verdict.outcome != "delivered" and (delivery_required or commit_required):
        return code == _GOAL_NOT_DELIVERED
    return code == 0 or (code == _GOAL_NOT_DELIVERED and commit_required)


def _candidate_provider_flags(providers: Mapping[str, str] | None) -> list[str]:
    flags = []
    for candidate, provider in sorted((providers or {}).items()):
        if not candidate.strip() or not provider.strip():
            raise ValueError(
                "candidate provider mappings require a nonempty selector and provider"
            )
        flags.append(f"--candidate-provider={candidate}={provider}")
    return flags


def _parse_comparison(out: bytes) -> Comparison | None:
    try:
        parsed = json.loads(out)
        if not parsed["name"]:
            return None
        return Comparison(
            name=parsed["name"],
            candidates=[
                Candidate(
                    id=item["id"],
                    agent=item.get("agent", ""),
                    state=item.get("state", ""),
                    tests=item.get("tests"),
                    error=item.get("error"),
                    last_output=item.get("lastOutput"),
                    branch=item.get("branch"),
                    files=item.get("files"),
                    insertions=item.get("insertions"),
                    deletions=item.get("deletions"),
                    unsaved=item.get("unsaved"),
                    provider=item.get("provider"),
                )
                for item in parsed.get("candidates") or []
            ],
            review=[
                CandidateReview(
                    id=item["id"],
                    files=[FileChange(**_change(each)) for each in item["files"] or []],
                    watch=item.get("watch") or [],
                )
                for item in parsed.get("review") or []
            ],
        )
    except (ValueError, KeyError, TypeError):
        return None


def _parse_compare_check(
    out: bytes, name: str, candidate: str, provider: str
) -> CompareCheckResult | None:
    try:
        reply = json.loads(out, parse_constant=_invalid_json_constant)
    except ValueError:
        return None
    if not isinstance(reply, dict):
        return None
    if (
        reply.get("comparison") != name
        or reply.get("candidate") != candidate
        or reply.get("provider") != provider
    ):
        return None
    tree, passed = reply.get("tree"), reply.get("passed")
    if (
        isinstance(tree, str)
        and _CHECK_TREE.fullmatch(tree)
        and isinstance(passed, bool)
    ):
        return CompareCheckResult(name, candidate, tree, provider, passed)
    return None


def _parse_matrix(
    out: bytes, identity: tuple[str, str, str], providers: tuple[str, ...]
) -> CompareMatrixResult | None:
    try:
        reply = json.loads(out, parse_constant=_invalid_json_constant)
        if (reply["comparison"], reply["candidate"], reply["tree"]) != identity:
            return None
        passed, targets = reply["passed"], reply["targets"]
        if not isinstance(passed, bool) or not isinstance(targets, list):
            return None
        result = []
        for provider, target in zip(providers, targets, strict=True):
            ran, ok = target["ran"], target["passed"]
            if type(ran) is not bool or type(ok) is not bool:
                return None
            if (
                target["provider"] != provider
                or (ok and not ran)
                or (passed and not ok)
            ):
                return None
            result.append(CompareMatrixTarget(provider, ran, ok))
        return CompareMatrixResult(*identity, passed, result)
    except (ValueError, KeyError, TypeError):
        return None


def _change(item: Mapping[str, Any]) -> dict[str, Any]:
    keys = ("path", "status", "added", "removed", "binary", "only")
    return {key: item[key] for key in keys if key in item}
