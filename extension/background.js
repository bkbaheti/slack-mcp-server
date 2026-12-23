// Reads the Slack sign-ins from this Chrome, checks each with Slack from inside
// the Slack tab, and gives the ones the user picks to the helper on this Mac
// (scripts/token_host.py). It runs here, not in the popup, so that closing the
// popup does not stop it. Nothing here logs or keeps a token, the popup never
// gets one, and only the Slack tab talks to Slack.
"use strict";

const HOST = "com.slack_mcp.tokens";
const VERSION = 3; // of the requests to the helper
const SHOW_LAST_MS = 60000;
const APP = "https://app.slack.com";
const LOAD_TIMEOUT_MS = 30000;
const SETTLE_MS = 2000; // Slack writes its sign-in list while the client starts
const READ_WAIT_MS = 10000;
const POLL_MS = 500;
const SIGN_IN = "Sign in to Slack at app.slack.com in this Chrome first, then open this again.";
const NO_HELPER = "The helper is not installed. In the slack-mcp-server folder run: make install-token-helper";
const CHECK_LOST = "The Slack tab closed or reloaded during the check. Try again.";
const GONE = "A Slack workspace you picked is no longer signed in. Nothing was changed.";

class UserError extends Error {}

const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

function validDomain(domain) {
  return typeof domain === "string" && domain.length <= 100 &&
    /^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.enterprise)?$/.test(domain);
}

function teamDomain(team) {
  if (validDomain(team.domain)) return team.domain;
  try {
    const host = new URL(team.url).hostname;
    const domain = host.endsWith(".slack.com") ? host.slice(0, -".slack.com".length) : "";
    return validDomain(domain) ? domain : "";
  } catch {
    return "";
  }
}

// The signed-in teams in localStorage's localConfig_v2: id, name, domain and
// token only. The helper refuses a request with anything it does not expect,
// so a team that does not fit is left out here.
function parseTeams(raw) {
  let teams;
  try {
    teams = JSON.parse(raw).teams;
  } catch {
    return []; // the parser's message would quote the input
  }
  const out = [];
  for (const [id, team] of Object.entries(teams || {})) {
    if (!team || typeof team.token !== "string" || team.token.length > 1024) continue;
    if (!/^xoxc-[A-Za-z0-9-]+$/.test(team.token)) continue;
    if (id.length > 32 || !/^[TE][A-Z0-9]+$/.test(id)) continue;
    out.push({
      id,
      name: Array.from(String(team.name || id)).slice(0, 100).join(""),
      domain: teamDomain(team),
      token: team.token,
    });
  }
  return out.slice(0, 50);
}

async function readFrom(tabId) {
  const [frame] = await chrome.scripting.executeScript({
    target: { tabId },
    func: () => location.origin === "https://app.slack.com"
      ? localStorage.getItem("localConfig_v2")
      : null,
  });
  return parseTeams(frame && frame.result);
}

