# Issue #869 — rendered demo of the e2e harness (test/e2e/run.sh).
#
# One tape, three scenes, same legs the harness asserts on, replayed
# against a fully local stand-in stack:
#   - scene 1: the GitHub App credential-mint ceremony (DEMO_VERBOSE=1)
#   - scene 2: bare-clone `--check` (exit 2, the scaffolds' absent
#     rows), fresh setup (exit 0, `setup ready`), the idempotent
#     re-run (ready), and the negative leg (bogus App id dies with the
#     mint literal, nothing mutated). No push step exists any more
#     (#908): setup writes the scaffolds locally and pushes nothing
#   - scene 3: the interactive provider selection (#857) — provider,
#     model and the masked api key prompt
#
# No real credentials, no network, no disposable real repo: the tape's
# only dependency is `source demo/env.sh`, which rebuilds the sandbox
# (bare origin.git + clone + api stub + fake App key) from scratch each
# render. Everything on screen is demo tooling answering with pinned
# demo constants under the real factory binary.
#
# The Waits are content-based: every leg releases when its recorded
# outcome lands in the screen buffer (and doubles as a watchdog — a
# missing literal fails the render). vhs 0.11.0 semantics:
#   Wait[Line|Screen][@<timeout>] /<regexp>/
# A bare Wait scopes to the current (cursor) line and, with no regex,
# to the default `>$` prompt pattern; +Screen scopes to the buffer's
# TOP rows — absolute rows 0..rows-1 of the current window, NOT the
# visible screen — so content scrolled past those rows never matches.
# Each scene therefore starts with `clear` (CSI 3J resets the window)
# and every leg is shorter than one screen, keeping its outcome
# reachable. Interactive prompts (which end in `:`, not the `>$`
# pattern) get their own line patterns.
#
# Render (vhs does not chdir to the tape's directory — run from here):
#   cd test/e2e && vhs demo.tape
# Pins: vhs 0.11.0, ttyd 1.7.7, ffmpeg 4.1.0, Chromium 158.
Output "demo.gif"

Set Width 1400
Set Height 840
Set FontSize 14
Set FontFamily "DejaVu Sans Mono"
Set Theme "Catppuccin Mocha"
Set Padding 24
Set Margin 0
Set TypingSpeed 12ms
Set Framerate 15

Type "source demo/env.sh"
Enter
Wait+Screen@20s /api stub at/

Type "DEMO_VERBOSE=1 $QUEUE_GH_APP_TOKEN token --repo $DEMO_REPO"
Enter
Wait+Screen@15s /token cached for 30 min/

Sleep 2s
Type "clear"
Enter

# bare-clone --check first — the same fac-check-fresh leg: the repo
# carries none of the scaffolds, so the check demands the full setup
# run. The action count is not pinned (host home state varies); the
# absent rows on screen are the proof.
Type "$FACTORY_BIN setup --check"
Enter
Wait+Screen@15s /action required/

Sleep 2s
Type "clear"
Enter

# fresh setup — everything it does is local scaffolding + remote label
# creates, so the pass ends ready, exit 0
Type "$FACTORY_BIN setup"
Enter
Wait+Screen@15s /setup ready/

Sleep 2s
Type "clear"
Enter

# idempotent re-run — the same command, now ready
Type "$FACTORY_BIN setup"
Enter
Wait+Screen@15s /setup ready/

Sleep 2s
Type "clear"
Enter

# negative leg: a bogus App id is a pair that cannot mint — factory
# stops classified (exit 2), the sandbox is untouched
Type "env GITHUB_APP_ID=999999999 $FACTORY_BIN setup"
Enter
Wait+Screen@15s /the recorded pair does not mint/

Sleep 2s
Type "clear"
Enter

# scene 3 — interactive provider selection (empty FACTORY_SETUP_NO_
# PROMPTS turns the prompts back on: provider, model, masked key)
Type "env FACTORY_SETUP_NO_PROMPTS= $FACTORY_BIN setup"
Enter
Wait@15s /Enter to skip/
Type "anthropic"
Enter
Wait@15s /claude-sonnet-4-5/
Enter
Wait@15s /input hidden/
Type "sk-ant-demo-not-a-real-secret"
Enter
Wait+Screen@10s /key: configured/
Wait@10s
Sleep 6s
