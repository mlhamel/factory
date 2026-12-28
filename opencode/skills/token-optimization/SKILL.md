---
name: token-optimization
description: Use when sessions burn excessive tokens or hit context limits, when tool searches ingest junk, or when tuning model routing, tool-output caps, and cost/latency; covers .gitignore/.ignore ingestion boundaries, schema-not-dataset payloads, session discipline, and the oc-tokens audit loop
---

# Token efficiency

Operating protocol for minimizing token consumption, API cost, and latency in
opencode sessions. The loop: **measure → find the outlier → fix → re-measure.**

## 1. Measure first: `bin/oc-tokens`

`~/.config/opencode/bin/oc-tokens` turns opencode's SQLite session DB into a
report: top sessions by input tokens, spirals (sessions above a message-count
threshold, default 50), per-agent/model efficiency, and baselines. Read-only;
`--days`, `--spiral`, `--db` flags.

Run it weekly and after any agent/model change. Aim for sessions around 8
messages; use the report to spot outliers. Every fix below should trace back
to a number in this report.

## 2. Ingestion boundaries

opencode's `grep`/`glob` run on ripgrep, which respects `.gitignore` by
default — files excluded from git are excluded from tool search. There is no
`.opencodeignore`; control ingestion through:

- `.gitignore` — the primary mechanism.
- `.ignore` — ripgrep-specific overrides; `!pattern` lines re-include what
  `.gitignore` excludes.

Keep build artifacts (`target/`, `dist/`, `build/`, lockfiles), binaries and
media, and bulky generated/static data out of search context. For repos where
gitignoring is wrong (data must be committed), prefer a committed `.ignore` if
the tooling supports it, or scope searches to `src/`-style subtrees.

**Golden rule for large datasets:** never let the agent read a full database
dump (hundreds of star systems, ship variants, trade tables). Provide a 3–5
line schema representation instead:

```rust
// schema, not dataset
pub struct SystemData {
    pub id: u32,
    pub name: String,
    pub coordinates: [f32; 2],
    pub jump_links: Vec<u32>,
}
```

## 3. Session discipline

- **Feature-scoped sessions**: end or fork the thread once a unit of work
  finishes. A 40-turn history resends every prior file dump on every turn —
  exponential growth.
- **Commit-and-reset cycle**: define requirement → implement + tests →
  commit → fresh session for the next task.
- Use `/session-handoff` to checkpoint a long thread before resetting it.
- **State outlives the session**: the SSSM execution rules persist task state
  in `.opencode/STATE.md` (goal, progress, artifacts, next action, blockers),
  so the essentials survive compaction and thread resets instead of living
  in the transcript.
- Enforcement: the `session-nudger` plugin injects a one-shot nudge
  (recommend `/session-handoff`, fresh session) each time a session
  crosses a new multiple of the 50-message spiral bar; tune with
  `SESSION_NUDGER_THRESHOLD`, disable with `SESSION_NUDGER=0`.

## 4. Payload minimization

- **Interface over implementation**: send trait/function signatures, not the
  500-line implementations behind them:

  ```rust
  // pass this
  pub trait PilotController {
      fn apply_thrust(&mut self, heading: f32, power: f32);
  }

  // not the 500-line controller implementation
  ```

- **Targeted tool invocation**: paste `cargo check` error snippets or
  compiler excerpts, never whole file buffers.
- **Tool-output caps**: `"tool_output": { "max_lines": ..., "max_bytes": ... }`
  in `opencode.json` truncates oversized tool results (full output is written
  to a file the agent can read in slices) — tight enough to force targeted
  reads, loose enough to keep useful command output intact.

## 5. Model routing

Divide labor by model strength; pin per agent via `model:` frontmatter.

| Responsibility                              | Model                                   | Where                                          |
| ------------------------------------------- | --------------------------------------- | ---------------------------------------------- |
| Heavy build work                            | `ollama/glm-5.3:cloud`                  | `agents/build-no-flash.md`                     |
| Fast build work (default)                   | `ollama/glm-5.3-flash:cloud`            | global default                                 |
| Local build + local Q&A                     | `ollama/qwen3:4b`                       | `agents/build-local.md`, `agents/ask-local.md` |
| Mini-build work                             | `ollama/inkling-2-small:cloud`          | `agents/build-mini.md`                         |
| Independent review, diagrams (cross-family) | `ollama/deepseek-v4.1-flash:1214-cloud` | `agents/review.md`, `agents/diagrams.md`       |
| Routine internal tasks (titles, summaries)  | `ollama/glm-5.3-flash:cloud`            | `agents.title.model` in `opencode.json`        |

## 6. Gateway

All traffic flows through one local OpenAI-compatible endpoint (ollama at
`http://localhost:11434/v1`), so models swap without touching opencode config.
If response caching or provider-side prefix caching becomes necessary, LiteLLM
(Redis-backed, port 8000) can slot in between opencode and the providers
without any other change.
