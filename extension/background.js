// Reads the Slack sign-in from this Chrome, checks it with Slack from inside the
// Slack page, and gives it to the helper on this Mac (scripts/token_host.py).
// It runs here, not in the popup, so that closing the popup does not stop it.
// Nothing here logs a token, and only the Slack page talks to Slack.
"use strict";

const HOST = "com.slack_mcp.tokens";
const APP = "https://app.slack.com";
const LOAD_TIMEOUT_MS = 30000;
const SETTLE_MS = 2000; // Slack writes its sign-in list while the client starts
const READ_WAIT_MS = 10000;
const POLL_MS = 500;
const SIGN_IN = "Sign in to Slack at app.slack.com in this Chrome first, then press the button again.";
const NO_HELPER = "The helper is not installed. In the slack-mcp-server folder run: make install-token-helper";
const CHECK_LOST = "The Slack tab closed or reloaded during the check. Press the button again.";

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

// Runs in the Slack page itself, so that each request is the browser's own, with
// its cookies, user agent and TLS. Slack can end a browser session that is used
// from anything else. Chrome copies only this function into the page, so it
// cannot use anything from outside it.
async function checkInPage(teams) {
  if (location.origin !== "https://app.slack.com") return null;
  const text = (value, length) => typeof value === "string"
    ? Array.from(value.replace(/xox[a-z]-[^\s"']*/g, "<redacted>")).slice(0, length).join("")
    : "";

  // Throws only when the host gives no answer at all.
  async function ask(host, token) {
    const body = new FormData();
    body.append("token", token);
    const response = await fetch("https://" + host + "/api/auth.test", {
      method: "POST",
      body,
      credentials: "include",
      signal: AbortSignal.timeout(20000),
    });
    try {
      return (await response.json()) || {};
    } catch {
      return { error: "HTTP " + response.status };
    }
  }

  const checks = [];
  for (const { token, domain } of teams) {
    const hosts = ["app.slack.com"];
    if (domain) hosts.push(domain + ".slack.com");
    let answer = { error: "no answer from Slack" };
    for (const host of hosts) {
      try {
        answer = await ask(host, token);
        break;
      } catch {
        // a network error; try the next host
      }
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

async function checkTeams(tabId, teams) {
  let result;
  try {
    const [frame] = await chrome.scripting.executeScript({
      target: { tabId },
      world: "MAIN",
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

async function checkInNewTab() {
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
      if (teams.length) return await checkTeams(tab.id, teams); // before the tab closes
      if (Date.now() >= deadline) return null;
      await sleep(POLL_MS);
    }
  } finally {
    await chrome.tabs.remove(tab.id).catch(() => {});
  }
}

// The signed-in teams and their checks, from an open Slack tab or a new one.
// null when nobody is signed in.
async function readAndCheck() {
  for (const tab of await chrome.tabs.query({ url: APP + "/*" })) {
    if (tab.discarded) continue;
    let teams = [];
    try {
      teams = await readFrom(tab.id);
    } catch {
      // an error page or a closing tab; try the next one
    }
    if (teams.length) return checkTeams(tab.id, teams);
  }
  return checkInNewTab();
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

async function send() {
  await signInCookie(); // before any tab is opened
  const found = await readAndCheck();
  if (!found) throw new UserError(SIGN_IN);
  const { teams, userAgent, checks } = found;
  // What the popup shows: no token.
  const shown = teams.map((team, i) => ({
    name: team.name,
    ok: checks[i].ok,
    user: checks[i].user,
    error: checks[i].error,
  }));
  try {
    // Read after the checks: Slack may have changed it while answering.
    const d = await signInCookie();
    const reply = await askHelper({
      type: "tokens",
      version: 2,
      d,
      user_agent: userAgent,
      teams: teams.map((team, i) => {
        const { ok, team_id, team: teamName, user, error } = checks[i];
        return { ...team, check: { ok, team_id, team: teamName, user, error } };
      }),
    });
    return { checks: shown, reply };
  } catch (e) {
    e.checks = shown;
    throw e;
  }
}

let running = null; // one run at a time, also after the popup is reopened

chrome.runtime.onMessage.addListener((message, sender, sendResponse) => {
  if (!message || message.type !== "send") return false;
  if (!running) {
    running = send()
      .catch((e) => ({
        checks: e.checks,
        error: e instanceof UserError ? e.message : "The extension failed: " + e.message,
      }))
      .finally(() => { running = null; });
  }
  running.then(sendResponse);
  return true; // the answer comes later
});
