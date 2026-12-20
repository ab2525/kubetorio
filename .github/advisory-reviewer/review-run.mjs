/**
 * Run review chunks under one overall deadline. The caller supplies the
 * chunk runner; this module owns the shared budget and stop-on-first-failure
 * behavior so it can be tested without Pi, Bedrock, or a workflow.
 */
export async function runChunkSequence({
  chunks,
  timeoutMs,
  runChunk,
  now = Date.now,
}) {
  const started = now();
  const results = [];

  for (const [index, chunk] of chunks.entries()) {
    const elapsed = now() - started;
    const remaining = timeoutMs - elapsed;
    if (remaining <= 0) {
      return {
        ok: false,
        status: "timeout",
        detail: "the overall review deadline was reached before all chunks completed",
        durationMs: elapsed,
        chunkIndex: index,
        results,
      };
    }

    const result = await runChunk(chunk, Math.min(timeoutMs, remaining));
    if (!result.ok) {
      return {
        ...result,
        durationMs: now() - started,
        chunkIndex: index,
        results,
      };
    }
    results.push(result);
  }

  return { ok: true, results, durationMs: now() - started };
}