// Runs the extension's scripts against fake chrome, page and popup APIs. Fake
// tokens only: no Chrome, no Slack, and nothing outside this process but one
// python3 run that checks the messages against the helper's own validation.
//
// Run: node scripts/extension_test.js
"use strict";

const assert = require("assert");
const { execFileSync } = require("child_process");
const fs = require("fs");
const path = require("path");
const vm = require("vm");

const root = path.join(__dirname, "..");
const source = (name) => fs.readFileSync(path.join(root, "extension", name), "utf8");
const { guessName } = require("../extension/names.js");

const UA = "Mozilla/5.0 (Macintosh) Chrome/141.0.0.0 Safari/537.36";
const APP_URL = "https://app.slack.com/api/auth.test";
const TEAMS = {
  T1: { token: "xoxc-1-aa", name: "Arca", domain: "arca-fko4122" },
  T2: { token: "xoxc-2-bb", name: "Procedure", domain: "procedure-tech" },
  E3: { token: "xoxc-3-cc", name: "Org", url: "https://org.enterprise.slack.com/" },
  T9: { name: "no token" },
  bad: { token: "xoxc-9" },
};
const CONFIG = JSON.stringify({ teams: TEAMS });
const WORKSPACES = [
  { name: "hw", team_id: "T1", domain: "arca-fko4122", status: "working", detail: "" },
  { name: "pro", team_id: "T7", domain: "old", status: "failed", detail: "invalid_auth" },
];
const LIST_REPLY = { ok: true, workspaces: WORKSPACES, default_workspace: "" };

const plain = (x) => x === undefined ? x : JSON.parse(JSON.stringify(x));
const tick = () => new Promise((resolve) => setImmediate(resolve));
const settle = async () => { for (let i = 0; i < 50; i++) await tick(); };

// What the helper would say about a message; throws when it refuses it.
function helperAccepts(message) {
  execFileSync("python3", ["-c",
    "import json, sys; sys.path.insert(0, 'scripts'); import token_host; " +
    "token_host.parse_request(json.load(sys.stdin))"],
  { cwd: root, input: JSON.stringify(message), env: { ...process.env, PYTHONDONTWRITEBYTECODE: "1" } });
}

// --- background.js ----------------------------------------------------------

const teamOf = (token) => Object.keys(TEAMS).find((id) => TEAMS[id].token === token);
const signedIn = (url, token) => ({ status: 200, body: { ok: true, team_id: teamOf(token),
  team: TEAMS[teamOf(token)].name, user: "me", user_id: "U1", extra: "dropped" } });

