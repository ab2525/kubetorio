import test from "node:test";
import assert from "node:assert/strict";
import { aggregateReviewTexts, parseReview } from "../review-aggregate.mjs";
import { sanitizeReviewText } from "../review-output.mjs";

function findingReview({
  summary,
  heading = "Must fix",
  number = 1,
  title,
  reference,
  body = "A concrete failure.",
  includeReference = true,
}) {
  return [
    `What this change does: ${summary}`,
    `### ${heading}`,
    `${number}. **${title}**${includeReference ? ` (\`${reference}\`)` : ""}`,
    `   - **What this is:** ${body}`,
    `   - **Problem:** ${body}`,
    "   - **Fix:** Return before the bad access.",
    "   - **If we skip it:** The caller sees the failure.",
    `Verdict: fix ${number} first.`,
  ].join("\n");
}

const noFindings = (summary, checked = "the complete diff, its callers, and tests") => [
  `What this change does: ${summary}`,
  `Looks good. Ship. Checked ${checked}.`,
].join("\n");

test("aggregateReviewTexts merges chunks and removes cross-chunk duplicates", () => {
  const first = findingReview({
    summary: "Changes paging. Load is one caller.",
    title: "Empty page panics",
    reference: "bridge/page.go:L12-L16",
  });
  const second = [
    "What this change does: Adds the matching test. Load is one caller.",
    "### Must fix",
    "1. **Empty page panics** (`bridge/page.go:L12-L16`)",
    "   - **What this is:** A concrete failure.",
    "   - **Problem:** The same panic.",
    "   - **Fix:** Return before the bad access.",
    "   - **If we skip it:** The caller sees the failure.",
    "### Should fix",
    "2. **Missing regression test** (`bridge/page_test.go:L1-L2`)",
    "   - **What this is:** No test covers the empty page.",
    "   - **Problem:** The regression can return.",
    "   - **Fix:** Add the table case.",
    "   - **If we skip it:** CI will not catch it.",
    "Verdict: fix 1 and 2 first.",
  ].join("\n");

  const result = aggregateReviewTexts([
    { text: first, chunk: 0 },
    { text: second, chunk: 1 },
  ]);
  assert.equal(result.ok, true);
  assert.equal((result.text.match(/Empty page panics/g) || []).length, 1);
  assert.equal((result.text.match(/^### Must fix$/gm) || []).length, 1);
  assert.equal((result.text.match(/^### Should fix$/gm) || []).length, 1);
  assert.match(result.text, /^1\. \*\*Empty page panics\*\*/m);
  assert.match(result.text, /^2\. \*\*Missing regression test\*\*/m);
  assert.equal((result.text.match(/^Verdict:/gm) || []).length, 1);
  assert.equal((result.text.match(/^What this change does:/gm) || []).length, 1);
  assert.match(result.text, /Changes paging/);
  assert.match(result.text, /Adds the matching test/);
  assert.equal(sanitizeReviewText(result.text).ok, true, sanitizeReviewText(result.text).detail);
});

test("aggregateReviewTexts keeps different findings at the same range", () => {
  const first = findingReview({
    summary: "Changes paging.",
    title: "Empty page panics",
    reference: "bridge/page.go:L12-L16",
    body: "A crash detail.",
  });
  const second = findingReview({
    summary: "Changes auth.",
    title: "Token leaks to the log",
    reference: "bridge/page.go:L12-L16",
    body: "A leak detail.",
  });
  const result = aggregateReviewTexts([
    { text: first, chunk: 0 },
    { text: second, chunk: 1 },
  ]);
  assert.equal(result.ok, true);
  assert.match(result.text, /Empty page panics/);
  assert.match(result.text, /Token leaks to the log/);
  assert.equal((result.text.match(/^\d+\. \*\*/gm) || []).length, 2);
});

test("aggregateReviewTexts keeps same-chunk findings at the same range", () => {
  const review = [
    "What this change does: Changes paging. Load is one caller.",
    "### Must fix",
    "1. **First defect** (`bridge/page.go:L12-L16`)",
    "   - **What this is:** First detail.",
    "2. **Second defect** (`bridge/page.go:L12-L16`)",
    "   - **What this is:** Second detail.",
    "Verdict: fix 1 and 2 first.",
  ].join("\n");
  const result = aggregateReviewTexts([review]);
  assert.equal(result.ok, true);
  assert.match(result.text, /First defect/);
  assert.match(result.text, /Second defect/);
});

test("aggregateReviewTexts preserves a clean review's checked text", () => {
  const single = noFindings("Changes one file. Load is one caller.", "src/api.js and npm test");
  const preserved = aggregateReviewTexts([single]);
  assert.equal(preserved.ok, true);
  assert.equal(preserved.text, single);

  const result = aggregateReviewTexts([
    noFindings("Changes one file. Load is one caller.", "src/api.js and npm test"),
    noFindings("Changes another file. Load is one caller.", "src/worker.js and npm test"),
  ]);
  assert.equal(result.ok, true);
  assert.equal((result.text.match(/Looks good\. Ship\./g) || []).length, 1);
  assert.match(result.text, /src\/api\.js/);
  assert.match(result.text, /src\/worker\.js/);
  assert.match(result.text, /Combined across 2 chunks/);
  assert.equal(sanitizeReviewText(result.text).ok, true);
});

test("aggregateReviewTexts preserves references found below the finding title", () => {
  const review = [
    "What this change does: Changes auth. Load is one caller.",
    "### Must fix",
    "1. **Missing auth check**",
    "   - **What this is:** The handler trusts its input.",
    "   - **Problem:** Reached from `src/api.js:L20-L30`.",
    "   - **Fix:** Check the token.",
    "   - **If we skip it:** Anyone can call it.",
    "Verdict: fix 1 first.",
  ].join("\n");
  const result = aggregateReviewTexts([review]);
  assert.equal(result.ok, true);
  assert.match(result.text, /Missing auth check/);
  assert.match(result.text, /src\/api\.js:L20-L30/);
  assert.equal(sanitizeReviewText(result.text).ok, true);
});

test("aggregateReviewTexts rejects a finding with no reference instead of shipping", () => {
  const review = [
    "What this change does: Changes auth. Load is one caller.",
    "### Must fix",
    "1. **Missing auth check**",
    "   - **What this is:** No location anywhere.",
    "Verdict: fix 1 first.",
  ].join("\n");
  const result = aggregateReviewTexts([review]);
  assert.equal(result.ok, false);
  assert.equal(result.reason, "malformed");
  assert.doesNotMatch(result.text || "", /Looks good\. Ship\./);
});

test("aggregateReviewTexts keeps the merged review under the output cap", () => {
  const reviews = [];
  for (let chunk = 0; chunk < 4; chunk += 1) {
    const lines = [`What this change does: Chunk ${chunk} changes files. Load is one caller.`];
    for (let finding = 0; finding < 3; finding += 1) {
      lines.push(
        finding === 0 ? "### Must fix" : finding === 1 ? "### Should fix" : "### Nice to have",
        `${finding + 1}. **Finding ${chunk}-${finding}** (\`src/file${chunk}.js:L${finding + 1}-L${finding + 2}\`)`,
        `   - **What this is:** ${"detail ".repeat(180)}`,
        `   - **Problem:** ${"failure ".repeat(180)}`,
        "   - **Fix:** Fix it.",
        "   - **If we skip it:** It stays broken.",
      );
    }
    lines.push("Verdict: fix 1 first.");
    reviews.push({ text: lines.join("\n"), chunk });
  }

  const result = aggregateReviewTexts(reviews);
  assert.equal(result.ok, true, result.detail);
  assert.ok(result.text.length <= 20_000, `merged length ${result.text.length}`);
  assert.match(result.text, /additional finding\(s\) were omitted/);
  const sanitized = sanitizeReviewText(result.text);
  assert.equal(sanitized.ok, true, sanitized.detail);
});

