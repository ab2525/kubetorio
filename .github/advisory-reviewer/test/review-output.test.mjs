import test from "node:test";
import assert from "node:assert/strict";
import {
  estimateCostUsd,
  parsePiJson,
  sanitizeReviewText,
} from "../review-output.mjs";

function piStream(finalText, {
  stopReason = "stop",
  usage,
  errorMessage,
  rawStopReason,
} = {}) {
  const events = [
    { type: "session", version: 3 },
    { type: "agent_start" },
    {
      type: "message_end",
      message: {
        role: "assistant",
        content: [{ type: "text", text: finalText }],
        stopReason,
        ...(errorMessage ? { errorMessage } : {}),
        ...(rawStopReason ? { rawStopReason } : {}),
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

test("parsePiJson uses the final attempt after a retry", () => {
  const events = [
    {
      type: "message_end",
      message: {
        role: "assistant",
        content: [{ type: "text", text: "partial" }],
        stopReason: "error",
        errorMessage: "ServiceUnavailableException: try again",
      },
    },
    { type: "agent_end", willRetry: true },
    {
      type: "message_end",
      message: {
        role: "assistant",
        content: [{ type: "text", text: noFindings }],
        stopReason: "stop",
        usage: { input: 1, output: 1, cacheRead: 0, cacheWrite: 0, totalTokens: 2 },
      },
    },
    { type: "agent_end", willRetry: false },
  ];
  const parsed = parsePiJson(events.map((event) => JSON.stringify(event)).join("\n"));
  assert.equal(parsed.ok, true);
  assert.equal(parsed.text, noFindings);
});

test("parsePiJson does not reuse an answer Pi discarded for a retry", () => {
  const valid = {
    type: "message_end",
    message: {
      role: "assistant",
      content: [{ type: "text", text: noFindings }],
      stopReason: "stop",
      usage: { input: 1, output: 1, cacheRead: 0, cacheWrite: 0, totalTokens: 2 },
    },
  };
  const retryOnly = parsePiJson([
    JSON.stringify(valid),
    JSON.stringify({ type: "agent_end", willRetry: true }),
  ].join("\n"));
  assert.equal(retryOnly.ok, false);
  assert.equal(retryOnly.reason, "malformed");

  const finalWithoutAnswer = parsePiJson([
    JSON.stringify(valid),
    JSON.stringify({ type: "agent_end", willRetry: true }),
    JSON.stringify({ type: "agent_end", willRetry: false }),
  ].join("\n"));
  assert.equal(finalWithoutAnswer.ok, false);
  assert.equal(finalWithoutAnswer.detail, "missing assistant response");
});

test("parsePiJson only calls auth when Pi reports auth evidence", () => {
  const auth = parsePiJson(piStream("partial", {
    stopReason: "error",
    errorMessage: "AccessDeniedException: not authorized to perform bedrock:InvokeModel",
  }));
  assert.equal(auth.ok, false);
  assert.equal(auth.reason, "auth");
  assert.match(auth.authEvidence, /AccessDeniedException|not authorized/);

  const throttling = parsePiJson(piStream("partial", {
    stopReason: "error",
    errorMessage: "ThrottlingException: rate exceeded",
  }));
  assert.equal(throttling.reason, "model_error");
  assert.equal(throttling.authEvidence, undefined);

  const invalidModel = parsePiJson(piStream("partial", {
    stopReason: "error",
    errorMessage: "ValidationException: The provided model identifier is invalid",
  }));
  assert.equal(invalidModel.reason, "model_error");
});

test("parsePiJson distinguishes context and output limit stops", () => {
  const context = parsePiJson(piStream("partial", {
    stopReason: "length",
    rawStopReason: "MODEL_CONTEXT_WINDOW_EXCEEDED",
  }));
  assert.equal(context.ok, false);
  assert.equal(context.reason, "context_limit");

  const output = parsePiJson(piStream("partial", {
    stopReason: "length",
    rawStopReason: "MAX_TOKENS",
  }));
  assert.equal(output.ok, false);
  assert.equal(output.reason, "output_limit");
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

test("parsePiJson rejects JSON lines that are not events", () => {
  for (const line of ["null", "[]", "1"]) {
    const parsed = parsePiJson(`${line}\n${piStream(noFindings)}`);
    assert.equal(parsed.reason, "malformed", line);
  }
});

test("sanitizeReviewText rejects a must-fix finding with a ship verdict", () => {
  const ship = findings.replace("Verdict: fix 1 first.", "Verdict: Ship.");
  assert.equal(sanitizeReviewText(ship).reason, "malformed");
  assert.equal(sanitizeReviewText(ship.replace("Must fix", "Nice to have")).ok, true);
});

test("sanitizeReviewText needs a clean review to say what was checked", () => {
  const [preamble] = noFindings.split("\n");
  for (const rest of ["Verdict: Ship.", "Not checked: the tests."]) {
    const result = sanitizeReviewText(`${preamble}\nLooks good. Ship.\n${rest}`);
    assert.equal(result.reason, "malformed", rest);
  }
});

test("sanitizeReviewText strips C1 controls and lone carriage returns", () => {
  const result = sanitizeReviewText(`${noFindings}\u009b2J\rhidden`);
  assert.equal(result.ok, true);
  assert.doesNotMatch(result.text, /[\r\x80-\x9f]/);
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
  const awsKeyShape = `${"ASIA"}${"ABCDEFGHIJKLMNOP"}`;
  const result = sanitizeReviewText(`${noFindings}\n${awsKeyShape}`);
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
