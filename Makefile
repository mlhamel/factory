# Local parity with the test job in .github/workflows/lint.yml.
# Run `make` to list targets (default), `make test` to run the full suite.

.DEFAULT_GOAL := help

.PHONY: help test openhands openhands-up openhands-down openhands-status \
        openhands-restart openhands-migrate-state openhands-migrate-workspace \
        openhands-help setup opencode-install ollama director oh-fix oc-tokens \
        apt-sources apt-install apt-generate

help:
	@echo 'Targets:'
	@echo '  make test          run the full suite: node tests (plugins, eval, profiles) + shell suite'
	@echo 'Agent Canvas (openhands/openhands.sh):'
	@echo '  make openhands     bring the Canvas up (same as openhands-up)'
	@echo '  make openhands-up / openhands-down / openhands-status / openhands-restart'
	@echo '  make openhands-migrate-state / openhands-migrate-workspace / openhands-help'
	@echo 'Machine bootstrap:'
	@echo '  make setup         full machine bootstrap (./setup.sh)'
	@echo '  make opencode-install   install + symlink the opencode config (opencode/install.sh)'
	@echo '  make ollama        set up the Ollama gateway and models (opencode/setup-ollama.sh)'
	@echo '  make director      set up Director + wiring (opencode/setup-director.sh)'
	@echo 'Maintenance:'
	@echo '  make oh-fix        retake ownership of agent-created files in this repo (opencode/bin/oh-fix)'
	@echo '  make oc-tokens     opencode token usage report (opencode/bin/oc-tokens)'
	@echo '  make apt-sources   configure the third-party apt sources (sudo; apt/sources.sh)'
	@echo '  make apt-install   install the packages listed in apt/Aptfile (sudo)'
	@echo '  make apt-generate  regenerate apt/Aptfile from the installed packages'

test:
	node --test test/plugins/*.test.js
	node --test test/eval/*.test.js
	node --test test/profiles/*.test.js
	bash test/shell/run.sh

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
