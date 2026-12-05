// Written by Tomrade: reports OpenCode sessions to Tomrade. Delete this file to stop.
const eventUrl = "http://127.0.0.1:19090/sessions/event";
const names = { bash: "Bash", read: "Read", edit: "Edit", write: "Write", grep: "Grep", glob: "Glob", list: "LS" };
const loaded = Symbol.for("tomrade.opencode");
const textOf = (parts) => Array.isArray(parts) ? parts.filter((part) => part?.type === "text").map((part) => part.text).join("\n") : typeof parts === "string" ? parts : "";
const promptOf = (p) => textOf(p?.parts) || textOf(p?.info?.parts) || textOf(p?.info?.content) || (typeof p?.info?.text === "string" ? p.info.text : "");

export const TomradePlugin = async ({ directory }) => {
  if (globalThis[loaded]) return {};
  globalThis[loaded] = true;
  const token = process.env.TOMRADE_MCP_TOKEN;
  const url = token ? eventUrl.replace("/sessions/event", "/sessions/" + token + "/event") : eventUrl;
  const prompts = new Set();
  const pane = { ...(process.env.HERDR_PANE_ID ? { herdr_pane: process.env.HERDR_PANE_ID } : {}), ...(process.env.TERM_PROGRAM || process.env.WT_SESSION ? { terminal: process.env.TERM_PROGRAM || "WindowsTerminal" } : {}) };
  const ask = (payload) => fetch(url, { method: "POST", headers: { "content-type": "application/json", "x-tomrade-agent": "opencode" },
    body: JSON.stringify({ cwd: directory, ...pane, ...payload }), signal: AbortSignal.timeout(2000) }).then((response) => response.json()).catch(() => ({}));
  const post = (payload) => { void ask(payload); };
  return {
    event: async ({ event }) => {
      const p = event.properties ?? {};
      const session_id = p.sessionID ?? p.info?.id;
      if (event.type === "session.created") post({ hook_event_name: "SessionStart", session_id, ...(p.info?.title ? { title: p.info.title } : {}) });
      else if (event.type === "session.updated" && p.info?.title) post({ hook_event_name: "TitleUpdate", session_id, title: p.info.title });
      else if (event.type === "message.updated" && p.info?.role === "user" && !prompts.has(p.info.id)) {
        prompts.add(p.info.id);
        const prompt = promptOf(p);
        post({ hook_event_name: "UserPromptSubmit", session_id, ...(prompt ? { prompt } : {}) });
      } else if (event.type === "session.idle") post({ hook_event_name: "Stop", session_id });
      else if (event.type === "session.error") post({ hook_event_name: "StopFailure", session_id, error_message: p.error?.data?.message ?? p.error?.name });
      else if (event.type === "session.deleted") post({ hook_event_name: "SessionEnd", session_id, reason: "exit" });
    },
    // Tomrade may refuse a tool (a code change before the session claimed a ticket): the reason reaches the agent as the tool's error.
    "tool.execute.before": async (input, output) => {
      const reply = await ask({ hook_event_name: "PreToolUse", session_id: input.sessionID, tool_name: names[input.tool] ?? input.tool, tool_input: output?.args ?? {} });
      const decision = reply?.hookSpecificOutput;
      if (decision?.permissionDecision === "deny") throw new Error(decision.permissionDecisionReason || "Tomrade refused this tool call");
    },
    "tool.execute.after": async (input, output) => post({ hook_event_name: "PostToolUse", session_id: input.sessionID, tool_name: names[input.tool] ?? input.tool, tool_input: input.args ?? {}, tool_output: String(output?.output ?? "").slice(0, 2000) })
  };
};
