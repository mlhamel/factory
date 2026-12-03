# Local parity with the test job in .github/workflows/lint.yml.
# Run `make` to list targets (default), `make test` to run the full suite.

# Recipes run under bash: the help target sources banner.sh, so the help
# colors are the banner.sh palette (real escapes on an interactive TTY,
# empty strings on a pipe, in CI, or under NO_COLOR).
SHELL := /bin/bash

# go.mod requires 1.26.0, but the go that resolves from the starting PATH
# can be older (then any go command fails with an opaque GOSUMDB
# toolchain-download error while sandboxed) or missing. The working
# toolchain lives at /usr/local/go/bin: prepend it whenever the resolved
# go is older than, broken against, or missing under the go.mod
# requirement (see AGENTS.md, "Go toolchain").
GO_REQUIRED := $(shell awk '/^go /{print $$2; exit}' go.mod)
GO_RESOLVED := $(shell go env GOVERSION 2>/dev/null | sed 's/^go//')
GO_UP_TO_DATE := $(shell [ -n '$(GO_RESOLVED)' ] && printf '%s\n%s\n' '$(GO_REQUIRED)' '$(GO_RESOLVED)' | sort -VC 2>/dev/null && echo yes)
ifneq ($(GO_UP_TO_DATE),yes)
export PATH := /usr/local/go/bin:$(PATH)
endif

.DEFAULT_GOAL := help

.PHONY: banner help unit test lint build clean \
        queue-drain queue-drain-install queue-drain-status queue-drain-list \
        queue-drain-logs queue-drain-show queue-drain-review queue-drain-uninstall \
        queue-drain-respond-install queue-drain-respond-status queue-drain-respond-uninstall \
        openhands openhands-up openhands-down openhands-status openhands-restart \
        openhands-migrate-state openhands-migrate-workspace openhands-help \
        web web-install web-status web-uninstall \
        gh-app-install gh-app-status gh-app-uninstall \
        setup sync status opencode-install ollama director \
        go-install \
        changelog \
        oh-fix oc-tokens apt-sources apt-install apt-generate

# The "factory" sign: cosmetic header shown before every user-facing
# command (banner.sh at the repo root). It renders only on an interactive
# TTY and never under NO_COLOR, so pipes, CI and the test suite stay
# plain. Targets backed by a script that shows the sign itself (openhands.sh,
# setup.sh, the opencode setup and apt scripts, bin/oh-fix, bin/oc-tokens)
# do not take it as a prerequisite: the script prints it exactly once per
# invocation, directly or through make.
banner:
	@./banner.sh

##@ Workflow

help: banner ## show this help
	@. ./banner.sh; \
	awk 'BEGIN { FS = ":.*##"; sec = ENVIRON["C_OK"]; cmd = ENVIRON["C_STEP"]; rst = ENVIRON["C_RESET"]; printf "\nUsage:\n  make %s<target>%s [ISSUE=N] [PR=N]\n\n", cmd, rst } /^##@/ { printf "%s%s%s\n", sec, substr($$0, 5), rst } /^[a-zA-Z0-9_%\/][^=]*:.*##/ { d = $$2; sub(/^[ \t]+/, "", d); printf "  %s%-32s%s %s\n", cmd, $$1, rst, d }' $(MAKEFILE_LIST)

unit: banner ## fast shell-helper unit tests only (seconds; see test/README.md)
	bash test/shell/unit.sh