// answer(url, token): { status, body }; body undefined: not JSON; null answer:
// network error. helper(message): the reply; a string: the port's lastError.
function world({ cookie = "xoxd-d%2F", cookieAfter, tabs = [{ id: 1 }], stored = CONFIG, newStored = CONFIG,
  answer = signedIn, origin = "https://app.slack.com", checkThrows = false,
  helper = (m) => m.type === "list" ? LIST_REPLY : { ok: true, user_agent_updated: false, results: [] } } = {}) {
  const log = { created: [], removed: [], sent: [], fetched: [], events: [] };
  const session = {};
  const clock = { now: 0 };
  let listener;
  const chrome = {
    cookies: { get: async (q) => {
      assert.strictEqual(q.url, "https://app.slack.com");
      const value = cookieAfter !== undefined && log.fetched.length ? cookieAfter : cookie;
      return value ? { value } : null;
    } },
    storage: { session: {
      get: async (key) => ({ [key]: plain(session[key]) }),
      set: async (values) => void Object.assign(session, plain(values)),
    } },
    tabs: {
      query: async () => tabs,
      create: async (o) => (log.created.push(o), { id: 99 }),
      get: async () => ({ status: "complete" }),
      remove: async (id) => { log.removed.push(id); log.events.push("remove"); },
    },
    scripting: { executeScript: async ({ target, func, args = [], world }) => {
      const value = target.tabId === 99 ? newStored : stored;
      const checking = func.name === "checkInPage";
      assert.strictEqual(world, undefined); // the isolated world, out of the page's reach
      if (checking && checkThrows) throw new Error("No tab with id");
      const page = {
        location: { origin }, localStorage: { getItem: () => value },
        navigator: { userAgent: UA }, AbortSignal,
        FormData: class { constructor() { this.fields = {}; } append(k, v) { this.fields[k] = v; } },
        fetch: async (url, o) => {
          assert.strictEqual(o.method, "POST");
          assert.strictEqual(o.credentials, "include");
          assert.ok(o.signal);
          assert.deepStrictEqual(Object.keys(o.body.fields), ["token"]);
          assert.ok(!url.includes("xox"));
          log.fetched.push(url); log.events.push("fetch");
          const r = answer(url, o.body.fields.token);
          if (!r) throw new TypeError("Failed to fetch");
          return { status: r.status, ok: r.status >= 200 && r.status < 300, json: async () => {
            if (r.body === undefined) throw new SyntaxError("Unexpected token <");
            return r.body;
          } };
        },
      };
      // Chrome copies only the function's source into the page, and the result back.
      const result = await vm.runInNewContext("(" + func + ")(..." + JSON.stringify(args) + ")", page);
      return [{ result: plain(result) }];
    } },
    runtime: {
      onMessage: { addListener: (f) => (listener = f) },
      connectNative: (host) => {
        assert.strictEqual(host, "com.slack_mcp.tokens");
        let onMessage, onDisconnect;
        return {
          onMessage: { addListener: (f) => (onMessage = f) },
          onDisconnect: { addListener: (f) => (onDisconnect = f) },
          disconnect() {},
          postMessage: (m) => {
            log.sent.push(plain(m));
            Promise.resolve(helper(plain(m))).then((reply) => setImmediate(() => {
              if (typeof reply === "string") { chrome.runtime.lastError = { message: reply }; onDisconnect(); }
              else onMessage(reply);
            }));
          },
        };
      },
    },
  };
  chrome.runtime.id = "our-id";
  chrome.runtime.getURL = (file) => "chrome-extension://our-id/" + file;
  const popupSender = { id: "our-id", url: "chrome-extension://our-id/popup.html" };
  const printed = [];
  const context = {
    chrome, URL,
    console: new Proxy({}, { get: () => (...a) => printed.push(a) }),
    setTimeout: (f) => setImmediate(f),
    Date: { now: () => (clock.now += 1000) }, // moves, so waits for a new tab end
  };
  vm.runInNewContext(source("background.js"), context);
  const send = (message) => new Promise((resolve) => {
    assert.strictEqual(listener(message, popupSender, (r) => resolve(plain(r))), true);
  });
  return { log, send, clock, printed, popupSender, listener: () => listener };
}

const SELECT = [{ id: "T1", action: "update", name: "hw" }, { id: "E3", action: "add", name: "org" }];

