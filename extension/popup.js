// Shows the Slack sessions of this Chrome next to the server's workspaces and
// sends what the user ticks to background.js. No token reaches this page.
"use strict";

const resultBox = document.getElementById("result");
const note = document.getElementById("note");
const groups = document.getElementById("groups");
const button = document.getElementById("apply");

const usedRows = []; // { id, workspace, box, moved, ticked }
const newRows = []; // { id, team, box, details, name, existing, warning }
let busy = false;

function el(tag, props, ...children) {
  const node = document.createElement(tag);
  Object.assign(node, props);
  node.append(...children);
  return node;
}

function lines(box, texts) {
  box.replaceChildren(...texts.map((text) => el("p", { textContent: text })));
}

// --- the result of a run ----------------------------------------------------

function resultLine(r) {
  const name = r.team ? r.workspace + " \u2014 " + r.team : r.workspace;
  const detail = r.detail ? " (" + r.detail + ")" : "";
  switch (r.status) {
    case "updated_and_working":
      return "\u2713 " + name + ", working";
    case "updated":
      return "\u2713 " + name + ", saved" + detail;
    case "failed_to_start":
      return "\u2717 " + name + ", saved, but the server could not start it" + detail;
    default:
      return "\u2717 " + name + detail;
  }
}

function resultLines(result) {
  if (result.error) return [result.error];
  const reply = result.reply;
  if (!reply || !reply.ok) {
    return [
      "The helper reported a problem: " + ((reply && reply.error) || "no answer"),
      ...((reply && reply.problems) || []).map((p) => "\u2717 " + p),
      "Details: ~/Library/Logs/slack-mcp/token-host.log",
    ];
  }
  const out = reply.results.map(resultLine);
  if (reply.user_agent_updated) out.push("User agent updated to match this Chrome.");
  return out;
}

const succeeded = (result) => Boolean(result && result.reply && result.reply.ok);

// --- the form ---------------------------------------------------------------

const label = (team) => team.domain ? team.name + " (" + team.domain + ")" : team.name;

function heading(text) {
  return el("h2", { textContent: text });
}

function tickRow(box, text) {
  return el("label", { className: "team" }, box, el("span", { textContent: text }));
}

function signedInAs(session) {
  return el("p", { className: "hint",
    textContent: session.user ? "Signed in as " + session.user : "" });
}

function usedRow(session, workspace) {
  const box = el("input", { type: "checkbox", checked: true, onchange: update });
  const moved = el("p", { className: "hint", hidden: true,
    textContent: "Not updated: " + workspace.name + " is used for another Slack workspace below." });
  const server = workspace.status === "unknown"
    ? workspace.detail
    : workspace.status + (workspace.detail ? " (" + workspace.detail + ")" : "");
  // workspace.user: who the server last signed in as.
  const other = Boolean(workspace.user && session.user && workspace.user !== session.user);
  const otherUser = el("p", { className: "warning", hidden: !other,
    textContent: other
      ? "The server last signed in to " + workspace.name + " as " + workspace.user +
        ". Saving makes it act as " + session.user + "."
      : "" });
  usedRows.push({ id: session.id, workspace: workspace.name, box, moved, ticked: true });
  return el("div", { className: "row" },
    tickRow(box, label(session) + " \u2192 " + workspace.name),
    signedInAs(session),
    otherUser,
    el("p", { className: "hint", textContent: server ? "Server: " + server : "" }),
    moved);
}

function newRow(session, suggested, names) {
  const box = el("input", { type: "checkbox", onchange: update });
  const name = el("input", { type: "text", value: suggested, maxLength: 32, spellcheck: false });
  const existing = el("select", { onchange: update },
    el("option", { value: "", textContent: "no, add a new one" }),
    ...names.map((n) => el("option", { value: n, textContent: n })));
  existing.value = "";
  const warning = el("p", { className: "warning", hidden: true });
  const details = el("div", { className: "details", hidden: true },
    el("label", {}, el("span", { textContent: "Name " }), name),
    el("label", { className: "hint" },
      el("span", { textContent: "or use it for an existing workspace instead: " }), existing),
    warning);
  newRows.push({ id: session.id, team: session.name, box, details, name, existing, warning });
  return el("div", { className: "row" }, tickRow(box, label(session)), signedInAs(session), details);
}

