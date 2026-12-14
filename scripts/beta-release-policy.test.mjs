import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { verifyAcceptance } from "./check-release-acceptance.mjs";

const workflow = readFileSync(new URL("../.github/workflows/release.yml", import.meta.url), "utf8");

test("Beta releases never publish to the npm registry or request publication credentials", () => {
  assert.doesNotMatch(workflow, /\b(?:npm|pnpm|yarn)\s+(?:npm\s+)?publish\b/u);
  assert.doesNotMatch(workflow, /NPM_TOKEN|NODE_AUTH_TOKEN|registry-url|id-token\s*:\s*write/u);
});

test("Beta releases verify the single immutable root tag, reviewed notes, and a TypeScript archive", () => {
  assert.match(workflow, /workflow_dispatch:/u);
  assert.doesNotMatch(workflow, /push:\s*tags:/u);
  assert.ok(workflow.includes('test "$RELEASE_TAG" = "v$version"'));
  assert.ok(workflow.includes('git show-ref --verify --quiet "refs/tags/$RELEASE_TAG"'));
  assert.ok(workflow.includes('release_sha="$(git rev-list -n 1 "refs/tags/$RELEASE_TAG")"'));
  assert.ok(workflow.includes('test "$release_sha" = "$(git rev-parse HEAD)"'));
  assert.ok(workflow.includes('test "$release_sha" = "$ACCEPTED_SHA"'));
  assert.doesNotMatch(workflow, /grep '\^go\/|refs\/tags\/\$tag\b|while IFS=/u);
  assert.match(workflow, /cache-dependency-path: \|\s+go\.sum\s+go\/\*\*\/go\.sum/u);
  assert.match(workflow, /node scripts\/check-release\.mjs --pack-ts=artifacts/u);
  assert.match(workflow, /gh release create "\$RELEASE_TAG" artifacts\/\*\.tgz --prerelease --verify-tag/u);
  assert.match(workflow, /cat "docs\/releases\/\$RELEASE_TAG\.md"/u);
});

test("Publication binds an independently accepted same-tree candidate before consuming or packing", () => {
  const verify = workflow.indexOf("- name: Verify tag set");
  const accepted = workflow.indexOf("- name: Verify accepted candidate evidence");
  const published = workflow.indexOf("- name: Verify published Go module versions without local replacements");
  const pack = workflow.indexOf("- name: Pack and verify TypeScript client");
  const release = workflow.indexOf("- name: Create GitHub prerelease");
  assert.ok(verify >= 0 && verify < accepted && accepted < published && published < pack && pack < release);
  assert.match(workflow, /git merge-base --is-ancestor/u);
  assert.match(workflow, /GOSUMDB: sum.golang.org/u);
  assert.doesNotMatch(workflow, /make (check|coverage|security|integration|beta)|services:|GOSUMDB: off/u);
  const makefile = readFileSync(new URL("../Makefile", import.meta.url), "utf8");
  assert.match(makefile, /beta: ci-static ci-consumers ci-race ci-coverage security integration integration-otel/u);
  const consumer = readFileSync(new URL("./check-release.mjs", import.meta.url), "utf8");
  assert.doesNotMatch(consumer, /run\("pnpm", \["test"\]/u);
  assert.match(consumer, /checkTypeScriptConsumer\(path.resolve\(root, packDirectory\)\)/u);
});

const repo = "orz-i/Gaoge-Agent-Runtime";
const releaseSHA = "a".repeat(40), head = "b".repeat(40), tree = "c".repeat(40);
function fixture() {
  return { repo, number: "26", commentID: "1234", releaseSHA, tree,
    pr: { number: 26, merged: true, base: { ref: "main", repo: { full_name: repo } }, merge_commit_sha: releaseSHA, head: { sha: head } },
    candidate: { sha: head, tree: { sha: tree } },
    comment: { id: 1234, issue_url: `https://api.github.com/repos/${repo}/issues/26`, author_association: "COLLABORATOR",
      body: ["GAR-BETA-ACCEPTANCE-V1", `release-sha: ${releaseSHA}`, `candidate-sha: ${head}`, `tree-sha: ${tree}`,
        "gate: make beta PASS", "evidence: immutable test record", "independent-review: review reference"].join("\n") } };
}

test("publisher binds a real merged PR, exact candidate tree and unambiguous evidence", () => {
  assert.match(verifyAcceptance(fixture()), /issuecomment-1234/u);
  for (const change of [
    (f) => { f.pr.merged = false; },
    (f) => { f.pr.merge_commit_sha = head; },
    (f) => { f.pr.base.ref = "other"; },
    (f) => { f.candidate.tree.sha = head; },
    (f) => { f.comment.author_association = "NONE"; },
    (f) => { f.comment.issue_url += "0"; },
    (f) => { f.comment.body = f.comment.body.replace("PASS", "FAIL"); },
    (f) => { f.comment.body += `\nrelease-sha: ${head}`; },
    (f) => { f.comment.body = f.comment.body.replace(/independent-review:.*/u, ""); },
    (f) => { f.comment.body = f.comment.body.replace(head, releaseSHA); },
  ]) {
    const f = fixture(); change(f);
    assert.throws(() => verifyAcceptance(f));
  }
});
