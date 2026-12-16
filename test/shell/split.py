#!/usr/bin/env python3
"""Split test/shell/run.sh into runner + cases/<nn>-<subject>.sh (issue #848).

Mechanics (line indices printed 1-based):
- sections = the 44 subject banners; the 7 runner banners + the tail stay;
- the 6 cross-subject helpers are hoisted into the runner, each carrying its
  def-specific comment only when that comment travels (decision table);
- case files carry the SC2329 file directive, their defs and their run_case
  regs; sourcing order (nn prefix) = execution order = census order;
- the snapshot header grows a cases/ copy (issue #175 invariance).

Blank policy: trailing blanks at section ends are trimmed; at each hoist
removal point, the blank run around the hole is collapsed to one blank —
blank collapse NEVER happens elsewhere (heredoc bodies are protected).

Lint directives come from the lint matrix (issue #848): file-wide SC1091 on
the runner (44 sources shellcheck cannot follow), targeted SC2034 before
GO_PIN and the two GV_TEST_* hoisted lines, file-wide SC2034 (one line after
the SC2329 directive) on 22 case files, targeted SC2153 in 7 case files —
above the first physical line of the flagged command, never between its
continuation lines. The case-25 snapshot cases/ fix is baked into its body.

Every source line is placed or explicitly dropped; census cross-checks are
hard failures, not warnings. Source = the pre-split monolith (git show
MONO_SHA, or --mono PATH) — never the tree's run.sh, which stays --install's
destination with its mode preserved.
"""
import re
import shutil
import subprocess
import sys
from pathlib import Path

REPO = Path("/home/mlhamel/src/github.com/mlhamel/factory")
RUNSH = REPO / "test/shell/run.sh"
CEN = Path("/tmp/opencode/census-848")
OUT = CEN / "out"
STAGE_RUN = OUT / "run.sh"
STAGE_CASES = OUT / "cases"
SC_SHELL = "# shellcheck shell=bash"
SC_DIRECTIVE = (
    "# shellcheck disable=SC2329  # case functions are invoked indirectly via run_case"
)
SC2034 = "# shellcheck disable=SC2034"
SC2153 = "# shellcheck disable=SC2153"
MONO_SHA = "bd5450c62f49ebd96c63bd84fc76300c2a436471"

# case files with an unused-assignment flow SC2034 flags (lint matrix)
SC2034_FILES = frozenset({
    "07-go-install-setup-go-step.sh",
    "10-bin-oc-tokens.sh",
    "12-openhands-openhands.sh",
    "13-banner.sh",
    "14-cmd-factory-go-sign-e2e.sh",
    "16-status.sh",
    "18-opencode-web.sh",
    "20-opencode-gh-app-host-helper-fallback.sh",
    "21-repo-hygiene-tracked-scripts-keep-their-executable-bit.sh",
    "22-test-e2e-scratch-root.sh",
    "25-suite-header-self-snapshot-exec-issue-175.sh",
    "29-docker-session-run-dry-run-mints-no-real-token.sh",
    "30-613-the-docker-mode-drainer-hands-the-script-its-own-stamp-and.sh",
    "31-docker-session-run-queue-docker-runtime-passthrough.sh",
    "33-docker-egress-fence-per-session-internal-net-allow-list.sh",
    "34-docker-build-make-docker-build-builds-the-session-images.sh",
    "37-opencode-bin-lint-dockerfiles-dockerfile-hadolint-issue-594.sh",
    "38-opencode-bin-lint-workflows-actions-config-zizmor-issue-595.sh",
    "39-docker-gvisor.sh",
    "42-label-state-issue-678-queue-label-state-machine.sh",
    "43-scripts-release-build.sh",
    "44-install.sh",
})

