import { readFileSync } from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

const sha = /^[0-9a-f]{40}$/u;
const positiveID = /^[1-9][0-9]*$/u;

// The publisher verifies repository evidence and same-tree identity, not the
// truth of a human/Qual review. An authorized maintainer supplies that decision.
export function verifyAcceptance({ pr, comment, candidate, repo, number, commentID, releaseSHA, tree }) {
  if (!sha.test(releaseSHA) || !sha.test(tree) || !positiveID.test(number) || !positiveID.test(commentID)) {
    throw new Error("invalid release acceptance identity");
  }
  if (String(pr.number) !== number || pr.merged !== true || pr.base?.ref !== "main" ||
      pr.base?.repo?.full_name !== repo || pr.merge_commit_sha !== releaseSHA ||
      !sha.test(pr.head?.sha ?? "") || candidate.sha !== pr.head.sha || candidate.tree?.sha !== tree) {
    throw new Error("acceptance PR is not the merged, same-tree candidate");
  }
  const issueURL = `https://api.github.com/repos/${repo}/issues/${number}`;
  const commentURL = `https://github.com/${repo}/pull/${number}#issuecomment-${commentID}`;
  if (String(comment.id) !== commentID || comment.issue_url !== issueURL ||
      !["OWNER", "MEMBER", "COLLABORATOR"].includes(comment.author_association)) {
    throw new Error("acceptance comment is not from a repository collaborator on the merged PR");
  }
  const lines = (comment.body ?? "").split(/\r?\n/u).map((line) => line.trim());
  if (lines.filter((line) => line === "GAR-BETA-ACCEPTANCE-V1").length !== 1) {
    throw new Error("missing or duplicate fixed-candidate acceptance marker");
  }
  const field = (key) => {
    const entries = lines.filter((line) => line.startsWith(`${key}:`));
    if (entries.length !== 1 || !entries[0].slice(key.length + 1).trim()) {
      throw new Error(`missing or ambiguous ${key} reference`);
    }
    return entries[0].slice(key.length + 1).trim();
  };
  if (field("release-sha") !== releaseSHA || field("candidate-sha") !== candidate.sha ||
      field("tree-sha") !== tree || field("gate") !== "make beta PASS") {
    throw new Error("mismatched fixed-candidate acceptance record");
  }
  field("evidence");
  field("independent-review");
  return `Accepted release commit: ${releaseSHA}\n\nAccepted candidate: ${candidate.sha}\n\nIdentical Git tree: ${tree}\n\n[Independent candidate acceptance record](${commentURL})`;
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const [directory, repo, number, commentID, releaseSHA, tree] = process.argv.slice(2);
  const read = (name) => JSON.parse(readFileSync(path.join(directory, `${name}.json`), "utf8"));
  console.log(verifyAcceptance({ pr: read("pr"), comment: read("comment"), candidate: read("candidate"), repo, number, commentID, releaseSHA, tree }));
}
