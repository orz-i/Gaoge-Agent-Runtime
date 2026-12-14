import { existsSync, mkdtempSync, mkdirSync, readFileSync, readdirSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { run } from "./release-command.mjs";
import { runPublishedGoCommand } from "./published-go-command.mjs";
import { packageGroups, runtimeModule } from "./go-workspace-layout.mjs";
import { checkConsumerPackages, consumerGoMod } from "./go-consumer-policy.mjs";

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const version = readFileSync(path.join(root, "VERSION"), "utf8").trim();
const temporary = mkdtempSync(path.join(tmpdir(), "gaoge-agent-runtime-release-"));
const consumerNames = packageGroups.map((group) => path.basename(group));
const argument = process.argv[2];
const published = argument === "--published";
const packDirectory = argument?.startsWith("--pack-ts=") && argument.slice("--pack-ts=".length);
if (process.argv.length > 3 || (argument && !published && !packDirectory)) {
  throw new Error("usage: node scripts/check-release.mjs [--published|--pack-ts=<directory>]");
}
const consumers = path.join(root, "contracts", "consumers");

try {
  if (packDirectory) {
    checkTypeScriptConsumer(path.resolve(root, packDirectory));
    console.log(`Agent Runtime ${version} packed TypeScript consumer gate passed`);
  } else {
    const boundary = JSON.parse(readFileSync(path.join(root, "agent-runtime-boundary.json"), "utf8"));
    if (boundary.goModules.length !== 1 || boundary.goModules[0] !== runtimeModule) {
      throw new Error("expected the single Runtime root module in the release boundary");
    }
    const fixtureNames = readdirSync(path.join(consumers, "go"))
      .filter((file) => file.endsWith("_test.go") && file !== "provider-transport_test.go")
      .map((file) => file.slice(0, -"_test.go".length)).sort();
    if (JSON.stringify(fixtureNames) !== JSON.stringify([...consumerNames].sort())) {
      throw new Error("the isolated Go consumer fixture set changed");
    }
    for (const name of consumerNames) await checkGoConsumer(name);
    if (!published) checkTypeScriptConsumer(temporary);
    console.log(published
      ? `Agent Runtime ${version} published Go consumer gate passed (no replaces)`
      : `Agent Runtime ${version} local Go and packed TypeScript consumers passed`);
  }
} finally {
  rmSync(temporary, { recursive: true, force: true });
}

async function checkGoConsumer(name) {
  const consumer = path.join(temporary, name);
  mkdirSync(consumer);
  const runGo = published ? runPublishedGoCommand : run;
  const env = { ...process.env, GOWORK: "off", GOFLAGS: "" };
  writeFileSync(path.join(consumer, "go.mod"), consumerGoMod(name, version, published ? null : root));
  writeFileSync(path.join(consumer, "runtime_test.go"), readFileSync(path.join(consumers, "go", `${name}_test.go`)));
  await runGo("go", ["mod", "tidy"], consumer, env);
  // Tidy can discover older submodules when a published root is incomplete.
  const mod = JSON.parse(await runGo("go", ["mod", "edit", "-json"], consumer, env, true));
  const sdk = mod.Require.filter(({ Path }) => Path === runtimeModule || Path.startsWith(`${runtimeModule}/`));
  if (sdk.length !== 1 || sdk[0].Path !== runtimeModule || sdk[0].Version !== `v${version}` ||
      (mod.Replace?.length ?? 0) !== (published ? 0 : 1)) {
    throw new Error(`${name} consumer did not resolve the single ${runtimeModule}@v${version} release`);
  }
  await runGo("go", ["test", "./..."], consumer, env);
  const dependencies = await runGo("go", ["list", "-deps", "-test", "./..."], consumer, env, true);
  checkConsumerPackages(name, dependencies);
}

function checkTypeScriptConsumer(archiveDirectory) {
  const packageRoot = path.join(root, "ts", "agent-runtime-client");
  run("pnpm", ["build"], packageRoot);
  mkdirSync(archiveDirectory, { recursive: true });
  const packed = JSON.parse(run("npm", ["pack", "--json", "--pack-destination", archiveDirectory], packageRoot, process.env, true));
  if (!Array.isArray(packed) || packed.length !== 1 || packed[0].version !== version) throw new Error("npm pack returned an unexpected manifest");
  const archivePath = path.join(archiveDirectory, packed[0].filename);
  if (!existsSync(archivePath)) throw new Error("npm pack did not create an archive");
  const files = new Set((packed[0].files ?? []).map((entry) => entry.path));
  for (const required of ["dist/index.js", "dist/index.d.ts", "LICENSE", "README.md", "package.json"]) {
    if (!files.has(required)) throw new Error(`TypeScript package is missing ${required}`);
  }
  for (const file of files) {
    if (file.includes(".test.") || file.startsWith("src/")) throw new Error(`TypeScript package leaked development file ${file}`);
  }
  const packageJSON = JSON.parse(readFileSync(path.join(packageRoot, "package.json"), "utf8"));
  if (packageJSON.dependencies && Object.keys(packageJSON.dependencies).length > 0) {
    throw new Error("TypeScript client must have zero runtime dependencies");
  }

  const consumer = path.join(temporary, "ts-consumer");
  mkdirSync(consumer);
  writeFileSync(path.join(consumer, "package.json"), JSON.stringify({ name: "runtime-ts-consumer", private: true, type: "module" }));
  for (const name of ["index.mjs", "index.ts"]) {
    writeFileSync(path.join(consumer, name), readFileSync(path.join(consumers, "typescript", name)));
  }
  const fixtureRoot = path.join(root, "contracts", "agent-runtime", "v1", "fixtures");
  const fixtureCases = JSON.parse(readFileSync(path.join(fixtureRoot, "manifest.json"), "utf8"));
  const fixtureTypes = [...new Set(fixtureCases.map((entry) => entry.typescript).filter(Boolean))];
  const declarations = [`import type { ${fixtureTypes.join(", ")} } from "@orz-i/agent-runtime-client";`];
  mkdirSync(path.join(consumer, "fixtures"));
  for (const [index, fixture] of fixtureCases.entries()) {
    const raw = readFileSync(path.join(fixtureRoot, fixture.file), "utf8");
    // Emit JSON literals so tsc checks required fields and literal unions against
    // the packed declarations. JSON.parse (any) would silently bypass this gate.
    if (fixture.typescript) {
      declarations.push(`export const fixture${index}: ${fixture.typescript} = ${JSON.stringify(JSON.parse(raw))};`);
    }
    writeFileSync(path.join(consumer, "fixtures", fixture.file), raw);
  }
  writeFileSync(path.join(consumer, "wire.ts"), declarations.join("\n"));
  const readme = readFileSync(path.join(packageRoot, "README.md"), "utf8");
  const examples = [...readme.matchAll(/```ts\r?\n([\s\S]*?)```/gu)].map((match) => match[1]);
  if (examples.length === 0) throw new Error("TypeScript README has no executable examples");
  writeFileSync(path.join(consumer, "readme.ts"), examples.join("\n"));
  writeFileSync(path.join(consumer, "tsconfig.json"), JSON.stringify({
    compilerOptions: {
      strict: true,
      noEmit: true,
      module: "NodeNext",
      moduleResolution: "NodeNext",
      target: "ES2022",
      skipLibCheck: false,
    },
    include: ["index.ts", "readme.ts", "wire.ts"],
  }, null, 2));
  run("pnpm", ["add", archivePath], consumer);
  const tsc = path.join(root, "node_modules", "typescript", "bin", "tsc");
  run(process.execPath, [tsc, "--project", path.join(consumer, "tsconfig.json")], root);
  run(process.execPath, ["index.mjs"], consumer);
}