async function backgroundTests() {
  // load: the helper's list and the sessions, without tokens
  let w = world();
  let data = await w.send({ type: "load" });
  assert.deepStrictEqual(data, { workspaces: WORKSPACES, sessions: [
    { id: "T1", name: "Arca", domain: "arca-fko4122", ok: true, user: "me", error: "" },
    { id: "T2", name: "Procedure", domain: "procedure-tech", ok: true, user: "me", error: "" },
    { id: "E3", name: "Org", domain: "org.enterprise", ok: true, user: "me", error: "" }] });
  assert.deepStrictEqual(w.log.sent, [{ type: "list", version: 3 }]);
  helperAccepts(w.log.sent[0]);
  assert.deepStrictEqual(w.log.fetched, [APP_URL, APP_URL, APP_URL]);
  assert.strictEqual(w.log.created.length, 0);
  assert.strictEqual(w.printed.length, 0);

  // no Slack tab: one is opened in the background, also for two popups at once
  w = world({ tabs: [] });
  await Promise.all([w.send({ type: "load" }), w.send({ type: "load" })]);
  assert.deepStrictEqual(plain(w.log.created), [{ url: "https://app.slack.com/client", active: false }]);
  assert.deepStrictEqual(w.log.removed, [99]);
  assert.deepStrictEqual(w.log.events, ["fetch", "fetch", "fetch", "remove"]);
  assert.strictEqual(w.log.sent.length, 1);

  // the workspace's own host is asked when app.slack.com gives no JSON answer
  const first = async (answer) => {
    const x = world({ answer, stored: JSON.stringify({ teams: { T1: TEAMS.T1 } }) });
    const r = await x.send({ type: "load" });
    return { fetched: x.log.fetched, session: r.sessions[0] };
  };
  const own = "https://arca-fko4122.slack.com/api/auth.test";
  for (const broken of [null, { status: 404 }, { status: 500, body: { ok: false } }, { status: 200 }]) {
    const r = await first((url, t) => url === APP_URL ? broken : signedIn(url, t));
    assert.deepStrictEqual(r.fetched, [APP_URL, own]);
    assert.strictEqual(r.session.ok, true);
  }
  // a JSON answer is the answer
  let r = await first(() => ({ status: 200, body: { ok: false, error: "invalid_auth" } }));
  assert.deepStrictEqual([r.fetched.length, r.session.ok, r.session.error], [1, false, "invalid_auth"]);
  r = await first(() => null);
  assert.deepStrictEqual([r.fetched.length, r.session.error], [2, "no answer from Slack"]);
  r = await first(() => ({ status: 403 }));
  assert.deepStrictEqual([r.fetched.length, r.session.error], [2, "HTTP 403"]);
  r = await first(() => ({ status: 200, body: { ok: true, team_id: "T2" } }));
  assert.deepStrictEqual([r.session.ok, r.session.error], [false, "signed in to another team"]);
  r = await first(() => ({ status: 200, body: { ok: "true", error: "bad xoxc-1-aa " + "y".repeat(500) } }));
  assert.ok(!r.session.ok && r.session.error.startsWith("bad <redacted>") && r.session.error.length === 100);

  // not signed in, or no helper: the other half still shows
  w = world({ cookie: "" });
  data = await w.send({ type: "load" });
  assert.match(data.sessionError, /Sign in to Slack/);
  assert.deepStrictEqual(data.workspaces, WORKSPACES);
  assert.strictEqual(w.log.fetched.length, 0);
  data = await world({ tabs: [], newStored: "xoxc-not-json" }).send({ type: "load" });
  assert.ok(/Sign in to Slack/.test(data.sessionError) && !data.sessionError.includes("xoxc"));
  data = await world({ helper: () => "Specified native messaging host not found." }).send({ type: "load" });
  assert.match(data.listError, /make install-token-helper/);
  assert.strictEqual(data.sessions.length, 3);
  data = await world({ helper: () => ({ ok: false, error: "boom" }) }).send({ type: "load" });
  assert.match(data.listError, /boom/);
  data = await world({ origin: "https://slack.com", tabs: [] }).send({ type: "load" });
  assert.match(data.sessionError, /Sign in to Slack/);

  // apply: only the picked teams are checked again, and sent with their tokens
  w = world();
  let result = await w.send({ type: "apply", selections: SELECT });
  assert.strictEqual(result.reply.ok, true);
  assert.deepStrictEqual(w.log.fetched, [APP_URL, APP_URL]);
  const check = (id) => ({ ok: true, team_id: id, team: TEAMS[id].name, user: "me", error: "" });
  assert.deepStrictEqual(w.log.sent, [{ type: "apply", version: 3, d: "xoxd-d%2F", user_agent: UA, items: [
    { action: "update", name: "hw", team: { id: "T1", name: "Arca", domain: "arca-fko4122",
      token: "xoxc-1-aa", check: check("T1") } },
    { action: "add", name: "org", team: { id: "E3", name: "Org", domain: "org.enterprise",
      token: "xoxc-3-cc", check: check("E3") } }] }]);
  helperAccepts(w.log.sent[0]);
  assert.ok(!JSON.stringify(result).includes("xox"));

  // a cookie that Slack changed during the check is the one sent
  w = world({ cookieAfter: "xoxd-new" });
  await w.send({ type: "apply", selections: SELECT });
  assert.strictEqual(w.log.sent[0].d, "xoxd-new");
  // nothing is sent after a sign-out, a team that is gone or a tab that closed
  for (const [options, why] of [
    [{ cookieAfter: "" }, /Sign in to Slack/],
    [{ stored: JSON.stringify({ teams: { T1: TEAMS.T1 } }) }, /no longer signed in/],
    [{ checkThrows: true }, /closed or reloaded/],
    [{ checkThrows: true, tabs: [] }, /closed or reloaded/],
  ]) {
    w = world(options);
    result = await w.send({ type: "apply", selections: SELECT });
    assert.match(result.error, why);
    assert.strictEqual(w.log.sent.length, 0);
    assert.deepStrictEqual(w.log.removed, options.tabs ? [99] : []);
  }

  // one run at a time; the result is kept for a minute, without tokens
  let answer;
  w = world({ helper: () => new Promise((resolve) => { answer = resolve; }) });
  assert.deepStrictEqual(await w.send({ type: "state" }), { busy: false, last: null });
  const one = w.send({ type: "apply", selections: SELECT });
  await settle();
  assert.strictEqual((await w.send({ type: "state" })).busy, true);
  const two = w.send({ type: "apply", selections: SELECT });
  const waiting = w.send({ type: "wait" });
  await settle();
  const reply = { ok: true, user_agent_updated: true, results: [] };
  answer(reply);
  assert.deepStrictEqual(await Promise.all([one, two, waiting]), [{ reply }, { reply }, { reply }]);
  assert.strictEqual(w.log.sent.length, 1);
  assert.deepStrictEqual(await w.send({ type: "state" }), { busy: false, last: { reply } });
  assert.deepStrictEqual(await w.send({ type: "wait" }), { reply });
  w.clock.now += 60000;
  assert.deepStrictEqual(await w.send({ type: "state" }), { busy: false, last: null });
  assert.strictEqual(w.listener()({ type: "constructor" }, w.popupSender, assert.fail), false);

  // only this extension's popup is answered
  for (const sender of [
    {},
    { id: "another", url: w.popupSender.url },
    { id: "our-id" },
    { id: "our-id", url: "https://app.slack.com/client", tab: { id: 1 } },
    { id: "our-id", url: "chrome-extension://our-id/other.html" },
  ]) {
    for (const type of ["load", "apply", "state", "wait"]) {
      const message = { type, selections: SELECT };
      assert.strictEqual(w.listener()(message, sender, assert.fail), false);
    }
  }
  await settle();
  assert.strictEqual(w.log.sent.length, 1); // the one run above
}

