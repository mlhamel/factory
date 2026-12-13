# opencode web UI over Tailscale

The factory's control plane is the web UI opencode ships itself: the same
server that powers the TUI, run on the always-on PC and reached from the
laptop over Tailscale. No new agent, no container — one `opencode serve`
process under systemd.

## Install (on the PC)

```bash
opencode/web.sh install
```

That installs the systemd user unit (`opencode-web.service`), generates a
server password when there is none yet (one line in
`~/.config/factory/opencode-web.env`, mode 600 — printed once, save it),
and starts the service. The server binds the PC's Tailscale IPv4 on port 4096.

If the PC's user services do not survive logout, the installer says so:
run the `sudo loginctl enable-linger` line it prints.

`make sync` keeps the service aligned with the rest of the factory: it
restarts the web UI after an opencode upgrade (the running server keeps
the binary it started with), refreshes the unit from the repo template
when it drifts, and starts the service when it is down. If the unit is
not installed, sync skips it — it never installs the service on its own.

## Use (from the laptop)

Open the URL the installer prints — `http://<tailscale-ip>:4096` — and
sign in with the server password. The session lasts 30 days. The TUI
connects to the same server:

```bash
OPENCODE_PASSWORD=<password> opencode --server http://<tailscale-ip>:4096
```

Check the service any time with `opencode/web.sh status`, or `./status.sh` for
the whole board (the `opencode web` row). Run it in the foreground instead
with `opencode/web.sh run`; remove it with `opencode/web.sh uninstall` (the
password file is kept).

## Password

The password lives only in `~/.config/factory/opencode-web.env` — never
in the repo. To rotate it, edit that file and restart:

```bash
systemctl --user restart opencode-web.service
```

Changing the password signs every session out. With no password file and
no `OPENCODE_PASSWORD` in the environment, the server generates a new
password on every start and prints it to its log — run
`opencode/web.sh install` once instead.

## Security

The UI is plain HTTP, password-protected. It must only ever listen on
the tailnet: `web.sh` binds the Tailscale IPv4 (or `127.0.0.1` when there
is no tailscale at all, local-only). Never bind it to `0.0.0.0` on a
machine with a public interface, and never expose port 4096 beyond the
tailnet.

Do not run the managed background service (`opencode service start`,
port 49374) alongside the unit: one server per machine, or sessions and
passwords diverge. The unit is the server; the TUI, the web UI and the
desktop app all connect to it and share its sessions.

## Troubleshooting

- `opencode/web.sh status` shows the unit state and the HTTP probe. A unit
  `active` that does not answer means the server failed after start —
  read the log:
  `journalctl --user -u opencode-web.service -n 100`
- "No Tailscale IPv4" means `tailscaled` is down or not logged in; the
  unit retries on its own (`Restart=on-failure`, 5 s).
- `opencode/web.sh install` failing with `permission denied` means the scripts
  lost their executable bit in transit — run
  `bash opencode/web.sh install` instead, then `chmod +x opencode/web.sh`
  from a real clone.
- Todos in the web UI: the TUI shows a todos panel; whether the web UI
  shows the same list is unconfirmed — open a session with a `todowrite`
  and look. If it does not, the fallback is the TUI over SSH + tmux,
  which always shows them.
