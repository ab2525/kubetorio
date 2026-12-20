import { readFileSync, statSync } from "node:fs";
import { pathToFileURL } from "node:url";
import { sanitizeReviewText } from "./review-output.mjs";

const MARKER = "<!-- kubetorio-advisory-review:v1 -->";
const PI_VERSION = "1.10.0";
const PONYTAIL_VERSION = "5.4.0";
const MODEL = "us.amazon.ergo-1.0";

const NOTICES = {
  not_configured: {
    title: "Advisory review skipped: AWS role not configured",
    text: "Set the repository variable `KUBETORIO_BEDROCK_REVIEW_ROLE_ARN` to enable the Ergo review. This is a configuration notice, not a code finding.",
  },
  setup_failed: {
    title: "Advisory review unavailable",
    text: "The reviewer could not prepare its inputs or pinned tools. No code findings were produced.",
  },
  aws_credentials: {
    title: "Advisory review unavailable",
    text: "AWS OIDC credentials were unavailable. No code findings were produced.",
  },
  timeout: {
    title: "Advisory review timed out",
    text: "The review exceeded its 10-minute deadline and was stopped. This is a timeout, not an authentication failure. No code findings were produced.",
  },
  output_limit: {
    title: "Advisory review hit an output limit",
    text: "The reviewer exceeded the model output/JSON stream limit or the 20,000-character review cap. This is a size-limit failure, not an authentication failure. No code findings were produced.",
  },
  context_limit: {
    title: "Advisory review exceeded the model context window",
    text: "The review input exceeded Ergo's context window. Split the change into smaller reviews. No code findings were produced.",
  },
  auth: {
    title: "Advisory review could not authenticate to Amazon Bedrock",
    text: "Pi reported an authentication or authorization failure. Check the OIDC role, trust policy, Bedrock model access, and the redacted job log. No code findings were produced.",
  },
  malformed: {
    title: "Advisory review unavailable",
    text: "The reviewer returned malformed or incomplete output. This is an output-format failure, not an authentication diagnosis. No code findings were produced.",
  },
  credential_guard: {
    title: "Advisory review output withheld",
    text: "The output failed the credential-leak guard and was not posted. No code findings were produced.",
  },
  model_error: {
    title: "Advisory review unavailable",
    text: "Pi or Amazon Bedrock could not complete the review because of a model, service, or runtime error. This is not an authentication diagnosis unless the job log shows auth evidence. No code findings were produced.",
  },
  reviewer_error: {
    title: "Advisory review unavailable",
    text: "The reviewer hit an internal setup error. No code findings were produced.",
  },
  no_result: {
    title: "Advisory review unavailable",
    text: "The review job did not produce a result. No code findings were produced.",
  },
};

function loadResult(path) {
  try {
    if (!path || statSync(path).size > 128 * 1024) return null;
    const value = JSON.parse(readFileSync(path, "utf8"));
    return value && typeof value === "object" ? value : null;
  } catch {
    return null;
  }
}

function safeDuration(value) {
  return Number.isFinite(value) && value >= 0 && value <= 15 * 60 * 1000
    ? `${Math.round(value / 1000)}s`
    : null;
}

function safeCost(value) {
  return Number.isFinite(value) && value >= 0 && value < 100
    ? `$${value.toFixed(3)}`
    : null;
}

