#!/usr/bin/env node
import { spawnSync } from "node:child_process";
import {
  cpSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { homedir, tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import {
  buildPiArgs,
  buildReviewPrompt,
  PINNED_PI_CLI,
  pinnedModelConfig,
} from "../../.github/advisory-reviewer/review-config.mjs";
import {
  estimateCostUsd,
  parsePiJson,
  sanitizeReviewText,
} from "../../.github/advisory-reviewer/review-output.mjs";

const FIXTURE_ROOT = dirname(fileURLToPath(import.meta.url));

const fixture = process.argv[2];
if (!["seeded-defect", "clean"].includes(fixture)) {
  console.error("usage: run-fixture.mjs <seeded-defect|clean>");
  process.exit(2);
}

const temp = mkdtempSync(join(tmpdir(), `kubetorio-${fixture}-`));
const keep = process.env.KEEP_FIXTURE_TEMP === "1";
let exitCode = 0;

try {
  const fixtureDir = join(FIXTURE_ROOT, "fixtures", fixture);
  const baseDir = join(temp, "base");
  const headDir = join(temp, "head");
  cpSync(join(fixtureDir, "base"), baseDir, { recursive: true });
  cpSync(join(fixtureDir, "base"), headDir, { recursive: true });

  const git = (args) => {
    const result = spawnSync("git", args, { cwd: headDir, encoding: "utf8" });
    if (result.status !== 0) throw new Error(result.stderr || `git ${args.join(" ")} failed`);
    return result.stdout;
  };
  git(["init", "-q"]);
  git(["add", "."]);
  git([
    "-c", "user.name=Advisory Review Fixture",
    "-c", "user.email=advisory-review@example.invalid",
    "commit", "-q", "-m", "base",
  ]);
  cpSync(join(fixtureDir, "head"), headDir, { recursive: true });
  const diff = git(["diff", "--no-color"]);
  if (!diff.trim()) throw new Error("fixture produced an empty diff");
  const diffFile = join(temp, "pr.diff");
  writeFileSync(diffFile, diff);

  const agentDir = join(temp, "agent");
  mkdirSync(agentDir);
  const sourceAgent = process.env.PI_CODING_AGENT_DIR || join(homedir(), ".pi", "agent");
  for (const file of ["auth.json", "models.json"]) {
    const source = join(sourceAgent, file);
    if (existsSync(source)) cpSync(source, join(agentDir, file));
  }
  writeFileSync(join(agentDir, "models.json"), JSON.stringify(pinnedModelConfig()));

  const piPath = process.env.PI_CLI || (existsSync(PINNED_PI_CLI) ? PINNED_PI_CLI : null);
  const prompt = buildReviewPrompt({
    headDir,
    baseDir,
    diffFile,
    diffTruncated: false,
  });
  const args = buildPiArgs({ agentDir, prompt });

  const started = Date.now();
  const run = piPath
    ? spawnSync(process.execPath, [piPath, ...args], {
        cwd: headDir,
        encoding: "utf8",
        timeout: 600_000,
        maxBuffer: 16 * 1024 * 1024,
      })
    : spawnSync("pi", args, {
        cwd: headDir,
        encoding: "utf8",
        timeout: 600_000,
        maxBuffer: 16 * 1024 * 1024,
      });
  const durationMs = Date.now() - started;
  if (run.error) throw run.error;
  if (run.status !== 0) {
    console.error(run.stderr || `Pi exited with status ${run.status}`);
    throw new Error(`Pi exited with status ${run.status}`);
  }

  const parsed = parsePiJson(run.stdout);
  if (!parsed.ok) throw new Error(`Pi output was ${parsed.reason}: ${parsed.detail}`);
  const secretValues = [
    process.env.AWS_ACCESS_KEY_ID,
    process.env.AWS_SECRET_ACCESS_KEY,
    process.env.AWS_SESSION_TOKEN,
    process.env.ACTIONS_ID_TOKEN_REQUEST_TOKEN,
  ];
  const sanitized = sanitizeReviewText(parsed.text, secretValues);
  const result = {
    fixture,
    ok: sanitized.ok,
    status: sanitized.ok ? "ok" : sanitized.reason,
    durationMs,
    estimatedCostUsd: estimateCostUsd(parsed.usage),
    usage: parsed.usage,
    review: sanitized.ok ? sanitized.text : null,
    piJson: run.stdout,
  };
  writeFileSync(join(temp, "result.json"), JSON.stringify(result, null, 2));

  if (!sanitized.ok) {
    throw new Error(`review was ${sanitized.reason}: ${sanitized.detail}`);
  }

  if (fixture === "seeded-defect") {
    if (!/^### Must fix/m.test(sanitized.text) ||
        !/paginate\/paginate\.go:L\d+/.test(sanitized.text) ||
        !/PageCount/.test(sanitized.text)) {
      throw new Error("seeded defect did not produce a concrete PageCount finding");
    }
  } else if (!/^Looks good\. Ship\./m.test(sanitized.text) ||
             /^#{1,6}\s*(?:Must fix|Should fix|Nice to have)/im.test(sanitized.text)) {
    throw new Error("clean fixture did not produce an explicit no-findings result");
  }

  console.log(`fixture: ${fixture}`);
  console.log(`duration: ${(durationMs / 1000).toFixed(1)}s`);
  console.log(`estimated model cost: $${result.estimatedCostUsd.toFixed(4)}`);
  console.log(`tokens: ${JSON.stringify(parsed.usage)}`);
  console.log(`\n${sanitized.text}\n`);
} catch (error) {
  exitCode = 1;
  console.error(error instanceof Error ? error.message : String(error));
} finally {
  if (keep) {
    console.log(`fixture files kept in ${temp}`);
  } else {
    rmSync(temp, { recursive: true, force: true });
  }
}

process.exitCode = exitCode;
