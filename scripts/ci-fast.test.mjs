import assert from "node:assert/strict";
import test from "node:test";
import { copyFileSync, mkdirSync, mkdtempSync, writeFileSync, chmodSync, realpathSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import { spawnSync } from "node:child_process";
import { additionalFastModules, missingRequiredPasses } from "./ci-fast.mjs";
import { fullImpact } from "./ci-impact-policy.mjs";

test("Fast adds scoped package groups and standalone modules while keeping the native floor", () => {
  assert.deepEqual(additionalFastModules({recommendation:"go",affectedGoModules:["go/agent-runtime","go/agent-runtime-provider","go/agent-runtime-harness-postgres"]}),["go/agent-runtime-provider"]);
  assert.deepEqual(additionalFastModules(fullImpact("risk",[{path:"go/agent-runtime/agent/agent.go"},{path:"go/agent-runtime-acp/adapter.go"}])),["go/agent-runtime-acp"]);
  assert.deepEqual(additionalFastModules(fullImpact("unavailable")),[]);
  const example = "go/agent-runtime-harness/examples/task-agent";
  const transport = "go/provider-transport";
  assert.deepEqual(additionalFastModules(fullImpact("risk", ["go.mod", `${example}/main.go`, `${transport}/request.go`,
    "integration/otel-e2e/go.mod"].map((path) => ({ path })))), [example, transport]);
  assert.deepEqual(additionalFastModules({ recommendation: "go", affectedGoModules: ["go/agent-runtime-provider", example] }),
    ["go/agent-runtime-provider", example]);
});
test("real-engine anchors need actual pass events, not empty selection, skips or foreign package names", () => {
  const expected=[["go/agent-runtime-postgres","TestRequired/callback-entry"]];
  const Package="github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-postgres";
  const Test=expected[0][1];
  for (const events of [[],[{Action:"skip",Package,Test}],[{Action:"pass",Package,Test:"TestRequired"}],[{Action:"pass",Package:"other",Test}],[{Action:"pass",Package}]]) {
    assert.deepEqual(missingRequiredPasses(events,expected),expected);
  }
  assert.deepEqual(missingRequiredPasses([{Action:"pass",Package,Test}],expected),[]);
});

test("Full integration shards partition all four suites with only continuation detached", (t) => {
  const directory = realpathSync(mkdtempSync(path.join(tmpdir(), "ci-integration-plan-")));
  t.after(() => rmSync(directory,{recursive:true,force:true}));
  const go = path.join(directory,"go");
  writeFileSync(go, `#!/usr/bin/env node
const args=process.argv.slice(2);
const plan=JSON.stringify({cwd:process.cwd(),args,work:process.env.GOWORK});
if(!args.includes("-json")) console.log(plan);
else {
  console.log(JSON.stringify({Action:"output",Output:plan+"\\n"}));
  const Package="github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-postgres";
  for(const Test of ["TestPostgresFrozenIdentityPagesAndUnknown","TestRealPostgresPositiveIdentityShape","TestRealPostgresNativeSchemaReadOnly","TestRealPostgresEraseScopeAcrossParameterBudget"]){
    const action=Test===process.env.OMIT_PASS?"skip":"pass";
    console.log(JSON.stringify({Action:action,Package,Test}));
    console.log(JSON.stringify({Action:"pass",Package:"other",Test}));
  }
}
`);
  chmodSync(go,0o700);
  const script = path.join(directory, "scripts", "run-integration.mjs");
  const detached = path.join(directory, "integration/continuation-e2e");
  mkdirSync(path.dirname(script));
  mkdirSync(detached, { recursive: true });
  copyFileSync(new URL("./run-integration.mjs", import.meta.url), script);
  if (process.platform === "win32") {
    copyFileSync(process.execPath, path.join(directory, "go.exe"));
    for (const cwd of [directory, detached]) {
      writeFileSync(path.join(cwd, "test"), `process.argv.splice(2, 0, 'test'); require(${JSON.stringify(go)});`);
    }
  }
  const env={...process.env,PATH:directory+path.delimiter+process.env.PATH,TEST_POSTGRES_DSN:"fixture",TEST_REDIS_ADDR:"fixture",GOWORK:"auto"};
  const run=(...args)=>spawnSync(process.execPath,[script,"--external-services",...args],{env,encoding:"utf8"});
  const parse=(result)=>{assert.equal(result.status,0,result.stderr);return result.stdout.trim().split("\n").map(JSON.parse);};
  const full=parse(run());
  assert.equal(full.length,4);
  const shards=["kernel","harness","redis","continuation"].flatMap(suite=>parse(run("--suite="+suite)));
  assert.deepEqual(shards,full);
  const patterns = ["./go/agent-runtime-postgres/...", "./go/agent-runtime-harness-postgres/...", "./go/agent-runtime-redis/...", "./..."];
  assert.deepEqual(full.map(row=>row.args),["^(TestRealPostgres|TestPostgresFrozenIdentityPagesAndUnknown$)","^TestRealPostgres","^TestRealRedis","^(TestRealPostgres|TestPR151)"].map((pattern,index)=>["test","-race",patterns[index],"-run",pattern,"-count=1",index===0?"-json":"-v"]));
  assert.deepEqual(full.map(row => row.cwd), [directory, directory, directory, detached]);
  assert.deepEqual(full.map(row => row.work), ["auto", "auto", "auto", "off"]);
  env.OMIT_PASS="TestPostgresFrozenIdentityPagesAndUnknown";
  assert.match(run("--suite=kernel").stderr,/required passes missing: TestPostgresFrozenIdentityPagesAndUnknown/);
  env.OMIT_PASS="TestRealPostgresNativeSchemaReadOnly";
  assert.match(run("--suite=kernel").stderr,/required passes missing: TestRealPostgresNativeSchemaReadOnly/);
  for(const args of [["--suite=unknown"],["--suite=kernel","--suite=harness"],["--unknown"]]) assert.notEqual(run(...args).status,0);
});
