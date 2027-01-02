import { test } from "node:test";
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";

test("an independently edited transport corpus fails the production checker", (t) => {
  const dir = mkdtempSync(join(tmpdir(), "responses-corpus-"));
  t.after(() => rmSync(dir, {recursive: true, force: true}));
  const script = "scripts/check-responses-corpus.mjs";
  const copy = "go/provider-transport/testdata/responses-corpus.json";
  for (const file of [script, copy, "go/agent-runtime-provider/openai/testdata/responses-corpus.json"]) {
    mkdirSync(join(dir, dirname(file)), {recursive: true});
    copyFileSync(new URL("../" + file, import.meta.url), join(dir, file));
  }
  const run = (...args) => spawnSync(process.execPath, [join(dir, script), ...args], {encoding: "utf8"});
  assert.equal(run().status, 0);
  const corpus = JSON.parse(readFileSync(join(dir, copy), "utf8"));
  assert.equal(corpus[0].stopReason, "end_turn");
  corpus[0].stopReason = "tool_calls";
  writeFileSync(join(dir, copy), JSON.stringify(corpus, null, 2) + "\n");
  const bad = run();
  assert.equal(bad.status, 1);
  assert.match(bad.stderr, /Responses conformance fixtures diverged/);
  assert.equal(run("--sync").status, 0);
  assert.equal(run().status, 0);

  const original = join(dir, "go/agent-runtime-provider/openai/testdata/responses-corpus.json");
  const cases = JSON.parse(readFileSync(original, "utf8"));
  for (const broken of [cases.filter(t => !t.frames), cases.filter(t => !t.raw), cases.concat(cases[0])]) {
    writeFileSync(original, JSON.stringify(broken));
    assert.equal(run("--sync").status, 1);
    assert.deepEqual(JSON.parse(readFileSync(join(dir, copy), "utf8")), cases);
  }
});