function signedOutRow(session, workspace) {
  const arrow = workspace ? " \u2192 " + workspace.name : "";
  const where = session.domain ? session.domain + ".slack.com" : "app.slack.com";
  return el("div", { className: "row off" },
    tickRow(el("input", { type: "checkbox", disabled: true }), label(session) + arrow),
    el("p", { className: "hint",
      textContent: "Signed out: " + session.error + ". Sign in again at " + where + "." }));
}

function selections() {
  return [
    ...usedRows.filter((r) => r.box.checked)
      .map((r) => ({ id: r.id, action: "update", name: r.workspace })),
    ...newRows.filter((r) => r.box.checked).map((r) => r.existing.value
      ? { id: r.id, action: "move", name: r.existing.value }
      : { id: r.id, action: "add", name: r.name.value.trim() }),
  ];
}

function update() {
  const moved = new Set(newRows.filter((r) => r.box.checked).map((r) => r.existing.value));
  for (const r of usedRows) {
    const replaced = moved.has(r.workspace);
    if (replaced && !r.box.disabled) r.ticked = r.box.checked;
    if (replaced) r.box.checked = false;
    else if (r.box.disabled) r.box.checked = r.ticked;
    r.box.disabled = replaced;
    r.moved.hidden = !replaced;
  }
  for (const r of newRows) {
    const target = r.existing.value;
    r.details.hidden = !r.box.checked;
    r.name.disabled = Boolean(target);
    r.warning.hidden = !target;
    r.warning.textContent = target
      ? target + " will point to " + r.team + " instead of its current Slack workspace."
      : "";
  }
  button.disabled = busy || !selections().length;
}

function render(data) {
  if (data.error) return lines(note, [data.error]);
  const { workspaces, sessions } = data;
  const problems = [data.listError, data.sessionError].filter(Boolean);
  lines(note, problems);
  if (!workspaces || !sessions) return; // nothing to compare

  const used = [];
  const unused = [];
  const signedOut = [];
  const matched = new Set();
  for (const session of sessions) {
    const workspace = workspaces.find((w) => w.team_id === session.id);
    if (workspace) matched.add(workspace.name);
    if (!session.ok) signedOut.push([session, workspace]);
    else (workspace ? used : unused).push([session, workspace]);
  }

  const names = workspaces.map((w) => w.name);
  const taken = [...names];
  const parts = [];
  if (used.length) {
    parts.push(heading("Used by your MCP"), ...used.map(([s, w]) => usedRow(s, w)));
  }
  if (unused.length) {
    parts.push(heading("Not used yet"), ...unused.map(([s]) => {
      const suggested = guessName(s.domain, s.name, taken);
      taken.push(suggested);
      return newRow(s, suggested, names);
    }));
  }
  if (signedOut.length) {
    parts.push(heading("Signed out"), ...signedOut.map(([s, w]) => signedOutRow(s, w)));
  }
  parts.push(...names.filter((n) => !matched.has(n)).map((n) =>
    el("p", { textContent: n + ": no matching session in this Chrome." })));
  groups.replaceChildren(...parts);
  button.hidden = false;
  update();
}

// --- running ----------------------------------------------------------------

function setBusy(on) {
  busy = on;
  button.textContent = on ? "Saving and restarting\u2026" : "Save and restart";
  button.disabled = on;
  groups.inert = on;
}

// The form stays after a refusal, so that it can be corrected.
function finish(result) {
  setBusy(false);
  lines(note, []);
  lines(resultBox, result ? resultLines(result) : []);
  if (succeeded(result) || !(usedRows.length || newRows.length)) {
    groups.replaceChildren();
    button.hidden = true;
    lines(note, ["Open this again to see the current state."]);
  } else {
    update();
  }
}

async function run(message) {
  setBusy(true);
  button.hidden = false;
  lines(resultBox, []);
  try {
    finish(await chrome.runtime.sendMessage(message));
  } catch (e) {
    finish({ error: "The extension failed: " + e.message });
  }
}

button.addEventListener("click", () => run({ type: "apply", selections: selections() }));

async function start() {
  try {
    const state = await chrome.runtime.sendMessage({ type: "state" });
    if (state.busy) return await run({ type: "wait" });
    if (state.last) lines(resultBox, resultLines(state.last));
    lines(note, ["Reading your Slack sign-ins\u2026"]);
    render(await chrome.runtime.sendMessage({ type: "load" }));
  } catch (e) {
    lines(note, ["The extension failed: " + e.message]);
  }
}

start();
