import { spawn, execFile as execFileCallback } from "node:child_process";
import {
  chmodSync,
  existsSync,
  mkdirSync,
  readFileSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { promisify } from "node:util";
import {
  buildPiArgs,
  buildReviewPrompt,
  MAX_STDOUT_BYTES,
  MODEL,
  PI_VERSION,
  PINNED_PI_CLI,
  PONYTAIL_PROMPT_FILE,
  PONYTAIL_VERSION,
  pinnedModelConfig,
  prepareDiff,
  REVIEW_CONTRACT_FILE,
  REVIEW_TIMEOUT_MS,
  REVIEW_ROOT,
} from "./review-config.mjs";
import {
  estimateCostUsd,
  parsePiJson,
  sanitizeReviewText,
} from "./review-output.mjs";

const execFile = promisify(execFileCallback);
const BROKER_USER = "kt-review-broker";
const MODEL_USER = "kt-review-model";

const tempBase = process.env.RUNNER_TEMP ||
  join(tmpdir(), `kubetorio-review-temp-${process.pid}`);
const outputDir = process.env.REVIEW_OUTPUT_DIR || join(tempBase, "advisory-review-result");
const resultFile = join(outputDir, "result.json");
const publicRoot = join(tmpdir(), `kubetorio-advisory-${process.pid}`);
const secretValues = [
  process.env.AWS_ACCESS_KEY_ID,
  process.env.AWS_SECRET_ACCESS_KEY,
  process.env.AWS_SESSION_TOKEN,
  process.env.AWS_SECURITY_TOKEN,
  process.env.ACTIONS_ID_TOKEN_REQUEST_TOKEN,
  process.env.GITHUB_TOKEN,
].filter((value) => typeof value === "string" && value.length >= 8);

mkdirSync(outputDir, { recursive: true, mode: 0o700 });

function writeResult(kind, status, extra = {}) {
  const result = {
    version: 1,
    kind,
    status,
    piVersion: PI_VERSION,
    ponytailVersion: PONYTAIL_VERSION,
    model: MODEL,
    ...extra,
  };
  writeFileSync(resultFile, JSON.stringify(result), { mode: 0o600 });
  console.log(`advisory reviewer result: ${kind}/${status}`);
  return result;
}

function fail(status, extra = {}) {
  return writeResult(status === "not_configured" ? "skip" : "infra", status, extra);
}

function sleep(ms) {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

async function run(command, args, options = {}) {
  const { stdout, stderr } = await execFile(command, args, {
    timeout: 30_000,
    maxBuffer: 1024 * 1024,
    ...options,
  });
  return { stdout, stderr };
}

async function ensureUser(name) {
  try {
    await run("id", [name]);
    return;
  } catch {
    // Create below.
  }
  await run("sudo", [
    "-n",
    "useradd",
    "--system",
    "--no-create-home",
    "--shell",
    "/usr/sbin/nologin",
    name,
  ]);
}

async function makePrivateDir(path, owner) {
  const group = (await run("id", ["-gn", owner])).stdout.trim();
  await run("sudo", [
    "-n",
    "install",
    "-d",
    "-m",
    "0700",
    "-o",
    owner,
    "-g",
    group,
    path,
  ]);
}

async function makeOwnedDir(path, owner, mode) {
  const group = (await run("id", ["-gn", owner])).stdout.trim();
  await run("sudo", [
    "-n",
    "install",
    "-d",
    "-m",
    mode,
    "-o",
    owner,
    "-g",
    group,
    path,
  ]);
}

async function killUserProcesses(user) {
  try {
    await run("sudo", ["-n", "pkill", "-u", user]);
  } catch {
    // No matching processes, or procps is unavailable.
  }
}

function killChild(child, signal = "SIGTERM") {
  if (!child?.pid) return;
  try {
    process.kill(-child.pid, signal);
  } catch {
    try {
      child.kill(signal);
    } catch {
      // Already gone.
    }
  }
}

function makeModelConfig() {
  const path = join(publicRoot, "models.json");
  writeFileSync(path, JSON.stringify(pinnedModelConfig(), null, 2), { mode: 0o600 });
  return path;
}

function modelEnvironment(home, credentialsUri, region) {
  return [
    "env",
    "-i",
    `PATH=${process.env.PATH || "/usr/local/bin:/usr/bin:/bin"}`,
    `HOME=${home}`,
    `TMPDIR=${home}/tmp`,
    "LANG=C.UTF-8",
    "NO_COLOR=1",
    "TERM=dumb",
    "PI_OFFLINE=1",
    "PI_SKIP_VERSION_CHECK=1",
    "AWS_EC2_METADATA_DISABLED=true",
    `AWS_REGION=${region}`,
    `AWS_DEFAULT_REGION=${region}`,
    `AWS_CONTAINER_CREDENTIALS_FULL_URI=${credentialsUri}`,
  ];
}

async function startBroker(region) {
  const brokerDir = join(publicRoot, "broker");
  await makeOwnedDir(brokerDir, BROKER_USER, "0755");
  const portFile = join(brokerDir, "port");
  const preserve = [
    "AWS_ACCESS_KEY_ID",
    "AWS_SECRET_ACCESS_KEY",
    "AWS_SESSION_TOKEN",
    "AWS_CREDENTIAL_EXPIRATION",
  ].join(",");

  const child = spawn(
    "sudo",
    [
      "-n",
      `-u`, BROKER_USER,
      `--preserve-env=${preserve}`,
      process.execPath,
      join(REVIEW_ROOT, "credential-broker.mjs"),
      portFile,
    ],
    {
      env: {
        PATH: process.env.PATH || "/usr/local/bin:/usr/bin:/bin",
        HOME: "/tmp",
        AWS_REGION: region,
        AWS_ACCESS_KEY_ID: process.env.AWS_ACCESS_KEY_ID,
        AWS_SECRET_ACCESS_KEY: process.env.AWS_SECRET_ACCESS_KEY,
        AWS_SESSION_TOKEN: process.env.AWS_SESSION_TOKEN,
        AWS_CREDENTIAL_EXPIRATION: process.env.AWS_CREDENTIAL_EXPIRATION || "",
      },
      stdio: ["ignore", "ignore", "pipe"],
      detached: true,
    },
  );

  let stderr = "";
  child.stderr.on("data", (chunk) => {
    if (stderr.length < 4096) stderr += chunk.toString();
  });

  for (let attempt = 0; attempt < 100; attempt += 1) {
    if (existsSync(portFile)) {
      const port = readFileSync(portFile, "utf8").trim();
      if (/^\d{2,5}$/.test(port)) {
        return {
          child,
          uri: `http://127.0.0.1:${port}/credentials`,
          stderr: () => stderr,
        };
      }
    }
    if (child.exitCode !== null) break;
    await sleep(50);
  }

  killChild(child, "SIGKILL");
  throw new Error(`credential broker did not start: ${stderr.slice(0, 300)}`);
}

function redactForLog(text) {
  let safe = text;
  for (const secret of secretValues) safe = safe.split(secret).join("[redacted]");
  return safe.slice(-3000);
}

function runPi({ home, agentDir, credentialsUri, region, diffFile, headDir, baseDir, diffTruncated }) {
  return new Promise((resolve) => {
    const prompt = buildReviewPrompt({
      headDir,
      baseDir,
      diffFile,
      diffTruncated,
    });
    const args = [PINNED_PI_CLI, ...buildPiArgs({ agentDir, prompt })];

    const started = Date.now();
    const child = spawn(
      "sudo",
      [
        "-n",
        "-u", MODEL_USER,
        ...modelEnvironment(home, credentialsUri, region),
        process.execPath,
        ...args,
      ],
      {
        cwd: headDir,
        env: {
          PATH: process.env.PATH || "/usr/local/bin:/usr/bin:/bin",
          HOME: home,
        },
        stdio: ["ignore", "pipe", "pipe"],
        detached: true,
      },
    );

    let stdout = "";
    let stdoutBytes = 0;
    let stderr = "";
    let timedOut = false;
    let overflow = false;

    const timer = setTimeout(() => {
      timedOut = true;
      killChild(child, "SIGTERM");
      setTimeout(() => killChild(child, "SIGKILL"), 5000).unref();
    }, REVIEW_TIMEOUT_MS);

    child.stdout.on("data", (chunk) => {
      stdoutBytes += chunk.length;
      if (stdoutBytes > MAX_STDOUT_BYTES) {
        overflow = true;
        killChild(child, "SIGKILL");
        return;
      }
      stdout += chunk.toString();
    });
    child.stderr.on("data", (chunk) => {
      if (stderr.length < 65_536) stderr += chunk.toString();
    });
    child.on("error", (error) => {
      clearTimeout(timer);
      resolve({
        ok: false,
        status: "model_error",
        detail: error.message,
        durationMs: Date.now() - started,
      });
    });
    child.on("close", (code, signal) => {
      clearTimeout(timer);
      const durationMs = Date.now() - started;
      if (timedOut) {
        resolve({ ok: false, status: "timeout", durationMs });
        return;
      }
      if (overflow) {
        resolve({ ok: false, status: "output_limit", durationMs });
        return;
      }
      if (code !== 0) {
        resolve({
          ok: false,
          status: "model_error",
          detail: `exit ${code}, signal ${signal || "none"}: ${redactForLog(stderr)}`,
          durationMs,
        });
        return;
      }
      resolve({ ok: true, stdout, stderr: redactForLog(stderr), durationMs });
    });
  });
}

async function main() {
  if (!process.env.REVIEW_ROLE_ARN?.trim()) {
    fail("not_configured");
    return;
  }

  const headDir = process.env.REVIEW_HEAD_DIR;
  const baseDir = process.env.REVIEW_BASE_DIR;
  const sourceDiff = process.env.REVIEW_DIFF_FILE;
  const region = process.env.REVIEW_AWS_REGION || "us-east-1";
  if (!headDir || !baseDir || !sourceDiff) {
    fail("setup_failed", { detail: "missing review paths" });
    return;
  }
  if (!/^[a-z]{2}(?:-gov)?-[a-z]+-\d$/.test(region)) {
    fail("setup_failed", { detail: "invalid AWS region" });
    return;
  }
  if (!process.env.AWS_ACCESS_KEY_ID ||
      !process.env.AWS_SECRET_ACCESS_KEY ||
      !process.env.AWS_SESSION_TOKEN) {
    fail("aws_credentials", { detail: "AWS OIDC credentials are unavailable" });
    return;
  }

  for (const path of [
    headDir,
    baseDir,
    sourceDiff,
    PINNED_PI_CLI,
    PONYTAIL_PROMPT_FILE,
    REVIEW_CONTRACT_FILE,
  ]) {
    if (!existsSync(path)) {
      fail("setup_failed", { detail: "review input or pinned tool is missing" });
      return;
    }
  }

  // RUNNER_TEMP holds the runner's file-command files and AWS exports.
  // Make it inaccessible to the unprivileged model user before starting Pi.
  try {
    chmodSync(tempBase, 0o700);
  } catch {
    fail("setup_failed", { detail: "could not isolate runner temp" });
    return;
  }

  mkdirSync(publicRoot, { recursive: true, mode: 0o755 });
  const modelDiff = join(publicRoot, "pr.diff");
  let diffTruncated;
  try {
    diffTruncated = prepareDiff(sourceDiff, modelDiff);
  } catch {
    fail("setup_failed", { detail: "could not prepare pull-request diff" });
    return;
  }

  let broker;
  try {
    await ensureUser(BROKER_USER);
    await ensureUser(MODEL_USER);
    const modelHome = join(publicRoot, "model-home");
    const agentDir = join(modelHome, ".pi", "agent");
    await makePrivateDir(modelHome, MODEL_USER);
    await makePrivateDir(join(modelHome, "tmp"), MODEL_USER);
    await makePrivateDir(agentDir, MODEL_USER);
    const modelGroup = (await run("id", ["-gn", MODEL_USER])).stdout.trim();
    const modelConfig = makeModelConfig();
    await run("sudo", [
      "-n", "install", "-m", "0600", "-o", MODEL_USER, "-g", modelGroup,
      modelConfig, join(agentDir, "models.json"),
    ]);

    broker = await startBroker(region);
    const result = await runPi({
      home: modelHome,
      agentDir,
      credentialsUri: broker.uri,
      region,
      diffFile: modelDiff,
      headDir,
      baseDir,
      diffTruncated,
    });

    if (!result.ok) {
      fail(result.status, {
        durationMs: result.durationMs,
        detail: result.detail,
        diffTruncated,
      });
      return;
    }

    const parsed = parsePiJson(result.stdout);
    if (!parsed.ok) {
      fail(parsed.reason, {
        durationMs: result.durationMs,
        detail: [redactForLog(parsed.detail || ""), result.stderr].filter(Boolean).join(": "),
        diffTruncated,
      });
      return;
    }

    const sanitized = sanitizeReviewText(parsed.text, secretValues);
    if (!sanitized.ok) {
      fail(sanitized.reason, {
        durationMs: result.durationMs,
        detail: [redactForLog(sanitized.detail || ""), result.stderr].filter(Boolean).join(": "),
        diffTruncated,
      });
      return;
    }

    writeResult("review", "ok", {
      body: sanitized.text,
      usage: parsed.usage,
      estimatedCostUsd: estimateCostUsd(parsed.usage),
      durationMs: result.durationMs,
      diffTruncated,
    });
  } catch (error) {
    fail("reviewer_error", {
      detail: redactForLog(error instanceof Error ? error.message : String(error)),
    });
  } finally {
    if (broker?.child) killChild(broker.child, "SIGTERM");
    await killUserProcesses(BROKER_USER);
    await killUserProcesses(MODEL_USER);
  }
}

main().catch((error) => {
  fail("reviewer_error", {
    detail: redactForLog(error instanceof Error ? error.message : String(error)),
  });
});
