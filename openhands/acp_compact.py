"""Delegate manual condensation for ACP agents to opencode's HTTP API.

The canvas compact action reaches agent-server's ``EventService.condense``,
which requires an OpenHands SDK condenser. ACP agents (opencode) have none
and condense fails with ``CondensationUnavailable`` (HTTP 409). Installing
this module patches ``EventService.condense`` so ACP agents delegate to
opencode's own compaction over its embedded HTTP server:
``POST /api/session/{sessionID}/compact``, then polls the message list until
the queued compaction completes, fails, or exceeds the wait window (the
compaction keeps running inside opencode either way). Completion, failure
and timeout are all reported: failure and timeout surface through the
existing 409 path so the canvas shows what happened.

The module is imported at agent-server and automation startup via the
appended ``import acp_compact`` in ``canvas_ui_tool`` (see the Dockerfile).
Import must never raise outside the agent-server context, so installation is
guarded and idempotent.
"""

from __future__ import annotations

import asyncio
import base64
import json
import logging
import os
import re
import time
import urllib.error
import urllib.parse
import urllib.request

_LOG = logging.getLogger(__name__)

_HTTP_TIMEOUT_S = 10.0
_POLL_INTERVAL_S = 2.0
_COMPACTION_TIMEOUT_S = 90.0

_SESSION_ID_RE = re.compile(r"[A-Za-z0-9_-]+")


class OpenCodeUnavailable(Exception):
    """opencode's HTTP server cannot be reached or rejected the request."""


class CompactionFailed(Exception):
    """opencode reported the queued compaction as failed."""


class CompactionTimeout(Exception):
    """The queued compaction was not observed to finish within the window."""


def _read_bytes(path: str) -> bytes | None:
    try:
        with open(path, "rb") as f:
            return f.read()
    except OSError:
        return None


def _cmdline_args(pid: int) -> list[str]:
    raw = _read_bytes(f"/proc/{pid}/cmdline")
    if raw is None:
        return []
    return [a.decode("utf-8", "replace") for a in raw.split(b"\0") if a]


def _environ(pid: int) -> dict[str, str]:
    raw = _read_bytes(f"/proc/{pid}/environ")
    if raw is None:
        return {}
    env = {}
    for item in raw.split(b"\0"):
        if b"=" in item:
            key, _, value = item.partition(b"=")
            env[key.decode("utf-8", "replace")] = value.decode("utf-8", "replace")
    return env


def _socket_inodes(pid: int) -> set[str]:
    fd_dir = f"/proc/{pid}/fd"
    try:
        names = os.listdir(fd_dir)
    except OSError:
        return set()
    inodes = set()
    for name in names:
        try:
            target = os.readlink(os.path.join(fd_dir, name))
        except OSError:
            continue
        if target.startswith("socket:[") and target.endswith("]"):
            inodes.add(target[len("socket:[") : -1])
    return inodes


def _listen_inode_ports() -> dict[str, int]:
    ports: dict[str, int] = {}
    for path in ("/proc/net/tcp", "/proc/net/tcp6"):
        try:
            with open(path, encoding="ascii") as f:
                lines = f.read().splitlines()[1:]
        except OSError:
            continue
        for line in lines:
            fields = line.split()
            if len(fields) < 10 or fields[3] != "0A":
                continue
            try:
                port = int(fields[1].rsplit(":", 1)[1], 16)
                ports[fields[9]] = port
            except ValueError:
                continue
    return ports


def find_opencode_serve() -> tuple[int, str]:
    """Return the (port, password) of the running opencode serve process."""
    for entry in os.listdir("/proc"):
        if not entry.isdigit():
            continue
        pid = int(entry)
        args = _cmdline_args(pid)
        if not args or os.path.basename(args[0]) != "opencode" or "serve" not in args[1:]:
            continue
        password = _environ(pid).get("OPENCODE_PASSWORD")
        if not password:
            continue
        listen_ports = _listen_inode_ports()
        ports = {listen_ports[i] for i in _socket_inodes(pid) if i in listen_ports}
        if not ports:
            continue
        port = min(ports)
        _LOG.info("acp_compact: opencode serve discovered on port %d (pid %d)", port, pid)
        return port, password
    raise OpenCodeUnavailable("opencode serve process not found in /proc")


def _request(
    port: int,
    password: str,
    method: str,
    path: str,
    body: dict | None,
    timeout_s: float,
) -> dict:
    token = base64.b64encode(f"opencode:{password}".encode()).decode("ascii")
    headers = {"Authorization": f"Basic {token}"}
    data = None
    if body is not None:
        data = json.dumps(body).encode()
        headers["Content-Type"] = "application/json"
    req = urllib.request.Request(
        f"http://127.0.0.1:{port}{path}", data=data, headers=headers, method=method
    )
    try:
        with urllib.request.urlopen(req, timeout=timeout_s) as resp:
            payload = resp.read()
            return json.loads(payload) if payload else {}
    except urllib.error.HTTPError as exc:
        detail = exc.read().decode("utf-8", "replace")[:500]
        raise OpenCodeUnavailable(
            f"opencode HTTP {exc.code} on {method} {path}: {detail}"
        ) from exc
    except (urllib.error.URLError, OSError, TimeoutError) as exc:
        raise OpenCodeUnavailable(
            f"opencode request {method} {path} failed: {exc}"
        ) from exc


def _messages(body: dict) -> list[dict]:
    data = body.get("data") if isinstance(body, dict) else body
    return [m for m in data if isinstance(m, dict)] if isinstance(data, list) else []


def _created(message: dict) -> float:
    return (message.get("time") or {}).get("created") or 0


