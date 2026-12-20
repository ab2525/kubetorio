#!/usr/bin/env node
import { spawn, spawnSync } from "node:child_process";
import {
  accessSync,
  constants as fsConstants,
  cpSync,
  existsSync,
  lstatSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  readlinkSync,
  realpathSync,
  rmSync,
  statSync,
  symlinkSync,
  writeFileSync,
} from "node:fs";
import { homedir, tmpdir } from "node:os";
import {
  delimiter,
  dirname,
  isAbsolute,
  join,
  relative,
  resolve,
  sep,
} from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";
import {
  buildPiArgs,
  buildReviewPrompt,
  LOCAL_MAX_STDOUT_BYTES,
  LOCAL_MODEL_MAX_OUTPUT_TOKENS,
  LOCAL_REVIEW_TIMEOUT_MS,
  MAX_DIFF_BYTES,
  MAX_REVIEW_CHUNKS,
  MODEL,
  PI_VERSION,
  PINNED_PI_CLI,
  PONYTAIL_PROMPT_FILE,
  PONYTAIL_VERSION,
  prepareDiff,
  prepareDiffChunks,
  REVIEW_CONTRACT_FILE,
  withPinnedModelConfig,
} from "./review-config.mjs";
import {
  authEvidence,
  classifyParsedFailure,
  estimateCostUsd,
  parsePiJson,
  piAuthEvidence,
  sanitizeReviewText,
} from "./review-output.mjs";
import { aggregateReviewTexts } from "./review-aggregate.mjs";

export { classifyParsedFailure };

const USAGE = `Usage:
  make review [BASE=<branch-or-commit>]
  node .github/advisory-reviewer/local-review.mjs [--base <branch-or-commit>]

BASE defaults to main. The review covers committed, staged and unstaged
changes to tracked files between BASE and the working tree.`;

