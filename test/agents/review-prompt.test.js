import { test } from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import url from "node:url";

const root = path.join(
  path.dirname(url.fileURLToPath(import.meta.url)),
  "..",
  "..",
);

const prompt = fs.readFileSync(
  path.join(root, "opencode", "agents", "review.md"),
  "utf8",
);
const flat = prompt.replace(/\s+/g, " ");

test("pins the blocking vs. nit criteria", () => {
  assert.match(prompt, /## Blocking vs\. nit/);
  assert.match(flat, /must never block/);
  assert.match(
    flat,
    /criterion neither documented nor enforced by repo tooling cannot justify REQUEST CHANGES/,
  );
});

test("undeclared formatting is at most a nit", () => {
  assert.match(
    flat,
    /Undeclared formatting is at most `\[nit\]` and must never block/,
  );
  assert.match(
    flat,
    /including prose or code line length when nothing sets a width/,
  );
});

test("carries the undeclared-formatting example", () => {
  assert.match(
    flat,
    /At most `\[nit\]`: lines exceed 80 columns in a repo whose docs state no width rule/,
  );
  assert.match(
    flat,
    /Can block: the repo's `\.prettierrc`, pre-commit hook, or `gofmt` check fails on the diff/,
  );
});

test("verdict gate: nits alone approve", () => {
  assert.match(flat, /REQUEST CHANGES needs at least one blocking finding/);
  assert.match(flat, /nits alone never block/);
});

test("review agent runs without tools", () => {
  assert.match(prompt, /^  edit: deny$/m);
  assert.match(prompt, /^\s*"\*": deny$/m);
  assert.ok(!/"[^"]*": allow/.test(prompt));
  assert.match(prompt, /without shell access/);
  assert.match(prompt, /## Parent: pre-stage the review artifacts/);
  assert.match(flat, /verify against the provided content only/);
  assert.match(
    flat,
    /never a blocking finding and never REQUEST CHANGES by itself/,
  );
  assert.match(flat, /run them and paste the output/);
});
