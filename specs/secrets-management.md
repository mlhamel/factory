---
type: Spec
title: Secrets management — 1Password vs sops vs age (evaluation)
description: Evaluate 1Password, sops and age on cost, autonomous-agent fit, safety and gitops fit; adopt sops with an age backend for repo-borne secrets, keep GitHub Actions secrets for CI-only credentials, and design (not implement) the pre-commit secret scan (Betterleaks / TruffleHog) plus the free GitHub push protection.
tags:
  - secrets
  - security
  - gitops
  - sops
  - age
  - 1password
  - evaluation
timestamp: 2026-11-30T18:16:39-05:00
generated:
  at: 2026-11-30T18:16:39-05:00
  by: agent:queue-drainer
status: draft
sources:
  - id: issue-70
    resource: "https://github.com/mlhamel/factory/issues/70"
    title: "Issue #70 — Evaluate secrets management (1Password / sops / age)"
    last_modified: 2026-11-30T18:00:00-05:00
  - id: spec-github-app
    resource: openhands-github-app.md
    title: "OpenHands — GitHub App for push + PR with secrets management (host-file custody pattern)"
    last_modified: 2026-11-30T18:00:00-05:00
  - id: web-sops
    resource: "https://github.com/getsops/sops"
    title: sops — getsops (v3.13.3, 2026-07-23)
    last_modified: 2026-11-30T18:00:00-05:00
  - id: web-age
    resource: "https://github.com/FiloSottile/age"
    title: age — FiloSottile (v1.3.2, 2026-08; post-quantum since v1.3.0)
    last_modified: 2026-11-30T18:00:00-05:00
  - id: web-1password-pricing
    resource: "https://1password.com/business/pricing"
    title: "1Password Business pricing (Business $8.99/user/mo billed yearly ≈ $107.88/yr; Teams Starter Pack $299.40/yr flat)"
    last_modified: 2026-11-30T19:45:00-05:00
  - id: web-betterleaks
    resource: "https://github.com/betterleaks/betterleaks/releases"
    title: Betterleaks — gitleaks successor (latest stable v1.10.1, 2026-11-12)
    last_modified: 2026-11-30T19:45:00-05:00
  - id: web-github-secret-scanning
    resource: "https://docs.github.com/en/code-security/concepts/secret-security/secret-scanning"
    title: GitHub secret scanning — free on public repositories
    last_modified: 2026-11-30T18:00:00-05:00
---

# Spec: Secrets management — 1Password vs sops vs age (evaluation)

Answers issue #70. The task was an evaluation and a spec, not an
implementation: pick the tool that is cheapest, best for an autonomous
agent working with humans, safest, and gitops-able, then design the
adoption. Implementation stays out of scope (the pre-commit secret scan
is part of the design below; building it is a separate item in
`TODOs.md`).

## Context

- The repo is public; CI runs on GitHub Actions. CI-only credentials
  (`ROLLUP_TOKEN`-style workflow tokens, the `OLLAMA_API_KEY`) already
  live as GitHub Actions secrets — that is fine and unchanged by this
  spec.
- Long-lived non-CI credentials use the host-file pattern established in
  [the GitHub App spec](openhands-github-app.md): the app's private key
  is a file on the host, mode `600`, mounted read-only, never in git.