export class ReviewSetupError extends Error {
  constructor(message, hint, kind = "setup") {
    super(message);
    this.name = "ReviewSetupError";
    this.hint = hint;
    this.kind = kind;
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

/**
 * Snapshot the files a PR would contain: tracked files as they exist in the
 * working tree, with no untracked files. The reviewer reads this snapshot, not
 * a live checkout that could change during the run.
 */
export function copyTrackedWorktree(root, destination) {
  const result = git(root, ["ls-files", "-z"]);
  if (result.status !== 0) {
    throw new ReviewSetupError(
      "could not list tracked files for the review snapshot",
      (result.stderr || "").trim(),
    );
  }

  mkdirSync(destination, { recursive: true, mode: 0o700 });
  const symlinks = [];
  for (const relativeName of result.stdout.split("\0")) {
    if (!relativeName) continue;
    const source = join(root, relativeName);
    const target = join(destination, relativeName);
    let stat;
    try {
      stat = lstatSync(source);
    } catch (error) {
      if (error?.code === "ENOENT") continue; // deleted in the working tree
      throw error;
    }
    if (!stat.isFile() && !stat.isSymbolicLink()) continue; // e.g. submodule
    mkdirSync(dirname(target), { recursive: true, mode: 0o700 });
    if (stat.isSymbolicLink()) {
      const link = readlinkSync(source);
      if (isAbsolute(link)) continue;
      let type = "file";
      try {
        if (statSync(source).isDirectory()) type = "dir";
      } catch {
        // Keep the file default for a dangling link; validation removes it.
      }
      try {
        symlinkSync(link, target, type);
        symlinks.push(target);
      } catch {
        // Do not dereference-copy: the target may be outside the checkout.
      }
      continue;
    }
    cpSync(source, target, { force: true });
  }

  // path.resolve cannot see through symlinks followed by `..`. Validate the
  // finished snapshot with realpath so no link can reach the live checkout or
  // another host path.
  const snapshotRoot = realpathSync(destination);
  for (const linkPath of symlinks) {
    try {
      const resolved = realpathSync(linkPath);
      const rel = relative(snapshotRoot, resolved);
      if (rel === ".." || rel.startsWith(`..${sep}`) || isAbsolute(rel)) {
        rmSync(linkPath, { force: true });
      }
    } catch {
      rmSync(linkPath, { force: true });
    }
  }
}

function writeRawLocalDiff(root, mergeBase, destination) {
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
      "-c", "diff.noprefix=false",
      "-c", "diff.mnemonicPrefix=false",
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
  return raw;
}

function emptyDiffError(untrackedCount) {
  return new ReviewSetupError(
    "there are no changes to review",
    untrackedCount > 0
      ? `Untracked files are not in the diff. Include them with: git add -N <paths> (or git add <paths>), then run make review again.`
      : "Commit, stage, or edit tracked files before running make review.",
  );
}

export function writeLocalDiff(root, mergeBase, destination, untrackedCount) {
  const raw = writeRawLocalDiff(root, mergeBase, destination);
  try {
    return prepareDiff(raw, destination);
  } catch (error) {
    if (!(error instanceof Error) || error.message !== "empty diff") throw error;
    throw emptyDiffError(untrackedCount);
  }
}

export function writeLocalDiffChunks(
  root,
  mergeBase,
  destination,
  untrackedCount,
  options,
) {
  const raw = writeRawLocalDiff(root, mergeBase, destination);
  try {
    return prepareDiffChunks(raw, destination, options);
  } catch (error) {
    if (!(error instanceof Error) || error.message !== "empty diff") throw error;
    throw emptyDiffError(untrackedCount);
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

function runtimeFor(candidate, env) {
  if (process.platform === "win32" && /\.(?:cmd|bat)$/i.test(candidate)) {
    return {
      command: env.ComSpec || "cmd.exe",
      args: ["/c", candidate],
      label: candidate,
    };
  }
  return { command: candidate, args: [], label: candidate };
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
    if (process.platform === "win32") {
      // npm installs pi.cmd and pi.bat on Windows, not necessarily pi.exe.
      for (const extension of [".exe", ".cmd", ".bat"]) {
        const candidate = join(directory, `pi${extension}`);
        if (isExecutable(candidate)) return runtimeFor(candidate, env);
      }
      continue;
    }
    const candidate = join(directory, executable);
    if (isExecutable(candidate)) {
      return runtimeFor(candidate, env);
    }
  }

  throw new ReviewSetupError(
    "Pi runtime not found",
    "Install Pi so `pi` is on PATH, or install the pinned reviewer runtime:\n  cd .github/advisory-reviewer && npm ci --ignore-scripts",
  );
}

function collectCredentialSecrets(value, key, secrets) {
  if (Array.isArray(value)) {
    for (const entry of value) collectCredentialSecrets(entry, key, secrets);
    return secrets;
  }
  if (!value || typeof value !== "object") return secrets;
  for (const [name, entry] of Object.entries(value)) {
    if (name === "env" && entry && typeof entry === "object") {
      for (const [envName, envValue] of Object.entries(entry)) {
        if (typeof envValue === "string" && envValue.length >= 8 &&
            /key|token|secret|password|credential/i.test(envName)) {
          secrets.push(envValue);
        }
      }
      continue;
    }
    if (typeof entry === "string") {
      if (entry.length >= 8 &&
          /key|token|secret|password|credential|access|refresh|authorization/i.test(name)) {
        secrets.push(entry);
      }
      continue;
    }
    collectCredentialSecrets(entry, name, secrets);
  }
  return secrets;
}

function defaultAgentDir() {
  return join(homedir(), ".pi", "agent");
}

export function prepareAgentDir(temp, env) {
  const sourceAgent = env.PI_CODING_AGENT_DIR?.trim()
    ? resolve(env.PI_CODING_AGENT_DIR)
    : defaultAgentDir();
  const agentDir = join(temp, "agent");
  mkdirSync(agentDir, { recursive: true, mode: 0o700 });

  const authSource = join(sourceAgent, "auth.json");
  const authDestination = join(agentDir, "auth.json");
  if (existsSync(authSource)) {
    // Read through a dotfile symlink and write a regular file. cpSync would
    // preserve the link and chmodSync would then change the real target.
    writeFileSync(authDestination, readFileSync(authSource), { mode: 0o600 });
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
  const secrets = [];
  if (existsSync(authSource)) {
    try {
      collectCredentialSecrets(
        JSON.parse(readFileSync(authSource, "utf8")),
        "",
        secrets,
      );
    } catch {
      // Pi reports malformed auth; the local runner still must not echo it.
    }
  }
  collectCredentialSecrets(existingModels, "", secrets);
  writeFileSync(
    join(agentDir, "models.json"),
    `${JSON.stringify(withPinnedModelConfig(existingModels, {
      maxTokens: LOCAL_MODEL_MAX_OUTPUT_TOKENS,
    }), null, 2)}\n`,
    { mode: 0o600 },
  );

  return { agentDir, sourceAgent, hasStoredAuth: existsSync(authSource), secrets };
}

function secretValues(env, extra = []) {
  return [
    env.AWS_ACCESS_KEY_ID,
    env.AWS_SECRET_ACCESS_KEY,
    env.AWS_SESSION_TOKEN,
    env.AWS_SECURITY_TOKEN,
    env.AWS_BEARER_TOKEN_BEDROCK,
    env.ACTIONS_ID_TOKEN_REQUEST_TOKEN,
    env.GITHUB_TOKEN,
    ...extra,
  ]
    .filter((value) => typeof value === "string" && value.length >= 8)
    .sort((left, right) => right.length - left.length);
}

function redact(text, secrets) {
  let safe = text || "";
  for (const secret of secrets) safe = safe.split(secret).join("[redacted]");
  return safe.slice(-3000);
}

function killChild(child, signal = "SIGKILL") {
  if (!child?.pid) return;
  if (process.platform === "win32") {
    const result = spawnSync(
      "taskkill",
      ["/T", "/F", "/PID", String(child.pid)],
      { stdio: "ignore" },
    );
    if (result.status === 0) return;
  }
  try {
    if (process.platform !== "win32") process.kill(-child.pid, signal);
    else child.kill(signal);
  } catch {
    try {
      child.kill(signal);
    } catch {
      // Already gone.
    }
  }
}

function runPiProcess({ command, args, cwd, env, timeoutMs, maxStdoutBytes, onChild }) {
  return new Promise((resolvePromise, reject) => {
    const child = spawn(command, args, {
      cwd,
      env,
      stdio: ["ignore", "pipe", "pipe"],
      detached: process.platform !== "win32",
    });
    onChild?.(child);

    let stdout = "";
    let stdoutBytes = 0;
    let stderr = "";
    let timedOut = false;
    let overflow = false;
    const timer = setTimeout(() => {
      timedOut = true;
      killChild(child, "SIGTERM");
      setTimeout(() => killChild(child, "SIGKILL"), 5000).unref();
    }, timeoutMs);

    child.stdout.setEncoding("utf8");
    child.stderr.setEncoding("utf8");
    child.stdout.on("data", (chunk) => {
      stdoutBytes += Buffer.byteLength(chunk, "utf8");
      if (stdoutBytes > maxStdoutBytes) {
        overflow = true;
        killChild(child);
        return;
      }
      stdout += chunk;
    });
    child.stderr.on("data", (chunk) => {
      stderr = (stderr + chunk).slice(-65_536);
    });
    child.on("error", (error) => {
      clearTimeout(timer);
      onChild?.(null);
      reject(error);
    });
    child.on("close", (code, signal) => {
      clearTimeout(timer);
      onChild?.(null);
      resolvePromise({ code, signal, stdout, stderr, timedOut, overflow });
    });
  });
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
    "Pi could not authenticate to Amazon Bedrock.",
    `Check ${configured}/auth.json and your AWS environment (AWS_PROFILE, AWS_REGION, AWS credentials, or AWS_BEARER_TOKEN_BEDROCK).`,
    "Run `pi` and use /login amazon-bedrock if needed, and verify access to us.amazon.ergo-1.0.",
  ].join("\n");
}

function modelFailureHint() {
  return [
    "No review was produced. This is not an authentication diagnosis.",
    "Check the Pi/Bedrock error above for model access, quota, or service health, then re-run.",
    "Use KEEP_REVIEW_TEMP=1 make review to inspect Pi's raw JSON output.",
  ].join("\n");
}

function malformedHint() {
  return [
    "Pi returned incomplete or invalid output. This is not an authentication diagnosis.",
    "Re-run the review; if it repeats, use KEEP_REVIEW_TEMP=1 make review to inspect Pi's raw JSON output.",
  ].join("\n");
}

function limitHint(kind) {
  const what = kind === "context_limit"
    ? "the model's context window"
    : "the model's output-token/JSON-stream limit or the 20,000-character review cap";
  return [
    `The review exceeded ${what}. This is an oversized-review failure, not an authentication failure.`,
    "Re-run with a smaller change or lower MAX_DIFF_BYTES in review-config.mjs. MAX_REVIEW_CHUNKS controls coverage, not chunk size; any hard limit is reported in Not checked.",
  ].join("\n");
}

/** Classify a Pi process result. Timeout wins even if stderr contains auth text. */
export function classifyPiRun(run) {
  if (run?.timedOut) return { kind: "timeout" };
  if (run?.overflow) return { kind: "output_limit" };
  const evidence = authEvidence(run?.stderr) || piAuthEvidence(run?.stdout);
  return evidence ? { kind: "auth", evidence } : { kind: "model_error" };
}

export async function main(argv = process.argv.slice(2), env = process.env) {
  let temp;
  let agentTemp;
  let activeChild;
  const cleanup = () => {
    for (const directory of [temp, agentTemp]) {
      if (!directory) continue;
      try {
        rmSync(directory, { recursive: true, force: true });
      } catch {
        console.error(
          `warning: could not remove temporary review directory ${directory}; delete it manually.`,
        );
      }
    }
  };
  const signalNumbers = { SIGINT: 2, SIGTERM: 15, SIGHUP: 1 };
  const signalHandlers = Object.entries(signalNumbers).map(([signal, number]) => {
    const handler = () => {
      if (activeChild) killChild(activeChild);
      cleanup();
      process.exit(128 + number);
    };
    process.on(signal, handler);
    return [signal, handler];
  });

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
    const prepared = writeLocalDiffChunks(
      root,
      mergeBase,
      diffFile,
      untrackedCount,
    );
    const diffTruncated = prepared.hardLimited ||
      prepared.chunks.some((chunk) => chunk.truncated);

    const headDir = join(temp, "head");
    copyTrackedWorktree(root, headDir);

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
    agentTemp = mkdtempSync(join(tmpdir(), "kubetorio-review-agent-"));
    const {
      agentDir,
      sourceAgent,
      hasStoredAuth,
      secrets: credentialSecrets,
    } = prepareAgentDir(agentTemp, env);
    const secrets = secretValues(env, credentialSecrets);

    console.error(`review base: ${base} (merge-base ${mergeBase.slice(0, 12)})`);
    console.error(`review runtime: ${runtime.label}`);
    console.error(`review auth: ${sourceAgent}${hasStoredAuth ? "/auth.json" : " (ambient credentials)"}`);
    console.error(`review model: ${MODEL}, Ponytail ${PONYTAIL_VERSION}, read/search-only tools`);
    if (prepared.chunks.length > 1) {
      console.error(
        `review chunks: ${prepared.chunks.length} model call(s) of at most ${MAX_DIFF_BYTES / 1024} KiB each.`,
      );
    }
    if (prepared.hardLimited) {
      const omittedFiles = prepared.omittedFiles.slice(0, 10).join(", ");
      console.error(
        `note: the diff needs ${prepared.totalChunks} chunks; the hard limit is ${MAX_REVIEW_CHUNKS}. ` +
          `${prepared.omittedChunks} chunk(s) are not reviewed` +
          `${omittedFiles ? `: ${omittedFiles}${prepared.omittedFiles.length > 10 ? ", ..." : ""}` : ""}.`,
      );
    } else if (diffTruncated) {
      console.error(`note: diff truncated at ${MAX_DIFF_BYTES / 1024} KiB; the reviewer was asked to inspect the rest.`);
    }
    if (untrackedCount > 0) {
      console.error(
        `note: ${untrackedCount} untracked file(s) are not in the diff. Include them with: git add -N <paths>`,
      );
    }
    console.error("running local review (this can take a few minutes)...\n");

    const started = Date.now();
    const reviews = [];
    const reviewNotes = [];
    if (prepared.hardLimited) {
      reviewNotes.push(
        `the ${MAX_REVIEW_CHUNKS}-chunk review limit was reached; ${prepared.omittedChunks} later chunk(s)` +
          `${prepared.omittedFiles.length > 0 ? ` with unreviewed content in ${prepared.omittedFiles.slice(0, 20).join(", ")}` : ""}` +
          " were not reviewed.",
      );
    }
    let estimatedCostUsd = 0;
    let partialNote = null;

    for (const chunk of prepared.chunks) {
      try {
      const chunkLabel = chunk.count > 1
        ? ` (chunk ${chunk.index + 1}/${chunk.count})`
        : "";
      if (chunk.count > 1) {
        console.error(`reviewing chunk ${chunk.index + 1}/${chunk.count}${chunk.files.length > 0 ? `: ${chunk.files.join(", ")}` : ""}`);
      }
      const prompt = buildReviewPrompt({
        headDir,
        baseDir,
        diffFile: chunk.file,
        diffTruncated: chunk.truncated,
        local: true,
        untrackedCount,
        chunk,
      });
      const args = buildPiArgs({ agentDir, prompt });

      let run;
      try {
        run = await runPiProcess({
          command: runtime.command,
          args: [...runtime.args, ...args],
          cwd: headDir,
          env,
          timeoutMs: LOCAL_REVIEW_TIMEOUT_MS,
          maxStdoutBytes: LOCAL_MAX_STDOUT_BYTES,
          onChild: (child) => {
            activeChild = child;
          },
        });
      } catch (error) {
        throw new ReviewSetupError(
          `Pi runtime could not be started: ${error instanceof Error ? error.message : String(error)}`,
          "Check PI_CLI or the pinned runtime. This is a runtime startup failure, not an authentication diagnosis.",
          "runtime",
        );
      }

      const failure = classifyPiRun(run);
      if (env.KEEP_REVIEW_TEMP === "1" && temp) {
        const suffix = chunk.count > 1 ? `.${chunk.index + 1}` : "";
        writeFileSync(join(temp, `pi-stdout${suffix}.jsonl`), run.stdout || "", { mode: 0o600 });
        writeFileSync(join(temp, `pi-stderr${suffix}.txt`), run.stderr || "", { mode: 0o600 });
      }
      if (failure.kind === "timeout") {
        throw new ReviewSetupError(
          `Pi review timed out after ${LOCAL_REVIEW_TIMEOUT_MS / 60_000} minutes${chunkLabel}`,
          "No review was produced. The review did not finish within its deadline; re-run with a smaller diff or a larger timeout in review-config.mjs.",
          "timeout",
        );
      }
      if (failure.kind === "output_limit") {
        throw new ReviewSetupError(
          `Pi produced more output than the local runner allows${chunkLabel}`,
          limitHint("output_limit"),
          "output_limit",
        );
      }
      if (run.code !== 0) {
        const detail = redact(run.stderr || run.stdout, secrets);
        const status = run.code === null ? `signal ${run.signal}` : `status ${run.code}`;
        if (failure.kind === "auth") {
          throw new ReviewSetupError(
            `Pi could not authenticate to Amazon Bedrock${chunkLabel}`,
            `${detail ? `${detail}\n\n` : ""}${authHint(env)}`,
            "auth",
          );
        }
        throw new ReviewSetupError(
          `Pi exited with ${status}${chunkLabel}; the review model/runtime failed`,
          `${detail ? `${detail}\n\n` : ""}${modelFailureHint()}`,
          "model_error",
        );
      }

      const parsed = parsePiJson(run.stdout);
      if (!parsed.ok) {
        const detail = redact(parsed.detail || "", secrets);
        const stderr = redact(run.stderr, secrets);
        const classified = classifyParsedFailure(parsed, run.stderr);
        if (classified.kind === "auth") {
          throw new ReviewSetupError(
            `Pi could not authenticate to Amazon Bedrock${chunkLabel}`,
            [detail, stderr, authHint(env)].filter(Boolean).join("\n"),
            "auth",
          );
        }
        if (classified.kind === "context_limit" || classified.kind === "output_limit") {
          throw new ReviewSetupError(
            `The review hit ${classified.kind === "context_limit" ? "the model's context window" : "the model's output limit"}${chunkLabel}`,
            [detail, stderr, limitHint(classified.kind)].filter(Boolean).join("\n"),
            classified.kind,
          );
        }
        if (classified.kind === "model_error") {
          throw new ReviewSetupError(
            `The review model/service could not complete the review${chunkLabel}`,
            [detail, stderr, modelFailureHint()].filter(Boolean).join("\n"),
            "model_error",
          );
        }
        throw new ReviewSetupError(
          `Pi did not produce a usable review (malformed: ${parsed.detail || "invalid output"})${chunkLabel}`,
          [detail, stderr, malformedHint()].filter(Boolean).join("\n"),
          "malformed",
        );
      }

      const sanitized = sanitizeReviewText(parsed.text, secrets);
      if (!sanitized.ok) {
        const kind = sanitized.reason === "output_limit" ? "output_limit" : sanitized.reason;
        throw new ReviewSetupError(
          `review output was rejected (${sanitized.reason}: ${sanitized.detail})${chunkLabel}`,
          kind === "output_limit" ? limitHint("output_limit") : malformedHint(),
          kind,
        );
      }

      reviews.push({ text: sanitized.text, chunk: chunk.index });
      estimatedCostUsd += estimateCostUsd(parsed.usage);
      } catch (error) {
        if (reviews.length === 0 ||
            !(error instanceof ReviewSetupError) ||
            error.kind === "credential_guard") {
          throw error;
        }
        partialNote = `chunk ${chunk.index + 1} of ${chunk.count} failed (${error.kind}); later chunks were not reviewed.`;
        break;
      }
    }

    if (partialNote) reviewNotes.push(partialNote);
    const aggregated = aggregateReviewTexts(reviews, {
      notes: reviewNotes,
      hardLimited: prepared.hardLimited,
    });
    if (!aggregated.ok) {
      const kind = aggregated.reason === "output_limit" ? "output_limit" : "malformed";
      throw new ReviewSetupError(
        `could not aggregate chunk reviews (${aggregated.detail})`,
        kind === "output_limit" ? limitHint("output_limit") : malformedHint(),
        kind,
      );
    }
    const sanitized = sanitizeReviewText(aggregated.text, secrets);
    if (!sanitized.ok) {
      throw new ReviewSetupError(
        `aggregated review output was rejected (${sanitized.reason}: ${sanitized.detail})`,
        sanitized.reason === "output_limit" ? limitHint("output_limit") : malformedHint(),
        sanitized.reason,
      );
    }

    const durationMs = Date.now() - started;
    console.log(sanitized.text);
    console.error(
      `\nreview completed in ${(durationMs / 1000).toFixed(1)}s ` +
        `across ${reviews.length} of ${prepared.chunks.length} chunk(s), ` +
        `estimated model cost $${estimatedCostUsd.toFixed(4)}.` +
        `${partialNote ? ` Partial review: ${partialNote}` : ""}`,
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
    for (const [signal, handler] of signalHandlers) {
      process.off(signal, handler);
    }
    const keep = env.KEEP_REVIEW_TEMP === "1";
    if (keep) {
      if (temp) console.error(`review files kept in ${temp}.`);
      if (agentTemp) {
        console.error(
          `agent credentials kept in ${agentTemp}; delete it when done.`,
        );
      }
    } else {
      cleanup();
    }
  }
}

const invokedDirectly = process.argv[1] &&
  pathToFileURL(resolve(process.argv[1])).href === import.meta.url;
if (invokedDirectly) {
  process.exitCode = await main();
}