test: banner ## full suite: node tests (plugins, eval, profiles) + shell suite + go tests
	node --test test/plugins/*.test.js
	node --test test/eval/*.test.js
	node --test test/profiles/*.test.js
	bash test/shell/unit.sh
	bash test/shell/run.sh
	go test ./...

# Local parity with the go job in .github/workflows/lint.yml: prek has no
# Go hooks, so gofmt and go vet are the CI checks — no extra lint tools.
lint: banner ## gofmt check + go vet (parity with the CI go job)
	@unformatted="$$(gofmt -l .)"; [ -z "$$unformatted" ] || { echo "unformatted: $$unformatted"; exit 1; }
	go vet ./...

##@ Build

# The single factory binary (PR #115): the systemd unit runs
# build/factory; queue-drain.sh stays as a manual fallback.
build: ## compile the factory binary to build/factory (CGO_ENABLED=0)
	CGO_ENABLED=0 go build -trimpath -o build/factory ./cmd/factory

clean: ## remove the build/ artifacts
	rm -rf build

##@ Queue drain (factory queue-drain)

queue-drain: build ## run one drain pass in the foreground (oldest agent-ready issue)
	build/factory queue-drain run

queue-drain-install: build ## install + enable the systemd timer and service
	build/factory queue-drain install

queue-drain-status: build ## report the timer and service state
	build/factory queue-drain status

queue-drain-list: build ## one row per issue: working, done, broken
	build/factory queue-drain list

queue-drain-logs: build ## tail -f the newest (or ISSUE=N) drain log
	build/factory queue-drain logs $(ISSUE)

queue-drain-show: build ## what the drainer knows about ISSUE=N
	build/factory queue-drain show $(ISSUE)

queue-drain-review: build ## relaunch a review session on an open queue PR=N (ignores the watermark)
	@test -n "$(PR)" || { printf 'usage: make queue-drain-review PR=<PR-number>\n' >&2; exit 2; }
	build/factory queue-drain review "$(PR)"

queue-drain-resume: build ## relabel a needs-human issue N back to agent-ready (+ append MESSAGE as a body note)
	@test -n "$(N)" || { printf 'usage: make queue-drain-resume N=<issue-number> [MESSAGE="…"]\n' >&2; exit 2; }
	build/factory queue-drain resume "$(N)" "$(MESSAGE)"

queue-drain-uninstall: build ## remove the systemd timer and service
	build/factory queue-drain uninstall

queue-drain-respond-install: build ## install + enable the signal responder service (listens for conflicts, CI, reviews)
	build/factory queue-drain respond-install

queue-drain-respond-status: build ## report the signal responder service state (exits 0 when absent)
	build/factory queue-drain respond-status

queue-drain-respond-uninstall: build ## remove the signal responder service
	build/factory queue-drain respond-uninstall

##@ Agent Canvas (openhands/openhands.sh)

# openhands.sh resolves its own directory, so these work from here.
openhands openhands-up: ## bring the Canvas up
	openhands/openhands.sh up

openhands-down: ## bring the Canvas down
	openhands/openhands.sh down

openhands-status: ## report the Canvas state
	openhands/openhands.sh status

openhands-restart: ## restart the Canvas
	openhands/openhands.sh restart

openhands-migrate-state: ## migrate the Canvas state to the current layout
	openhands/openhands.sh migrate-state

openhands-migrate-workspace: ## migrate the Canvas workspace to the current layout
	openhands/openhands.sh migrate-workspace

openhands-help: ## Canvas help
	openhands/openhands.sh help

##@ Web UI (opencode/web.sh, Tailscale)

web: ## run the opencode web UI in the foreground (Tailscale IP, port 4096)
	opencode/web.sh run

web-install: ## install + enable the web UI service
	opencode/web.sh install

web-status: ## report the web UI service state
	opencode/web.sh status

web-uninstall: ## remove the web UI service
	opencode/web.sh uninstall

##@ GitHub App (opencode/gh-app.sh, direct)

gh-app-install: ## install the GitHub App credential helper
	opencode/gh-app.sh install

gh-app-status: ## report the GitHub App setup
	opencode/gh-app.sh status

gh-app-uninstall: ## remove the GitHub App setup
	opencode/gh-app.sh uninstall

##@ Machine bootstrap

setup: ## full machine bootstrap (./setup.sh)
	./setup.sh

sync: ## converge opencode, Director, Canvas + web UI to the versions.env pins (./sync.sh --check = report-only)
	./sync.sh

status: ## status board: running + pinned versions, report-only (./status.sh)
	./status.sh

opencode-install: ## install + symlink the opencode config (opencode/install.sh)
	opencode/install.sh

ollama: ## set up the Ollama gateway and models (opencode/setup-ollama.sh)
	opencode/setup-ollama.sh

director: ## set up Director + wiring (opencode/setup-director.sh)
	opencode/setup-director.sh

go-install: ## install the pinned Go toolchain (go/install.sh; sudo)
	go/install.sh

##@ Changelog (opencode/changelog.sh)

changelog: banner ## fold changelog.d/ fragments into CHANGELOG.md (prettier-reflowed) and delete them
	opencode/changelog.sh aggregate

##@ Maintenance

oh-fix: ## retake ownership of agent-created files in this repo (opencode/bin/oh-fix)
	opencode/bin/oh-fix

oc-tokens: ## opencode token usage report (opencode/bin/oc-tokens)
	opencode/bin/oc-tokens

apt-sources: ## configure the third-party apt sources (sudo; apt/sources.sh)
	sudo apt/sources.sh

apt-install: ## install the packages listed in apt/Aptfile (sudo)
	sudo apt/install.sh

apt-generate: ## regenerate apt/Aptfile from the installed packages
	apt/generate.sh
