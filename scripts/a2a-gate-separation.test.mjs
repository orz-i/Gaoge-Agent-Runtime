import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";

const source = fileURLToPath(new URL("../", import.meta.url));

test("renaming the support-matrix heading changes only the docs verdict", (t) => {
  const root = mkdtempSync(path.join(tmpdir(), "gar-a2a-gates-"));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  const dir = (file) => path.join(root, file);
  const write = (file, data) => writeFileSync(dir(file), data);
  const copy = (file) => copyFileSync(path.join(source, file), dir(file));
  for (const sub of ["docs", "scripts", "go/agent-runtime", "go/agent-runtime-a2a"]) {
    mkdirSync(dir(sub), { recursive: true });
  }
  for (const file of ["docs/a2a.md", "scripts/check-a2a-product.mjs", "scripts/check-a2a-docs.mjs", "scripts/run-a2a-tck.mjs"]) copy(file);
  // Use real source declarations for the checker, but let the Go subprocess
  // execute only a tiny offline test, independent of the full A2A suite.
  for (const base of ["plugin.go", "client.go", "host.go"]) {
    const file = "go/agent-runtime-a2a/" + base;
    write(file, "//go:build ignore\n\n" + readFileSync(path.join(source, file), "utf8"));
  }
  write("go/agent-runtime-a2a/go.mod", "module example.invalid/gatefixture\n\ngo 1.23\n");
  write("go/agent-runtime-a2a/fixture_test.go", 'package fixture\nimport "testing"\nfunc TestFixture(t *testing.T) {}\n');
  write("go/agent-runtime/core.go", "package core\n");

  const check = (gate) => {
    const result = spawnSync(process.execPath, [dir(`scripts/check-a2a-${gate}.mjs`)], {
      cwd: root, encoding: "utf8",
      env: { ...process.env, GOFLAGS: "", GOWORK: "off", GOPROXY: "off", GOTOOLCHAIN: "local" },
    });
    assert.ifError(result.error);
    return { status: result.status, output: result.stdout + result.stderr };
  };
  const productPasses = () => {
    const { status, output } = check("product");
    assert.equal(status, 0, output);
    assert.match(output, /ok\s+example\.invalid\/gatefixture/u);
  };
  const before = check("docs");
  assert.equal(before.status, 0, before.output);
  productPasses();

  const original = readFileSync(dir("docs/a2a.md"), "utf8");
  write("docs/a2a.md", original.replace("## Beta.2 support matrix", "## Supported features"));
  const renamed = check("docs");
  assert.equal(renamed.status, 1, renamed.output);
  assert.match(renamed.output, /missing documentation marker: ## Beta\.2 support matrix/u);
  productPasses();

  // A real source boundary violation still fails the product check even with
  // the original documented policy intact.
  write("docs/a2a.md", original);
  write("go/agent-runtime/core.go", 'package core\nimport _ "github.com/a2aproject/example"\n');
  const coupled = check("product");
  assert.equal(coupled.status, 1, coupled.output);
  assert.match(coupled.output, /couples the protocol-neutral runtime to A2A/u);
});
