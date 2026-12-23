// Reads the Slack sign-in from this Chrome and gives it to the helper on this
// Mac (scripts/token_host.py). It runs here, not in the popup, so that closing
// the popup does not stop it. Nothing here logs a token or uses the network.
"use strict";

const HOST = "com.slack_mcp.tokens";
const APP = "https://app.slack.com";
const LOAD_TIMEOUT_MS = 30000;
const SETTLE_MS = 2000; // Slack writes its sign-in list while the client starts
const READ_WAIT_MS = 10000;
const POLL_MS = 500;
const SIGN_IN = "Sign in to Slack at app.slack.com in this Chrome first, then press the button again.";
const NO_HELPER = "The helper is not installed. In the slack-mcp-server folder run: make install-token-helper";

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

async function readFromNewTab() {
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
      if (teams.length || Date.now() >= deadline) return teams;
      await sleep(POLL_MS);
    }
  } finally {
    await chrome.tabs.remove(tab.id).catch(() => {});
  }
}

async function readTeams() {
  for (const tab of await chrome.tabs.query({ url: APP + "/*" })) {
    if (tab.discarded) continue;
    try {
      const teams = await readFrom(tab.id);
      if (teams.length) return teams;
    } catch {
      // an error page or a closing tab; try the next one
    }
  }
  return readFromNewTab();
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

async function send() {
  const cookie = await chrome.cookies.get({ url: APP, name: "d" });
  if (!cookie || !cookie.value) throw new UserError(SIGN_IN);
  const teams = await readTeams();
  if (!teams.length) throw new UserError(SIGN_IN);
  return askHelper({ type: "tokens", d: cookie.value, teams });
}

let running = null; // one run at a time, also after the popup is reopened

chrome.runtime.onMessage.addListener((message, sender, sendResponse) => {
  if (!message || message.type !== "send") return false;
  if (!running) {
    running = send()
      .then(
        (reply) => ({ reply }),
        (e) => ({
          error: e instanceof UserError ? e.message : "The extension failed: " + e.message,
        }),
      )
      .finally(() => { running = null; });
  }
  running.then(sendResponse);
  return true; // the answer comes later
});
