import test from "node:test";
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import {
  mkdtempSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import {
  buildPiArgs,
  buildReviewPrompt,
  MAX_DIFF_BYTES,
  MODEL,
  MODEL_MAX_OUTPUT_TOKENS,
  PONYTAIL_PROMPT_FILE,
  REVIEW_CONTRACT_FILE,
  withPinnedModelConfig,
} from "../review-config.mjs";
import {
  countUntracked,
  copyTrackedWorktree,
  parseArgs,
  resolveBase,
  resolvePiRuntime,
  ReviewSetupError,
  writeLocalDiff,
} from "../local-review.mjs";

const here = dirname(fileURLToPath(import.meta.url));
const reviewerRoot = dirname(here);
const localReview = join(reviewerRoot, "local-review.mjs");

function tempDir(prefix) {
  return mkdtempSync(join(tmpdir(), prefix));
}

function makeRepo() {
  const dir = tempDir("kubetorio-local-review-repo-");
  const git = (...args) => {
    const result = spawnSync("git", args, { cwd: dir, encoding: "utf8" });
    assert.equal(result.status, 0, result.stderr || `git ${args.join(" ")} failed`);
    return result.stdout;
  };
  git("init", "-q");
  git("config", "user.name", "Local Review Test");
  git("config", "user.email", "local-review@example.invalid");
  git("config", "commit.gpgsign", "false");
  writeFileSync(join(dir, "tracked.txt"), "one\n");
  git("add", ".");
  git("commit", "-q", "-m", "base");
  return { dir, git };
}

test("shared Pi args pin the model, review assets and read/search-only tools", () => {
  const args = buildPiArgs({ agentDir: "/tmp/agent", prompt: "REVIEW PROMPT" });
  assert.equal(args[args.indexOf("--model") + 1], MODEL);
  assert.equal(args[args.indexOf("--tools") + 1], "read,grep,find,ls");
  assert.equal(args.at(-1), "REVIEW PROMPT");
  for (const flag of [
    "--no-extensions",
    "--no-mcp",
    "--no-skills",
    "--no-prompt-templates",
    "--no-themes",
    "--no-context-files",
    "--no-session",
    "--offline",
    "--no-approve",
  ]) {
    assert.ok(args.includes(flag), `missing ${flag}`);
  }
  for (const forbidden of ["bash", "edit", "write"]) {
    assert.ok(!args.includes(forbidden), `tool ${forbidden} must not be enabled`);
  }
  assert.ok(args.includes(PONYTAIL_PROMPT_FILE));
  assert.ok(args.includes(REVIEW_CONTRACT_FILE));
});

test("shared prompt names the same diff, base and contract in both modes", () => {
  const ci = buildReviewPrompt({
    headDir: "/head",
    baseDir: "/base",
    diffFile: "/tmp/pr.diff",
    diffTruncated: false,
  });
  assert.match(ci, /^Review the pull request in \/head/);
  assert.match(ci, /The unified PR diff is \/tmp\/pr\.diff/);
  assert.match(ci, /The pre-change base checkout is \/base/);
  assert.match(ci, /The diff file is complete\./);

  const local = buildReviewPrompt({
    headDir: "/work",
    baseDir: "/base",
    diffFile: "/tmp/local.diff",
    diffTruncated: true,
    local: true,
  });
  assert.match(local, /^Review the local working-tree change in \/work/);
  assert.match(local, /The unified local diff is \/tmp\/local\.diff/);
  assert.match(local, /ordered in layers: branch commits, staged changes/);
  assert.match(local, /truncated at 256 KiB/);
  assert.match(local, /Follow the review contract exactly\./);
});

test("model override preserves the developer's provider configuration", () => {
  const existing = {
    $schema: "https://pi.dev/schemas/models.schema.json",
    providers: {
      "amazon-bedrock": {
        apiKey: "keep-me",
        models: [{ id: MODEL, name: "Ergo", maxTokens: 131_000 }],
        modelOverrides: { [MODEL]: { contextWindow: 1_000_000 } },
      },
    },
  };
  const merged = withPinnedModelConfig(existing);
  const provider = merged.providers["amazon-bedrock"];
  assert.equal(provider.apiKey, "keep-me");
  assert.deepEqual(provider.models, existing.providers["amazon-bedrock"].models);
  assert.equal(provider.modelOverrides[MODEL].contextWindow, 1_000_000);
  assert.equal(provider.modelOverrides[MODEL].maxTokens, MODEL_MAX_OUTPUT_TOKENS);
  assert.equal(merged.$schema, existing.$schema);
  assert.equal(
    existing.providers["amazon-bedrock"].modelOverrides[MODEL].maxTokens,
    undefined,
    "must not mutate the caller's config",
  );

  const local = withPinnedModelConfig(existing, { maxTokens: 32 * 1024 });
  assert.equal(
    local.providers["amazon-bedrock"].modelOverrides[MODEL].maxTokens,
    32 * 1024,
  );
});

test("parseArgs defaults to main and accepts another base", () => {
  assert.deepEqual(parseArgs([]), { base: "main", help: false });
  assert.deepEqual(parseArgs(["--base", "origin/main"]), {
    base: "origin/main",
    help: false,
  });
  assert.deepEqual(parseArgs(["--base=HEAD~3"]), { base: "HEAD~3", help: false });
  assert.equal(parseArgs(["--help"]).help, true);
  assert.throws(() => parseArgs(["--base"]), ReviewSetupError);
  assert.throws(() => parseArgs(["--unknown"]), ReviewSetupError);
});

test("review snapshot copies tracked edits but not untracked files", () => {
  const { dir, git } = makeRepo();
  const snapshot = tempDir("kubetorio-local-review-snapshot-");
  try {
    writeFileSync(join(dir, "tracked.txt"), "snapshot\n");
    writeFileSync(join(dir, "untracked.txt"), "not reviewed\n");
    copyTrackedWorktree(dir, snapshot);
    assert.equal(readFileSync(join(snapshot, "tracked.txt"), "utf8"), "snapshot\n");
    assert.throws(() => readFileSync(join(snapshot, "untracked.txt"), "utf8"));

    git("add", "-N", "untracked.txt");
    copyTrackedWorktree(dir, snapshot);
    assert.equal(readFileSync(join(snapshot, "untracked.txt"), "utf8"), "not reviewed\n");
  } finally {
    rmSync(dir, { recursive: true, force: true });
    rmSync(snapshot, { recursive: true, force: true });
  }
});

test("local diff includes tracked edits and opt-in untracked files", () => {
  const { dir, git } = makeRepo();
  const out = tempDir("kubetorio-local-review-diff-");
  try {
    writeFileSync(join(dir, "tracked.txt"), "two\n");
    writeFileSync(join(dir, "new.txt"), "brand new\n");
    assert.equal(countUntracked(dir), 1);

    const { mergeBase } = resolveBase(dir, "HEAD");
    const diffFile = join(out, "change.diff");
    const untracked = countUntracked(dir);
    writeLocalDiff(dir, mergeBase, diffFile, untracked);
    let diff = readFileSync(diffFile, "utf8");
    assert.match(diff, /tracked\.txt/);
    assert.match(diff, /\+two/);
    assert.doesNotMatch(diff, /new\.txt/);

    git("add", "-N", "new.txt");
    assert.equal(countUntracked(dir), 0);
    writeLocalDiff(dir, mergeBase, diffFile, 0);
    diff = readFileSync(diffFile, "utf8");
    assert.match(diff, /new\.txt/);
    assert.match(diff, /\+brand new/);
  } finally {
    rmSync(dir, { recursive: true, force: true });
    rmSync(out, { recursive: true, force: true });
  }
});

test("local diff keeps committed and staged layers when the worktree hides them", () => {
  const { dir, git } = makeRepo();
  const out = tempDir("kubetorio-local-review-layers-");
  try {
    const { mergeBase } = resolveBase(dir, "HEAD");

    writeFileSync(join(dir, "tracked.txt"), "committed\n");
    git("add", "tracked.txt");
    git("commit", "-q", "-m", "committed change");
    // Leave the index at the commit but restore the base content in the
    // working tree, so only the committed layer still sees the change.
    writeFileSync(join(dir, "tracked.txt"), "one\n");

    const diffFile = join(out, "change.diff");
    writeLocalDiff(dir, mergeBase, diffFile, 0);
    let diff = readFileSync(diffFile, "utf8");
    assert.match(diff, /\+committed/);

    writeFileSync(join(dir, "tracked.txt"), "staged\n");
    git("add", "tracked.txt");
    writeFileSync(join(dir, "tracked.txt"), "one\n");
    writeLocalDiff(dir, mergeBase, diffFile, 0);
    diff = readFileSync(diffFile, "utf8");
    assert.match(diff, /\+staged/);
  } finally {
    rmSync(dir, { recursive: true, force: true });
    rmSync(out, { recursive: true, force: true });
  }
});

test("an empty diff is a setup failure, not a review", () => {
  const { dir } = makeRepo();
  const out = tempDir("kubetorio-local-review-empty-");
  try {
    const { mergeBase } = resolveBase(dir, "HEAD");
    assert.throws(
      () => writeLocalDiff(dir, mergeBase, join(out, "change.diff"), 0),
      (error) => {
        assert.ok(error instanceof ReviewSetupError);
        assert.match(error.message, /no changes to review/);
        return true;
      },
    );
  } finally {
    rmSync(dir, { recursive: true, force: true });
    rmSync(out, { recursive: true, force: true });
  }
});

test("resolvePiRuntime fails clearly for a bad PI_CLI", () => {
  assert.throws(
    () => resolvePiRuntime({ PI_CLI: "/definitely/not/a/pi/cli.js", PATH: "" }),
    /PI_CLI does not exist/,
  );
});

test("local review prints a valid review and treats auth failure as infrastructure", () => {
  const { dir } = makeRepo();
  const agentDir = tempDir("kubetorio-local-review-agent-");
  const out = tempDir("kubetorio-local-review-fake-");
  const finalText = [
    "What this change does: Updates a tracked file. The load is one local checkout.",
    "Looks good. Ship. Checked the complete diff, tracked.txt, and the base version.",
  ].join("\n");
  const events = [
    {
      type: "message_end",
      message: {
        role: "assistant",
        content: [{ type: "text", text: finalText }],
        stopReason: "stop",
        usage: { input: 10, output: 5, cacheRead: 0, cacheWrite: 0, totalTokens: 15 },
      },
    },
    { type: "agent_end", willRetry: false },
  ];
  const fakePi = join(out, "fake-pi.mjs");
  writeFileSync(fakePi, `console.log(${JSON.stringify(events.map((event) => JSON.stringify(event)).join("\n"))});\n`);
  const env = {
    ...process.env,
    PI_CLI: fakePi,
    PI_CODING_AGENT_DIR: agentDir,
  };

  try {
    writeFileSync(join(dir, "tracked.txt"), "two\n");
    const ok = spawnSync(process.execPath, [localReview, "--base", "HEAD"], {
      cwd: dir,
      env,
      encoding: "utf8",
      timeout: 30_000,
    });
    assert.equal(ok.status, 0, ok.stderr);
    assert.match(ok.stdout, /Looks good\. Ship\./);
    assert.match(ok.stderr, /review completed/);

    const authFailure = spawnSync(
      process.execPath,
      [localReview, "--base", "HEAD"],
      {
        cwd: dir,
        env: { ...env, PI_CLI: join(out, "missing-pi.mjs") },
        encoding: "utf8",
        timeout: 30_000,
      },
    );
    assert.equal(authFailure.status, 1);
    assert.match(authFailure.stderr, /PI_CLI does not exist/);
    assert.match(authFailure.stderr, /not a code finding/);
    assert.doesNotMatch(authFailure.stdout, /Looks good\. Ship\./);
  } finally {
    rmSync(dir, { recursive: true, force: true });
    rmSync(agentDir, { recursive: true, force: true });
    rmSync(out, { recursive: true, force: true });
  }
});
