import test from "node:test";
import assert from "node:assert/strict";
import { spawn, spawnSync } from "node:child_process";
import {
  chmodSync,
  existsSync,
  lstatSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  readlinkSync,
  rmSync,
  statSync,
  symlinkSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { basename, dirname, join } from "node:path";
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
  prepareAgentDir,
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
    untrackedCount: 2,
  });
  assert.match(local, /^Review the local working-tree change in \/work/);
  assert.match(local, /The unified local diff is \/tmp\/local\.diff/);
  assert.match(local, /ordered in layers: branch commits, staged changes/);
  assert.match(local, /2 untracked file\(s\) are excluded/);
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

test("review snapshot preserves safe symlinks and omits escaping ones", { skip: process.platform === "win32" }, () => {
  const { dir, git } = makeRepo();
  const snapshot = tempDir("kubetorio-local-review-symlink-");
  try {
    symlinkSync("tracked.txt", join(dir, "alias.txt"));
    symlinkSync("/etc/passwd", join(dir, "absolute.txt"));
    symlinkSync("../../outside.txt", join(dir, "escape.txt"));
    // This resolves inside the live repo but would resolve back to the live
    // repo (outside the snapshot) from the temporary head directory.
    symlinkSync(`../${basename(dir)}/tracked.txt`, join(dir, "leak.txt"));
    mkdirSync(join(dir, "sub"));
    symlinkSync(".", join(dir, "sub", "d"));
    symlinkSync(
      `d/../../${basename(dir)}/tracked.txt`,
      join(dir, "sub", "escape-through-dot.txt"),
    );
    git("add", ".");
    copyTrackedWorktree(dir, snapshot);

    assert.equal(lstatSync(join(snapshot, "alias.txt")).isSymbolicLink(), true);
    assert.equal(readlinkSync(join(snapshot, "alias.txt")), "tracked.txt");
    assert.equal(lstatSync(join(snapshot, "sub", "d")).isSymbolicLink(), true);
    for (const name of [
      "absolute.txt",
      "escape.txt",
      "leak.txt",
      join("sub", "escape-through-dot.txt"),
    ]) {
      assert.throws(() => lstatSync(join(snapshot, name)), { code: "ENOENT" });
    }

    writeFileSync(join(dir, "tracked.txt"), "live edit\n");
    assert.equal(readFileSync(join(snapshot, "alias.txt"), "utf8"), "one\n");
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

test("agent auth copy is a regular file and leaves a symlinked source alone", { skip: process.platform === "win32" }, () => {
  const source = tempDir("kubetorio-agent-source-");
  const targetDir = tempDir("kubetorio-agent-target-");
  const temp = tempDir("kubetorio-agent-copy-");
  try {
    const realAuth = join(targetDir, "auth.json");
    writeFileSync(realAuth, JSON.stringify({
      "amazon-bedrock": { type: "api_key", key: "super-secret-key-value" },
    }), { mode: 0o644 });
    chmodSync(realAuth, 0o644);
    symlinkSync(realAuth, join(source, "auth.json"));

    const { agentDir, secrets } = prepareAgentDir(temp, {
      PI_CODING_AGENT_DIR: source,
    });
    const copied = join(agentDir, "auth.json");
    assert.equal(lstatSync(copied).isSymbolicLink(), false);
    assert.equal(readFileSync(copied, "utf8"), readFileSync(realAuth, "utf8"));
    assert.equal(statSync(realAuth).mode & 0o777, 0o644);
    assert.ok(secrets.includes("super-secret-key-value"));
  } finally {
    rmSync(source, { recursive: true, force: true });
    rmSync(targetDir, { recursive: true, force: true });
    rmSync(temp, { recursive: true, force: true });
  }
});

test("signal cleanup removes review and credential temp directories", {
  skip: process.platform === "win32",
  timeout: 20_000,
}, async () => {
  const { dir } = makeRepo();
  const agentSource = tempDir("kubetorio-local-review-agent-source-");
  const out = tempDir("kubetorio-local-review-signal-");
  const stateFile = join(out, "state.json");
  const fakePi = join(out, "fake-pi.mjs");
  writeFileSync(fakePi, `
import { appendFileSync, writeFileSync } from "node:fs";
import { dirname } from "node:path";
const agentDir = process.argv[process.argv.indexOf("--agent-dir") + 1];
const prompt = process.argv[process.argv.length - 1];
const line = prompt.split("\\n").find((entry) => entry.startsWith("The unified local diff is "));
const diffFile = line.slice("The unified local diff is ".length).replace(/\\.$/, "");
writeFileSync(process.env.FAKE_PI_STATE, JSON.stringify({
  agentDir,
  reviewTemp: dirname(diffFile),
}));
writeFileSync(process.env.FAKE_PI_HEARTBEAT, "");
setInterval(() => appendFileSync(process.env.FAKE_PI_HEARTBEAT, "x"), 100);
setTimeout(() => {}, 60_000);
`);
  writeFileSync(join(dir, "tracked.txt"), "two\n");

  const child = spawn(process.execPath, [localReview, "--base", "HEAD"], {
    cwd: dir,
    env: {
      ...process.env,
      PI_CLI: fakePi,
      PI_CODING_AGENT_DIR: agentSource,
      FAKE_PI_STATE: stateFile,
      FAKE_PI_HEARTBEAT: join(out, "heartbeat"),
    },
    stdio: ["ignore", "pipe", "pipe"],
  });
  let stderr = "";
  child.stderr.on("data", (chunk) => {
    if (stderr.length < 4000) stderr += chunk.toString();
  });

  try {
    const started = Date.now();
    while (!existsSync(stateFile) || !existsSync(join(out, "heartbeat"))) {
      if (child.exitCode !== null || child.signalCode !== null) {
        throw new Error(`local review exited before the fake Pi started: ${stderr}`);
      }
      if (Date.now() - started > 15_000) {
        throw new Error(`fake Pi did not start: ${stderr}`);
      }
      await new Promise((resolve) => setTimeout(resolve, 50));
    }
    const state = JSON.parse(readFileSync(stateFile, "utf8"));
    assert.ok(existsSync(state.agentDir));
    assert.ok(existsSync(state.reviewTemp));

    const exited = new Promise((resolve) => {
      child.on("exit", (code, signal) => resolve({ code, signal }));
    });
    child.kill("SIGTERM");
    const result = await exited;
    assert.equal(result.code, 143);
    assert.equal(existsSync(state.agentDir), false);
    assert.equal(existsSync(state.reviewTemp), false);

    const heartbeatFile = join(out, "heartbeat");
    const firstBeat = readFileSync(heartbeatFile, "utf8").length;
    await new Promise((resolve) => setTimeout(resolve, 300));
    assert.equal(readFileSync(heartbeatFile, "utf8").length, firstBeat);
  } finally {
    child.kill("SIGKILL");
    rmSync(dir, { recursive: true, force: true });
    rmSync(agentSource, { recursive: true, force: true });
    rmSync(out, { recursive: true, force: true });
  }
});

test("local review keeps the end of a large Pi stderr log", () => {
  const { dir } = makeRepo();
  const agentDir = tempDir("kubetorio-local-review-agent-");
  const out = tempDir("kubetorio-local-review-stderr-");
  const marker = "UNIQUE_FINAL_AUTH_ERROR_MARKER";
  const fakePi = join(out, "fake-pi.mjs");
  writeFileSync(fakePi, `
import { writeSync } from "node:fs";
writeSync(2, "x".repeat(70 * 1024) + "\\n${marker}\\n");
process.exit(1);
`);
  writeFileSync(join(dir, "tracked.txt"), "two\n");

  try {
    const run = spawnSync(process.execPath, [localReview, "--base", "HEAD"], {
      cwd: dir,
      env: {
        ...process.env,
        PI_CLI: fakePi,
        PI_CODING_AGENT_DIR: agentDir,
      },
      encoding: "utf8",
      timeout: 30_000,
    });
    assert.equal(run.status, 1);
    assert.match(run.stderr, new RegExp(marker));
    assert.match(run.stderr, /not a code finding/);
  } finally {
    rmSync(dir, { recursive: true, force: true });
    rmSync(agentDir, { recursive: true, force: true });
    rmSync(out, { recursive: true, force: true });
  }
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
