# Specs

OKF-format spec documents for work in this repo. Each file in this folder
is a standalone spec (frontmatter + prose); this index lists them.

- [Measurement v1 — scheduled evals + trend log](measure-eval-v1.md) - make eval results visible over time: append-only history log, deterministic trend summary, and recorded/manual run entry points (draft).
- [Measurement — GitHub Actions scheduled evals](measure-github-actions.md) - run the eval measurement on a schedule in GitHub Actions (Zen free model, no Ollama gateway) and commit the history + summary back to the repo (draft).
- [Measurement — Ollama Cloud API key (GLM in CI)](measure-ollama-cloud.md) - wire the OLLAMA_API_KEY secret into the scheduled measurement so ollama/<model>:cloud models resolve via the Ollama Cloud API with no local gateway (draft).
- [OpenHands — GitHub App for push + PR (multi-repo) with secrets management](openhands-github-app.md) - let the OpenHands ACP agent push branches and open PRs on any repo where a GitHub App is installed, with the app's private key as a host file (mode 600) mounted read-only and installation tokens minted on demand (draft).
- [Secrets management — 1Password vs sops vs age (evaluation)](secrets-management.md) - evaluate the three candidates on cost, autonomous-agent fit, safety and gitops fit, and adopt sops with an age backend for repo-borne secrets, plus the free GitHub push protection and the scanner choice (draft).
- [Migrate everything to opencode 2.x with centrally pinned versions and Dependabot](opencode-2x-migration.md) - move the OpenHands container agent from opencode 1.19.6 to the latest 2.x, centralize every version pin in one file, and wire Dependabot plus a drift check so pins stay current (draft).
