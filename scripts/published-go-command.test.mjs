import assert from "node:assert/strict";
import test from "node:test";

import { runPublishedGoCommand } from "./published-go-command.mjs";

const options = { cwd: "consumer", env: { GOWORK: "off" } };

test("retries a sum.golang.org 404 backed by a transient GitHub fetch failure", async () => {
  const transientFailure = new Error([
    "go mod tidy failed with exit code 1",
    "verifying module: reading https://sum.golang.org/lookup/example/module@v1.2.3: 404 Not Found",
    "not found: example/module@v1.2.3: invalid version: git fetch: fatal: unable to access 'https://github.com/example/module/': Failed to connect to github.com port 443",
  ].join("\n"));
  const calls = [], waits = [], retries = [];
  const result = await runPublishedGoCommand("go", ["mod", "tidy"], options.cwd, options.env, false, {
    runCommand: (...args) => {
      calls.push(args);
      if (calls.length === 1) throw transientFailure;
      return "";
    },
    wait: async (delayMs) => waits.push(delayMs),
    onRetry: (error, details) => retries.push({ error, ...details }),
  });

  assert.equal(result, "");
  assert.equal(calls.length, 2);
  assert.deepEqual(calls[0], ["go", ["mod", "tidy"], options.cwd, options.env, false]);
  assert.deepEqual(waits, [1_000]);
  assert.deepEqual(retries, [{ error: transientFailure, attempt: 1, delayMs: 1_000, maxAttempts: 4 }]);
});

test("retries transient module proxy HTTP failures", async () => {
  const calls = [], waits = [];
  const result = await runPublishedGoCommand("go", ["test", "./..."], options.cwd, options.env, false, {
    runCommand: () => {
      calls.push(true);
      if (calls.length < 3) throw new Error("reading https://proxy.golang.org/example/module/@v/v1.2.3.zip: 503 Service Unavailable");
      return "passed";
    },
    wait: async (delayMs) => waits.push(delayMs),
    onRetry: () => {},
  });

  assert.equal(result, "passed");
  assert.equal(calls.length, 3);
  assert.deepEqual(waits, [1_000, 2_000]);
});

test("does not retry permanent missing-version or checksum failures", async (t) => {
  for (const message of [
    "go mod tidy failed: invalid version: unknown revision v9.9.9",
    "go mod tidy failed: https://sum.golang.org/lookup/example/module@v9.9.9: 404 Not Found\ninvalid version: git fetch failed: unknown revision v9.9.9",
    "go mod tidy failed: verifying module: checksum mismatch",
    "go mod tidy failed: SECURITY ERROR: downloaded module does not match go.sum",
  ]) {
    await t.test(message, async () => {
      const failure = new Error(message);
      let calls = 0;
      const waits = [];
      await assert.rejects(runPublishedGoCommand("go", ["mod", "tidy"], options.cwd, options.env, false, {
        runCommand: () => { calls++; throw failure; },
        wait: async (delayMs) => waits.push(delayMs),
        onRetry: () => {},
      }), (error) => error === failure);
      assert.equal(calls, 1);
      assert.deepEqual(waits, []);
    });
  }
});

test("stops after four attempts and preserves the final command error", async () => {
  const calls = [], waits = [];
  const finalFailure = new Error("dial tcp: i/o timeout");
  await assert.rejects(runPublishedGoCommand("go", ["list", "-deps", "./..."], options.cwd, options.env, true, {
    runCommand: () => {
      calls.push(true);
      throw calls.length === 4 ? finalFailure : new Error("dial tcp: i/o timeout");
    },
    wait: async (delayMs) => waits.push(delayMs),
    onRetry: () => {},
  }), (error) => error === finalFailure);

  assert.equal(calls.length, 4);
  assert.deepEqual(waits, [1_000, 2_000, 4_000]);
});
