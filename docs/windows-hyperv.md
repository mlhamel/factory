# Running factory on Windows (Hyper-V VM)

factory is Linux software: systemd user units, slot flocks, worktrees, and
agent sessions sandboxed under gVisor (`runsc` is Linux-only). There is no
native Windows port, and Docker Desktop cannot host the sandbox — its engine
lives in a VM Docker Desktop manages, and adding a custom OCI runtime such as
`runsc` to it is not a supported path.

The supported way to run factory on a Windows machine is a Linux VM under
Hyper-V, started automatically with Windows, running headless. This walkthrough
goes from a bare Windows install to a factory that survives reboots of both the
VM and the host. Budget 1 to 1.5 hours, much of it downloads.

## 0. Before you start

- **Windows edition**: Hyper-V requires Windows 10/11 **Pro, Enterprise, or
  Education**. Home editions do not have it — upgrade to Pro or pick another
  route (WSL2 — whose keepalive recipe and environment facts live in
  [wsl2.md](wsl2.md)). Check under Settings → System → About.
- **Resources**: session containers are capped at 4 CPU / 8 GB by default and
  `maxParallel` is 2–3. Give the VM **8 vCPUs, 16 GB of RAM minimum (32 GB is
  comfortable), and 100 GB of disk** (session images ~1 GB, worktrees, logs).
- **Virtualization** must be enabled in the BIOS/UEFI (Intel VT-x / AMD-V). It
  almost always is by default.

## 1. Enable Hyper-V

In an elevated PowerShell:

```powershell
Enable-WindowsOptionalFeature -Online -FeatureName Microsoft-Hyper-V -All
```

Restart Windows when prompted.

## 2. Create the VM

In Hyper-V Manager → New → Virtual Machine:

- **Generation 2** (UEFI).
- Memory: 16–32 GB, **dynamic memory off** — a build machine does not like its
  RAM taken away mid-session.
- Processors: 8 vCPUs (VM settings → Processor).
- Disk: 100 GB dynamically expanding VHDX.
- Network: create an **external virtual switch** (Virtual Switch Manager →
  External → your network adapter) and attach the VM to it. The VM gets its own
  LAN address, stable with a DHCP reservation on the router. The Default Switch
  (NAT) works too, but its address changes and inbound access is painful.
- **Automatic checkpoints: off** (VM settings → Checkpoints). On a server they
  cause clock jumps and disk merges at the worst moments.

Autostart settings — what makes the VM simply always there:

- VM settings → **Automatic Start Action**: "Always start this virtual machine
  automatically", with a 30–60 s delay so the host network settles first.
- VM settings → **Automatic Stop Action**: "Shut down the guest operating
  system" (a clean shutdown, not a power cut).

## 3. Install Linux

Debian 13 or Ubuntu Server 24.04 LTS, minimal install:

- One user (yours), **OpenSSH server selected**.
- No graphical environment.
- After first boot, update and note the address (`ip a`), then continue over
  SSH from Windows:

```bash
sudo apt update && sudo apt full-upgrade
ssh <user>@<vm-address>
```

Optional but handy: install **Tailscale** in the VM, so you can reach it by
name from anywhere instead of depending on the LAN address.

## 4. Base tooling

```bash
sudo apt install -y git make python3 curl build-essential
```

- **Go**: factory's `go.mod` requires the toolchain pinned in `versions.env`.
  The Go in the Debian/Ubuntu repositories is often too old — install from
  go.dev if `go version` is behind.
- **opencode**: at the version pinned in `versions.env`; follow the repo
  README for the pinned-tooling procedure.

## 5. Docker Engine

Install **Docker Engine** from Docker's official repository (not the `snap`
package; there is no Docker Desktop inside the VM — that is the point):

```bash
# follow https://docs.docker.com/engine/install/ for your distro, then:
sudo usermod -aG docker $USER
# log out and back in over SSH so the group takes effect
docker run --rm hello-world
```

## 6. gVisor (runsc)

The manual, root-level step — the same one as on a bare Linux host:

1. Install `runsc` and `containerd-shim-runsc-v1` at the version pinned in
   `docs/queue-docker.md`.
2. Register the runtime in `/etc/docker/daemon.json`:

   ```json
   {
     "runtimes": {
       "runsc": {
         "path": "/usr/local/bin/runsc"
       }
     }
   }
   ```

3. Restart Docker and verify:

   ```bash
   sudo systemctl restart docker
   docker info | grep -A2 Runtimes            # runsc must be listed
   docker run --rm --runtime=runsc uname -r   # must end in -gvisor
   ```

If `docker run` fails with "unknown or invalid runtime name: runsc", the
registration did not take — re-check `daemon.json` and the binary path before
going any further. No nested virtualization is required: runsc intercepts
syscalls in userspace and does not need KVM.

## 7. factory

```bash
mkdir -p ~/src/github.com/mlhamel
cd ~/src/github.com/mlhamel
git clone https://github.com/mlhamel/factory.git
cd factory
```

- **GitHub App key**: copy `github-app.pem` from your current machine with
  `scp`, directly, with no intermediary:

```bash
mkdir -p ~/.config/openhands
scp <your-machine>:~/.config/openhands/github-app.pem ~/.config/openhands/
chmod 600 ~/.config/openhands/github-app.pem
```

- **opencode config**: carry over the one from your current machine (pinned
  cloud model, Ollama Cloud subscription).
- **Session images**:

```bash
make docker-build
```

- **Install** (gVisor becomes the default with #699; until then, say it
  explicitly):

```bash
make install SANDBOX=gvisor
```

## 8. The easy step to forget: lingering

The units are systemd **user** units. Without an open session they do not run
— unless lingering is enabled. On a headless VM this is mandatory:

```bash
sudo loginctl enable-linger $USER
```

Without it, the 5-minute timer and the responder stop the moment you close
your SSH session. This is the number-one trap of this installation.

## 9. Bring-up and verification

```bash
factory setup            # in the target repo, if not already done
factory status           # timer active, next pass shown
```

Then the end-to-end test:

1. Label a trivial issue `agent-ready` in the target repo.
2. Wait for the tick (≤ 5 minutes) or run `factory run`.
3. Confirm the session runs under gVisor and the egress fence holds (a request
   outside the allow-list, e.g. `example.com`, must be refused).
4. Confirm the PR opens with `Closes #N`.

## 10. Resilience test (do not skip)

1. Restart the VM: the timer must come back on its own, with no login.
2. Restart Windows: the VM must start automatically, and factory with it.
3. `factory status` after each restart.

If both pass, the installation is done for good.

## Known traps

- **Windows Home**: no Hyper-V (see step 0).
- **Windows Update** restarting the host overnight: fine with autostart in
  place, but an agent session in flight dies with the VM. The stale-claim
  reaper (#537) recovers the slot and the issue goes around again.
- **Clock**: a paused or restored VM can drift. Keep the distro's NTP sync on
  (`timedatectl` should report synchronization active).
- **Disk**: images, worktrees, and logs grow. Start at 100 GB;
  `factory clean` exists for housekeeping.
- **Dynamic memory**: keep it off, or Windows reclaims RAM during a build and
  sessions get killed.
- **WSL2 instead of a VM**: systemd is supported inside WSL2 and Docker Engine
  can run there, but the distro stops when nothing holds it awake, while the
  5-minute timer and the responder need an always-on host. Keeping it alive is
  exactly the kind of magic this setup avoids; the Hyper-V VM is the
  predictable route.
