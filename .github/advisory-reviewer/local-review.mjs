#!/usr/bin/env node
import { spawnSync } from "node:child_process";
import {
  accessSync,
  chmodSync,
  constants as fsConstants,
  cpSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  statSync,
  writeFileSync,
} from "node:fs";
import { homedir, tmpdir } from "node:os";
import { delimiter, join, resolve } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";
import {
  buildPiArgs,
  buildReviewPrompt,
  LOCAL_MODEL_MAX_OUTPUT_TOKENS,
  MAX_DIFF_BYTES,
  MODEL,
  PI_VERSION,
  PINNED_PI_CLI,
  PONYTAIL_PROMPT_FILE,
  PONYTAIL_VERSION,
  prepareDiff,
  REVIEW_CONTRACT_FILE,
  REVIEW_TIMEOUT_MS,
  withPinnedModelConfig,
} from "./review-config.mjs";
import {
  estimateCostUsd,
  parsePiJson,
  sanitizeReviewText,
} from "./review-output.mjs";

const USAGE = `Usage:
  make review [BASE=<branch-or-commit>]
  node .github/advisory-reviewer/local-review.mjs [--base <branch-or-commit>]

BASE defaults to main. The review covers committed, staged and unstaged
changes to tracked files between BASE and the working tree.`;

export class ReviewSetupError extends Error {
  constructor(message, hint) {
    super(message);
    this.name = "ReviewSetupError";
    this.hint = hint;
  }
}

export function parseArgs(argv) {
  let base = "main";
  for (let index = 0; index < argv.length; index += 1) {
    const arg = argv[index];
    if (arg === "--help" || arg === "-h") return { base, help: true };
    if (arg === "--base") {
      index += 1;
      if (index >= argv.length || !argv[index].trim()) {
        throw new ReviewSetupError("--base needs a branch or commit");
      }
      base = argv[index];
      continue;
    }
    if (arg.startsWith("--base=")) {
      base = arg.slice("--base=".length);
      if (!base.trim()) throw new ReviewSetupError("--base needs a branch or commit");
      continue;
    }
    throw new ReviewSetupError(`unknown argument: ${arg}`, USAGE);
  }
  return { base, help: false };
}

function git(cwd, args) {
  return spawnSync("git", args, {
    cwd,
    encoding: "utf8",
    maxBuffer: 16 * 1024 * 1024,
  });
}

export function resolveBase(root, base) {
  const baseResult = git(root, ["rev-parse", "--verify", `${base}^{commit}`]);
  if (baseResult.status !== 0) {
    throw new ReviewSetupError(
      `base revision "${base}" was not found in this repository`,
      "Fetch it, or choose another base: make review BASE=<branch-or-commit>.",
    );
  }
  const baseCommit = baseResult.stdout.trim();
  const mergeResult = git(root, ["merge-base", baseCommit, "HEAD"]);
  if (mergeResult.status !== 0) {
    throw new ReviewSetupError(
      `could not find a merge base between "${base}" and HEAD`,
      "Choose a base that shares history with this branch: make review BASE=<branch-or-commit>.",
    );
  }
  return { baseCommit, mergeBase: mergeResult.stdout.trim() };
}

export function countUntracked(root) {
  const result = git(root, ["ls-files", "--others", "--exclude-standard", "-z"]);
  if (result.status !== 0 || !result.stdout) return 0;
  return result.stdout.split("\0").filter(Boolean).length;
}