- The [2026-10-01 audit](https://github.com/mlhamel/factory/issues/70)
  found no committed secrets. The gap is structural, not current:
  nothing scans before a push, and there is no documented place for the
  _next_ repo-borne credential beyond the one App key.
- Consumers of secrets here are (a) the human, (b) autonomous agents
  driven by the queue drainer running headless in CI and on the PC.
  Any solution must work without a human session, without a desktop
  app, and without pasting values into logs.

## The three candidates (state as of 2026-11-30)

### 1Password — SaaS password manager + secrets automation

- Commercial, closed-source clients, zero-knowledge E2E model, mature
  vendor security posture (SOC 2 / ISO certs, public security docs).
- Pricing rose in 2026 (new-customer effect from 2026-06-30): Business
  is `$8.99/user/month` billed annual (list `$7.99` before), with a
  1-seat minimum — roughly `$110/year` for one seat. Teams Starter
  Pack is flat ~`$299/year` (10-user minimum, `$2.49/user/month`
  billed annual). Cheaper personal tiers exist but do not carry the
  automation features.
- The automation story is first-class in 2026 ("1Password for Agents",
  an MCP server, [Environments](https://www.1password.dev/environments)
  that inject secret values as runtime environment variables), but the
  non-interactive engine — [service
  accounts](https://www.1password.dev/service-accounts) — still hands
  you a long-lived bearer token to store on every host that needs
  headless access. No plan requirement is documented on the
  service-accounts pages as of 2026-11; budget a Business-tier seat —
  `$8.99/user/month` billed yearly (≈`$107.88`) — for an autonomous
  setup and confirm entitlements at purchase time. The Credential
  Broker that removes the token entirely via OIDC identity is still
  public preview and limited to GitHub Actions-style workflows.
- Git interaction: git holds no secrets and no ciphertext — only
  references. Cleaner hygiene, but the PR-review loop cannot audit
  secret changes, and gitops tools need 1Password connectors.

### sops — encrypts files so ciphertext is committed to git

- Free, open source (MPL-2.0, Go), maintained by the independent
  [getsops](https://github.com/getsops/sops) organization; recent
  cadence: 3.13.0 (2026-05-08), 3.13.2 (2026-06-30), 3.13.3
  (2026-07-23).
- Encrypts structured files (YAML, JSON, .env, INI, binary) so the
  encrypted file is a normal git blob: still valid YAML, keys visible,
  values ciphertext. Per-repo `.sops.yaml` decides who can decrypt and
  which file patterns use which key; supports key groups with Shamir
  secret splitting (threshold custody across several identities) and
  `sops updatekeys` re-encryption as a tidy PR.
- Works with age as the primary encryption key type (plus KMS, Vault,
  GPG for those who already run them). `sops exec-env` and
  `sops exec-file` hand decrypted values to a process via a temp
  environment/file — the headless-agent path — with no plaintext left
  behind.
- Gitops-native: [Flux](https://fluxcd.io) decrypts sops secrets in
  the controller (`decryption.provider: sops`), Argo CD via the KSops
  plugin. CI decrypts with an age identity stored as a repo secret.

### age — modern file-encryption tool

- Free, open source, single-purpose by
  [design](https://github.com/FiloSottile/age): encrypt a file to one
  or more recipient identities, decrypt with a matching identity file.
- Current release v1.3.2 (2026-08); v1.3.0 (2025-12) added post-quantum
  resistance (X25519 + ML-KEM hybrid), v1.1+ added the plugin system
  (YubiKey and friends) and SSH-key recipients.
- Excellent primitive, tiny attack surface. It is not a secrets
  management system: no per-repo policy, no env-injection layer, no
  editor workflow, no rotation tooling. On its own it just moves the
  "plaintext secrets" problem to "plaintext key files" with the same
  workflow gaps as today.

## Answers to the issue's questions

### 1 — The three, evaluated

| Criterion                  | 1Password                                                                                                                                                                                                           | sops                                                                                                                                            | age                                                                         |
| -------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------- |
| Cost                       | SaaS: from ~$110/yr (Business, 1 seat, automation features required for headless use)                                                                                                                               | free (open source, MPL-2.0)                                                                                                                     | free (open source)                                                          |
| Autonomous agent, headless | service-account tokens (no plan requirement documented as of 2026-11; budget/confirm a Business seat at purchase) — works, but each host holds a long-lived bearer token; SaaS is a network dependency in every run | works fully headless: age identity file + `sops exec-env` / `sops -d`; same custody model as the app's existing host-file key                   | decrypt works headless, but no runtime/env layer — each tool must be taught |
| Human workflow             | best in class (desktop app, plugins)                                                                                                                                                                                | good: `sops edit <file>` in `$EDITOR`, encrypted result committed                                                                               | raw: hand-roll every file                                                   |
| Safety (2026 view)         | strong platform security; adds a third party (SaaS) to trust and an always-usable non-interactive token per host                                                                                                    | inherits age's modern crypto; custody = age identity files on hosts (same single point as today); Shamir key groups available for split custody | smallest attack surface, post-quantum recipients since v1.3.0               |
| Git / gitops               | nothing in git; review loop blind; needs connectors                                                                                                                                                                 | ciphertext committed; encrypted files diff-able as structure; Flux / Argo CD decrypt natively; re-key via `sops updatekeys` PR                  | no repo workflow of its own                                                 |

### 2 — Cheapest

sops + age: `$0` of licensing, forever, plus a modest one-time setup
cost. 1Password starts at roughly `$110/year` (Business,
`$8.99/user/month` billed annual, 1-user minimum) and its prices just
rose again in 2026. age alone is also
`$0` but is not a complete system (see 6). Verdict: sops + age, with
1Password the paid alternative if its platform features become
worth the recurring cost.

### 3 — Best for an autonomous agent interacting with humans

1Password has the most polished vendor agent story in 2026 (MCP
server, Environments, runtime injection) — that is a real point in its
favor, for real money. For this repo the decisive comparison is
sops + age against the status quo: the agent must run unattended in CI
and on the PC, and it already holds the GitHub App key as a host file
mode 600. sops + age keeps exactly that one custody model (one
additional file, the age identity) and gives the agent
`sops exec-env -- <cmd>` to consume secrets without a human, while
humans edit with `sops edit` inside `$EDITOR` and review the encrypted
result in normal PRs. No vendor, no SaaS call in the critical path,
nothing new for the human to learn beyond one command each. Verdict:
sops + age for this repo; 1Password is the pick when human-facing
password UX and vendor-integration breadth outweigh the fee (more
humans, mobile use, shared vaults beyond this repo).

### 4 — Safest

age has the smallest attack surface and the most modern crypto
(post-quantum since v1.3.0); sops inherits exactly that. The custody
model is identical to what the repo already trusts (private key as a
host file, mode 600) so it does not add a new failure class — the age
identity file becomes the one file whose loss requires a re-key, which
`sops updatekeys` and Shamir key groups (2-of-3 across host and human
identities) are designed to absorb. 1Password is a very hard platform
to beat on operational security, but it adds a required third party to
trust plus a long-lived service-account token per host — an always-on
target identical in nature to the token problem it solves. Verdict:
sops + age (with an optional Shamir key group) is safe _enough_ for a
one-human repo with agent workloads, without introducing the SaaS
trust or the rented bearer tokens.

### 5 — Git and gitops

sops is the definition of this question. Encrypted files are
first-class git objects: `secrets/*.enc.*` ciphertext lands in
commits, PR diffs show structure with values encrypted, encryption
changes are reviewed like any other change, and re-keying is a normal
`updatekeys` commit. Downstream, Flux and Argo CD decrypt sops output
natively; in CI the age identity rides as a traditional repo secret
and decryption is one step. 1Password deliberately keeps secrets out
of git entirely — defensible hygiene, but it moves state into a system
the PR loop cannot see, and gitops integration requires vendor
connectors. age alone prescribes nothing. Verdict: sops, decisively.

### 6 — Anything else relevant found

- The highest-value control is free and one click away: GitHub
  [push protection](https://docs.github.com/en/code-security/secret-scanning/push-protection-for-repositories-and-organizations)
  blocks a push that carries a secret before it lands, and
  [secret scanning](https://docs.github.com/en/code-security/concepts/secret-security/secret-scanning)
  is included at no cost on public repositories like this one. Enable
  push protection in repo settings before any scanner work; it is
  server-side insurance covering every contributor and every agent.
- The usual pre-commit tool [gitleaks](https://github.com/gitleaks/gitleaks)
  is feature-complete (security patches only) — its README carries the
  warning notice verbatim — and its author has moved
  to [Betterleaks](https://github.com/betterleaks/betterleaks) — the
  same team, MIT, latest stable v1.10.1 (2026-11-12) with built-in
  validation that checks whether a detected secret is still active.
  [TruffleHog](https://github.com/trufflesecurity/trufflehog)
  (AGPL-3.0) also verifies detected credentials against the live
  service rather than just pattern-matching them. A scanner that
  verifies (Betterleaks or TruffleHog) is the stronger pick for a
  pre-commit/pre-push hook; the choice is deferred to the
  implementation item.
- [git-crypt](https://github.com/AGWA/git-crypt) — the historical
  encrypted-blob-in-git alternative — is effectively dormant (2013
  design, no meaningful maintenance), and access revocation requires
  rewriting repo history. Rejected.
- dotenvx-style "encrypted at rest in the repo" env files are a fun
  pattern (`dotenvx encrypt`) but add a runtime dependency all tools
  must learn; sops covers the same ground with a standard toolset.
- The [existing app-key spec](openhands-github-app.md) is already this
  system's founding document: host-file custody, mode 600, read-only
  mount. The age identity file should follow the same pattern, which
  is also what keeps the sops recommendation safe (see the Safest
  answer): no new custodian, one new file.

## Verdict

**Adopt sops with age as the encryption backend for repo-borne
secrets.** Keep GitHub Actions secrets for CI-only values, keep the
host-file pattern for the GitHub App key, enable the free GitHub push
protection, and pick the scanner (Betterleaks or TruffleHog) as the
separate pre-commit item already tracked in `TODOs.md`. 1Password is
the documented upgrade path: revisit if (a) more humans join the
project, (b) budget for Business seats is approved, or (c) a
vendor-integration requirement (shared passwords, 2FA codes, mobile)
appears. age alone is rejected as a standalone system; it is adopted
as sops's backend.

## Design (for the future implementation — out of scope today)

A future implementing agent would build roughly this, and should
re-validate against current tool versions first:

1. Tooling: install `age` and `sops` (Aptfile / Brewfile entries);
   pin nothing to a version that does not exist upstream.
2. Identity custody: one age identity per machine that holds secrets
   (human's PC, any CI runner consumes only via the repo secret), file
   under the same host-file regime (`~/.config/sops/age/keys.txt`,
   mode `600`, never in git, backed up once to the human's offline
   store).
3. Layout: `secrets/` in the repo with `*.enc.*` files; `.sops.yaml`
   at the repo root with a creation rule (default key group) and
   per-file-path rules if needed; a `.gitignore` entry for the
   decrypted twins (decrypted output belongs in process env or temp,
   per `sops exec-env`, ideally never on disk outside `$TMPDIR`).
4. Usage, headless (agent): `sops exec-env -- secrets.env -- <cmd>`
   style; no `eval $(sops -d ...)` in shell history, no plaintext in
   logs. Usage, human: `sops edit secrets/foo.enc.yaml`, review the
   ciphertext in the PR like any other change.
5. CI: the age identity as a GitHub Actions secret; a decrypt step
   scopes it to the job; no expansion of the existing
   `GITHUB_TOKEN`-only workflows beyond that.
6. Gitops: if a deploy controller is ever introduced, use its native
   sops decryption provider rather than shipping plaintext manifests
   or new SaaS connectors.
7. Rotation: rotating a secret = `sops edit` the value (a normal
   commit); retiring a custodian = `sops updatekeys` after removing
   the recipient from `.sops.yaml` (a normal reviewable commit).
8. Scanner (the separate `TODOs.md` item): enable GitHub push
   protection first (settings change, zero cost); then one pre-commit /
   pre-push hook — TruffleHog for live verification or Betterleaks as
   the maintained gitleaks successor — wired the same way as the
   existing prek hooks, never reading decrypted content.

## Acceptance criteria for a future implementation

- All values under `secrets/` are stored sops-encrypted; no plaintext
  secret file is ever committed, and CI proves it (scanner green).
- A headless agent run can list and consume a secret via
  `sops exec-env` with no human session.
- `sops updatekeys` and a value rotation each work as reviewable
  commits.
- Push protection is on; the chosen scanner runs as a hook and in CI;
  the toolchain (`age`, `sops`) is declared in the Aptfile/Brewfile
  pins.
- Documented in the repo (the "documented place" the 2026-10-01 audit
  asked for): what lives where, custody rules, and the rotation
  procedure.

## Gitleaks allowlist (opencode/bin/lint-secrets)

The repo lint runs gitleaks over full git history with `--redact`. When
it reports a secret that is a test fixture or demo constant, not a
credential, add a scoped `[allowlist] paths` entry to `.gitleaks.toml`
with a comment saying why — that is what the lint failure message
points at. Entries are evaluated even under `--redact`: gitleaks 8.30
matches allowlist `regexes` against the redacted `REDACTED` value, so
value-scoped entries are inert; only `paths` entries filter. Keep the
paths narrow and one reason per entry: a secret-shaped string in a
path outside the allowlist still fails the lint, which is the intended
friction.

CI checkout is shallow: gitleaks sees a single-commit history and
decodes the head tree as one root commit, i.e. one whole-file hunk per
file. Rules that span several lines then fire even when the
full-history lint is green — `private-key` on
`internal/queue/setup/setup_githubapp_test.go:1181` matches the PEM anchors
at lines 1181 and 1206 only inside that whole-file hunk. Confirm each
allowlist change against both modes (archive the head tree into a
scratch repo, commit it as one root commit, run `gitleaks detect`
there, then re-run the full-history lint).

## Sources

- [Issue #70 — evaluate secrets management](https://github.com/mlhamel/factory/issues/70)
- [getsops/sops — releases and changelog](https://github.com/getsops/sops/releases)
- [FiloSottile/age — releases (v1.3.2; PQ since v1.3.0)](https://github.com/FiloSottile/age/releases)
- [1Password Business pricing, 2026 (+$8.99/user/mo billed yearly)](https://1password.com/business/pricing)
- [1Password service accounts](https://www.1password.dev/service-accounts)
- [GitHub secret scanning (free on public repos)](https://docs.github.com/en/code-security/concepts/secret-security/secret-scanning)
- [GitHub push protection — blocks secret pushes before they land](https://docs.github.com/en/code-security/secret-scanning/push-protection-for-repositories-and-organizations)
- [gitleaks — README notice: feature complete, focus on Betterleaks](https://github.com/gitleaks/gitleaks)
- [Betterleaks — the gitleaks successor from the same team (v1.10.1, 2026-11-12)](https://github.com/betterleaks/betterleaks/releases)
- [TruffleHog](https://github.com/trufflesecurity/trufflehog)
- [git-crypt (dormant)](https://github.com/AGWA/git-crypt)
