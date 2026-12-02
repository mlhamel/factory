# Local parity with the test job in .github/workflows/lint.yml.
# Run `make` to list targets (default), `make test` to run the full suite.

.DEFAULT_GOAL := help

.PHONY: banner help test lint sync status openhands openhands-up openhands-down openhands-status \
        openhands-restart openhands-migrate-state openhands-migrate-workspace \
        openhands-help setup opencode-install ollama director oh-fix oc-tokens \
        apt-sources apt-install apt-generate web web-install web-status web-uninstall \
        gh-app-install gh-app-status gh-app-uninstall \
        factory \
        queue-drain queue-drain-review queue-drain-install queue-drain-status \
        queue-drain-list queue-drain-logs queue-drain-show queue-drain-uninstall \
        changelog

# The "factory" sign: cosmetic header shown before every user-facing
# command (banner.sh at the repo root). It renders only on an interactive
# TTY and never under NO_COLOR, so pipes, CI and the test suite stay
# plain. Targets backed by a script that shows the sign itself (openhands.sh,
# setup.sh, the opencode setup and apt scripts, bin/oh-fix, bin/oc-tokens)
# do not take it as a prerequisite: the script prints it exactly once per
# invocation, directly or through make.
banner:
	@./banner.sh

help: banner
	@echo 'Targets:'
	@echo '  make test          run the full suite: node tests (plugins, eval, profiles) + shell suite + go tests'
	@echo '  make lint          gofmt check + go vet (parity with the CI go job)'
	@echo 'Agent Canvas (openhands/openhands.sh):'
	@echo '  make openhands     bring the Canvas up (same as openhands-up)'
	@echo '  make openhands-up / openhands-down / openhands-status / openhands-restart'
	@echo '  make openhands-migrate-state / openhands-migrate-workspace / openhands-help'
	@echo 'Web UI (opencode/web.sh):'
	@echo '  make web          run the opencode web UI in the foreground (Tailscale IP, port 4096)'
	@echo '  make web-install / web-status / web-uninstall'
	@echo 'GitHub App (opencode/gh-app.sh):'
	@echo '  make gh-app-install / gh-app-status / gh-app-uninstall'
	@echo 'Agent task queue drainer (factory queue-drain):'
	@echo '  make queue-drain            run one drain pass in the foreground (oldest agent-ready issue)'
	@echo '  make queue-drain-install / queue-drain-status / queue-drain-uninstall'
	@echo '  make queue-drain-list       one row per issue: working, done, broken'
	@echo '  make queue-drain-logs / make queue-drain-logs ISSUE=N  tail -f the newest (or per-issue) log'
	@echo '  make queue-drain-show ISSUE=N   what the drainer knows about issue N'
	@echo '  make queue-drain-review PR=N    relaunch a review session on an open queue PR (ignores the watermark)'
	@echo '  make factory                build the drainer binary (build/factory; factory queue-drain <cmd>)'
	@echo 'Changelog fragments (opencode/changelog.sh):'
	@echo '  make changelog     fold changelog.d/ fragments into CHANGELOG.md and delete them'
	@echo 'Machine bootstrap:'
	@echo '  make setup         full machine bootstrap (./setup.sh)'
	@echo '  make sync          converge opencode, Director, Canvas + web UI to the versions.env pins (./sync.sh --check = report-only)'
	@echo '  make status        status board: running + pinned version of opencode, Director, Canvas, ollama (./status.sh, report-only)'
	@echo '  make opencode-install   install + symlink the opencode config (opencode/install.sh)'
	@echo '  make ollama        set up the Ollama gateway and models (opencode/setup-ollama.sh)'
	@echo '  make director      set up Director + wiring (opencode/setup-director.sh)'
	@echo 'Maintenance:'
	@echo '  make oh-fix        retake ownership of agent-created files in this repo (opencode/bin/oh-fix)'
	@echo '  make oc-tokens     opencode token usage report (opencode/bin/oc-tokens)'
	@echo '  make apt-sources   configure the third-party apt sources (sudo; apt/sources.sh)'
	@echo '  make apt-install   install the packages listed in apt/Aptfile (sudo)'
	@echo '  make apt-generate  regenerate apt/Aptfile from the installed packages'

test: banner
	node --test test/plugins/*.test.js
	node --test test/eval/*.test.js
	node --test test/profiles/*.test.js
	bash test/shell/run.sh
	go test ./...

# Local parity with the go job in .github/workflows/lint.yml: prek has no
# Go hooks, so gofmt and go vet are the CI checks — no extra lint tools.
lint: banner
	@unformatted="$$(gofmt -l .)"; [ -z "$$unformatted" ] || { echo "unformatted: $$unformatted"; exit 1; }
	go vet ./...

# --- Agent Canvas (openhands.sh resolves its own directory, so these work from here) ---

openhands openhands-up:
	openhands/openhands.sh up

openhands-down:
	openhands/openhands.sh down

openhands-status:
	openhands/openhands.sh status

openhands-restart:
	openhands/openhands.sh restart

openhands-migrate-state:
	openhands/openhands.sh migrate-state

openhands-migrate-workspace:
	openhands/openhands.sh migrate-workspace

openhands-help:
	openhands/openhands.sh help

# --- Machine bootstrap ---

setup:
	./setup.sh

opencode-install:
	opencode/install.sh

ollama:
	opencode/setup-ollama.sh

director:
	opencode/setup-director.sh

sync:
	./sync.sh

status:
	./status.sh

# --- opencode web UI (Tailscale) ---

web:
	opencode/web.sh run

web-install:
	opencode/web.sh install

web-status:
	opencode/web.sh status

web-uninstall:
	opencode/web.sh uninstall

# --- GitHub App for opencode (direct) ---

gh-app-install:
	opencode/gh-app.sh install

gh-app-status:
	opencode/gh-app.sh status

gh-app-uninstall:
	opencode/gh-app.sh uninstall

# --- Agent task queue drainer (factory queue-drain) ---

# The drainer binary (issues #98, #108): the Go drainer is the real
# one now — the systemd unit runs build/factory; queue-drain.sh stays
# as a manual fallback during the phase-5 flip.
factory:
	CGO_ENABLED=0 go build -trimpath -o build/factory ./cmd/factory

queue-drain: factory
	build/factory queue-drain run

queue-drain-install: factory
	build/factory queue-drain install

queue-drain-status: factory
	build/factory queue-drain status

queue-drain-list: factory
	build/factory queue-drain list

queue-drain-logs: factory
	build/factory queue-drain logs $(ISSUE)

queue-drain-show: factory
	build/factory queue-drain show $(ISSUE)

queue-drain-review: factory
	@test -n "$(PR)" || { printf 'usage: make queue-drain-review PR=<PR-number>\n' >&2; exit 2; }
	build/factory queue-drain review "$(PR)"

queue-drain-uninstall: factory
	build/factory queue-drain uninstall

# --- Changelog (towncrier-style fragments in changelog.d/) ---

changelog: banner
	opencode/changelog.sh aggregate

# --- Maintenance ---

oh-fix:
	opencode/bin/oh-fix

oc-tokens:
	opencode/bin/oc-tokens

apt-sources:
	sudo apt/sources.sh

apt-install:
	sudo apt/install.sh

apt-generate:
	apt/generate.sh
