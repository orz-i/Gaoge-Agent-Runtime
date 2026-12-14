import { runtimeModule } from "./go-workspace-layout.mjs";

export function consumerGoMod(name, version, localRoot) {
  const replacement = localRoot ? `\nreplace ${runtimeModule} => ${JSON.stringify(localRoot.replaceAll("\\", "/"))}\n` : "";
  return `module example.com/${name}-consumer\n\ngo 1.26.6\n\nrequire ${runtimeModule} v${version}\n${replacement}`;
}

// The shared module declares all adapters. Only packages in the consumer's
// compiled test graph count toward its dependency isolation contract.
export function checkConsumerPackages(name, dependencies) {
  const packages = dependencies.split(/\r?\n/u).map((line) => line.split(/\s/u)[0]);
  const uses = (pkg, prefix) => pkg === prefix || pkg.startsWith(`${prefix}/`);
  const core = `${runtimeModule}/go/agent-runtime`;
  const violations = packages.filter((pkg) => {
    if (uses(pkg, "github.com/orz-i/Gaoge/backend")) return true;
    if (name === "agent-runtime-harness-postgres") return /sqlite/iu.test(pkg);
    if (name !== "agent-runtime" && name !== "agent-runtime-harness") return false;
    if (/sqlite|(?:^|\/)(?:gorm|gin)(?:[./-]|$)/iu.test(pkg)) return true;
    if (uses(pkg, "github.com/go-redis/redis") || uses(pkg, "github.com/redis/go-redis") ||
        uses(pkg, "github.com/jackc/pgx")) return true;
    if (!pkg.startsWith(`${runtimeModule}/go/`) || uses(pkg, core)) return false;
    return name !== "agent-runtime-harness" || !uses(pkg, `${core}-harness`);
  });
  if (violations.length) throw new Error(`${name} consumer compiled forbidden packages: ${violations.join(", ")}`);
  if (!packages.some((pkg) => uses(pkg, `${runtimeModule}/go/${name}`))) {
    throw new Error(`${name} consumer did not compile its target package`);
  }
}
