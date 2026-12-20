import test from "node:test";
import assert from "node:assert/strict";
import { buildComment, NOTICES } from "../publish-review.mjs";

const repo = "ab2525/kubetorio";
const noFindings = `What this change does: Adds a table test. Load is one caller.
Looks good. Ship. Checked the diff, implementation, and tests.`;

test("buildComment renders a bounded review", () => {
  const body = buildComment({
    kind: "review",
    status: "ok",
    body: noFindings,
    durationMs: 13_300,
    estimatedCostUsd: 0.0116,
    diffTruncated: false,
  }, repo);
  assert.match(body, /<!-- kubetorio-advisory-review:v1 -->/);
  assert.match(body, /Looks good\. Ship\./);
  assert.match(body, /Pi 1\.10\.0/);
  assert.match(body, /13s/);
  assert.match(body, /estimated model cost \$0\.012/);
  assert.match(body, /Existing CI checks remain the merge gate/);
});

test("buildComment marks a timeout as infrastructure, not a finding", () => {
  const body = buildComment({ kind: "infra", status: "timeout" }, repo);
  assert.match(body, /not a code finding/);
  assert.match(body, /No code findings were produced/);
  assert.doesNotMatch(body, /Must fix/);
  assert.doesNotMatch(body, /could not authenticate/);
  assert.match(body, /docs\/ADVISORY_REVIEW\.md/);
});

test("buildComment reserves auth wording for auth evidence", () => {
  const auth = buildComment({ kind: "infra", status: "auth" }, repo);
  assert.match(auth, /could not authenticate to Amazon Bedrock/);
  assert.match(auth, /not a code finding/);

  for (const status of ["malformed", "model_error", "context_limit", "output_limit"]) {
    const body = buildComment({ kind: "infra", status }, repo);
    assert.doesNotMatch(body, /could not authenticate to Amazon Bedrock/, status);
    assert.match(body, /No code findings were produced/, status);
  }
});

test("buildComment withholds malformed review text", () => {
  const body = buildComment({
    kind: "review",
    status: "ok",
    body: "AWS failed, so this is a code finding.",
  }, repo);
  assert.match(body, /malformed or incomplete/);
  assert.doesNotMatch(body, /Must fix/);
});

test("buildComment has a clear setup notice", () => {
  const body = buildComment({ kind: "skip", status: "not_configured" }, repo);
  assert.match(body, /KUBETORIO_BEDROCK_REVIEW_ROLE_ARN/);
  assert.match(body, /not a code finding/);
  assert.equal(NOTICES.not_configured.title, "Advisory review skipped: AWS role not configured");
});
