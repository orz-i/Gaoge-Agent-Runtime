# Releasing a Beta

The Runtime Beta cohort uses one root Go module and one root release tag. The
developer-only task-agent example, Provider Transport, and detached integration
consumers remain separate modules and are not additional Runtime release tags.

## Pull request description quality

Author pull requests using real Markdown line breaks, paragraphs, headings and
lists. Do not paste literal escaped newline sequences such as the two characters
backslash and `n` in place of Markdown line breaks. The recommended CLI workflow
is to prepare a UTF-8 Markdown body file, validate it, and pass it with
`gh pr create --body-file path/to/body.md` (or `gh pr edit --body-file`).
Never use a shell-quoted `--body` string containing escaped line separators.
Inspect the actual PR body on GitHub immediately after creation/editing; a
successful CLI exit status is not sufficient evidence that Markdown rendered
correctly.

The PR template and `scripts/check-pr-body-format.mjs` provide automated
format validation on PR creation, edits and subsequent commits. A PR must not
merge while this check fails.

Content quality is a **human merge-review requirement** and cannot be replaced
by a Markdown syntax check. Before approving the PR description, verify:

- **Problem and outcome:** a concrete before/after behavior, affected users or
  runtime behavior, and why the change is necessary.
- **Design and invariants:** what actually changed, who owns the state, where
  authorization and hard safety boundaries are enforced, and notable negative
  cases. A commit-message dump is not a substitute for an explanation.
- **Evidence:** exact local test commands with outcomes, remaining CI checks,
  and important untested scenarios; never report pending checks as passed.
- **Compatibility and release:** public contracts, state upgrades, rollback
  constraints, and any dependent release/host adoption. Clearly distinguish
  shipped functionality from follow-up work.

Delete placeholder instructions before requesting review. Prefer a concise
before/after and only the details needed for the reviewer to evaluate risks;
avoid vague summaries and unrelated promotion.

## Preconditions

1. Update `VERSION`, release metadata, the TypeScript package version, notes
   and changelog in one pull request. The root module has no sibling version
   pins. The development example and detached consumers use local source.
2. Run `pnpm install --frozen-lockfile`, then `make beta` on one fixed candidate. It runs the complete static and consumer checks, race, coverage (ordinary tests execute here once), security, real PostgreSQL/Redis, and OpenTelemetry Collector gates. The full task-agent corpus remains in race and coverage. Keep actual results, SHA/tree and an independent acceptance decision; failed or unavailable checks are not passes. If the pinned Collector is unreachable, preload it or use an approved mirror/digest rather than skipping it.
3. Merge the accepted candidate to protected `main` and compare the resulting Git tree to the tested candidate tree. A squash commit may have a different SHA but must have the same tree. If the tree differs, requalify the final tree before tagging.
4. Keep npm registry publication disabled for all prereleases. Beta artifacts
   are the root Go tag and the TypeScript archive attached to GitHub Releases.
   No npm publication credentials are required.

On Windows, add an existing POSIX shell (for example Git's `bin` directory) to
`PATH` and run `make SHELL=sh beta`; the Makefile includes POSIX environment
assignments.

Review changes to `contracts/consumers` and the shared HTTP fixtures as public
contract changes, not generated test churn. A changed constructor, required
port method, wire field/type, status/error behavior, or persisted representation
needs a compatibility assessment and a concrete upgrade note. Preserve existing
fixtures unless an intentional change is documented. `make check` runs both
the Go/OpenAPI wire tests and the clean Go/packed TypeScript consumer gate;
`make integration` checks populated-store migration reapplication on real
PostgreSQL. These checks do not establish compatibility with older releases.

## Create and push the root tag

```bash
# Run ONLY after the release candidate is reviewed and merged to main.
node scripts/release-tags.mjs --version "$(cat VERSION)"
node scripts/release-tags.mjs --version "$(cat VERSION)" --create
# Use the git push command printed by release-tags.mjs.
# NEVER move existing immutable tags.
```

The canonical module list lives in `agent-runtime-boundary.json` and contains
`github.com/orz-i/Gaoge-Agent-Runtime`. The single `vX.Y.Z-beta.N` tag must point
to the accepted merge commit. Go and TypeScript source consumers are checked
during candidate acceptance; published Go consumers must resolve the actual
public version with no replacements and checksum verification enabled.

## Publish the accepted commit

After the complete local `make beta` and independent acceptance, a repository
maintainer records the actual evidence on the **merged PR** in this format
(use actual SHAs and references, not placeholders):

```text
GAR-BETA-ACCEPTANCE-V1
release-sha: <40-char merged SHA>
candidate-sha: <40-char accepted PR head SHA>
tree-sha: <40-char identical Git tree SHA>
gate: make beta PASS
evidence: <complete test evidence reference>
independent-review: <actual independent decision reference>
```

The verifier checks the PR's actual merged commit and head tree against the tag,
the comment's PR and repository collaborator association, and the unambiguous
acceptance fields. It is not a substitute for the maintainer's independent review
or a cryptographic attestation of the local test logs. Never record a PASS for a
failed or incomplete local gate. The maintainer explicitly dispatches the
publisher from `main` using the actual comment ID:

```bash
gh workflow run release.yml --ref main \
  -f release_tag="v$(cat VERSION)" \
  -f accepted_sha="<merged SHA>" \
  -f acceptance_pr="<PR number>" \
  -f acceptance_comment="<comment ID>"
```

The publisher verifies the immutable root tag and accepted tree before installing
build dependencies. It runs all 13 public Go consumers without replacements,
tests both SQLite packages with `GOWORK=off`, builds and verifies the packed
TypeScript archive, then creates the GitHub prerelease with the reviewed notes
and acceptance link. It does not rerun the complete local candidate matrix or
start database services. Full candidate acceptance and publication are separate
and neither can be replaced by a declaration of the other's success. No npm
registry publication is performed. The old automatic root-tag trigger is retired.

Never move a published tag. If a release fails because its source is defective,
fix the problem in a new prerelease version. If only a public service fails,
retain the same immutable tags and retry the publication checks after recovery.
