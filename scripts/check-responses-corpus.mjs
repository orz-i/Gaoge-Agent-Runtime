// The nested Go module must package its own testdata; never import Runtime to share a test.
import {readFileSync,writeFileSync} from "node:fs";
const root=new URL("../go/agent-runtime-provider/openai/testdata/responses-corpus.json",import.meta.url);
const nested=new URL("../go/provider-transport/testdata/responses-corpus.json",import.meta.url);
const canonical=readFileSync(root,"utf8").replaceAll("\r\n","\n");
if(process.argv.includes("--sync"))writeFileSync(nested,canonical);
if(readFileSync(nested,"utf8").replaceAll("\r\n","\n")!==canonical)throw Error("Responses conformance fixtures diverged: run node scripts/check-responses-corpus.mjs --sync");
