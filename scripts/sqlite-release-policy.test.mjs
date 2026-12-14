import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { existsSync, readFileSync, readdirSync } from "node:fs";
import path from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { checkConsumerPackages, consumerGoMod } from "./go-consumer-policy.mjs";
import { detachedModules, packageGroups } from "./go-workspace-layout.mjs";

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const read = (relative) => readFileSync(path.join(root, relative), "utf8");
const version = read("VERSION").trim();
const boundary = JSON.parse(read("agent-runtime-boundary.json"));
const rootModule = "github.com/orz-i/Gaoge-Agent-Runtime";
const consumers = ["agent-runtime", "agent-runtime-provider", "agent-runtime-harness", "agent-runtime-harness-postgres",
  "agent-runtime-harness-sqlite", "agent-runtime-mcp", "agent-runtime-otel", "agent-runtime-a2a", "agent-runtime-acp",
  "agent-runtime-postgres", "agent-runtime-sqlite", "agent-runtime-redis", "agent-runtime-http"];

test("SQLite package paths ship inside the single root Go module", () => {
  assert.equal(boundary.version, version);
  assert.deepEqual(boundary.goModules, [rootModule]);
  const mod = read("go.mod");
  assert.equal(mod.match(/^module\s+(\S+)$/mu)?.[1], rootModule);
  assert.doesNotMatch(mod, /^\s*replace\b/mu);
  assert.ok(!mod.includes(`${rootModule}/go/`));
  assert.deepEqual(packageGroups, consumers.map((name) => `go/${name}`));
  for (const directory of packageGroups) {
    assert.ok(readdirSync(path.join(root, directory)).length > 0);
    assert.equal(existsSync(path.join(root, directory, "go.mod")), false, `${directory} has no nested go.mod`);
    assert.equal(existsSync(path.join(root, directory, "go.sum")), false, `${directory} has no nested go.sum`);
  }
});

test("the Provider demo and detached E2Es resolve one root dependency with distinct workspace rules", () => {
  const example = "go/agent-runtime-harness/examples/task-agent";
  assert.ok(read(`${example}/compose.go`).includes(`${rootModule}/go/agent-runtime-provider`));
  assert.ok(read(`${example}/go.mod`).includes(`module ${rootModule}/${example}\n`));
  for (const directory of [example, ...detachedModules]) {
    const lines = read(`${directory}/go.mod`).split("\n").map((line) => line.trim().replace(/^require /u, ""));
    const deps = lines.filter((line) => line.startsWith(rootModule));
    assert.equal(deps.length, 1);
    assert.equal(deps[0].split(" ")[0], rootModule);
    assert.match(deps[0].split(" ")[1], /^v\d+\.\d+\.\d+-beta\.\d+$/u);
    assert.deepEqual(lines.filter((line) => /^replace\b/u.test(line)),
      directory === example ? [] : [`replace ${rootModule} => ../..`]);
  }
});

test("all 13 consumers start from the exact root version and only local checks replace it", () => {
  for (const name of consumers) {
    assert.ok(read(`contracts/consumers/go/${name}_test.go`).includes(`${rootModule}/go/${name}`));
    const published = consumerGoMod(name, version, null);
    assert.deepEqual(published.trim().split(/\n+/u), [
      `module example.com/${name}-consumer`, "go 1.26.6", `require ${rootModule} v${version}`,
    ]);
    assert.equal(consumerGoMod(name, version, "D:\\local source"), `${published}\nreplace ${rootModule} => "D:/local source"\n`);
    const target = `${rootModule}/go/${name}`;
    assert.throws(() => checkConsumerPackages(name, "context\ntesting"), /did not compile/u);
    assert.throws(() => checkConsumerPackages(name, `${target}\ngithub.com/orz-i/Gaoge/backend/internal`), /forbidden/u);
  }
});

test("compiled Core and Harness stay vendor-neutral and Harness Postgres rejects all SQLite packages", () => {
  const core = `${rootModule}/go/agent-runtime`;
  const sqlite = ["modernc.org/sqlite/lib", "github.com/libtnb/sqlite", "github.com/mattn/go-sqlite3",
    "github.com/ncruces/go-sqlite3/vfs", "example.org/new/SQLiteAdapter", `${core}-sqlite/profile`, `${core}-harness-sqlite`];
  for (const name of ["agent-runtime", "agent-runtime-harness", "agent-runtime-harness-postgres"]) {
    const target = `${rootModule}/go/${name}`;
    const dependencies = [`${core}/kernel`, target, "context", "testing"];
    const forbidden = [...sqlite];
    if (name === "agent-runtime-harness-postgres") dependencies.push("gorm.io/gorm", "gorm.io/driver/postgres");
    else forbidden.push(`${core}-provider/openai`, `${core}-redis`, `${core}-postgres`, `${core}-harness-postgres`,
      "github.com/go-redis/redis/v8", "github.com/jackc/pgx/v5/pgconn", "gorm.io/driver/postgres", "gorm.io/gorm", "github.com/gin-gonic/gin");
    if (name === "agent-runtime") forbidden.push(...packageGroups.slice(1).map((group) => `${rootModule}/${group}`));
    checkConsumerPackages(name, dependencies.join("\n"));
    for (const pkg of forbidden) {
      assert.throws(() => checkConsumerPackages(name, [...dependencies, pkg].join("\r\n")), /forbidden/u, `${name} compiled ${pkg}`);
    }
  }
});

test("release tag set contains only the root tag", () => {
  const output = execFileSync(process.execPath, ["scripts/release-tags.mjs", "--version", version], {
    cwd: root, encoding: "utf8",
  });
  assert.equal(output, `Release tag set:\nv${version}\nPush with:\ngit push origin v${version}\n`);
});

test("publisher verifies the tagged root without source replacements and checks both SQLite packages", () => {
  const script = read("scripts/check-release.mjs");
  const workflow = read(".github/workflows/release.yml");
  assert.match(script, /consumerGoMod\(name, version, published \? null : root\)/);
  assert.ok(script.includes('["list", "-deps", "-test", "./..."]'));
  assert.ok(script.includes("checkConsumerPackages(name, dependencies)"));
  assert.match(script, /GOWORK: "off"/);
  assert.match(script, /if \(!published\) checkTypeScriptConsumer\(temporary\)/);
  assert.ok(read("contracts/consumers/go/agent-runtime-sqlite_test.go").includes("TestStandaloneSQLiteConsumerPersistsSnapshotAndRelation"));
  const fullGate = workflow.indexOf("- name: Verify accepted candidate evidence");
  const published = workflow.indexOf("- name: Verify published Go module versions without local replacements");
  const release = workflow.indexOf("- name: Create GitHub prerelease");
  assert.ok(fullGate >= 0 && fullGate < published && published < release);
  assert.match(workflow, /node scripts\/check-release\.mjs --published/);
  assert.match(workflow, /GOWORK=off GOFLAGS=-mod=readonly go test \.\/go\/agent-runtime-sqlite\/\.\.\. \.\/go\/agent-runtime-harness-sqlite\/\.\.\. -count=1/);
  const windows = read(".github/workflows/ci.yml").split("\n  sqlite-windows:\n")[1].split("\n  coverage-go:\n")[0];
  assert.match(windows, /CGO_ENABLED: "0"\s+GOWORK: "off"\s+GOFLAGS: -mod=readonly/u);
  assert.ok(windows.includes("go test ./go/agent-runtime-sqlite/... ./go/agent-runtime-harness-sqlite/... -count=1"));
});
