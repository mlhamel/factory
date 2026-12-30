# Local parity with the test job in .github/workflows/lint.yml.
# Run `make` to list targets (default), `make test` to run the full suite.

# Recipes run under bash: the help target sources banner.sh, so the help
# colors are the banner.sh palette (real escapes on an interactive TTY,
# empty strings on a pipe, in CI, or under NO_COLOR).
SHELL := /bin/bash

# go.mod requires 1.26.0, but the go that resolves from the starting PATH
# can be older (then any go command fails with an opaque GOSUMDB
# toolchain-download error while sandboxed) or missing. The pinned
# toolchain resolves through go/install.sh's env contract — GO_PREFIX
# holds it, GO_BIN_DIR carries its PATH symlinks ("none" for none) — the
# same resolution setup.sh ran at bootstrap. Prepend both whenever the
# resolved go is older than, broken against, or missing under the go.mod
# requirement (see AGENTS.md, "Go toolchain").
GO_REQUIRED := $(shell awk '/^go /{print $$2; exit}' go.mod)
GO_RESOLVED := $(shell go env GOVERSION 2>/dev/null | sed 's/^go//')
GO_UP_TO_DATE := $(shell [ -n '$(GO_RESOLVED)' ] && printf '%s\n%s\n' '$(GO_REQUIRED)' '$(GO_RESOLVED)' | sort -VC 2>/dev/null && echo yes)
GO_PREFIX ?= /usr/local/go
GO_BIN_DIR ?= /usr/local/bin
ifneq ($(GO_UP_TO_DATE),yes)
ifneq ($(GO_BIN_DIR),none)
export PATH := $(GO_PREFIX)/bin:$(GO_BIN_DIR):$(PATH)
else
export PATH := $(GO_PREFIX)/bin:$(PATH)
endif
endif

# The runner-shaped env for every go test make target: PATH with the
# home-local bin dirs scrubbed and $(GO_PREFIX)/bin guaranteed at the
# head, XDG_* unset — not defaulted to the HOME-relative paths: the
# old default preserved a hostile override whenever the variable was
# already set, while unset's fallback chain resolves exactly where the
# default pointed, so the override is simply gone (#939) — and QUEUE_*
# unset — a drainer session exports QUEUE_REPO and QUEUE_REPO_DIR, and
# unpinned repo/dir resolution in tests must not see them (#248,
# #251, #264). Each consumer expands it at the head of its recipe so
# the whole set-up runs in the same shell as its go test: ci-go-test
# (go test ./...) and test-go (the #358 subset) share it verbatim.
define GO_RUNNER_ENV
scrub=$(GO_PREFIX)/bin:$$(printf '%s\n' "$$PATH" | tr ':' '\n' | grep -v "^$${HOME:-/nonexistent}/" | paste -sd:); \
export PATH="$$scrub"; \
unset XDG_CONFIG_HOME XDG_CACHE_HOME XDG_DATA_HOME XDG_STATE_HOME; \
for v in $$(printenv | sed -n 's/^\(QUEUE_[A-Za-z0-9_]*\)=.*/\1/p'); do unset $$v; done;
endef

.DEFAULT_GOAL := help

export FILES

.PHONY: help unit count-node-subtests test test-full test-go test-shell e2e ci-go-test ci-go-test-race lint lint-shell \
        build clean install \
        docker-build gvisor-install gvisor-status \
        gh-app-install gh-app-status gh-app-uninstall \
        brew-bundle-install brew-bundle-update sync \
        changelog

# The "factory" sign: cosmetic header shown before every user-facing
# command (banner.sh at the repo root). It renders only on an interactive
# TTY and never under NO_COLOR, so pipes, CI and the test suite stay
# plain. `help` prints it from its own recipe (sourcing banner.sh for the
# palette) and renders it exactly once per invocation; work targets
# (unit, test, lint, changelog) never pay the animation.

##@ Workflow