# SC2153 sites: (case file, first-physical-line anchor, expected anchor hits);
# the directive (anchor indentation + SC2153) goes above the first hit
SC2153_TARGETS = {
    "07-go-install-setup-go-step.sh": [(
        '  GO_VERSION="${GO_PIN}"'
        ' GO_PREFIX="${CASE_HOME}/go"'
        ' GO_BIN_DIR="${CASE_HOME}/bin" \\',
        8,
    )],
    "11-bin-oh-fix.sh": [(
        '  OH_FIX_ROOT="${CASE_HOME}/org" OH_CANVAS_UID="$(id -u)"'
        ' bash "${ROOT}/opencode/bin/oh-fix" "${root}"'
        ' > "${CASE_HOME}/out.log" 2> "${CASE_HOME}/err.log"',
        1,
    )],
    "36-opencode-bin-lint-renames-rename-residue-lint-issue-178.sh": [(
        '  cp "${ROOT}/opencode/bin/lint-renames" "${root}/"',
        2,
    )],
    "37-opencode-bin-lint-dockerfiles-dockerfile-hadolint-issue-594.sh": [(
        '  cp "${ROOT}/opencode/bin/lint-dockerfiles" "${root}/"',
        1,
    )],
    "38-opencode-bin-lint-workflows-actions-config-zizmor-issue-595.sh": [(
        '  cp "${ROOT}/opencode/bin/lint-workflows" "${root}/"',
        1,
    )],
    "40-opencode-bin-lint-blockquotes-markdown-blockquote-continuation.sh": [(
        '  cp "${ROOT}/opencode/bin/lint-blockquotes" "${root}/"',
        1,
    )],
    "41-opencode-bin-lint-hooks-prek-hooks-lint-issue-780.sh": [(
        '  cp "${ROOT}/opencode/bin/lint-hooks" "${root}/"',
        1,
    )],
}

# the case-25 snapshot fix (issue #175): 3 lines after each run.sh cp site
BAKE25_FILE = "25-suite-header-self-snapshot-exec-issue-175.sh"
BAKE25 = [
    (
        '  cp -- "${ROOT}/test/shell/run.sh" "${child_run}"',
        [
            "  # The runner sources cases/ next to the script file (issue #848): a suite",
            "  # copy without its cases tree cannot reach its aggregate line.",
            '  cp -R -- "${ROOT}/test/shell/cases" "${CASE_HOME}/cases"',
        ],
    ),
    (
        '  cp -- "${ROOT}/test/shell/run.sh" "${diverged_snapshot}"',
        [
            "  # The trusted-inherited snapshot ($0 == RUN_SH_SNAPSHOT_PATH) skips the",
            "  # re-snapshot, so it sources cases/ next to itself too (issue #848).",
            '  cp -R -- "${ROOT}/test/shell/cases" "${TMPDIR}/opencode/run-sh/cases"',
        ],
    ),
]

BANNER_RE = re.compile(r"^# --- ")
DEF_RE = re.compile(r"^([A-Za-z_][A-Za-z0-9_]*)\(\) \{$")
HEREDOC_RE = re.compile(r"<<(-?)\s*(['\"]?)([A-Za-z_][A-Za-z0-9_]*)\2")

RUNNER_PREFIXES = (
    "# --- assertions (set",
    "# --- per-case sandbox",
    "# --- PATH surgery",
    "# --- stubs (written into",
    "# --- setup-wsl2.sh stubs",
    "# --- queue unit helpers",
    "# --- runner ",
)
HOIST = [  # (name, def-specific comment travels?)
    ("stub_sudo_passthrough", False),
    ("stub_sudo_locked", True),
    ("install_host_app_files", True),
    ("require_jq", True),
    ("gvisor_fixture", True),
    ("stub_gvisor_curl", True),
]

NEW_SNAP_COMMENT = """# The suite runs for minutes while the repo keeps changing; on every start,
# exec a byte-identical snapshot first — a mktemp directory holding a copy
# of run.sh AND of the sourced cases/ — so bash never parses shifting bytes
# (issue #175: a mid-run edit of run.sh used to truncate the run to exit 0
# with no aggregate line; the snapshot covers the cases/ files the same way,
# issue #848). RUN_SH_SCRIPT carries the original path for ROOT below. Only
# the exec-ed snapshot removes itself on exit: the parent exports its path
# as RUN_SH_SNAPSHOT_PATH and $0 must match it byte-for-byte — any inherited
# RUN_SH_SNAPSHOT=1 without that match re-snapshots instead (issue #79).
# Case subshells replace the EXIT trap in new_case, and stray fires
# elsewhere only unlink the copy bash is already reading through an open fd."""

