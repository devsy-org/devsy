from __future__ import annotations

import json
from dataclasses import dataclass
from typing import Literal, TypeGuard

StartupSource = Literal["compose", "dockerfile", "image", "unspecified"]
StartupLocation = Literal["host", "container"]


@dataclass(frozen=True)
class StartupHostRequirements:
    cpus: int | None
    memory: str | None
    storage: str | None
    gpu: str | None


@dataclass(frozen=True)
class StartupPlanStep:
    name: str
    location: StartupLocation
    declared: bool
    before_connection: bool


@dataclass(frozen=True)
class StartupPlan:
    source: StartupSource
    host_requirements: StartupHostRequirements
    privileged: bool
    capabilities: list[str]
    mount_kinds: list[str]
    lifecycle: list[StartupPlanStep]
    wait_for: str
    other_access_declared: bool


_PHASES = (
    "initializeCommand",
    "onCreateCommand",
    "updateContentCommand",
    "postCreateCommand",
    "postStartCommand",
    "postAttachCommand",
)
_INVALID_PLAN = "devsy: invalid workspace startup plan"


def startup_plan_args(folder: str, config: str | None) -> list[str]:
    if not isinstance(folder, str) or not folder.strip():
        raise ValueError("a workspace folder is required")
    args = ["config", "plan", f"--workspace-folder={folder}"]
    if config:
        args.append(f"--config={config}")
    return args


def parse_startup_plan(out: bytes) -> StartupPlan:
    try:
        fields = _fields(json.loads(out))
    except (ValueError, RecursionError):
        raise ValueError(_INVALID_PLAN) from None
    source = fields.get("source")
    wait_for = fields.get("waitFor")
    if (
        not _is_source(source)
        or not isinstance(wait_for, str)
        or wait_for not in _PHASES
    ):
        raise ValueError(_INVALID_PLAN)
    return StartupPlan(
        source=source,
        host_requirements=_host(_fields(fields.get("hostRequirements"))),
        privileged=_bool(fields.get("privileged")),
        capabilities=_strings(fields.get("capabilities")),
        mount_kinds=_strings(fields.get("mountKinds")),
        lifecycle=_steps(fields.get("lifecycle"), _PHASES.index(wait_for)),
        wait_for=wait_for,
        other_access_declared=_bool(fields.get("otherAccessDeclared")),
    )


def _is_source(value: object) -> TypeGuard[StartupSource]:
    return value in ("compose", "dockerfile", "image", "unspecified")


def _fields(value: object) -> dict[str, object]:
    if not isinstance(value, dict):
        raise ValueError(_INVALID_PLAN)
    return value


def _host(fields: dict[str, object]) -> StartupHostRequirements:
    cpus = fields.get("cpus")
    if "cpus" in fields and (type(cpus) is not int or abs(cpus) >= 2**53):
        raise ValueError(_INVALID_PLAN)
    return StartupHostRequirements(
        cpus if isinstance(cpus, int) else None,
        _optional_string(fields, "memory"),
        _optional_string(fields, "storage"),
        _optional_string(fields, "gpu"),
    )


def _optional_string(fields: dict[str, object], key: str) -> str | None:
    if key not in fields:
        return None
    value = fields[key]
    if not isinstance(value, str):
        raise ValueError(_INVALID_PLAN)
    return value


def _strings(value: object) -> list[str]:
    if not isinstance(value, list) or not all(isinstance(item, str) for item in value):
        raise ValueError(_INVALID_PLAN)
    return value


def _bool(value: object) -> bool:
    if not isinstance(value, bool):
        raise ValueError(_INVALID_PLAN)
    return value


def _steps(value: object, boundary: int) -> list[StartupPlanStep]:
    if not isinstance(value, list) or len(value) != len(_PHASES):
        raise ValueError(_INVALID_PLAN)
    return [_step(_fields(step), index, boundary) for index, step in enumerate(value)]


def _step(fields: dict[str, object], index: int, boundary: int) -> StartupPlanStep:
    name = _PHASES[index]
    location: StartupLocation = "host" if index == 0 else "container"
    before = _bool(fields.get("beforeConnection"))
    if (
        fields.get("name") != name
        or fields.get("location") != location
        or before != (index <= boundary)
    ):
        raise ValueError(_INVALID_PLAN)
    return StartupPlanStep(name, location, _bool(fields.get("declared")), before)
