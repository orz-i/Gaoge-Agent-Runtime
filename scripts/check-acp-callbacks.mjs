// Verify named physical peer scenarios, not just a successfully exiting package.
import { spawnSync } from "node:child_process";

const platform = spawnSync("go", ["env", "GOOS", "GOARCH"], {encoding: "utf8"});
if (platform.error || platform.status !== 0) throw Error("cannot establish Go target");
console.log("ACP race target:", platform.stdout.trim().split(/\s+/u).join("/"));

const name = "TestACPStdioHostCallbacksCannotBlockCancelOrTeardown";
const pkg = "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-acp";
const required = new Set([name, name + "/blocked-permission", name + "/blocked-stream"]);
const run = spawnSync("go", ["test", "-race", "-count=1", "-json", "./go/agent-runtime-acp", "-run", "^" + name + "$"], { encoding: "utf8", stdio: ["ignore", "pipe", "inherit"] });
if (run.error) throw run.error;
for (const line of (run.stdout ?? "").split("\n").filter(Boolean)) {
  const event = JSON.parse(line);
  if (event.Output) process.stdout.write(event.Output);
  if (event.Package === pkg && event.Action === "pass") required.delete(event.Test);
}
if (run.status !== 0 || required.size) throw Error("ACP race: exit=" + run.status + "; missing required passes: " + [...required].join(", "));
