import test from "node:test";
import assert from "node:assert/strict";
import { runChunkSequence } from "../review-run.mjs";

test("runChunkSequence does not start another chunk after the budget is spent", async () => {
  let now = 0;
  const calls = [];
  const result = await runChunkSequence({
    chunks: [{ index: 0 }, { index: 1 }],
    timeoutMs: 100,
    now: () => now,
    runChunk: async (chunk, remaining) => {
      calls.push(remaining);
      now += 100;
      return { ok: true };
    },
  });
  assert.equal(result.ok, false);
  assert.equal(result.status, "timeout");
  assert.equal(result.chunkIndex, 1);
  assert.deepEqual(calls, [100]);
});

test("runChunkSequence passes the remaining budget to the next chunk", async () => {
  let now = 0;
  const calls = [];
  const result = await runChunkSequence({
    chunks: [{ index: 0 }, { index: 1 }],
    timeoutMs: 100,
    now: () => now,
    runChunk: async (chunk, remaining) => {
      calls.push(remaining);
      now += 60;
      return { ok: true, text: chunk.index };
    },
  });
  assert.equal(result.ok, true);
  assert.deepEqual(calls, [100, 40]);
  assert.deepEqual(result.results.map((entry) => entry.text), [0, 1]);
});

test("runChunkSequence stops at the first chunk failure", async () => {
  const calls = [];
  const result = await runChunkSequence({
    chunks: [{ index: 0 }, { index: 1 }],
    timeoutMs: 100,
    now: () => 0,
    runChunk: async (chunk) => {
      calls.push(chunk.index);
      return chunk.index === 0
        ? { ok: false, status: "model_error", detail: "service failed" }
        : { ok: true };
    },
  });
  assert.equal(result.ok, false);
  assert.equal(result.status, "model_error");
  assert.equal(result.chunkIndex, 0);
  assert.deepEqual(calls, [0]);
});