export function writeLocalDiff(root, mergeBase, destination, untrackedCount) {
  // A PR contains the branch commits; a local review must also include what is
  // staged and what is still only in the working tree. Keep the layers in that
  // order so the reviewer sees the same work the user is about to publish.
  const layers = [
    ["branch", [mergeBase, "HEAD"]],
    ["staged", ["--cached", "HEAD"]],
    ["worktree", []],
  ];
  const chunks = [];
  for (const [name, args] of layers) {
    const file = `${destination}.${name}`;
    const result = git(root, [
      "diff",
      "--no-color",
      "--no-ext-diff",
      `--output=${file}`,
      ...args,
    ]);
    if (result.status !== 0) {
      throw new ReviewSetupError(
        "git diff failed while preparing the review",
        (result.stderr || "").trim(),
      );
    }
    const data = readFileSync(file);
    if (data.length > 0) chunks.push(data);
  }

  const raw = `${destination}.raw`;
  const combined = [];
  for (const [index, chunk] of chunks.entries()) {
    if (index > 0) combined.push(Buffer.from("\n"));
    combined.push(chunk);
  }
  writeFileSync(raw, Buffer.concat(combined));

  try {
    return prepareDiff(raw, destination);
  } catch (error) {
    if (!(error instanceof Error) || error.message !== "empty diff") throw error;
    throw new ReviewSetupError(
      "there are no changes to review",
      untrackedCount > 0
        ? `Untracked files are not in the diff. Include them with: git add -N <paths> (or git add <paths>), then run make review again.`
        : "Commit, stage, or edit tracked files before running make review.",
    );
  }
}

function isExecutable(path) {
  try {
    if (!statSync(path).isFile()) return false;
    if (process.platform !== "win32") accessSync(path, fsConstants.X_OK);
    return true;
  } catch {
    return false;
  }
}

export function resolvePiRuntime(env = process.env) {
  const explicit = env.PI_CLI?.trim();
  if (explicit) {
    const cli = resolve(explicit);
    if (!existsSync(cli)) {
      throw new ReviewSetupError(
        `PI_CLI does not exist: ${cli}`,
        "Point PI_CLI at Pi's dist/cli.js, or unset it to use the pinned install or `pi` on PATH.",
      );
    }
    return { command: process.execPath, args: [cli], label: cli };
  }

  if (existsSync(PINNED_PI_CLI)) {
    return {
      command: process.execPath,
      args: [PINNED_PI_CLI],
      label: `pinned Pi ${PI_VERSION}`,
    };
  }

  const executable = process.platform === "win32" ? "pi.exe" : "pi";
  for (const directory of (env.PATH || "").split(delimiter)) {
    if (!directory) continue;
    const candidate = join(directory, executable);
    if (isExecutable(candidate)) {
      return { command: candidate, args: [], label: candidate };
    }
  }

  throw new ReviewSetupError(
    "Pi runtime not found",
    "Install Pi so `pi` is on PATH, or install the pinned reviewer runtime:\n  cd .github/advisory-reviewer && npm ci --ignore-scripts",
  );
}

function defaultAgentDir() {
  return join(homedir(), ".pi", "agent");
}

function prepareAgentDir(temp, env) {
  const sourceAgent = env.PI_CODING_AGENT_DIR?.trim()
    ? resolve(env.PI_CODING_AGENT_DIR)
    : defaultAgentDir();
  const agentDir = join(temp, "agent");
  mkdirSync(agentDir, { recursive: true, mode: 0o700 });

  const authSource = join(sourceAgent, "auth.json");
  const authDestination = join(agentDir, "auth.json");
  if (existsSync(authSource)) {
    cpSync(authSource, authDestination);
    chmodSync(authDestination, 0o600);
  }

  const modelsSource = join(sourceAgent, "models.json");
  let existingModels = {};
  if (existsSync(modelsSource)) {
    try {
      existingModels = JSON.parse(readFileSync(modelsSource, "utf8"));
    } catch {
      throw new ReviewSetupError(
        `cannot parse ${modelsSource}`,
        "Fix the JSON or point PI_CODING_AGENT_DIR at a valid Pi agent directory.",
      );
    }
  }
  writeFileSync(
    join(agentDir, "models.json"),
    `${JSON.stringify(withPinnedModelConfig(existingModels, {
      maxTokens: LOCAL_MODEL_MAX_OUTPUT_TOKENS,
    }), null, 2)}\n`,
    { mode: 0o600 },
  );

  return { agentDir, sourceAgent, hasStoredAuth: existsSync(authSource) };
}

