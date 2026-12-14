import { readFileSync } from "node:fs";
import path from "node:path";
import { execFileSync } from "node:child_process";
import { fileURLToPath } from "node:url";

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const version = readFileSync(path.join(root, "VERSION"), "utf8").trim();
const requestedVersion = argument("--version") ?? version;
const create = process.argv.includes("--create");
if (requestedVersion !== version) throw new Error(`requested ${requestedVersion}, repository VERSION is ${version}`);
if (!/^\d+\.\d+\.\d+-beta\.\d+$/u.test(version)) throw new Error(`VERSION is not a Beta SemVer: ${version}`);

const tag = `v${version}`;

if (create) {
  if (git(["status", "--porcelain", "--untracked-files=all"])) throw new Error("release tags require a clean worktree");
  if (git(["tag", "--list", tag])) throw new Error(`tag already exists: ${tag}`);
  git(["tag", "-a", tag, "-m", `Agent Runtime ${version}`]);
  console.log(`created ${tag}`);
} else {
  console.log(`Release tag set:\n${tag}`);
}
console.log(`Push with:\ngit push origin ${tag}`);

function argument(name) {
  const index = process.argv.indexOf(name);
  if (index >= 0 && !process.argv[index + 1]) throw new Error(`missing ${name} value`);
  return index >= 0 ? process.argv[index + 1] : null;
}

function git(args) {
  return execFileSync("git", args, { cwd: root, encoding: "utf8", stdio: ["ignore", "pipe", "ignore"] }).trim();
}