// --- popup.js ---------------------------------------------------------------

class Node {
  constructor(tag) { this.tag = tag; this.children = []; this.textContent = ""; this.hidden = false; this.disabled = false; }
  append(...nodes) { this.children.push(...nodes); }
  replaceChildren(...nodes) { this.children = nodes; }
}

const walk = (node) => [node, ...node.children.filter((c) => c instanceof Node).flatMap(walk)];
// The text a user would see.
const text = (node) => node.hidden ? [] : [
  ...(node.textContent ? [node.textContent] : []),
  ...node.children.flatMap((c) => c instanceof Node ? text(c) : [c]),
];

// send(message): what background.js answers.
async function popup(send) {
  const nodes = { result: new Node("div"), note: new Node("div"), groups: new Node("div"), apply: new Node("button") };
  nodes.apply.hidden = nodes.apply.disabled = true; // as in popup.html
  nodes.apply.addEventListener = (_, f) => (nodes.apply.click = f);
  const sent = [];
  const context = {
    document: { getElementById: (id) => nodes[id], createElement: (tag) => new Node(tag) },
    chrome: { runtime: { sendMessage: async (m) => (sent.push(plain(m)), send(plain(m))) } },
  };
  vm.createContext(context);
  vm.runInContext(source("names.js"), context);
  vm.runInContext(source("popup.js"), context);
  await settle();
  const all = () => walk(nodes.groups);
  // The row whose label starts with name.
  const row = (name) => {
    const found = all().find((n) => n.className && n.className.startsWith("row") &&
      text(n)[0].startsWith(name));
    assert.ok(found, "no row " + name);
    const parts = walk(found);
    const by = (p) => parts.find(p);
    return {
      node: found,
      box: by((n) => n.type === "checkbox"),
      name: by((n) => n.type === "text"),
      existing: by((n) => n.tag === "select"),
      details: by((n) => n.className === "details"),
      warning: by((n) => n.className === "warning"),
      text: () => text(found).join(" | "),
    };
  };
  const tickBox = (r, on) => { r.box.checked = on; r.box.onchange(); };
  const choose = (r, value) => { r.existing.value = value; r.existing.onchange(); };
  return { nodes, sent, row, tickBox, choose,
    shown: (id) => text(nodes[id]), click: async () => { nodes.apply.click(); await settle(); } };
}