help: ## show this help
	@. ./banner.sh; \
	show_banner; \
	awk 'BEGIN { FS = ":.*##"; sec = ENVIRON["C_OK"]; cmd = ENVIRON["C_STEP"]; rst = ENVIRON["C_RESET"]; printf "\nUsage:\n  make %s<target>%s\n\n", cmd, rst } /^##@/ { printf "%s%s%s\n", sec, substr($$0, 5), rst } /^[a-zA-Z0-9_%\/][^=]*:.*##/ { d = $$2; sub(/^[ \t]+/, "", d); printf "  %s%-32s%s %s\n", cmd, $$1, rst, d }' $(MAKEFILE_LIST)

unit: ## fast shell-helper unit tests only (seconds; see test/README.md)
	bash test/shell/unit.sh

# `make test` runs the full suite (test-full). Setting PKG routes it to
# test-go instead (#358): the scrubbed Go subset — e.g.
# `make test PKG="./internal/queue ./cmd/factory"`.
ifeq ($(strip $(PKG)),)
test: test-full
else
test: test-go
endif

test: ## full suite: node tests (agents, plugins, eval, profiles) + shell suite + go tests (PKG="pkg pkg" runs the test-go subset instead)

test-full: ## full suite without the PKG routing: node tests (agents, plugins, eval, profiles) + shell suite + go tests
	node --test test/agents/*.test.js
	node --test test/plugins/*.test.js
	node --test test/eval/*.test.js
	node --test test/profiles/*.test.js
	bash test/shell/unit.sh
	bash test/shell/run.sh
	$(MAKE) --no-print-directory ci-go-test

# The queue-session Go-subset incantation (#358, #264): the runner env
# ci-go-test applies — pinned toolchain, home bins scrubbed from PATH,
# XDG_* unset, QUEUE_* unset — over an explicit package list instead
# of ./... Bare `go test ./pkg …` in a drainer worktree skips the scrub
# that keeps repo/dir-targeting tests resolving "." — use this target.
# PKG is required.
test-go: ## scrubbed go test subset — PKG="./pkg ..." required (the ci-go-test runner env over named packages; queue sessions)
	@test -n '$(strip $(PKG))' || { echo 'test-go: PKG is required, e.g. make test-go PKG="./internal/queue ./cmd/factory"' >&2; exit 2; }
	@$(GO_RUNNER_ENV) \
	echo "test-go: go = $$(command -v go) ($$(go env GOVERSION)) pkgs=$(strip $(PKG))"; \
	go test $(strip $(PKG))

# Shell-only slice of `test` for shell-suite iterations (#228): unit.sh
# and run.sh, skipping the node and go stages. FILTER (when set) is
# forwarded as run.sh's first positional argument — the filter run.sh
# reads from "$1", not an env var (see the usage block atop run.sh).
test-shell: ## shell suite only: unit.sh + run.sh, skip the node/go stages (optional FILTER=<substring> filters run.sh cases)
	bash test/shell/unit.sh
	bash test/shell/run.sh "$(FILTER)"

# The CI e2e-setup job runs test/e2e/run.sh with the test-App creds from
# repo secrets; locally the same env names feed the harness (lib.sh
# contract): FACTORY_E2E_APP_ID plus FACTORY_E2E_APP_PRIVATE_KEY (PEM
# text) or FACTORY_E2E_APP_KEY_FILE (path). Ambient GITHUB_*/GH_* is
# scrubbed and the token is minted by the harness itself.
e2e: ## run the e2e harness (test/e2e/run.sh) — export FACTORY_E2E_APP_ID and FACTORY_E2E_APP_PRIVATE_KEY/_KEY_FILE first
	test/e2e/run.sh

