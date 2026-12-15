# WSL2: keeping the drain alive

WSL2 runs factory in a lightweight utility VM that Windows starts with the
first Linux process and stops again when the last Linux session closes —
and, after an idle stretch, regardless of open sessions. When the VM stops,
the drainer (the systemd timer or the long-running drain loop) dies with it:
the queue silently stops processing while the Windows side looks healthy.
This page is the keepalive recipe: hold one Linux session open at logon,
loosen the idle timeout, and let `factory setup` verify or nag about both.

`docs/windows-hyperv.md` covers the fuller alternative — a Hyper-V VM that
survives everything short of the host — for machines where these caveats
bite harder. No PowerShell here: every Windows-side step below is typed
into a prompt by a human, once.

## 1. Task Scheduler logon entry

Create a scheduled task that starts the distro with a long-running hold at
every Windows logon. From a Windows prompt (cmd), once:

```text
schtasks /create /tn "FactoryWSL2Keepalive" /sc onlogon /tr "wsl.exe -d <DISTRO> -- sleep infinity"
```

- `<DISTRO>` — the name `wsl -l -v` lists on Windows.
- The hold command is what keeps the VM alive: `wsl.exe -d <DISTRO> --`
  starts the distro and runs `sleep infinity` inside; the utility VM stays
  up while any Linux session is open, so the sleeper holds it. Any
  long-running hold works (`tail -f /dev/null` if the distro lacks GNU
  coreutils).
- The task name `FactoryWSL2Keepalive` is fixed on purpose: `factory setup`
  verifies keepalive exactly by querying that name read-only (below). A
  different task name reads as unverified forever, however faithfully it
  holds the distro.
- To start the hold now, at this logon, without waiting for the next one:
  `schtasks /run /tn "FactoryWSL2Keepalive"`.

## 2. `.wslconfig` idle timeout

The utility VM also shuts itself down after an idle period even with
sessions open. The knob lives in the Windows user profile, in
`C:\Users\<you>\.wslconfig`:

```ini
[wsl2]
vmIdleTimeout=20000
```

Raise the value to paper over short gaps; the Task Scheduler hold is what
guarantees liveness, so treat this as a smoothing knob, not the fix. The
unit, default and the versions that honor this setting are flagged in the
verify list below rather than asserted here.

## factory setup integration

On a WSL2 host, `factory setup` adds a `keepalive` row to its report:

- **verified** — the read-only interop probe
  (`schtasks.exe /query /tn "FactoryWSL2Keepalive"`) answered that the
  task exists. The manual action is suppressed; nothing else to do.
- **missing** — interop answered, the task is not there: the remaining
  manual actions carry the exact `schtasks /create` snippet above.
- **unverifiable** — interop is off, the Windows root is not mounted, or
  the query could not be classified: the manual action is still printed —
  never silently green (the setup report is loud by design, #746).

In every not-verified case setup prints the snippet with `<DISTRO>`
replaced by the running distro's name when the host exposes
`WSL_DISTRO_NAME`, or the `<DISTRO>` placeholder when it does not. Setup
queries; it never creates tasks — Windows-side registration stays manual.

## Verify on real WSL2 hardware

This page was written on a Linux sandbox with no access to Microsoft's
docs or to a WSL2 host, so the mechanics below are flagged, not asserted.
Before trusting the recipe end to end, confirm on real WSL2 hardware:

- `/sc onlogon` — the trigger's exact semantics: every user logon, which
  session types, and whether an interactive confirmation is required.
- the hold — that a detached (task-scheduler, hidden-window)
  `wsl.exe -- sleep infinity` session keeps the utility VM up
  indefinitely, and that the task terminates cleanly if it is not.
- `vmIdleTimeout` — governing page: WSL settings docs
  (`learn.microsoft.com/en-us/windows/wsl/wsl-config`). Verify the unit,
  the default, and which WSL releases honor the setting.
- `schtasks /run` — immediate start of the task outside its logon
  trigger.
- the setup probe's classification — `schtasks.exe /query`'s output and
  exit status for a missing task name (the probe classifies exit 0 with
  the task present, any other exit as missing, and probe failure as
  unverifiable).

Microsoft doc pages governing these flags (listed for the reader; not
reachable from this sandbox):

- `learn.microsoft.com/en-us/windows/wsl/wsl-config` — `.wslconfig`,
  including the `vmIdleTimeout` setting.
- `learn.microsoft.com/en-us/windows/wsl/basic-commands` — `wsl.exe`
  flags, `wsl -l -v`, `wsl --shutdown`.
- `learn.microsoft.com/windows-server/administration/windows-commands/schtasks`
  — `/create`, `/run`, `/query` and trigger flags.

The interop probe's own behavior (exit codes, stderr wording) is part of
that verify list: if real hardware classifies a missing task differently
than the probe assumes, the probe must learn it there — not in the docs
first.