function secretValues(env) {
  return [
    env.AWS_ACCESS_KEY_ID,
    env.AWS_SECRET_ACCESS_KEY,
    env.AWS_SESSION_TOKEN,
    env.AWS_SECURITY_TOKEN,
    env.AWS_BEARER_TOKEN_BEDROCK,
    env.ACTIONS_ID_TOKEN_REQUEST_TOKEN,
    env.GITHUB_TOKEN,
  ]
    .filter((value) => typeof value === "string" && value.length >= 8)
    .sort((left, right) => right.length - left.length);
}

function redact(text, secrets) {
  let safe = text || "";
  for (const secret of secrets) safe = safe.split(secret).join("[redacted]");
  return safe.slice(-3000);
}

function checkNodeVersion() {
  const [major, minor] = process.versions.node.split(".").map(Number);
  if (major < 22 || (major === 22 && minor < 19)) {
    throw new ReviewSetupError(
      `Node.js >=22.19.0 is required (found ${process.versions.node})`,
      "Install Node.js >=22.19.0 (for example with nvm), then re-run make review.",
    );
  }
}

function authHint(env) {
  const configured = env.PI_CODING_AGENT_DIR?.trim()
    ? resolve(env.PI_CODING_AGENT_DIR)
    : defaultAgentDir();
  return [
    "Pi could not authenticate to Amazon Bedrock or run the model.",
    `Check ${configured}/auth.json and your AWS environment (AWS_PROFILE, AWS_REGION, AWS credentials, or AWS_BEARER_TOKEN_BEDROCK).`,
    "Run `pi` and use /login amazon-bedrock if needed, and verify access to us.amazon.ergo-1.0.",
  ].join("\n");
}