NEW_SNAP_BODY = """  run_sh_self="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)/$(basename -- "${BASH_SOURCE[0]}")"
  run_sh_snapdir="${TMPDIR:-/tmp}/opencode/run-sh"
  mkdir -p "${run_sh_snapdir}"
  run_sh_snap="$(mktemp -d "${run_sh_snapdir}/run-sh.XXXXXX")"
  cp -- "${run_sh_self}" "${run_sh_snap}/run.sh" ||
    { echo "snapshot: could not copy run.sh" >&2; exit 1; }
  cp -R -- "$(dirname -- "${run_sh_self}")/cases" "${run_sh_snap}/cases" ||
    { echo "snapshot: could not copy cases/" >&2; exit 1; }
  export RUN_SH_SNAPSHOT=1 RUN_SH_SCRIPT="${run_sh_self}" \\
    RUN_SH_SNAPSHOT_PATH="${run_sh_snap}/run.sh"
  exec bash "${run_sh_snap}/run.sh" "$@\""""

NEW_SNAP_TRAP = '  trap \'rm -rf -- "$(dirname -- "$0")"\' EXIT'

HEADER_NOTE = """# The case sections live in test/shell/cases/<nn>-<subject>.sh, one file per
# subject banner (issue #848); the runner sources them in file-number order
# at the bottom, and sourcing order is execution order."""

SOURCE_BANNER = (
    "# --- case files: sourced in census order; sourcing order = execution order ---"
)


def die(msg):
    raise SystemExit(f"split.py: FAIL: {msg}")


def find_col0_def_end(lines, start, slug):
    """`name() {` at col-0 `start` -> index of its closing col-0 `}`.

    Heredoc bodies are skipped so a bare `}` inside them cannot close early.
    """
    pending = None
    for j in range(start + 1, len(lines)):
        line = lines[j]
        if pending is None:
            if line == "}":
                return j
            m = HEREDOC_RE.search(line)
            if m:
                pending = m.group(3)
        elif line.rstrip() == pending:
            pending = None
    die(f"no closing '}}' for def at line {start + 1} ({slug})")


def slugify(subject_text):
    t = re.sub(r"\s*\(#\d+\)", "", subject_text)
    t = re.sub(r"\b\.sh\b", "", t)
    return re.sub(r"[^a-z0-9]+", "-", t.lower()).strip("-")


def collapse_at_marks(body, marks):
    """Collapse blank runs to one blank ONLY where a hoist hole sits."""
    out = list(body)
    dropped = 0
    for m in sorted(marks, reverse=True):
        if m == 0 or m >= len(out):
            continue
        b = 0
        k = m - 1
        while k >= 0 and out[k][1] == "":
            b += 1
            k -= 1
        a = 0
        k = m
        while k < len(out) and out[k][1] == "":
            a += 1
            k += 1
        if b + a >= 2:
            drop = (b + a) - 1
            start_blank = m - b
            # remove `drop` blanks from the run spanning the mark
            removed = 0
            new_item = []
            for j, (si, tt) in enumerate(out):
                if start_blank <= j < start_blank + (b + a):
                    if removed < drop and tt == "":
                        removed += 1
                        continue
                new_item.append((si, tt))
            out = new_item
            dropped += drop
    return out, dropped