const SESSIONS = [
  { id: "T1", name: "Arca", domain: "arca-fko4122", ok: true, user: "braj", error: "" },
  { id: "T2", name: "Procedure", domain: "procedure-tech", ok: true, user: "bb", error: "" },
  { id: "T3", name: "Hw two", domain: "hw-x", ok: true, error: "" },
  { id: "T4", name: "Hw three", domain: "hw-y", ok: true, error: "" },
  { id: "T5", name: "Gone", domain: "gone", ok: false, error: "invalid_auth" },
];
const DATA = { workspaces: WORKSPACES, sessions: SESSIONS };
const answers = (more = {}) => (m) => ({ state: { busy: false, last: null }, load: DATA, ...more })[m.type];

async function popupTests() {
  const done = { reply: { ok: true, user_agent_updated: true, results: [
    { workspace: "hw", team: "Arca", action: "update", status: "updated_and_working", detail: "" },
    { workspace: "procedure", team: "Procedure", action: "add", status: "failed_to_start", detail: "err" },
    { workspace: "y", team: "Y", action: "move", status: "updated", detail: "note" }] } };
  let p = await popup(answers({ apply: done }));
  const groups = p.shown("groups");
  assert.deepStrictEqual(groups.filter((t) => ["Used by your MCP", "Not used yet", "Signed out"].includes(t)),
    ["Used by your MCP", "Not used yet", "Signed out"]);
  assert.ok(groups.includes("pro: no matching session in this Chrome."));
  assert.ok(!groups.some((t) => t.startsWith("hw: no matching")));

  const used = p.row("Arca");
  assert.strictEqual(used.text(), "Arca (arca-fko4122) \u2192 hw | Signed in as braj | Server: working");
  assert.match(p.row("Procedure").text(), /Signed in as bb/);
  assert.strictEqual(used.box.checked, true);
  const fresh = p.row("Procedure");
  assert.ok(!fresh.box.checked && fresh.details.hidden);
  assert.strictEqual(fresh.name.value, "procedure");
  // "hw" is taken, so are the suggestions before it
  assert.deepStrictEqual([p.row("Hw two").name.value, p.row("Hw three").name.value], ["hw-2", "hw-3"]);
  const gone = p.row("Gone");
  assert.ok(gone.box.disabled && !gone.box.checked && gone.node.className === "row off");
  assert.match(gone.text(), /invalid_auth\. Sign in again at gone\.slack\.com\./);

  assert.ok(!p.nodes.apply.hidden && !p.nodes.apply.disabled);
  p.tickBox(used, false);
  assert.strictEqual(p.nodes.apply.disabled, true);
  p.tickBox(used, true);

  // moving a name: warning, no name box, and the name's own row is left out
  p.tickBox(fresh, true);
  assert.ok(!fresh.details.hidden && fresh.warning.hidden && !fresh.name.disabled);
  p.choose(fresh, "hw");
  assert.strictEqual(fresh.warning.textContent,
    "hw will point to Procedure instead of its current Slack workspace.");
  assert.ok(!fresh.warning.hidden && fresh.name.disabled);
  assert.ok(used.box.disabled && !used.box.checked);
  p.choose(fresh, "");
  assert.ok(!used.box.disabled && used.box.checked && fresh.warning.hidden);
  p.choose(fresh, "pro");
  assert.strictEqual(used.box.checked, true);
  p.choose(fresh, "");
  const two = p.row("Hw two");
  p.tickBox(two, true);
  p.choose(two, "pro");

  await p.click();
  assert.deepStrictEqual(p.sent[p.sent.length - 1], { type: "apply", selections: [
    { id: "T1", action: "update", name: "hw" },
    { id: "T2", action: "add", name: "procedure" },
    { id: "T3", action: "move", name: "pro" }] });
  assert.deepStrictEqual(p.shown("result"), [
    "\u2713 hw \u2014 Arca, working",
    "\u2717 procedure \u2014 Procedure, saved, but the server could not start it (err)",
    "\u2713 y \u2014 Y, saved (note)",
    "User agent updated to match this Chrome."]);
  assert.strictEqual(p.nodes.apply.hidden, true);
  assert.strictEqual(p.nodes.groups.children.length, 0);

  // while it works, and after a refusal the form stays
  let answer;
  p = await popup(answers({ apply: new Promise((resolve) => { answer = resolve; }) }));
  await p.click();
  assert.strictEqual(p.nodes.apply.textContent, "Saving and restarting\u2026");
  assert.ok(p.nodes.apply.disabled && p.nodes.groups.inert);
  answer({ reply: { ok: false, error: "nothing was changed", problems: ["x: this name is already taken"] } });
  await settle();
  assert.deepStrictEqual(p.shown("result").slice(0, 2),
    ["The helper reported a problem: nothing was changed", "\u2717 x: this name is already taken"]);
  assert.ok(!p.nodes.apply.disabled && !p.nodes.groups.inert && !p.nodes.apply.hidden);
  assert.strictEqual(p.nodes.apply.textContent, "Save and restart");
  p.row("Arca");

  // opened again: during a run, and within a minute after it
  p = await popup(answers({ state: { busy: true, last: null }, wait: done }));
  assert.deepStrictEqual(p.sent.map((m) => m.type), ["state", "wait"]);
  assert.strictEqual(p.shown("result")[0], "\u2713 hw \u2014 Arca, working");
  assert.strictEqual(p.nodes.apply.hidden, true);
  p = await popup(answers({ state: { busy: false, last: { error: "The helper stopped" } } }));
  assert.deepStrictEqual(p.shown("result"), ["The helper stopped"]);
  p.row("Arca");

  // another user than the one the server last signed in as
  for (const [lastUser, warns] of [["braj", false], ["", false], [undefined, false], ["admin", true]]) {
    const workspaces = [{ ...WORKSPACES[0], user: lastUser }];
    p = await popup(answers({ load: { workspaces, sessions: SESSIONS }, apply: done }));
    const row = p.row("Arca");
    assert.strictEqual(!row.warning.hidden, warns, String(lastUser));
    if (warns) {
      assert.strictEqual(row.warning.textContent,
        "The server last signed in to hw as admin. Saving makes it act as braj.");
    }
  }

  // without the list or the sessions there is nothing to pick
  p = await popup(answers({ load: { listError: "no helper", sessions: SESSIONS } }));
  assert.deepStrictEqual(p.shown("note"), ["no helper"]);
  assert.ok(p.nodes.apply.hidden && !p.nodes.groups.children.length);
  p = await popup(answers({ load: { sessionError: "sign in", workspaces: WORKSPACES } }));
  assert.deepStrictEqual(p.shown("note"), ["sign in"]);
  assert.ok(p.nodes.apply.hidden && !p.nodes.groups.children.length);
  p = await popup(() => { throw new Error("worker gone"); });
  assert.match(p.shown("note")[0], /worker gone/);

  // the popup and the service worker together
  const w = world({ helper: (m) => m.type === "list" ? LIST_REPLY : done.reply });
  p = await popup((m) => w.send(m));
  await p.click();
  assert.deepStrictEqual(w.log.sent.map((m) => m.type), ["list", "apply"]);
  assert.deepStrictEqual(w.log.sent[1].items.map((i) => [i.action, i.name, i.team.id]), [["update", "hw", "T1"]]);
  assert.strictEqual(p.shown("result")[0], "\u2713 hw \u2014 Arca, working");
}

