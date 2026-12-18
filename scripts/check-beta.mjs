import { existsSync, readFileSync, readdirSync } from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const self = path.resolve(fileURLToPath(import.meta.url));
const version = read("VERSION").trim();
const boundary = JSON.parse(read("agent-runtime-boundary.json"));
const packageJSON = JSON.parse(read("ts/agent-runtime-client/package.json"));
const expectedModules = ["github.com/orz-i/Gaoge-Agent-Runtime"];
const violations = [];
const historicalPlanPath = (relative) =>
  relative === "CHANGELOG.md" || relative.startsWith("docs/releases/");
const retiredPlanMarkers = [
  ["Plan", "Execute"].join(""),
  ["plan", "execute"].join("_"),
  ["plan", "-runs"].join(""),
  ["Kind", "Plan", "Step"].join(""),
  ["runtime", "plan_execute"].join("."),
  ["Execution", "Plan", "Execute"].join(""),
  ["Capability", "Plan", "Execute"].join(""),
];

if (version !== "0.1.0-beta.28") violations.push(`unexpected VERSION ${version}`);
if (boundary.version !== version) violations.push("boundary version does not match VERSION");
if (JSON.stringify(boundary.goModules) !== JSON.stringify(expectedModules)) {
  violations.push("boundary Go module list is not the canonical ordered list");
}
if (boundary.typescriptPackage !== "@orz-i/agent-runtime-client") {
  violations.push("boundary TypeScript package is not canonical");
}
if (boundary.openAPI !== "contracts/agent-runtime/v1/openapi.yaml") {
  violations.push("boundary OpenAPI path is not repository-relative");
}

const rootGoMod = existsSync(path.join(root, "go.mod")) ? read("go.mod") : "";
if (rootGoMod.match(/^module\s+(\S+)/mu)?.[1] !== expectedModules[0]) {
  violations.push("root go.mod does not declare the canonical Runtime module");
}
if (/^\s*replace(?:\s|\()/mu.test(rootGoMod)) violations.push("root go.mod contains a release-unsafe replace");
if (rootGoMod.includes(`${expectedModules[0]}/go/`)) {
  violations.push("root go.mod must not depend on nested Go modules");
}

if (packageJSON.name !== boundary.typescriptPackage || packageJSON.version !== version) {
  violations.push("TypeScript name/version does not match boundary metadata");
}
if (packageJSON.private === true || packageJSON.publishConfig?.access !== "public") {
  violations.push("TypeScript package is not configured for public publication");
}
for (const field of ["description", "license", "repository", "homepage", "bugs", "engines"]) {
  if (!packageJSON[field]) violations.push(`TypeScript package is missing ${field}`);
}
if (packageJSON.license === "UNLICENSED") violations.push("a public license has not been selected");

for (const required of [
  "LICENSE",
  "README.md",
  "CHANGELOG.md",
  "SECURITY.md",
  "SUPPORT.md",
  "CONTRIBUTING.md",
  `docs/releases/v${version}.md`,
  "contracts/agent-runtime/v1/openapi.yaml",
  "go/agent-runtime-postgres/real_postgres_test.go",
  "go/agent-runtime-harness-postgres/real_postgres_test.go",
  "go/agent-runtime-redis/real_redis_test.go",
]) {
  if (!existsSync(path.join(root, required))) violations.push(`missing required release file ${required}`);
}

for (const file of walk(root)) {
  const relative = path.relative(root, file).replaceAll("\\", "/");
  if (path.resolve(file) === self) continue;
  if (/^go\/agent-runtime[^/]*\/go\.(?:mod|sum)$/u.test(relative)) {
    violations.push(`retired nested module file returned: ${relative}`);
  }
  const source = readFileSync(file, "utf8");
  if (source.includes("github.com/orz-i/Gaoge/sdk/go/")) violations.push(`${relative} contains retired Go module identity`);
  if (source.includes("@gaoge/agent-runtime-client")) violations.push(`${relative} contains retired TypeScript package identity`);
  if (!historicalPlanPath(relative)) {
    const lower = source.toLowerCase();
    for (const marker of retiredPlanMarkers) {
      if (lower.includes(marker.toLowerCase())) {
        violations.push(`${relative} reintroduces retired PlanExecute surface via ${marker}`);
        break;
      }
    }
  }
}

for (const retiredPath of [
  "go/agent-runtime/provider",
  "go/agent-runtime/planexecute",
  "go/agent-runtime-http/planexecute",
  "contracts/agent-runtime/v1/capabilities/planexecute.json",
  "ts/agent-runtime-client/src/capabilities/plans.ts",
]) {
  if (existsSync(path.join(root, retiredPath))) violations.push(`retired PlanExecute path returned: ${retiredPath}`);
}

if (violations.length > 0) {
  console.error(violations.map((item) => `- ${item}`).join("\n"));
  process.exit(1);
}
console.log(`Agent Runtime ${version} Beta metadata gate passed`);

function read(relative) {
  return readFileSync(path.join(root, relative), "utf8");
}

function walk(directory) {
  return readdirSync(directory, { withFileTypes: true }).flatMap((entry) => {
    const absolute = path.join(directory, entry.name);
    if (entry.isDirectory() && [".git", "artifacts", "dist", "node_modules"].includes(entry.name)) return [];
    return entry.isDirectory() ? walk(absolute) : [absolute];
  });
}
