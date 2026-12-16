# WSL2: factory in a WSL2 distro

Windows reaches factory's Linux bits through a WSL2 distribution: a full
Linux userland inside a lightweight utility VM that Windows starts with
the first Linux process and stops again when the last Linux session
closes — and, after an idle stretch, regardless of open sessions. That
lifecycle is the route's defining fact: when the VM stops, the drainer
(the systemd timer or the long-running drain loop) dies with it, and the
queue silently stops processing while the Windows side looks healthy.

This page owns the route's operating facts, consolidated from the sibling
work: the environment checks `factory setup` runs on a WSL2 host (#803),
the keepalive recipe (#804), and the sandbox posture (#805). What it does
not own, it links: the one-pass bootstrap walkthrough lives in
[bootstrap.md](bootstrap.md#wsl2), and the docker route's reasoning plus
the gVisor verdict live in [queue-docker.md](queue-docker.md#wsl2). The
fuller alternative — a Hyper-V VM that survives everything short of the
host — is [windows-hyperv.md](windows-hyperv.md), for machines where
these caveats bite harder. No PowerShell here: every Windows-side step
below is typed into a prompt by a human, once.

Nothing on this page is measured on WSL2 hardware yet. Mechanics are
flagged where they are stated, never asserted as fact, and the route as
a whole shares the flag: the e2e leg (`test/e2e/wsl2.sh`) has never run —
the run record in [test/e2e/README.md](../test/e2e/README.md) keeps the
loud "unrun" state — so no claim below has machine evidence behind it.

## 1. Bootstrap

`setup-wsl2.sh` takes a fresh distro to a running factory in one pass —
[bootstrap.md](bootstrap.md#wsl2) owns the walkthrough and the script's
knobs; this page does not restate them. One command reaches it on a
distro: the installer one-liner from the
[README](../README.md#install), run under WSL2, detects the distro and
chains straight into the script from a factory checkout — cloning the
checkout first when none exists — and with no terminal reachable from
the pipe it hands the exact manual commands back instead. The chain
itself is exercised by the shell suite; like every claim on this page,
it has not yet run on WSL2 hardware.

## 2. What `factory setup` checks on this host

Three setup-relevant facts hold only on WSL2, and `factory setup` checks
for each during its pass. The probes are gated on the host actually being
WSL2 — a native Linux or macOS pass prints none of the rows — and every
finding is report-only: action-required rows with the exact fix, setup
exits 2, nothing written or mutated.

- **systemd** — the drainer's per-repo systemd user units need the
  distro to run systemd, and a WSL2 distro boots without it by default.
  Enablement is opt-in: `[boot]` with `systemd=true` in `/etc/wsl.conf`,
  then `wsl --shutdown` from Windows and a restart of the distro.
- **paths under /mnt/** — a checkout or state root the user put under
  `/mnt/` sits on a Windows drive mount that loses the 9P-performant
  I/O, the permission bits and the inotify the queue's file watching
  relies on. The fix is to move it into the distro's own filesystem.
- **clock skew** — a distro clock that drifts outside GitHub's token
  window makes token minting reject the GitHub App JWT's `iat`/`exp`.
  Resync with `hwclock -s` (root) or by restarting the distro.

## 3. Sandbox posture

- **Docker route**: docker-ce installed inside the distro, not Docker
  Desktop — the Hyper-V walkthrough's constraint, whose reasoning
  [queue-docker.md](queue-docker.md#wsl2) owns: the sandbox ladder needs
  a dockerd that accepts a `runtimes` block in `/etc/docker/daemon.json`,
  and only a daemon you control does that.
- **gVisor verdict: unproven** on the Microsoft kernel. Every measured
  gVisor claim comes from bare-Linux hosts; the verdict statement, the
  loud posture and the manual proof commands live in
  [queue-docker.md](queue-docker.md#wsl2). Enabling the `gvisor` runtime
  is for after that proof passes — until then a fresh WSL2 install sits
  in the loud unproven posture it ships with.

## 4. Keepalive: holding the VM open

The lifecycle above is manageable, and the recipe is this page's to own:
hold one Linux session open at logon, loosen the idle timeout, and let
`factory setup` verify or nag about both.

### Task Scheduler logon entry

Create a scheduled task that starts the distro with a long-running hold
at every Windows logon. From a Windows prompt (cmd), once:

```text
schtasks /create /tn "FactoryWSL2Keepalive" /sc onlogon /tr "wsl.exe -d <DISTRO> -- sleep infinity"
```

- `<DISTRO>` — the name `wsl -l -v` lists on Windows.
- The hold command is what keeps the VM alive: `wsl.exe -d <DISTRO> --`
  starts the distro and runs `sleep infinity` inside; the utility VM
  stays up while any Linux session is open, so the sleeper holds it. Any
  long-running hold works (`tail -f /dev/null` if the distro lacks GNU
  coreutils).
- The task name `FactoryWSL2Keepalive` is fixed on purpose:
  `factory setup` verifies keepalive exactly by querying that name
  read-only (below). A different task name reads as unverified forever,
  however faithfully it holds the distro.
- To start the hold now, at this logon, without waiting for the next
  one: `schtasks /run /tn "FactoryWSL2Keepalive"`.

### `.wslconfig` idle timeout

The utility VM also shuts itself down after an idle period even with
sessions open. The knob lives in the Windows user profile, in
`C:\Users\<you>\.wslconfig`:

```ini
[wsl2]
vmIdleTimeout=20000
```

Raise the value to paper over short gaps; the Task Scheduler hold is
what guarantees liveness, so treat this as a smoothing knob, not the
fix. The unit, default and the versions that honor this setting are
flagged in the verify list below rather than asserted here.

### factory setup integration

On a WSL2 host, `factory setup` adds a `keepalive` row to its report:

- **verified** — the read-only interop probe
  (`schtasks.exe /query /tn "FactoryWSL2Keepalive"`) answered that the
  task exists. The manual action is suppressed; nothing else to do.
- **missing** — interop answered, the task is not there: the remaining
  manual actions carry the exact `schtasks /create` snippet above.
- **unverifiable** — interop is off, the Windows root is not mounted, or
  the query could not be classified: the manual action is still printed
  — never silently green (the setup report is loud by design, #746).

In every not-verified case setup prints the snippet with `<DISTRO>`
replaced by the running distro's name when the host exposes
`WSL_DISTRO_NAME`, or the `<DISTRO>` placeholder when it does not.
Setup queries; it never creates tasks — Windows-side registration stays
manual.

## 5. Verify on real WSL2 hardware

This page was written on a Linux sandbox with no access to Microsoft's
docs or to a WSL2 host, so the mechanics below are flagged, not
asserted. Before trusting the recipe end to end, confirm on real WSL2
hardware:

- `/sc onlogon` — the trigger's exact semantics: every user logon, which
  session types, and whether an interactive confirmation is required.
- the hold — that a detached (task-scheduler, hidden-window)
  `wsl.exe -- sleep infinity` session keeps the utility VM up
  indefinitely, and that the task terminates cleanly if it is not.
- `vmIdleTimeout` — governing page: WSL settings docs
  (`learn.microsoft.com/en-us/windows/wsl/wsl-config`). Verify the
  unit, the default, and which WSL releases honor the setting.
- `schtasks /run` — immediate start of the task outside its logon
  trigger.
- the setup probe's classification — `schtasks.exe /query`'s output and
  exit status for a missing task name (the probe classifies exit 0 with
  the task present, any other exit as missing, and probe failure as
  unverifiable).
- the #803 mechanics as real-hardware behavior, not just report text:
  `[boot] systemd=true` + `wsl --shutdown` for systemd, the `/mnt/` 9P
  diagnosis, `hwclock -s` for the clock.

Microsoft doc pages governing these flags (listed for the reader; not
reachable from this sandbox):

- `learn.microsoft.com/en-us/windows/wsl/wsl-config` — `.wslconfig`,
  including the `vmIdleTimeout` setting.
- `learn.microsoft.com/en-us/windows/wsl/basic-commands` — `wsl.exe`
  flags, `wsl -l -v`, `wsl --shutdown`.
- `learn.microsoft.com/windows-server/administration/windows-commands/schtasks`
  — `/create`, `/run`, `/query` and trigger flags.

The interop probe's own behavior (exit codes, stderr wording) is part
of that verify list: if real hardware classifies a missing task
differently than the probe assumes, the probe must learn it there — not
in the docs first.
