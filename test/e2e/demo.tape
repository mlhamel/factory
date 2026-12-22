# Issue #1025 — rendered demo of the first-run story: GitHub App setup,
# manifest-first, from fresh state.
#
# One tape, five scenes, the same legs the e2e harness asserts on,
# replayed against a fully local stand-in stack:
#   - scene 1: `source demo/env.sh`, a fresh-state scrub (the App
#     conf/key are repointed at sandbox paths that do not exist yet),
#     and `factory setup` → no credentials: the manual path on screen,
#     with the exact account/organization guidance, Only select
#     repositories (never All repositories) and the owner-approval
#     caveat
#   - scene 2: the surrogate pairing walk — the same GitHub App
#     manifest flow a human completes in a browser, played against the
#     api stub (which answers with pinned demo constants): fetch the
#     creation form, submit the manifest (the request GitHub asks the
#     owner to consent to), convert the single-use code, and record
#     the returned pair — private key + App id conf, both mode 600.
#     Nothing here bypasses the consent step; the stand-in only stands
#     in for github.com
#   - scene 3: real setup with the recorded pair (credentials verified,
#     repo-scoped token minted, `setup ready`), the idempotent re-run
#     (still ready), and `--check` (on the demo host the stubbed units
#     never run, so the check lands `action required (1)` — the report
#     itself is the point)
#   - scene 4: the negative leg — a bogus App id is a recorded pair
#     that cannot mint; factory stops classified, nothing mutated
#   - scene 5: the interactive provider selection (empty
#     FACTORY_SETUP_NO_PROMPTS turns the prompts back on: provider,
#     model, masked key)
#
# No real credentials, no network, no disposable real repo: the tape's
# only dependency is `source demo/env.sh`, which rebuilds the sandbox
# (bare origin.git + clone + api stub + fake App key) from scratch each
# render. Everything on screen is demo tooling answering with pinned
# demo constants under the real factory binary; typed lines carry
# variables (never expanded paths), and the only path that ever renders
# expanded is the stand-in's pinned sandbox.
#
# The Waits are content-based: every leg releases when its recorded
# outcome lands in the screen buffer (and doubles as a watchdog — a
# missing literal fails the render). vhs 0.11.0 semantics:
#   Wait[Line|Screen][@<timeout>] /<regexp>/
# A bare Wait scopes to the current (cursor) line and, with no regex,
# to the default `>$` prompt pattern; +Screen matches absolute buffer
# rows 0..rows-1 — the FIRST ~46 lines printed since the last `clear`
# (CSI 3J resets the buffer), never the viewport tail and never
# scrollback. Each leg therefore starts from a `clear`, and any leg
# whose waited literals would land past line ~45 (the check report is
# 54 lines) is piped through `tail` so its decision rows sit inside
# the matchable window. Interactive prompts (which end in `:`, not
# the `>$` pattern) get their own line patterns.
#
# Typed lines that carry quotes are wrapped in backticks: vhs 0.11.0
# lexes backtick, single quote and double quote as equivalent string
# delimiters with no escape processing (a token ends at its opening
# delimiter or a newline), so one backtick token carries curl/python
# quoting verbatim. No typed line contains a backtick.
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

# scene 1 — fresh state: no credentials, so no mint ceremony on the
# normal path. The scrub overrides env.sh's seeded App conf/key with
# sandbox paths that do not exist yet, putting setup on the
# manual-guidance branch — the exact flow a first-run operator sees.
Type "source demo/env.sh"
Enter
Wait+Screen@20s /api stub at/

Type "unset GITHUB_APP_ID GITHUB_APP_CONF"
Enter
Type "export GITHUB_APP_CONF=$DEMO_SANDBOX/github-app.conf GITHUB_APP_KEY_FILE=$DEMO_SANDBOX/github-app.key"
Enter

# no credentials yet → factory prints the manual path: register at
# github.com/settings/apps/new (pinned permissions), install for the
# exact account or organization with Repository access → only select
# repositories (never All repositories) — and an organization-owned
# repo may need owner approval
Type "$FACTORY_BIN setup"
Enter
Wait+Screen@15s /no credentials yet/
Wait+Screen@15s /only select repositories/
Wait+Screen@15s /never All repositories/
Wait+Screen@15s /owner may have to approve/