def main():
    argv = sys.argv[1:]
    if "--mono" in argv:
        i0 = argv.index("--mono")
        if i0 + 1 >= len(argv):
            die("--mono needs a path argument")
        mono_path = Path(argv[i0 + 1])
        text = mono_path.read_text()
        print(f"mono source: {mono_path}")
    else:
        proc = subprocess.run(
            ["git", "-C", str(REPO), "show", f"{MONO_SHA}:test/shell/run.sh"],
            capture_output=True,
        )
        if proc.returncode != 0:
            die(
                "git show mono failed: "
                + (proc.stderr or proc.stdout).decode(errors="replace")
            )
        text = proc.stdout.decode()
        print(f"mono source: git show {MONO_SHA}")
    install = "--install" in argv
    if "\r" in text:
        die("CRLF in run.sh: unexpected")
    lines = text.split("\n")
    if lines and lines[-1] == "":
        lines.pop()
    n = len(lines)
    print(f"source lines: {n}")

    # ---- banners ------------------------------------------------------------
    bidx = [i for i in range(n) if BANNER_RE.match(lines[i])]
    if len(bidx) != 51:
        die(f"expected 51 banners, found {len(bidx)}")
    runner_banners = {}
    for pref in RUNNER_PREFIXES:
        hits = [i for i in bidx if lines[i].startswith(pref)]
        if len(hits) != 1:
            die(f"runner banner {pref!r} matched {len(hits)}x")
        runner_banners[pref] = hits[0]
    subject_banners = [i for i in bidx if i not in set(runner_banners.values())]
    if len(subject_banners) != 44:
        die(f"expected 44 subject banners, found {len(subject_banners)}")

    tail_start = next(
        (i for i, l in enumerate(lines) if l.startswith('echo "shell tests: ')), None
    )
    if tail_start is None:
        die("aggregate echo line not found")

    first_subject = subject_banners[0]
    bounds = []
    for s in subject_banners:
        following = [i for i in bidx if i > s]
        e = following[0] if following else tail_start
        if e > tail_start:
            e = tail_start
        bounds.append((s, e))

    # ---- hoist spans (spans recomputed here, never hard-coded) --------------
    hoist = {}
    for name, travel in HOIST:
        starts = [i for i in range(n) if lines[i] == f"{name}() {{"]
        if len(starts) != 1:
            die(f"{name}() {{ matched {len(starts)}x")
        s = starts[0]
        e = find_col0_def_end(lines, s, name)
        c = s
        if travel:
            while (
                c > 0
                and lines[c - 1].startswith("#")
                and not BANNER_RE.match(lines[c - 1])
                and lines[c - 1] != SC_DIRECTIVE
            ):
                c -= 1
        block = lines[c : e + 1]
        if name == "stub_sudo_passthrough" and len(block) != 17:
            die(f"stub_sudo_passthrough span is {len(block)} lines, expected 17")
        if name == "stub_sudo_locked" and len(block) != 13:
            die(f"stub_sudo_locked span is {len(block)} lines, expected 13")
        hoist[name] = {
            "def_start": s,
            "def_end": e,
            "span": range(c, e + 1),
            "block": block,
        }
        cm = f"cm {c + 1}-{s}" if c < s else "no cm"
        print(f"hoist {name}: {cm}, def {s + 1}-{e + 1} ({len(block)} lines)")
    hoisted = set()
    for h in hoist.values():
        hoisted |= set(h["span"])

    # ---- census inputs ------------------------------------------------------
    reg_home = {}
    for row in (CEN / "reg-home.tsv").read_text().splitlines():
        if not row.strip():
            continue
        ln, fn, sect = row.split("\t", 2)
        reg_home[int(ln)] = (fn, sect.rstrip())
    case_defs = {}
    for row in (CEN / "case-defs.txt").read_text().splitlines():
        if not row.strip():
            continue
        ln, d = row.split(":", 1)
        case_defs[int(ln)] = d.strip()
    print(f"census: {len(reg_home)} regs, {len(case_defs)} case-def rows")

    # ---- extract sections ---------------------------------------------------
    case_files = []
    found_reg = {}
    found_def = {}
    for k, (s, e) in enumerate(bounds):
        subject_text = lines[s][len("# --- ") :]
        slug = slugify(subject_text)
        idxs = [i for i in range(s, e) if i not in hoisted]
        while idxs and lines[idxs[-1]] == "":
            idxs.pop()
        nn = k + 1
        marks = []  # positions in body where a hoist hole sits
        regs, defs = 0, 0
        j = 0
        spans_here = sorted(
            set(h["span"])
            for h in hoist.values()
            if s <= min(h["span"]) < e
        )
        spans_here = [sorted(sp) for sp in spans_here]
        body = []
        marks_pending = list(spans_here)
        for src_i in idxs:
            while marks_pending and marks_pending[0][0] < src_i:
                marks.append(len(body))
                marks_pending.pop(0)
            body.append((src_i, lines[src_i]))
        if marks_pending:
            die(f"hoist span at section end in {slug}: {marks_pending[0]}")

        # strict top-level classification
        j = 0
        while j < len(idxs):
            i = idxs[j]
            line = lines[i]
            if line == "" or line.startswith("#"):
                j += 1
                continue
            m = DEF_RE.match(line)
            if m:
                de = find_col0_def_end(lines, i, slug)
                if de >= e:
                    die(f"def at {i + 1} closes past section end in {slug}")
                defs += 1
                found_def[i + 1] = (m.group(1), slug, nn)
                while j < len(idxs) and idxs[j] <= de:
                    j += 1
                continue
            if re.match(r"^run_case\s", line.rstrip().rstrip("\\").rstrip()):
                t = j
                grp = 1
                while lines[idxs[t]].rstrip().endswith("\\"):
                    t += 1
                    if t >= len(idxs):
                        die(f"run_case continuation past end in {slug} @{i + 1}")
                    grp += 1
                regs += 1
                found_reg[i + 1] = (slug, nn, grp)
                j = t + 1
                continue
            die(f"unexpected top-level line in {slug} at {i + 1}: {line!r}")

        body, seam_dropped = collapse_at_marks(body, marks)
        case_files.append(
            {
                "nn": nn,
                "slug": slug,
                "banner": subject_text.rstrip(" -"),
                "body": body,
                "defs": defs,
                "regs": regs,
                "seam": seam_dropped,
            }
        )
        print(
            f"case {nn:02d}-{slug}.sh body={len(body)} defs={defs}"
            f" regs={regs} seam-dropped={seam_dropped}"
        )

    # body is already banner-first: idxs[0] is the banner, the rest follows
    # in source order

    # ---- census cross-checks (hard) ------------------------------------------
    src_to_file = {}
    for cf in case_files:
        for src_i, t_ in cf["body"]:
            if t_.strip():
                src_to_file[src_i] = (cf["nn"], cf["slug"])

    # reg rows: every census reg must land in its census section
    for ln, (fn, sect) in sorted(reg_home.items()):
        if ln not in found_reg:
            die(f"census reg line {ln} ({fn}) not classified as run_case")
        slug, nn, grp = found_reg[ln]
        census_sect = sect.rstrip(" -")
        census_line = next(
            (i for i in bidx if lines[i][len("# --- ") :].rstrip(" -") == census_sect),
            None,
        )
        if census_line is None:
            die(f"census section text not matched to banner: {sect[:50]!r}")
        want = next(k + 1 for k, (s2, e2) in enumerate(bounds) if s2 == census_line)
        if want != nn:
            die(
                f"reg line {ln} ({fn}): census section {want} ({census_sect[:32]})"
                f" != extracted {nn} ({slug})"
            )
    if len(found_reg) != len(reg_home):
        die(f"regs classified {len(found_reg)} != census {len(reg_home)}")

    # case-defs rows: section rows must land in that section; runner rows are
    # outside the 44 sections and are counted as ignored
    ignored_runner_defs = []
    placed_rows = []
    for ln, d in case_defs.items():
        in_section = next(
            ((k + 1) for k, (s2, e2) in enumerate(bounds) if s2 <= ln - 1 < e2), None
        )
        if in_section is None:
            ignored_runner_defs.append(ln)
            continue
        if ln not in found_def:
            die(f"census case-def line {ln} ({d.split('(', 1)[0]}) not extracted")
        name, slug, nn = found_def[ln]
        if in_section != nn:
            die(
                f"case-def line {ln} ({name}): census section {in_section}"
                f" != extracted {nn} ({slug})"
            )
        placed_rows.append(ln)
    if len(placed_rows) + len(ignored_runner_defs) != len(case_defs):
        die(
            f"census case-def rows {len(placed_rows)} placed +"
            f" {len(ignored_runner_defs)} runner-region != {len(case_defs)}"
        )
    print(f"census runner-region case-defs ignored: {len(ignored_runner_defs)}")

    # ---- runner -------------------------------------------------------------
    rcr_start = runner_banners["# --- runner "]
    rc_def = next(
        i for i, l in enumerate(lines) if l == "run_case() {" and i > rcr_start
    )
    rc_end = find_col0_def_end(lines, rc_def, "run_case")
    # the runner def region is bounded by the next banner after its closing }
    rcr_next = next(i for i in bidx if i > rc_end)
    rcr = lines[rcr_start : rc_end + 1]
    if rc_next_between(lines, rc_end, rcr_next):
        die("unexpected content between run_case def and next banner")
    head = lines[:first_subject]

    def one(needle, prefix=False):
        hits = [
            i for i, l in enumerate(head)
            if (l.startswith(needle) if prefix else l == needle)
        ]
        if len(hits) != 1:
            die(f"anchor {needle!r} matched {len(hits)}x in head")
        return hits[0]

    i_cm = one('# The suite runs for minutes', prefix=True)
    i_if = one('if [ -n "${RUN_SH_SNAPSHOT:-}" ] &&')
    i_trap = one('  trap \'rm -f -- "$0"\' EXIT')
    i_body_a = one(
        '  run_sh_self="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" '
        '&& pwd)/$(basename -- "${BASH_SOURCE[0]}")"'
    )
    i_body_b = one('  exec bash "${run_sh_snapshot}" "$@"')
    i_setu = one("set -u")
    if not (i_setu < i_cm < i_if <= i_trap <= i_body_a < i_body_b):
        die("snapshot block anchor order broken")
    if head[i_body_b + 1] != "fi":
        die("snapshot guard close not found (expected 'fi' after exec body)")

    new_head = []
    i = 0
    while i < len(head):
        if i == i_cm:
            new_head.extend(NEW_SNAP_COMMENT.split("\n"))
            i = i_if
            continue
        if i == i_trap:
            new_head.append(NEW_SNAP_TRAP)
            i += 1
            continue
        if i == i_body_a:
            new_head.extend(NEW_SNAP_BODY.split("\n"))
            i = i_body_b + 1
            continue
        if i == i_body_b + 1:
            new_head.append("fi")
            new_head.append("")
            new_head.extend(HEADER_NOTE.split("\n"))
            i += 1
            continue
        new_head.append(head[i])
        i += 1

    hoist_block = [
        "# --- cross-subject helpers (hoisted from case sections, issue #848) ---------",
        "",
    ]
    for name, _ in sorted(HOIST, key=lambda hn: hoist[hn[0]]["def_start"]):
        hoist_block.extend(hoist[name]["block"])
        hoist_block.append("")

    src_block = [SOURCE_BANNER, ""]
    src_block.append(
        'CASES_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/cases" && pwd)"'
    )
    for cf in case_files:
        src_block.append(f'source "${{CASES_DIR}}/{cf["nn"]:02d}-{cf["slug"]}.sh"')

    runner = []
    runner.extend(new_head)
    runner.append("")
    runner.extend(hoist_block)
    runner.extend(rcr)
    runner.append("")
    runner.extend(src_block)
    runner.append("")
    runner.extend(lines[tail_start:])

    def insert_above(rows, anchor, want, extra, tag):
        hits = [i for i, l in enumerate(rows) if l.startswith(anchor)]
        if len(hits) != want:
            die(
                f"runner anchor {tag}: {anchor!r} matched"
                f" {len(hits)}x (want {want})"
            )
        rows[hits[0] : hits[0]] = extra

    def insert_below(rows, anchor, want, extra, tag):
        hits = [i for i, l in enumerate(rows) if l.startswith(anchor)]
        if len(hits) != want:
            die(
                f"runner anchor {tag}: {anchor!r} matched"
                f" {len(hits)}x (want {want})"
            )
        rows[hits[0] + 1 : hits[0] + 1] = extra

    insert_below(
        runner,
        SC_DIRECTIVE,
        1,
        [
            "# 44 case sources resolve at runtime (cases/ order = execution order,",
            "# copied into the snapshot; shellcheck cannot follow them).",
            "# shellcheck disable=SC1091",
        ],
        "sc1091",
    )
    insert_above(
        runner, 'GO_PIN="$(. "${ROOT}/versions.env"', 1, [SC2034], "go-pin"
    )
    insert_above(
        runner, '  GV_TEST_VER="${ver}"', 1, ["  " + SC2034], "gv-ver"
    )
    insert_above(
        runner,
        '  GV_TEST_SHA="$(sha512sum "${GVISOR_TEST_TARBALL}"',
        1,
        ["  " + SC2034],
        "gv-sha",
    )
    runner_n = len(runner)
    print(f"runner lines: {runner_n}")
    if runner_n >= 1200:
        die(f"runner {runner_n} >= 1200")

    # ---- stage ---------------------------------------------------------------
    OUT.mkdir(parents=True, exist_ok=True)
    if STAGE_CASES.exists():
        for old in STAGE_CASES.glob("*.sh"):
            old.unlink()
    else:
        STAGE_CASES.mkdir(parents=True)
    big = []
    for cf in case_files:
        path = STAGE_CASES / f'{cf["nn"]:02d}-{cf["slug"]}.sh'
        fname = path.name
        body = [t_ for _, t_ in cf["body"]]
        if fname == BAKE25_FILE:
            for anchor, extra in BAKE25:
                hits = [i for i, l in enumerate(body) if l.startswith(anchor)]
                if len(hits) != 1:
                    die(f"case-25 bake anchor {anchor!r} matched {len(hits)}x")
                body[hits[0] + 1 : hits[0] + 1] = extra
            print("case-25: snapshot cases/ fix baked (2 sites)")
        if fname in SC2153_TARGETS:
            for anchor, want in SC2153_TARGETS[fname]:
                hits = [i for i, l in enumerate(body) if l.startswith(anchor)]
                if len(hits) != want:
                    die(
                        f"SC2153 anchor in {fname}: {anchor!r} matched"
                        f" {len(hits)}x (want {want})"
                    )
                hit = body[hits[0]]
                indent = hit[: len(hit) - len(hit.lstrip())]
                body[hits[0] : hits[0]] = [indent + SC2153]
        content = [SC_SHELL, SC_DIRECTIVE]
        if fname in SC2034_FILES:
            content.append(SC2034)
        content.append("")
        content.extend(body)
        path.write_text("\n".join(content) + "\n")
        cf["staged_lines"] = len(content) + 1
        if cf["staged_lines"] >= 800:
            big.append((cf["nn"], cf["slug"]))
    if big:
        die(f"case files >= 800 lines: {big}")
    STAGE_RUN.write_text("\n".join(runner) + "\n")

    with (CEN / "manifest.tsv").open("w") as fh:
        for cf in case_files:
            fh.write(
                f'{cf["nn"]:02d}\t{cf["slug"]}\t{cf["staged_lines"]}'
                f'\t{cf["defs"]}\t{cf["regs"]}\t{cf["banner"]}\n'
            )
    print(
        f"staged: runner={runner_n}; {len(case_files)} case files"
        f" max={max(cf['staged_lines'] for cf in case_files)}"
    )
    if install:
        mode = RUNSH.stat().st_mode & 0o777
        shutil.copyfile(STAGE_RUN, RUNSH)
        RUNSH.chmod(mode)
        real = REPO / "test/shell/cases"
        real.mkdir(exist_ok=True)
        for p in sorted(STAGE_CASES.glob("*.sh")):
            shutil.copyfile(p, real / p.name)
            (real / p.name).chmod(0o644)
        print("installed into repo")


def rc_next_between(lines, rc_end, rcr_next):
    return any(lines[i].strip() for i in range(rc_end + 1, rcr_next))


if __name__ == "__main__":
    main()