export function main(argv = process.argv.slice(2), env = process.env) {
  let temp;
  try {
    const { base, help } = parseArgs(argv);
    if (help) {
      console.log(USAGE);
      return 0;
    }
    checkNodeVersion();

    const rootResult = git(process.cwd(), ["rev-parse", "--show-toplevel"]);
    if (rootResult.status !== 0) {
      throw new ReviewSetupError(
        "not inside a git checkout",
        "Run make review from the Kubetorio repository.",
      );
    }
    const root = rootResult.stdout.trim();

    for (const path of [PONYTAIL_PROMPT_FILE, REVIEW_CONTRACT_FILE]) {
      if (!existsSync(path)) {
        throw new ReviewSetupError(`vendored reviewer asset is missing: ${path}`);
      }
    }

    const { mergeBase } = resolveBase(root, base);
    temp = mkdtempSync(join(tmpdir(), "kubetorio-review-"));

    const untrackedCount = countUntracked(root);
    const diffFile = join(temp, "change.diff");
    const diffTruncated = writeLocalDiff(root, mergeBase, diffFile, untrackedCount);

    const baseDir = join(temp, "base");
    mkdirSync(baseDir, { mode: 0o700 });
    const archiveFile = join(temp, "base.tar");
    const archive = git(root, [
      "archive",
      "--format=tar",
      `--output=${archiveFile}`,
      mergeBase,
    ]);
    if (archive.status !== 0) {
      throw new ReviewSetupError(
        "could not create the base checkout for the reviewer",
        (archive.stderr || "").trim(),
      );
    }
    const extract = spawnSync("tar", ["-xf", archiveFile, "-C", baseDir], {
      encoding: "utf8",
    });
    if (extract.error?.code === "ENOENT") {
      throw new ReviewSetupError("tar is required to prepare the base checkout");
    }
    if (extract.status !== 0) {
      throw new ReviewSetupError(
        "could not unpack the base checkout for the reviewer",
        (extract.stderr || "").trim(),
      );
    }

    const runtime = resolvePiRuntime(env);
    const { agentDir, sourceAgent, hasStoredAuth } = prepareAgentDir(temp, env);
    const prompt = buildReviewPrompt({
      headDir: root,
      baseDir,
      diffFile,
      diffTruncated,
      local: true,
    });
    const args = buildPiArgs({ agentDir, prompt });
    const secrets = secretValues(env);

    console.error(`review base: ${base} (merge-base ${mergeBase.slice(0, 12)})`);
    console.error(`review runtime: ${runtime.label}`);
    console.error(`review auth: ${sourceAgent}${hasStoredAuth ? "/auth.json" : " (ambient credentials)"}`);
    console.error(`review model: ${MODEL}, Ponytail ${PONYTAIL_VERSION}, read/search-only tools`);
    if (diffTruncated) {
      console.error(`note: diff truncated at ${MAX_DIFF_BYTES / 1024} KiB; the reviewer was asked to inspect the rest.`);
    }
    if (untrackedCount > 0) {
      console.error(
        `note: ${untrackedCount} untracked file(s) are not in the diff. Include them with: git add -N <paths>`,
      );
    }
    console.error("running local review (this can take a few minutes)...\n");

    const started = Date.now();
    const run = spawnSync(runtime.command, [...runtime.args, ...args], {
      cwd: root,
      env,
      encoding: "utf8",
      timeout: REVIEW_TIMEOUT_MS,
      maxBuffer: 16 * 1024 * 1024,
    });
    const durationMs = Date.now() - started;

    if (run.error) {
      if (run.error.code === "ETIMEDOUT") {
        throw new ReviewSetupError(
          `Pi review timed out after ${REVIEW_TIMEOUT_MS / 60_000} minutes`,
          "No review was produced. Re-run with a smaller diff or a larger timeout in review-config.mjs.",
        );
      }
      if (run.error.code === "ENOBUFS") {
        throw new ReviewSetupError(
          "Pi produced more output than the local runner allows",
          "No review was printed. Inspect the change for unusually large generated files.",
        );
      }
      throw new ReviewSetupError(
        `Pi runtime could not be started: ${run.error.message}`,
        authHint(env),
      );
    }
    if (run.status !== 0) {
      const detail = redact(run.stderr || run.stdout, secrets);
      throw new ReviewSetupError(
        `Pi exited with status ${run.status}; no review was produced`,
        `${detail ? `${detail}\n\n` : ""}${authHint(env)}`,
      );
    }

    const parsed = parsePiJson(run.stdout);
    if (env.KEEP_REVIEW_TEMP === "1" && temp) {
      writeFileSync(join(temp, "pi-stdout.jsonl"), run.stdout || "", { mode: 0o600 });
      writeFileSync(join(temp, "pi-stderr.txt"), run.stderr || "", { mode: 0o600 });
    }
    if (!parsed.ok) {
      const detail = redact(parsed.detail || "", secrets);
      const stderr = redact(run.stderr, secrets);
      throw new ReviewSetupError(
        `Pi did not produce a usable review (${parsed.reason})`,
        [detail, stderr, authHint(env)].filter(Boolean).join("\n"),
      );
    }

    const sanitized = sanitizeReviewText(parsed.text, secrets);
    if (!sanitized.ok) {
      throw new ReviewSetupError(
        `review output was rejected (${sanitized.reason}: ${sanitized.detail})`,
        "No review was printed. Re-run the review; if this repeats, inspect the reviewer output with the fixture verifier.",
      );
    }

    console.log(sanitized.text);
    console.error(
      `\nreview completed in ${(durationMs / 1000).toFixed(1)}s, ` +
        `estimated model cost $${estimateCostUsd(parsed.usage).toFixed(4)}.`,
    );
    return 0;
  } catch (error) {
    const setupError = error instanceof ReviewSetupError
      ? error
      : new ReviewSetupError(
          error instanceof Error ? error.message : String(error),
        );
    console.error(`\nmake review: ${setupError.message}`);
    if (setupError.hint) console.error(setupError.hint);
    console.error("This is a local review setup/infrastructure failure, not a code finding.");
    return 1;
  } finally {
    if (temp) {
      if (env.KEEP_REVIEW_TEMP === "1") {
        console.error(`review files kept in ${temp} (contains a private auth copy; delete when done).`);
      } else {
        rmSync(temp, { recursive: true, force: true });
      }
    }
  }
}

const invokedDirectly = process.argv[1] &&
  pathToFileURL(resolve(process.argv[1])).href === import.meta.url;
if (invokedDirectly) {
  process.exitCode = main();
}