function buildComment(result, repo) {
  if (result?.kind === "review" && result.status === "ok") {
    const checked = sanitizeReviewText(result.body);
    if (checked.ok) {
      const metadata = [
        `Pi ${PI_VERSION}`,
        `Ponytail ${PONYTAIL_VERSION}`,
        MODEL,
      ];
      const duration = safeDuration(result.durationMs);
      const cost = safeCost(result.estimatedCostUsd);
      if (duration) metadata.push(duration);
      if (cost) metadata.push(`estimated model cost ${cost}`);
      if (result.chunkCount > 1) metadata.push(`${result.chunkCount} diff chunks`);
      if (result.diffTruncated === true) {
        metadata.push(
          result.hardLimited === true
            ? "diff hard limit reached; later chunks were not reviewed"
            : "diff truncated at 256 KiB",
        );
      }
      return [
        MARKER,
        "## 🐴 Advisory review — Ergo + Ponytail",
        "",
        "Independent adversarial review. Existing CI checks remain the merge gate.",
        "",
        checked.text,
        "",
        "---",
        metadata.join(" · "),
      ].join("\n");
    }
    result = { kind: "infra", status: "malformed" };
  }

  const status = result?.kind === "skip" && result.status === "not_configured"
    ? "not_configured"
    : result?.status;
  const notice = NOTICES[status] || NOTICES.no_result;
  const docs = `https://github.com/${repo}/blob/main/docs/ADVISORY_REVIEW.md`;
  return [
    MARKER,
    `## ${notice.title}`,
    "",
    "**This is reviewer infrastructure output, not a code finding.**",
    "",
    `${notice.text} Existing CI checks remain the merge gate. Setup and limits: ${docs}`,
    "",
    "---",
    `Pi ${PI_VERSION} · Ponytail ${PONYTAIL_VERSION} · ${MODEL}`,
  ].join("\n");
}

async function github(path, token, options = {}) {
  const apiUrl = process.env.GITHUB_API_URL || "https://api.github.com";
  const response = await fetch(`${apiUrl}${path}`, {
    ...options,
    headers: {
      accept: "application/vnd.github+json",
      authorization: `Bearer ${token}`,
      "content-type": "application/json",
      "user-agent": "kubetorio-advisory-review",
      "x-github-api-version": "2022-11-28",
      ...options.headers,
    },
  });
  if (response.status === 204) return null;
  const text = await response.text();
  if (!response.ok) {
    throw new Error(`GitHub API ${response.status}: ${text.slice(0, 300)}`);
  }
  return text ? JSON.parse(text) : null;
}

async function main() {
  const token = process.env.GITHUB_TOKEN;
  const repo = process.env.GITHUB_REPOSITORY;
  const prNumber = Number(process.env.PR_NUMBER);
  if (!token || !repo || !Number.isInteger(prNumber) || prNumber <= 0) {
    console.log("::warning::advisory review comment skipped: missing repository or token");
    return;
  }
  if (!/^[A-Za-z0-9_.-]+\/[A-Za-z0-9_.-]+$/.test(repo)) {
    console.log("::warning::advisory review comment skipped: invalid repository");
    return;
  }

  const result = loadResult(process.env.REVIEW_RESULT_FILE);
  const body = buildComment(result, repo);
  const base = `/repos/${repo}/issues/${prNumber}/comments`;
  const comments = [];

  for (let page = 1; page <= 10; page += 1) {
    const batch = await github(`${base}?per_page=100&page=${page}`, token);
    comments.push(...batch);
    if (!Array.isArray(batch) || batch.length < 100) break;
  }

  const mine = comments
    .filter((comment) =>
      comment?.user?.login === "github-actions[bot]" &&
      typeof comment.body === "string" &&
      comment.body.includes(MARKER))
    .sort((a, b) => b.id - a.id);

  if (mine.length === 0) {
    await github(base, token, { method: "POST", body: JSON.stringify({ body }) });
    console.log("advisory review comment created");
    return;
  }

  const [current, ...duplicates] = mine;
  if (current.body !== body) {
    await github(`/repos/${repo}/issues/comments/${current.id}`, token, {
      method: "PATCH",
      body: JSON.stringify({ body }),
    });
    console.log("advisory review comment updated");
  } else {
    console.log("advisory review comment unchanged");
  }

  for (const duplicate of duplicates) {
    await github(`/repos/${repo}/issues/comments/${duplicate.id}`, token, {
      method: "DELETE",
    });
  }
  if (duplicates.length > 0) {
    console.log(`removed ${duplicates.length} duplicate advisory review comment(s)`);
  }
}

export { buildComment, main, NOTICES };

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  main().catch((error) => {
    const message = error instanceof Error ? error.message : String(error);
    console.log(`::warning::advisory review comment was not posted: ${message.slice(0, 300)}`);
  });
}
