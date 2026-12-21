import { readFileSync } from "node:fs";

const doc = readFileSync(new URL("../docs/a2a.md", import.meta.url), "utf8");
const required = ["The dependency direction is fixed", "## Beta.2 support matrix"];
const missing = required.filter((marker) => !doc.includes(marker));

if (missing.length) {
  for (const marker of missing) console.error(`docs/a2a.md: missing documentation marker: ${marker}`);
  process.exitCode = 1;
} else {
  console.log("A2A documentation check passed");
}