// --- names.js ---------------------------------------------------------------

function nameTests() {
  const rule = /^[a-z0-9][a-z0-9_-]{0,31}$/;
  for (const [domain, team, taken, want] of [
    ["arca-fko4122", "Arca", [], "arca"],
    ["procedure-tech", "Procedure", [], "procedure"],
    ["org.enterprise", "Org", [], "org"],
    ["Acme_1", "x", [], "acme_1"],
    ["", "Arca Health, Inc.", [], "arca"],
    ["", "__ (Zed)", [], "zed"],
    ["", "\u30c1\u30fc\u30e0", [], "workspace"],
    ["", "", [], "workspace"],
    ["arca", "Arca", ["arca"], "arca-2"],
    ["arca-x", "Arca", ["arca", "arca-2", "arca-3"], "arca-4"],
    ["a".repeat(40), "", [], "a".repeat(32)],
    ["a".repeat(40), "", ["a".repeat(32)], "a".repeat(30) + "-2"],
  ]) {
    const got = guessName(domain, team, taken);
    assert.strictEqual(got, want, `${domain} ${team}`);
    assert.match(got, rule);
  }
}

(async () => {
  nameTests();
  await backgroundTests();
  await popupTests();
  console.log("extension tests passed");
})().catch((e) => { console.error(e); process.exit(1); });
