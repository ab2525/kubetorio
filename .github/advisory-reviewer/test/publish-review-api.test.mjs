import test from "node:test";
import assert from "node:assert/strict";
import http from "node:http";
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { main } from "../publish-review.mjs";

const noFindings = `What this change does: Adds a table test. Load is one caller.
Looks good. Ship. Checked the diff, implementation, and tests.`;

function listen(handler) {
  const server = http.createServer(handler);
  return new Promise((resolve) => {
    server.listen(0, "127.0.0.1", () => {
      resolve({
        server,
        url: `http://127.0.0.1:${server.address().port}`,
      });
    });
  });
}

function close(server) {
  return new Promise((resolve) => server.close(resolve));
}

function requestBody(request) {
  return new Promise((resolve) => {
    let body = "";
    request.on("data", (chunk) => { body += chunk; });
    request.on("end", () => resolve(body));
  });
}

async function withEnv(values, fn) {
  const previous = {};
  for (const key of Object.keys(values)) previous[key] = process.env[key];
  Object.assign(process.env, values);
  try {
    await fn();
  } finally {
    for (const [key, value] of Object.entries(previous)) {
      if (value === undefined) delete process.env[key];
      else process.env[key] = value;
    }
  }
}

test("publisher creates one comment when none exists", async () => {
  const requests = [];
  const { server, url } = await listen(async (request, response) => {
    requests.push({ method: request.method, url: request.url });
    response.setHeader("content-type", "application/json");
    if (request.method === "GET") {
      response.end("[]");
      return;
    }
    if (request.method === "POST") {
      const body = JSON.parse(await requestBody(request));
      assert.match(body.body, /Looks good\. Ship\./);
      response.statusCode = 201;
      response.end("{}");
      return;
    }
    response.statusCode = 500;
    response.end("{}");
  });

  const temp = mkdtempSync(join(tmpdir(), "advisory-publish-test-"));
  const resultFile = join(temp, "result.json");
  writeFileSync(resultFile, JSON.stringify({ kind: "review", status: "ok", body: noFindings }));
  try {
    await withEnv({
      GITHUB_API_URL: url,
      GITHUB_TOKEN: "test-token",
      GITHUB_REPOSITORY: "ab2525/kubetorio",
      PR_NUMBER: "42",
      REVIEW_RESULT_FILE: resultFile,
    }, main);
    assert.deepEqual(requests.map((request) => request.method), ["GET", "POST"]);
    assert.match(requests[1].url, /\/issues\/42\/comments$/);
  } finally {
    await close(server);
    rmSync(temp, { recursive: true, force: true });
  }
});

test("publisher updates the newest marker and deletes only bot duplicates", async () => {
  const requests = [];
  let patchedBody = "";
  const marker = "<!-- kubetorio-advisory-review:v1 -->";
  const { server, url } = await listen(async (request, response) => {
    requests.push({ method: request.method, url: request.url });
    response.setHeader("content-type", "application/json");
    if (request.method === "GET") {
      response.end(JSON.stringify([
        { id: 1, user: { login: "github-actions[bot]" }, body: `${marker}\nold one` },
        { id: 2, user: { login: "github-actions[bot]" }, body: `${marker}\nnewer` },
        { id: 3, user: { login: "someone-else" }, body: `${marker}\nnot ours` },
      ]));
      return;
    }
    if (request.method === "PATCH") {
      patchedBody = JSON.parse(await requestBody(request)).body;
      response.end("{}");
      return;
    }
    if (request.method === "DELETE") {
      response.statusCode = 204;
      response.end();
      return;
    }
    response.statusCode = 500;
    response.end("{}");
  });

  const temp = mkdtempSync(join(tmpdir(), "advisory-publish-test-"));
  const resultFile = join(temp, "result.json");
  writeFileSync(resultFile, JSON.stringify({ kind: "review", status: "ok", body: noFindings }));
  try {
    await withEnv({
      GITHUB_API_URL: url,
      GITHUB_TOKEN: "test-token",
      GITHUB_REPOSITORY: "ab2525/kubetorio",
      PR_NUMBER: "42",
      REVIEW_RESULT_FILE: resultFile,
    }, main);
    assert.match(patchedBody, /Looks good\. Ship\./);
    assert.deepEqual(requests.map((request) => `${request.method} ${request.url}`), [
      "GET /repos/ab2525/kubetorio/issues/42/comments?per_page=100&page=1",
      "PATCH /repos/ab2525/kubetorio/issues/comments/2",
      "DELETE /repos/ab2525/kubetorio/issues/comments/1",
    ]);
  } finally {
    await close(server);
    rmSync(temp, { recursive: true, force: true });
  }
});
