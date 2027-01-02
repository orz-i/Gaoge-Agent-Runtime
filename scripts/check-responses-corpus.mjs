// Each module must carry the exact wire fixtures in its own published archive.
import { readFileSync, writeFileSync } from "node:fs";

const root = new URL("../go/agent-runtime-provider/openai/testdata/responses-corpus.json", import.meta.url);
const nested = new URL("../go/provider-transport/testdata/responses-corpus.json", import.meta.url);
const read = path => readFileSync(path, "utf8").replaceAll("\r\n", "\n");
const canonical = read(root);
// Keep raw messages as strings. Parsing and reserializing their JSON would
// silently erase duplicate keys, precisely the evidence under test.
const names = new Set();
const inputs = new Set();
for (const test of JSON.parse(canonical)) {
  const kinds = ["output", "raw", "frames"].filter(key => Object.hasOwn(test, key));
  if (!test.name || names.has(test.name) || kinds.length !== 1 ||
      kinds[0] === "raw" && typeof test.raw !== "string" ||
      kinds[0] === "frames" && (!Array.isArray(test.frames) || !test.frames.length ||
        !test.frames.every(frame => typeof frame === "string"))) {
    throw Error("Invalid or duplicate Responses fixture: " + test.name);
  }
  names.add(test.name);
  inputs.add(kinds[0]);
}
if (inputs.size !== 3) throw Error("Responses corpus requires output, raw and SSE fixtures");
if (process.argv.includes("--sync")) writeFileSync(nested, canonical);
if (read(nested) !== canonical) throw Error("Responses conformance fixtures diverged: run node scripts/check-responses-corpus.mjs --sync");