# Strict node-subtest counting from a captured run's log (#426) — the
# documented method of test/README.md's "Counting subtests". Col-0
# `ok N - ` lines are the top-level node tests (go-test's `ok  <package>`
# lines never match: the digit must follow one space plus a dash); the
# `# tests`/`# pass` footers are the authoritative totals. The target
# never runs the suites itself: point it at the log of a finished run with
# `make count-node-subtests LOG=/path/to/log` (pipe the log in instead of
# setting LOG to read stdin).
count-node-subtests: ## strict col-0 `ok N - ` count + per-suite `# tests`/`# pass` footers from a captured run's log — never runs the suites (LOG=<file>, else stdin)
	@awk '\
	/^ok [0-9]+ - / { ok++ } \
	/^# (tests|pass) [0-9]+$$/ { ft = ft $$0 "\n"; n++ } \
	END { \
		printf "strict col-0 ok-line count: %d\n", ok; \
		if (n != 0) { \
			printf "per-suite footers:\n%s", ft; \
		} else { \
			printf "no `# tests`/`# pass` footers in the input (empty or non-TAP log?)\n"; \
		} \
	}' $(if $(LOG),$(LOG),/dev/stdin)

# The CI runner env differs from a dev box in two ways that have each
# hidden a red suite behind a green one (#248, #251): the runner
# exports the XDG_* vars — so code deriving startup dirs from HOME
# via the XDG fallbacks resolves elsewhere — and its PATH carries no
# home-local bin dirs (no ~/.local/bin opencode, gh, gh-app-token).
# This target runs the Go suite in a runner-shaped environment: pass
# it to any Go change before pushing. The env is GO_RUNNER_ENV's
# (defined with the toolchain shim), shared verbatim with test-go
# (#358).
ci-go-test: ## run go test ./... the way the CI runner env does (XDG_*/QUEUE_* scrubbed, home dirs scrubbed from PATH)
	@$(GO_RUNNER_ENV) \
	echo "runner-em env: PATH=$$PATH"; \
	echo "runner-em env: XDG_CONFIG_HOME=$$XDG_CONFIG_HOME"; \
	echo "runner-em env: go = $$(command -v go) ($$(go env GOVERSION))"; \
	go test $(GO_TEST_FLAGS) ./...

# The -race counterpart of ci-go-test (#490): the same runner-shaped
# environment (see above), with -race. This is what the CI go-race job in
# .github/workflows/lint.yml runs; pass it to any goroutine-touching
# change before pushing.
ci-go-test-race: ## run go test -race ./... the way the CI runner env does (the go-race job in lint.yml)
	@$(MAKE) --no-print-directory ci-go-test GO_TEST_FLAGS="-race"

# Local parity with the go job in .github/workflows/lint.yml: prek has no
# Go hooks, so gofmt and go vet are the CI checks. The last steps grep the
# tracked tree for invocations of removed command/make-target names
# (lint-renames, issue #178), for Go-test stubs of opencode/bin/ scripts
# lacking a run.sh case (lint-stubs, issue #401), and check the README
# tree and the token-optimization routing table against opencode/agents/
# (lint-docs-sync, issue #1173), and lint the tracked
# Dockerfiles with hadolint (lint-dockerfiles, issue #594), and grep
# markdown prose wraps out of blockquotes (lint-blockquotes, issue #663),
# and scan the tracked tree's git history for hardcoded secrets with pinned
# gitleaks (lint-secrets, issue #1166), and run the repo's configured prek
# hooks over all tracked files (lint-hooks, issue #780); the CI go job runs
# renames, stubs, the blockquote lint and the docs-sync lint inline, and
# dedicated jobs run the workflow, Dockerfile, secrets and prek lints — full parity.
lint: ## gofmt check + go vet + removed-name grep + stub/shell-case guard + Dockerfile hadolint + hardcoded secret scan + markdown blockquote lint + agent-docs sync lint + prek hooks lint (CI parity)
	@unformatted="$$(gofmt -l .)"; [ -z "$$unformatted" ] || { echo "unformatted: $$unformatted"; exit 1; }
	go vet ./...
	opencode/bin/lint-renames .
	opencode/bin/lint-stubs .
	opencode/bin/lint-workflows .
	opencode/bin/lint-dockerfiles .
	opencode/bin/lint-secrets .
	opencode/bin/lint-blockquotes .
	opencode/bin/lint-docs-sync .
	opencode/bin/lint-hooks .

