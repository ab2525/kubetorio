const MAX_REVIEW_CHARS = 20_000;
const MAX_FINDINGS = 12;

// Evidence that the auth path itself failed. Do not add generic words like
// "credentials" here: model/runtime failures must not be relabelled as auth.
const AUTH_EVIDENCE_PATTERNS = [
  /\bUnrecognizedClientException\b/,
  /\bInvalidAccessKeyId\b/,
  /\bInvalidClientTokenId\b/,
  /\bInvalidIdentityToken\b/,
  /\bIDPCommunicationError\b/,
  /\bIDPRejectedClaim\b/,
  /\bExpiredToken(?:Exception)?\b/,
  /\bRequestExpired\b/,
  /\bRequestExpired\b/,
  /\bAccessDeniedException\b/,
  /\bAuthFailure\b/,
  /\bMissingAuthenticationToken(?:Exception)?\b/,
  /\bSignatureDoesNotMatch\b/,
  /\bUnauthorizedOperation\b/,
  /\bUnauthorized(?:Exception)?\b/i,
  /\bHTTP\/\d(?:\.\d)?\s+401\b/i,
  /\bHTTP\/\d(?:\.\d)?\s+403\b/i,
  /\bstatusCode["'\s:=]+401\b/,
  /\bstatusCode["'\s:=]+403\b/,
  /\b401\s+Unauthorized\b/i,
  /\b403\s+Forbidden\b/i,
  /security token/i,
  /could not load credentials/i,
  /unable to locate credentials/i,
  /failed to (?:load|resolve|refresh) credentials/i,
  /\bNo API key\b/i,
  /not authorized/i,
  /token (?:has )?expired/i,
  /\bSSOToken\b/,
  /\bSSOTokenProviderFailure\b/,
];

/** Return the matching auth evidence, or null when the failure is not auth. */
export function authEvidence(text) {
  if (typeof text !== "string" || !text) return null;
  for (const pattern of AUTH_EVIDENCE_PATTERNS) {
    const match = text.match(pattern);
    if (match) return match[0];
  }
  return null;
}

/** Classify parsed Pi output; auth requires evidence from Pi's error path. */
export function classifyParsedFailure(parsed, stderr = "") {
  if (parsed?.reason === "context_limit") return { kind: "context_limit" };
  if (parsed?.reason === "output_limit") return { kind: "output_limit" };
  const evidence = parsed?.authEvidence ||
    authEvidence(parsed?.detail) ||
    authEvidence(stderr);
  if (parsed?.reason === "auth" || evidence) {
    return { kind: "auth", evidence: evidence || "Pi reported an auth error" };
  }
  if (parsed?.reason === "model_error") return { kind: "model_error" };
  return { kind: "malformed" };
}

const ZERO_USAGE = Object.freeze({
  input: 0,
  output: 0,
  cacheRead: 0,
  cacheWrite: 0,
  totalTokens: 0,
});

function finite(value) {
  return Number.isFinite(value) && value >= 0 ? value : 0;
}

function addUsage(total, usage) {
  if (!usage || typeof usage !== "object") return;
  for (const key of Object.keys(ZERO_USAGE)) {
    total[key] += finite(usage[key]);
  }
}

function messageText(message) {
  if (!Array.isArray(message?.content)) return "";
  return message.content
    .filter((part) => part?.type === "text" && typeof part.text === "string")
    .map((part) => part.text)
    .join("\n")
    .trim();
}

/** Parse Pi's JSON event stream without retaining tool output or file contents. */
export function parsePiJson(stdout) {
  if (typeof stdout !== "string" || stdout.length === 0) {
    return { ok: false, reason: "malformed", detail: "empty output" };
  }

  const usage = { ...ZERO_USAGE };
  let sawAgentEnd = false;
  let sawFinalAgentEnd = false;
  let eventIndex = 0;
  let lastAssistantIndex = -1;
  let finalAgentEndIndex = -1;
  let lastAssistant;

  for (const line of stdout.split(/\r?\n/)) {
    if (!line.trim()) continue;
    eventIndex += 1;
    let event;
    try {
      event = JSON.parse(line);
    } catch {
      return { ok: false, reason: "malformed", detail: "non-JSON stdout" };
    }
    if (typeof event?.type !== "string") {
      return { ok: false, reason: "malformed", detail: "stdout line is not a Pi event" };
    }

    if (event.type === "agent_end") {
      sawAgentEnd = true;
      if (event.willRetry === true) {
        // A retried answer is discarded; only a later final attempt counts.
        lastAssistant = undefined;
        lastAssistantIndex = -1;
        sawFinalAgentEnd = false;
        finalAgentEndIndex = -1;
      } else {
        sawFinalAgentEnd = true;
        finalAgentEndIndex = eventIndex;
      }
      continue;
    }

    if (event.type !== "message_end" || event.message?.role !== "assistant") {
      continue;
    }

    addUsage(usage, event.message.usage);
    lastAssistant = {
      text: messageText(event.message),
      stopReason: event.message.stopReason,
      rawStopReason: typeof event.message.rawStopReason === "string"
        ? event.message.rawStopReason
        : undefined,
      errorMessage: typeof event.message.errorMessage === "string"
        ? event.message.errorMessage
        : undefined,
    };
    lastAssistantIndex = eventIndex;
  }

  if (!sawAgentEnd) {
    return { ok: false, reason: "malformed", detail: "missing agent_end" };
  }
  if (!sawFinalAgentEnd) {
    return { ok: false, reason: "malformed", detail: "missing final agent_end" };
  }
  if (!lastAssistant) {
    return { ok: false, reason: "malformed", detail: "missing assistant response" };
  }
  if (lastAssistantIndex > finalAgentEndIndex) {
    return { ok: false, reason: "malformed", detail: "assistant response after final agent_end" };
  }
  if (lastAssistant.stopReason === "error") {
    const evidence = authEvidence(lastAssistant.errorMessage || "");
    return {
      ok: false,
      reason: evidence ? "auth" : "model_error",
      detail: lastAssistant.errorMessage || "model stopped with error",
      ...(evidence ? { authEvidence: evidence } : {}),
    };
  }
  if (lastAssistant.stopReason === "length") {
    const contextExceeded =
      lastAssistant.rawStopReason === "MODEL_CONTEXT_WINDOW_EXCEEDED";
    return {
      ok: false,
      reason: contextExceeded ? "context_limit" : "output_limit",
      detail: contextExceeded
        ? "the model context window was exceeded"
        : "the model reached its output token limit",
    };
  }
  if (lastAssistant.stopReason !== "stop" || !lastAssistant.text) {
    return { ok: false, reason: "malformed", detail: "incomplete final response" };
  }

  return { ok: true, text: lastAssistant.text, usage };
}

/**
 * Return auth evidence only when Pi's JSON error path reports it. This avoids
 * treating numbers or words inside a partial review as an auth diagnosis.
 */
export function piAuthEvidence(stdout) {
  if (typeof stdout !== "string" || !stdout) return null;
  const parsed = parsePiJson(stdout);
  return !parsed.ok && parsed.reason === "auth"
    ? parsed.authEvidence || null
    : null;
}

function hasSeverityHeading(text) {
  return /^#{1,6}\s*(?:Must fix|Should fix|Nice to have)\s*:?\s*$/im.test(text) ||
    /^\*\*(?:Must fix|Should fix|Nice to have):\*\*/im.test(text);
}

/**
 * Validate and bound the model's review before it can become a PR comment.
 * Returns a reason code, never raw rejected model output.
 */
export function sanitizeReviewText(input, secretValues = []) {
  if (typeof input !== "string") {
    return { ok: false, reason: "malformed", detail: "review is not text" };
  }

  let text = input
    .replace(/\r\n/g, "\n")
    .replace(/\x1b\[[0-9;?]*[ -/]*[@-~]/g, "")
    .replace(/[\x00-\x08\x0b-\x1f\x7f-\x9f]/g, "")
    .replace(/<!--[\s\S]*?-->/g, "")
    .trim();

  for (const secret of secretValues) {
    if (typeof secret === "string" && secret.length >= 8 && text.includes(secret)) {
      return { ok: false, reason: "credential_guard", detail: "credential material in review" };
    }
  }

  if (/\b(?:AKIA|ASIA)[0-9A-Z]{16}\b/.test(text) ||
      /-----BEGIN [A-Z ]*PRIVATE KEY-----/.test(text)) {
    return { ok: false, reason: "credential_guard", detail: "credential material in review" };
  }

  if (!text || text.length > MAX_REVIEW_CHARS) {
    return { ok: false, reason: "output_limit", detail: "review is empty or exceeds 20,000 characters" };
  }
  if (!text.startsWith("What this change does:")) {
    return { ok: false, reason: "malformed", detail: "missing review preamble" };
  }

  const findings = hasSeverityHeading(text);
  const noFindings = /^Looks good\. Ship\.\s+Checked\b/m.test(text);
  const verdict = /^Verdict:\s+\S+/m.test(text);
  const shipVerdict = /^Verdict:\s+Ship\.?\s*$/im.test(text);
  const findingCount = (text.match(/^\d+\.\s+\S/gm) || []).length;
  const referenceCount = (text.match(/:L\d+(?:-L?\d+)?/g) || []).length;

  if (findings) {
    if (!verdict || noFindings) {
      return { ok: false, reason: "malformed", detail: "findings without verdict" };
    }
    if (shipVerdict && /^(?:#{1,6}\s*|\*\*)Must fix\b/im.test(text)) {
      return { ok: false, reason: "malformed", detail: "must-fix findings with a ship verdict" };
    }
    if (findingCount === 0 || findingCount > MAX_FINDINGS) {
      return { ok: false, reason: "malformed", detail: "invalid finding count" };
    }
    if (referenceCount < findingCount) {
      return { ok: false, reason: "malformed", detail: "missing file/line reference" };
    }
  } else if (!noFindings || (verdict && !shipVerdict) || findingCount > 0) {
    return { ok: false, reason: "malformed", detail: "neither findings nor no-findings result" };
  }

  // A review is data. Do not let model output notify arbitrary users or teams.
  text = text.replace(/@(?=[A-Za-z0-9][A-Za-z0-9-]{0,38}\b)/g, "@\u200b");

  return { ok: true, text };
}

export function estimateCostUsd(usage) {
  if (!usage) return 0;
  return (
    finite(usage.input) * 1.10 +
    finite(usage.output) * 3.30 +
    finite(usage.cacheRead) * 0.033 +
    finite(usage.cacheWrite) * 1.375
  ) / 1_000_000;
}

export { MAX_REVIEW_CHARS, MAX_FINDINGS };
