import test from "node:test";
import assert from "node:assert/strict";
import {
  estimateCostUsd,
  parsePiJson,
  sanitizeReviewText,
} from "../review-output.mjs";

function piStream(finalText, { stopReason = "stop", usage } = {}) {
  const events = [
    { type: "session", version: 3 },
    { type: "agent_start" },
    {
      type: "message_end",
      message: {
        role: "assistant",
        content: [{ type: "text", text: finalText }],
        stopReason,
        usage: usage || {
          input: 1000,
          output: 200,
          cacheRead: 300,
          cacheWrite: 400,
          totalTokens: 1900,
        },
      },
    },
    { type: "agent_end", messages: [], willRetry: false },
  ];
  return events.map((event) => JSON.stringify(event)).join("\n");
}

const noFindings = `What this change does: Adds a tested helper. The load is one CI job.
Looks good. Ship. Checked the complete diff, its caller, and the table test.`;

const findings = `What this change does: Changes page bounds. The load is one caller.
### Must fix
1. **Empty page panics** (\`bridge/page.go:L12-L16\`)
   - **What this is:** Slices the requested page.
   - **Problem:** An empty page at the end indexes past the slice.
   - **Fix:** Return an empty result before slicing.
   - **If we skip it:** Callers see a panic.
Verdict: fix 1 first.`;

test("parsePiJson extracts final text and usage", () => {
  const parsed = parsePiJson(piStream(noFindings));
  assert.equal(parsed.ok, true);
  assert.equal(parsed.text, noFindings);
  assert.deepEqual(parsed.usage, {
    input: 1000,
    output: 200,
    cacheRead: 300,
    cacheWrite: 400,
    totalTokens: 1900,
  });
});

test("parsePiJson rejects non-JSON output", () => {
  const parsed = parsePiJson("not json\n" + piStream(noFindings));
  assert.deepEqual(parsed, {
    ok: false,
    reason: "malformed",
    detail: "non-JSON stdout",
  });
});

test("parsePiJson treats a model error as infrastructure", () => {
  const parsed = parsePiJson(piStream("partial", { stopReason: "error" }));
  assert.equal(parsed.ok, false);
  assert.equal(parsed.reason, "model_error");
});

test("sanitizeReviewText accepts findings with file/line references", () => {
  const result = sanitizeReviewText(findings);
  assert.equal(result.ok, true);
  assert.equal(result.text, findings);
});

test("sanitizeReviewText accepts an explicit no-findings result", () => {
  const result = sanitizeReviewText(noFindings);
  assert.equal(result.ok, true);
  assert.equal(result.text, noFindings);
});

test("sanitizeReviewText rejects findings without line references", () => {
  const result = sanitizeReviewText(findings.replace(":L12-L16", ""));
  assert.equal(result.ok, false);
  assert.equal(result.reason, "malformed");
});

test("sanitizeReviewText rejects an accidental infrastructure finding", () => {
  const result = sanitizeReviewText("AWS timed out, so this PR must fix its credentials.");
  assert.equal(result.ok, false);
  assert.equal(result.reason, "malformed");
});

test("sanitizeReviewText rejects credential material", () => {
  const result = sanitizeReviewText(
    `${noFindings}\ntemporary-secret-value`,
    ["temporary-secret-value"],
  );
  assert.equal(result.ok, false);
  assert.equal(result.reason, "credential_guard");
});

test("sanitizeReviewText rejects an AWS access key shape", () => {
  const result = sanitizeReviewText(`${noFindings}\nASIAABCDEFGHIJKLMNOP`);
  assert.equal(result.ok, false);
  assert.equal(result.reason, "credential_guard");
});

test("sanitizeReviewText bounds output", () => {
  const result = sanitizeReviewText(`${noFindings}\n${"x".repeat(20_001)}`);
  assert.equal(result.ok, false);
  assert.equal(result.reason, "output_limit");
});

test("sanitizeReviewText neutralizes @mentions", () => {
  const result = sanitizeReviewText(noFindings.replace("Checked", "Checked @someone"));
  assert.equal(result.ok, true);
  assert.match(result.text, /@\u200bsomeone/);
});

test("estimateCostUsd uses Ergo US rates", () => {
  const cost = estimateCostUsd({
    input: 1_000_000,
    output: 1_000_000,
    cacheRead: 1_000_000,
    cacheWrite: 1_000_000,
  });
  assert.equal(cost, 5.808);
});