lint-shell: ## shellcheck via pre-commit on FILES="a.sh b.sh" (space-separated) or, unset, every tracked *.sh (no commit needed)
ifneq ($(strip $(FILES)),)
	@set -efo pipefail; \
	printf '%s\0' $$FILES | xargs -0 -r pre-commit run shellcheck --hook-stage manual --files
else
	@set -efo pipefail; \
	git ls-files -z -- '*.sh' | xargs -0 -r pre-commit run shellcheck --hook-stage manual --files
endif

##@ Build

# The single factory binary (PR #115): the systemd unit runs
# build/factory.
build: ## compile the factory binary to build/factory (CGO_ENABLED=0)
	CGO_ENABLED=0 go build -trimpath -o build/factory ./cmd/factory

# Per-repo queue-unit re-render on upgrade (#728 — the #718 heal): a
# plain binary replace left the installed units running the old CLI
# spell (`factory queue spawn`) and every drain pass died with usage
# text, status=2/INVALIDARGUMENT. After the replace, install re-renders
# each seeded instance's units with the new binary — drain and rollup,
# plus the respond unit that #727 taught `factory install` to refresh.
# Enumeration mirrors the Go side (stateQueueBase and the statsSources
# scan, internal/queue/stats.go): the state root's top-level
# directories are the seeded slugs — the wildcard skips dot entries,
# and a stray file folds into the loop's -d filter. Each instance's
# EnvironmentFile (~/.config/systemd/user/opencode-queue@<slug>.env)
# carries QUEUE_REPO/QUEUE_REPO_DIR and the recorded QUEUE_* knobs,
# which round-trip through the re-install: comment lines and the #726
# binary stamp are skipped from the export (the new install re-stamps,
# writeEnvFile), and writeEnvFile regenerates the file wholesale — a
# foreign KEY= line never reaches the re-install and drops with the
# rewrite, exactly what a hand-run factory install does today.
# QUEUE_SANDBOX gets one extra touch because writeEnvFile represents
# the #699 host opt-out as ABSENCE (the set-but-empty value drops
# from the file): an env file without the
# key re-installs with an explicit empty export, so the new install
# re-drops the key instead of adopting the #699 gvisor default (and
# skips the docker daemon preflight gvisor would demand), while a
# recorded gvisor/docker value re-renders as-is (sandboxInstallPreflight
# gates gvisor, unknown values die in sandboxValidate). A slug the
# EnvironmentFile cannot evidence (no file, no QUEUE_REPO_DIR, checkout
# gone) or a per-repo install failure is a queue: note, never a failed
# make — the fresh-machine case stays the exact no-op it is today.
QUEUE_SEEDED = $(wildcard $(HOME)/.local/share/factory/queue/*)

install: build ## install the factory binary to ~/.local/bin/factory, then re-render each seeded repo's queue units
	@mkdir -p "$(HOME)/.local/bin"
	install -m 0755 build/factory "$(HOME)/.local/bin/factory"
	-build/factory respond restart
	@factory="$(HOME)/.local/bin/factory"; \
	seeds=0; ok=0; bad=0; skipped=0; slugs=""; \
	for dir in $(QUEUE_SEEDED); do \
	  [ -d "$$dir" ] || continue; \
	  slug="$$(basename "$$dir")"; \
	  seeds=$$((seeds+1)); \
	  envfile="$(HOME)/.config/systemd/user/opencode-queue@$${slug}.env"; \
	  if [ ! -r "$$envfile" ]; then \
	    skipped=$$((skipped+1)); \
	    echo "queue: $$slug: no EnvironmentFile (units never installed?); skipping re-render" >&2; \
	    continue; \
	  fi; \
	  if ( \
	    saw_sandbox=0; \
	    while IFS= read -r line; do \
	      case "$$line" in \
	        ''|'#'*|FACTORY_BIN_STAMP=*) ;; \
	        QUEUE_SANDBOX=*) export "$$line"; saw_sandbox=1;; \
	        QUEUE_*=*) export "$$line";; \
	      esac; \
	    done < "$$envfile"; \
	    [ "$$saw_sandbox" -eq 1 ] || export QUEUE_SANDBOX=; \
	    if [ -z "$${QUEUE_REPO_DIR:-}" ]; then \
	      echo "queue: $$slug: EnvironmentFile records no QUEUE_REPO_DIR; skipping re-render" >&2; \
	      exit 2; \
	    fi; \
	    if [ ! -d "$$QUEUE_REPO_DIR" ]; then \
	      echo "queue: $$slug: recorded checkout $$QUEUE_REPO_DIR is gone; skipping re-render" >&2; \
	      exit 2; \
	    fi; \
	    exec "$$factory" install \
	  ); then \
	    ok=$$((ok+1)); slugs="$${slugs:+$$slugs }$${slug}"; \
	  else \
	    re_status=$$?; \
	    if [ "$$re_status" -eq 2 ]; then \
	      skipped=$$((skipped+1)); \
	    else \
	      bad=$$((bad+1)); \
	      echo "queue: $$slug: re-render failed — run factory install in the repo checkout for the full error" >&2; \
	    fi; \
	  fi; \
	done; \
	if [ "$$seeds" -eq 0 ]; then \
	  echo "make install: no seeded repos — nothing to re-render (factory install seeds the first one); verify the install with: factory status"; \
	elif [ "$$ok" -eq 0 ]; then \
	  echo "make install: no seeded repo re-rendered — see the queue: warnings above (hand-run: factory install in each checkout), then check: factory status"; \
	else \
	  printf 'make install: re-rendered the drain, rollup and respond units of %s seeded repo(s): %s\n' "$$ok" "$$slugs"; \
	  printf 'make install: upgrade note — units re-rendered for the new binary; verify the drainer with: factory status\n'; \
	  if [ "$$bad" -gt 0 ]; then \
	    printf 'make install: %s of %s seeded repo(s) failed to re-render — see the queue: warnings above\n' "$$bad" "$$seeds"; \
	  fi; \
	  if [ "$$skipped" -gt 0 ]; then \
	    printf 'make install: %s of %s seeded repo(s) skipped re-render — see the queue: lines above\n' "$$skipped" "$$seeds"; \
	  fi; \
	fi

clean: ## remove the build/ artifacts
	rm -rf build

##@ Docker (docker/build.sh, docker/gvisor.sh; session images + sandbox runtime)

# docker/build.sh owns the tag derivation (opencode pin in versions.env -
# never a literal here, #639) and the REPO validation, so a pin bump
# re-tags the images without touching this Makefile.
docker-build: ## build session images: base, then REPO layer (tag = versions.env opencode pin; REPO default factory)
	docker/build.sh

gvisor-install: ## provision the gVisor (runsc) runtime for the sandboxed modes (sudo; docker/gvisor.sh)
	sudo docker/gvisor.sh

gvisor-status: ## gVisor sandbox status board, report-only, no sudo (docker/gvisor.sh status)
	./docker/gvisor.sh status

##@ GitHub App (opencode/gh-app.sh, direct)

gh-app-install: ## install the GitHub App credential helper
	opencode/gh-app.sh install

gh-app-status: ## report the GitHub App setup
	opencode/gh-app.sh status

gh-app-uninstall: ## remove the GitHub App setup
	opencode/gh-app.sh uninstall

##@ Machine bootstrap

sync: ## converge host opencode, Director, session images, web UI, queue drainer + gVisor to the versions.env pins (./sync.sh --check = report-only)
	./sync.sh

brew-bundle-install: ## install the homebrew/Brewfile (macOS only)
	brew bundle --file=homebrew/Brewfile

brew-bundle-update: ## regenerate homebrew/Brewfile from installed packages (macOS only)
	brew bundle dump --file=homebrew/Brewfile --force

##@ Changelog

changelog: ## fold changelog.d/ fragments into CHANGELOG.md (prettier-reflowed) and delete them
	go run ./cmd/factory changelog aggregate
