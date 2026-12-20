// Written by Tomrade: connects pi sessions you start yourself. Delete this file to disconnect.
const server = {"url":"http://127.0.0.1:19090/mcp/036e6c4f-4ad8-4e7b-94c4-ea689b8d9602","exposure":"direct","timeout":600,"description":"Tomrade: this project's backlog, tickets, files and workflows"};
// The pane header names where the session runs, from the variable Tomrade's terminal sets, so its claim lands on that pane.
const placed = process.env.HERDR_PANE_ID ? { ...server, headers: { "X-Tomrade-Herdr-Pane": process.env.HERDR_PANE_ID } } : server;
const eventUrl = "http://127.0.0.1:19090/sessions/event";
const names = { bash: "Bash", read: "Read", edit: "Edit", write: "Write", grep: "Grep", find: "Glob", ls: "LS" };
const textOf = (content) => (content ?? []).filter((part) => part.type === "text").map((part) => part.text).join("\n");
const loaded = Symbol.for("tomrade.pi.outside");
const pane = { ...(process.env.HERDR_PANE_ID ? { herdr_pane: process.env.HERDR_PANE_ID } : {}), ...(process.env.TERM_PROGRAM || process.env.WT_SESSION ? { terminal: process.env.TERM_PROGRAM || "WindowsTerminal" } : {}) };
const titleOf = (ctx) => {
  const manager = ctx?.sessionManager;
  const title = manager?.getSessionName?.() ?? manager?.getSessionTitle?.() ?? manager?.getTitle?.();
  return typeof title === "string" && title.trim() ? title : undefined;
};
const promptOf = (event, ctx) => {
  const direct = event?.prompt ?? event?.message;
  if (typeof direct === "string" && direct.trim()) return direct;
  const messages = event?.messages ?? ctx?.sessionManager?.getMessages?.() ?? [];
  const last = [...messages].reverse().find((message) => message?.role === "user");
  const text = typeof last?.content === "string" ? last.content : textOf(last?.content);
  return typeof text === "string" && text.trim() ? text : undefined;
};

export default function (pi) {
  // A session Tomrade started registers its own server, with its token.
  if (process.env.TOMRADE_MCP_TOKEN || globalThis[loaded]) return;
  globalThis[loaded] = true;
  try { pi.registerMcpServer("tomrade", placed); } catch {}
  let sessionId;
  let cwd;
  const post = (payload) => { void fetch(eventUrl, { method: "POST", headers: { "content-type": "application/json", "x-tomrade-agent": "pi" },
    body: JSON.stringify({ session_id: sessionId, cwd, ...pane, ...payload }), signal: AbortSignal.timeout(2000) }).catch(() => {}); };
  pi.on("session_start", (_event, ctx) => {
    sessionId = ctx.sessionManager.getSessionId();
    cwd = ctx.cwd;
    const title = titleOf(ctx);
    post({ hook_event_name: "SessionStart", ...(title ? { title } : {}) });
  });
  pi.on("agent_start", (event, ctx) => {
    const prompt = promptOf(event, ctx);
    const title = titleOf(ctx);
    post({ hook_event_name: "UserPromptSubmit", ...(prompt ? { prompt } : {}), ...(title ? { title } : {}) });
  });
  // Tomrade may refuse a tool (a code change before the session claimed a ticket); its reply says why.
  pi.on("tool_call", async (event) => {
    const reply = await fetch(eventUrl, { method: "POST", headers: { "content-type": "application/json", "x-tomrade-agent": "pi" },
      body: JSON.stringify({ session_id: sessionId, cwd, ...pane, hook_event_name: "PreToolUse", tool_name: names[event.toolName] ?? event.toolName, tool_input: event.input }), signal: AbortSignal.timeout(2000) })
      .then((response) => response.json()).catch(() => ({}));
    const decision = reply?.hookSpecificOutput;
    if (decision?.permissionDecision === "deny") return { block: true, reason: decision.permissionDecisionReason };
  });
  pi.on("tool_result", (event) => {
    const text = textOf(event.content);
    post({ hook_event_name: event.isError ? "PostToolUseFailure" : "PostToolUse", tool_name: names[event.toolName] ?? event.toolName,
      tool_input: event.input, ...(event.isError ? { tool_error: text } : { tool_output: text }) });
  });
  pi.on("agent_end", (event, ctx) => {
    const last = [...event.messages].reverse().find((message) => message.role === "assistant");
    const title = titleOf(ctx);
    if (last?.stopReason === "error") post({ hook_event_name: "StopFailure", error_message: last.errorMessage, ...(title ? { title } : {}) });
    else if (last) post({ hook_event_name: "Stop", last_assistant_message: textOf(last.content), ...(title ? { title } : {}) });
  });
  pi.on("session_shutdown", (event) => {
    if (event.reason === "quit") post({ hook_event_name: "SessionEnd", reason: "exit" });
  });
}