test("aggregateReviewTexts does not dedupe on a shared generic body line", () => {
  const first = findingReview({
    summary: "Changes paging.",
    title: "Empty page panics",
    reference: "bridge/page.go:L12-L16",
    body: "A shared description.",
  });
  const second = [
    "What this change does: Changes auth.",
    "### Must fix",
    "1. **Token leaks to the log** (`bridge/page.go:L12-L16`)",
    "   - **What this is:** A shared description.",
    "   - **Problem:** The token is written at info level.",
    "   - **Fix:** Remove the log line.",
    "   - **If we skip it:** Tokens leak.",
    "Verdict: fix 1 first.",
  ].join("\n");
  const result = aggregateReviewTexts([
    { text: first, chunk: 0 },
    { text: second, chunk: 1 },
  ]);
  assert.equal(result.ok, true);
  assert.match(result.text, /Empty page panics/);
  assert.match(result.text, /Token leaks to the log/);
});

test("aggregateReviewTexts dedupes the same finding across overlapping ranges", () => {
  const first = findingReview({
    summary: "Changes paging.",
    title: "Empty page panics",
    reference: "bridge/page.go:L12-L16",
  });
  const second = findingReview({
    summary: "Changes paging.",
    title: "Empty page panics",
    reference: "bridge/page.go:L12-L17",
    body: "A different wording of the same failure.",
  });
  const result = aggregateReviewTexts([
    { text: first, chunk: 0 },
    { text: second, chunk: 1 },
  ]);
  assert.equal(result.ok, true);
  assert.equal((result.text.match(/Empty page panics/g) || []).length, 1);
});

