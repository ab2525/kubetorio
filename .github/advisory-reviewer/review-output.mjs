const MAX_REVIEW_CHARS = 20_000;
const MAX_FINDINGS = 12;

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
  let lastAssistant;

  for (const line of stdout.split(/\r?\n/)) {
    if (!line.trim()) continue;
    let event;
    try {
      event = JSON.parse(line);
    } catch {
      return { ok: false, reason: "malformed", detail: "non-JSON stdout" };
    }

    if (event.type === "agent_end") {
      sawAgentEnd = true;
      if (event.willRetry === true) {
        return { ok: false, reason: "model_error", detail: "Pi requested a retry" };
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
      errorMessage: typeof event.message.errorMessage === "string"
        ? event.message.errorMessage
        : undefined,
    };
  }

  if (!sawAgentEnd) {
    return { ok: false, reason: "malformed", detail: "missing agent_end" };
  }
  if (!lastAssistant) {
    return { ok: false, reason: "malformed", detail: "missing assistant response" };
  }
  if (lastAssistant.stopReason === "error") {
    return {
      ok: false,
      reason: "model_error",
      detail: lastAssistant.errorMessage || "model stopped with error",
    };
  }
  if (lastAssistant.stopReason !== "stop" || !lastAssistant.text) {
    return { ok: false, reason: "malformed", detail: "incomplete final response" };
  }

  return { ok: true, text: lastAssistant.text, usage };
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
    .replace(/[\x00-\x08\x0b\x0c\x0e-\x1f\x7f]/g, "")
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
    return { ok: false, reason: "output_limit", detail: "empty or oversized review" };
  }
  if (!text.startsWith("What this change does:")) {
    return { ok: false, reason: "malformed", detail: "missing review preamble" };
  }

  const findings = hasSeverityHeading(text);
  const noFindings = /^Looks good\. Ship\.\s+\S+/m.test(text);
  const verdict = /^Verdict:\s+\S+/m.test(text);
  const shipVerdict = /^Verdict:\s+Ship\.?\s*$/im.test(text);
  const findingCount = (text.match(/^\d+\.\s+\S/gm) || []).length;
  const referenceCount = (text.match(/:L\d+(?:-L?\d+)?/g) || []).length;

  if (findings) {
    if (!verdict || noFindings) {
      return { ok: false, reason: "malformed", detail: "findings without verdict" };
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
