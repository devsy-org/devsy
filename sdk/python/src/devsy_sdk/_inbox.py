from __future__ import annotations

import json
from collections.abc import Mapping
from dataclasses import dataclass
from typing import Literal, TypeGuard, cast

AgentInboxGroup = Literal["waiting", "review", "working"]


@dataclass(frozen=True)
class AgentInboxItem:
    group: AgentInboxGroup
    workspace: str
    name: str
    status: str
    task: str
    turn: int
    files: int
    added: int
    removed: int
    agent: str | None = None
    question: str | None = None
    question_id: str | None = None
    options: list[str] | None = None
    error: str | None = None


@dataclass(frozen=True)
class AgentInboxResult:
    items: list[AgentInboxItem]
    unreachable: list[str]


def inbox_args(workspace: str | None, group: AgentInboxGroup | None) -> list[str]:
    args = ["inbox"]
    if group is not None:
        args.append(f"--group={group}")
    if workspace is not None:
        args.extend(("--", workspace))
    return args


_INVALID_INBOX = "devsy: invalid agent inbox result"


def parse_agent_inbox(out: bytes) -> AgentInboxResult:
    try:
        payload: object = json.loads(out)
    except ValueError as error:
        raise ValueError(_INVALID_INBOX) from error
    if not isinstance(payload, dict):
        raise ValueError(_INVALID_INBOX)
    items, unreachable = payload.get("items"), payload.get("unreachable")
    if not isinstance(items, list) or not _is_string_list(unreachable):
        raise ValueError(_INVALID_INBOX)
    return AgentInboxResult([_read_item(item) for item in items], unreachable)


def _read_item(value: object) -> AgentInboxItem:
    if not isinstance(value, dict):
        raise ValueError(_INVALID_INBOX)
    group = value.get("group")
    if group not in ("waiting", "review", "working"):
        raise ValueError(_INVALID_INBOX)
    options = value.get("options")
    if "options" in value and not _is_string_list(options):
        raise ValueError(_INVALID_INBOX)
    return AgentInboxItem(
        group=cast(AgentInboxGroup, group),
        workspace=_string(value.get("workspace")),
        name=_string(value.get("name")),
        status=_string(value.get("status")),
        task=_string(value.get("task")),
        turn=_integer(value.get("turn")),
        files=_integer(value.get("files")),
        added=_integer(value.get("added")),
        removed=_integer(value.get("removed")),
        agent=_optional_string(value, "agent"),
        question=_optional_string(value, "question"),
        question_id=_optional_string(value, "questionId"),
        options=options,
        error=_optional_string(value, "error"),
    )


def _string(value: object) -> str:
    if not isinstance(value, str):
        raise ValueError(_INVALID_INBOX)
    return value


def _optional_string(fields: Mapping[str, object], key: str) -> str | None:
    return _string(fields[key]) if key in fields else None


def _integer(value: object) -> int:
    if type(value) is not int:
        raise ValueError(_INVALID_INBOX)
    return value


def _is_string_list(value: object) -> TypeGuard[list[str]]:
    return isinstance(value, list) and all(isinstance(item, str) for item in value)