def _find_manual_compaction(
    messages: list[dict], expected_id: str | None, known_ids: set
) -> dict | None:
    """Find the compaction message this call produced.

    ``expected_id`` is echoed by the compact endpoint's response and pins the
    exact message; without it, fall back to the newest manual compaction that
    did not exist before the request was sent.
    """
    candidates = [
        m
        for m in messages
        if m.get("type") == "compaction" and m.get("reason") == "manual"
    ]
    if expected_id:
        candidates = [m for m in candidates if m.get("id") == expected_id]
    else:
        candidates = [m for m in candidates if m.get("id") not in known_ids]
    return max(candidates, key=_created, default=None)


def _describe_error(error) -> str:
    if isinstance(error, dict):
        return error.get("message") or error.get("name") or json.dumps(error)[:200]
    return str(error)[:200]


def condense_session(session_id: str, *, timeout_s: float = _COMPACTION_TIMEOUT_S) -> None:
    """Queue compaction for an opencode session and wait for its outcome.

    Raises :class:`CompactionFailed` when opencode reports the compaction
    failed, :class:`CompactionTimeout` when completion is not observed within
    ``timeout_s`` (the compaction keeps running inside opencode), and
    :class:`OpenCodeUnavailable` when the request cannot be made. Returns
    silently once completion is observed.
    """
    if not _SESSION_ID_RE.fullmatch(session_id or ""):
        raise OpenCodeUnavailable(f"invalid opencode session id: {session_id!r}")
    sid = urllib.parse.quote(session_id, safe="")
    port, password = find_opencode_serve()
    messages_path = f"/api/session/{sid}/message"
    known_ids = {
        m.get("id")
        for m in _messages(
            _request(port, password, "GET", messages_path, None, _HTTP_TIMEOUT_S)
        )
    }
    queued = _request(
        port, password, "POST", f"/api/session/{sid}/compact", {}, _HTTP_TIMEOUT_S
    )
    queued_data = queued.get("data") if isinstance(queued, dict) else None
    expected_id = queued_data.get("id") if isinstance(queued_data, dict) else None
    _LOG.info(
        "acp_compact: compaction queued for opencode session %s (message %s)",
        session_id,
        expected_id,
    )
    deadline = time.monotonic() + timeout_s
    while True:
        try:
            latest = _find_manual_compaction(
                _messages(
                    _request(
                        port, password, "GET", messages_path, None, _HTTP_TIMEOUT_S
                    )
                ),
                expected_id,
                known_ids,
            )
            if latest is not None and latest.get("status") == "completed":
                model = (latest.get("model") or {}).get("id")
                _LOG.info(
                    "acp_compact: session %s compaction completed (model=%s)",
                    session_id,
                    model,
                )
                return
            if latest is not None and latest.get("status") == "failed":
                raise CompactionFailed(
                    "opencode compaction failed: " + _describe_error(latest.get("error"))
                )
        except (CompactionFailed, OpenCodeUnavailable):
            raise
        except (OSError, ValueError, KeyError) as exc:
            _LOG.warning("acp_compact: compaction poll error: %s", exc)
        if time.monotonic() >= deadline:
            raise CompactionTimeout(
                f"compaction of opencode session {session_id} not observed within "
                f"{timeout_s:.0f}s; compaction may still be running inside opencode"
            )
        time.sleep(_POLL_INTERVAL_S)


def _is_acp_agent(agent) -> bool:
    if agent is None:
        return False
    try:
        from openhands.sdk.agent.acp_agent import ACPAgent

        if isinstance(agent, ACPAgent):
            return True
    except Exception:
        pass
    cls = type(agent)
    return cls.__name__ == "ACPAgent" and cls.__module__.endswith(".acp_agent")


def _acp_session_id(conversation) -> str | None:
    agent = getattr(conversation, "agent", None)
    session_id = getattr(agent, "_session_id", None)
    if session_id:
        return session_id
    agent_state = getattr(getattr(conversation, "state", None), "agent_state", None)
    if isinstance(agent_state, dict):
        return agent_state.get("acp_session_id")
    return None


def patch_event_service() -> bool:
    """Monkey-patch ``EventService.condense`` to delegate ACP agents."""
    try:
        from openhands.agent_server.event_service import EventService
        from openhands.agent_server.exceptions import CondensationUnavailable
    except Exception as exc:
        _LOG.warning("acp_compact: EventService unavailable (%s); not patched", exc)
        return False
    if getattr(EventService.condense, "_acp_compact_delegates", False):
        return True
    original = EventService.condense

    async def condense(self) -> None:
        conversation = getattr(self, "_conversation", None)
        if conversation is None or not _is_acp_agent(conversation.agent):
            return await original(self)
        session_id = _acp_session_id(conversation)
        if not session_id:
            raise CondensationUnavailable(
                "Cannot condense conversation: ACP agent has no opencode session"
            )
        try:
            await asyncio.to_thread(condense_session, session_id)
        except (CompactionFailed, OpenCodeUnavailable, CompactionTimeout) as exc:
            _LOG.error("acp_compact: condense failed for session %s: %s", session_id, exc)
            raise CondensationUnavailable(f"Cannot condense conversation: {exc}") from exc

    condense._acp_compact_delegates = True
    EventService.condense = condense
    _LOG.info(
        "acp_compact: EventService.condense delegates ACP agents to the opencode HTTP API"
    )
    return True


def install() -> bool:
    """Install the patch; safe and idempotent from any import context."""
    try:
        return patch_event_service()
    except Exception:
        _LOG.exception("acp_compact: install failed")
        return False


install()