// Runs as this extension's content script in the Slack tab, so that each request
// is the browser's own, with the page's origin, cookies, user agent and TLS:
// Slack can end a browser session that is used from anything else. It runs in
// the isolated world (the default), where the page's scripts cannot replace
// fetch or navigator. Chrome copies only this function into the tab, so it
// cannot use anything from outside it.
async function checkInPage(teams) {
  if (location.origin !== "https://app.slack.com") return null;
  const text = (value, length) => typeof value === "string"
    ? Array.from(value.replace(/xox[a-z]-[^\s"']*/g, "<redacted>")).slice(0, length).join("")
    : "";

  const checks = [];
  for (const { token, domain } of teams) {
    const hosts = ["app.slack.com"];
    if (domain) hosts.push(domain + ".slack.com");
    let answer;
    // The next host is asked only when this one gives no JSON answer.
    for (const host of hosts) {
      let reason = "no answer from Slack";
      try {
        const body = new FormData();
        body.append("token", token);
        const response = await fetch("https://" + host + "/api/auth.test", {
          method: "POST",
          body,
          credentials: "include",
          signal: AbortSignal.timeout(20000),
        });
        reason = "HTTP " + response.status;
        if (response.ok) {
          answer = (await response.json()) || {};
          break;
        }
      } catch {
        // a network error, or an answer that is not JSON
      }
      answer = { error: reason };
    }
    checks.push({
      ok: answer.ok === true,
      team_id: text(answer.team_id, 32),
      team: text(answer.team, 100),
      user: text(answer.user, 100),
      user_id: text(answer.user_id, 32),
      error: text(answer.error, 100),
    });
  }
  return { userAgent: navigator.userAgent, checks };
}

// pick chooses which of the signed-in teams to check.
async function checkTeams(tabId, signedIn, pick) {
  const teams = pick(signedIn);
  let result;
  try {
    const [frame] = await chrome.scripting.executeScript({
      target: { tabId },
      func: checkInPage,
      args: [teams.map(({ token, domain }) => ({ token, domain }))],
    });
    result = frame && frame.result;
  } catch {
    // the tab is gone
  }
  if (!result) throw new UserError(CHECK_LOST);
  return { teams, userAgent: result.userAgent, checks: result.checks };
}

async function checkInNewTab(pick) {
  const tab = await chrome.tabs.create({ url: APP + "/client", active: false });
  try {
    const loaded = Date.now() + LOAD_TIMEOUT_MS;
    while ((await chrome.tabs.get(tab.id)).status !== "complete" && Date.now() < loaded) {
      await sleep(POLL_MS);
    }
    await sleep(SETTLE_MS);
    const deadline = Date.now() + READ_WAIT_MS;
    for (;;) {
      let teams = [];
      try {
        teams = await readFrom(tab.id);
      } catch {
        // between two pages; try again
      }
      if (teams.length) return await checkTeams(tab.id, teams, pick); // before the tab closes
      if (Date.now() >= deadline) return null;
      await sleep(POLL_MS);
    }
  } finally {
    await chrome.tabs.remove(tab.id).catch(() => {});
  }
}

// The picked teams and their checks, from an open Slack tab or a new one.
// null when nobody is signed in.
async function readAndCheck(pick) {
  for (const tab of await chrome.tabs.query({ url: APP + "/*" })) {
    if (tab.discarded) continue;
    let teams = [];
    try {
      teams = await readFrom(tab.id);
    } catch {
      // an error page or a closing tab; try the next one
    }
    if (teams.length) return checkTeams(tab.id, teams, pick);
  }
  return checkInNewTab(pick);
}

// connectNative, not sendNativeMessage: an open port keeps this worker alive
// while the helper waits for the server to restart.
function askHelper(message) {
  return new Promise((resolve, reject) => {
    const port = chrome.runtime.connectNative(HOST);
    let answered = false;
    port.onMessage.addListener((reply) => {
      answered = true;
      resolve(reply);
      port.disconnect();
    });
    port.onDisconnect.addListener(() => {
      const why = (chrome.runtime.lastError && chrome.runtime.lastError.message) || "";
      if (answered) return;
      if (/not found|forbidden/i.test(why)) reject(new UserError(NO_HELPER));
      else reject(new UserError("The helper stopped without an answer (" + why +
        "). See ~/Library/Logs/slack-mcp/token-host.log"));
    });
    port.postMessage(message);
  });
}

async function signInCookie() {
  const cookie = await chrome.cookies.get({ url: APP, name: "d" });
  if (!cookie || !cookie.value) throw new UserError(SIGN_IN);
  return cookie.value;
}

const explain = (e) => e instanceof UserError ? e.message : "The extension failed: " + e.message;

// Every signed-in team and what Slack said about it, without tokens.
async function readSessions() {
  await signInCookie(); // before any tab is opened
  const found = await readAndCheck((teams) => teams);
  if (!found) throw new UserError(SIGN_IN);
  return found.teams.map(({ id, name, domain }, i) => {
    const check = found.checks[i];
    const ok = check.ok && check.team_id === id;
    const error = ok ? "" : check.ok ? "signed in to another team" : check.error || "not ok";
    return { id, name, domain, ok, user: ok ? check.user : "", error };
  });
}

// What the popup shows: the server's workspaces and Chrome's Slack sessions.
async function load() {
  const [listed, read] = await Promise.all([
    askHelper({ type: "list", version: VERSION }).then(
      (reply) => reply && reply.ok
        ? { workspaces: reply.workspaces }
        : { listError: "The helper reported a problem: " + ((reply && reply.error) || "no answer") },
      (e) => ({ listError: explain(e) }),
    ),
    readSessions().then(
      (sessions) => ({ sessions }),
      (e) => ({ sessionError: explain(e) }),
    ),
  ]);
  return { ...listed, ...read };
}

// selections: [{ id, action, name }]. The tokens are read and checked again
// here, so none is kept while the popup is open.
async function apply(selections) {
  await signInCookie();
  const found = await readAndCheck((teams) => selections.map(({ id }) => {
    const team = teams.find((t) => t.id === id);
    if (!team) throw new UserError(GONE);
    return team;
  }));
  if (!found) throw new UserError(SIGN_IN);
  const { teams, userAgent, checks } = found;
  // Read after the checks: Slack may have changed it while answering.
  const d = await signInCookie();
  const reply = await askHelper({
    type: "apply",
    version: VERSION,
    d,
    user_agent: userAgent,
    items: selections.map(({ action, name }, i) => {
      const { ok, team_id, team, user, error } = checks[i];
      return { team: { ...teams[i], check: { ok, team_id, team, user, error } }, action, name };
    }),
  });
  return { reply };
}

// The result of the last run, for a popup that is opened again.
async function lastResult() {
  const { last } = await chrome.storage.session.get("last");
  return last && Date.now() - last.at < SHOW_LAST_MS ? last.result : null;
}

let loading = null; // one read at a time, also after the popup is reopened
let running = null; // and one run

function startLoad() {
  if (!loading) loading = load().finally(() => { loading = null; });
  return loading;
}

function startApply(selections) {
  if (!running) {
    running = apply(selections)
      .catch((e) => ({ error: explain(e) }))
      .then(async (result) => {
        await chrome.storage.session.set({ last: { result, at: Date.now() } }).catch(() => {});
        return result;
      })
      .finally(() => { running = null; });
  }
  return running;
}

// Only the popup of this extension may ask for anything.
const fromPopup = (sender) =>
  sender.id === chrome.runtime.id && sender.url === chrome.runtime.getURL("popup.html");

const handlers = {
  load: () => startLoad(),
  apply: (message) => startApply(message.selections),
  state: async () => ({ busy: Boolean(running), last: await lastResult() }),
  wait: async () => running || lastResult(),
};

chrome.runtime.onMessage.addListener((message, sender, sendResponse) => {
  const handler = fromPopup(sender) && message && Object.hasOwn(handlers, message.type) &&
    handlers[message.type];
  if (!handler) return false;
  handler(message).then(sendResponse, (e) => sendResponse({ error: explain(e) }));
  return true; // the answer comes later
});