test("aggregateReviewTexts bounds joined clean-review text", () => {
  const longChecked = `src/large-file.js ${"detail ".repeat(1000)}`;
  const result = aggregateReviewTexts([
    noFindings("Changes one file. Load is one caller.", longChecked),
    noFindings("Changes another file. Load is one caller.", longChecked),
  ]);
  assert.equal(result.ok, true, result.detail);
  assert.ok(result.text.length <= 20_000, `merged length ${result.text.length}`);
  assert.match(result.text, /Combined across 2 chunks/);
  assert.equal(sanitizeReviewText(result.text).ok, true);
});

test("aggregateReviewTexts reports hard limits in Not checked", () => {
  const result = aggregateReviewTexts(
    [
      noFindings("Changes one file. Load is one caller."),
      noFindings("Changes another file. Load is one caller."),
    ],
    { notes: ["the 4-chunk limit was reached; later files were not reviewed."] },
  );
  assert.equal(result.ok, true);
  assert.match(result.text, /Not checked:.*4-chunk limit/);
  assert.match(result.text, /Looks good\. Ship\./);
  assert.equal(sanitizeReviewText(result.text).ok, true);
});

test("aggregateReviewTexts keeps a wrapped multi-line preamble", () => {
  const first = [
    "What this change does: Changes paging.",
    "Load is one caller with an empty page.",
    "",
    "### Must fix",
    "1. **Empty page panics** (`bridge/page.go:L12-L16`)",
    "   - **What this is:** A concrete failure.",
    "   - **Problem:** An empty page panics.",
    "   - **Fix:** Return before the bad access.",
    "   - **If we skip it:** The caller sees the failure.",
    "Verdict: fix 1 first.",
  ].join("\n");
  const second = noFindings("Changes another file. Load is one caller.", "src/other.js");
  const result = aggregateReviewTexts([
    { text: first, chunk: 0 },
    { text: second, chunk: 1 },
  ]);
  assert.equal(result.ok, true);
  assert.match(result.text, /Load is one caller with an empty page\./);
});

test("aggregateReviewTexts parses inline bold severity headings", () => {
  const review = [
    "What this change does: Changes auth. Load is one caller.",
    "**Must fix:** see below",
    "1. **Missing auth check** (`src/api.js:L20-L30`)",
    "   - **What this is:** The handler trusts its input.",
    "   - **Problem:** Anyone can call it.",
    "   - **Fix:** Check the token.",
    "   - **If we skip it:** Unauthorized access.",
    "Verdict: fix 1 first.",
  ].join("\n");
  assert.equal(sanitizeReviewText(review).ok, true);
  const result = aggregateReviewTexts([review]);
  assert.equal(result.ok, true);
  assert.match(result.text, /Missing auth check/);
  assert.doesNotMatch(result.text, /Looks good\. Ship\./);
});

test("aggregateReviewTexts does not claim complete coverage on a hard limit", () => {
  const result = aggregateReviewTexts(
    [
      noFindings("Changes one file. Load is one caller."),
      noFindings("Changes another file. Load is one caller."),
    ],
    {
      hardLimited: true,
      notes: ["the 4-chunk limit was reached; 1 later chunk was not reviewed."],
    },
  );
  assert.equal(result.ok, true);
  assert.doesNotMatch(result.text, /complete diff/);
  assert.doesNotMatch(result.text, /Checked the complete/);
  assert.match(result.text, /Not checked:.*1 later chunk/);
  assert.match(result.text, /reviewed chunk\(s\)/);
  assert.equal(sanitizeReviewText(result.text).ok, true);
});

test("parseReview keeps finding bodies with their section", () => {
  const parsed = parseReview(findingReview({
    summary: "Changes paging.",
    title: "Empty page panics",
    reference: "bridge/page.go:L12-L16",
  }));
  assert.equal(parsed.findings.length, 1);
  assert.equal(parsed.findings[0].section, "Must fix");
  assert.equal(parsed.findings[0].reference.path, "bridge/page.go");
  assert.equal(parsed.findings[0].reference.start, 12);
  assert.equal(parsed.findings[0].reference.end, 16);
});

test("aggregateReviewTexts accepts a reference without backticks", () => {
  const plain = findingReview({
    summary: "Changes `parse`.",
    title: "Crash",
    reference: "src/a.ts:L10-L12",
  }).replace("`src/a.ts:L10-L12`", "src/a.ts:L10-L12");
  assert.equal(sanitizeReviewText(plain).ok, true);
  assert.deepEqual(parseReview(plain).findings[0].reference, {
    path: "src/a.ts",
    start: 10,
    end: 12,
  });
  assert.equal(aggregateReviewTexts([plain]).ok, true);
});