Sleep 2s
Type "clear"
Enter

# scene 2 — the surrogate pairing walk, the e2e harness's exact
# recipe. The creation form first…
Type `curl -sS -w 'form: %{http_code}' -o $DEMO_SANDBOX/form.html $GITHUB_API/settings/apps/new?state=demo0123456789abcdef && grep -o 'Create the demo GitHub App' $DEMO_SANDBOX/form.html`
Enter
Wait+Screen@15s /form: 200/
Wait+Screen@15s /Create the demo GitHub App/

Sleep 2s
Type "clear"
Enter

# …then the manifest POST: redirected to the callback with a
# single-use code, and the stand-in records the owner's consent (the
# step github.com would ask for)
Type `curl -sS -i -X POST --data-urlencode 'manifest={"name":"mlhamel-factory-agent","redirect_url":"http://127.0.0.1/github-app/callback?state=demo0123456789abcdef"}' $GITHUB_API/settings/apps/new?state=demo0123456789abcdef | grep -e ^HTTP -e ^Location -e 'Consent granted'`
Enter
Wait+Screen@15s /code=democode-1/
Wait+Screen@15s /Consent granted/

Sleep 2s
Type "clear"
Enter

# …and the code-to-credential conversion
Type `curl -sS -X POST -H 'Accept: application/vnd.github+json' -d '{}' -w 'converted: %{http_code}' -o $DEMO_SANDBOX/conv.json $GITHUB_API/app-manifests/democode-1/conversions`
Enter
Wait+Screen@15s /converted: 201/

Sleep 2s
Type "clear"
Enter

# record exactly what the conversion returned: pem to the key file,
# App id + bot user to the conf — both mode 600
Type `python3 -c 'import json,os,sys; c=json.load(open(sys.argv[1])); nl=chr(10); open(sys.argv[2],"w").write(c["pem"]); open(sys.argv[3],"w").writelines(["GITHUB_APP_ID=%d"%c["id"],nl,"QUEUE_BOT_USER=%s[bot]"%c["slug"],nl]); os.chmod(sys.argv[2],0o600); os.chmod(sys.argv[3],0o600); print("recorded: id",c["id"],"bot user",c["slug"]+"[bot]")' $DEMO_SANDBOX/conv.json $GITHUB_APP_KEY_FILE $GITHUB_APP_CONF`
Enter
Wait+Screen@15s /recorded: id 771/

Sleep 2s
Type "clear"
Enter

# scene 3 — real setup, now with the recorded pair
Type "$FACTORY_BIN setup"
Enter
Wait+Screen@15s /credentials verified/
Wait+Screen@15s /setup ready/

Sleep 2s
Type "clear"
Enter

# idempotent re-run — the same command, still ready
Type "$FACTORY_BIN setup"
Enter
Wait+Screen@15s /setup ready/

Sleep 2s
Type "clear"
Enter

# the check report — on the demo host the stubbed units never run, so
# the check lands `action required (1)` with the units fix on screen;
# the report itself is the point. Piped through `tail -22`: the report
# is 54 lines and +Screen only sees the first ~46 lines since the
# clear, so the last 22 rows — report banner through the units fix and
# the final count — carry every literal this leg waits on, inside the
# matchable window
Type "$FACTORY_BIN setup --check 2>&1 | tail -22"
Enter
Wait+Screen@20s /queue: setup report/
Wait+Screen@20s /units: action required/
Wait+Screen@20s /queue: setup action required/

Sleep 2s
Type "clear"
Enter

# scene 4 — negative leg: a bogus App id is a recorded pair that
# cannot mint — factory stops classified (exit 2), the sandbox is
# untouched
Type "env GITHUB_APP_ID=999999999 $FACTORY_BIN setup"
Enter
Wait+Screen@15s /the recorded pair does not mint/

Sleep 2s
Type "clear"
Enter

# scene 5 — interactive provider selection (empty
# FACTORY_SETUP_NO_PROMPTS turns the prompts back on: provider,
# model, masked key)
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
