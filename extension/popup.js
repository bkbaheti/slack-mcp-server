"use strict";

const button = document.getElementById("send");
const status = document.getElementById("status");

function show(lines) {
  status.replaceChildren(...lines.map((line) => {
    const p = document.createElement("p");
    p.textContent = line;
    return p;
  }));
}

function resultLine(r) {
  const name = r.team ? r.workspace + " \u2014 " + r.team : r.workspace;
  const detail = r.detail ? " (" + r.detail + ")" : "";
  switch (r.status) {
    case "updated_and_working":
      return "\u2713 " + name + ", working";
    case "updated":
      return "\u2713 " + name + ", saved" + detail;
    case "not_signed_in":
      return "\u2717 " + r.workspace + " \u2014 not signed in to " + r.team + " in this Chrome";
    case "failed_to_start":
      return "\u2717 " + name + ", saved, but the server could not start it" + detail;
    default:
      return "\u2717 " + name + detail;
  }
}

// What Slack said when the extension asked it from inside the Slack page.
function checkLines(checks) {
  if (!checks || !checks.length) return [];
  return [
    "Checked in Chrome:",
    ...checks.map((c) => c.ok
      ? "\u2713 " + c.name + (c.user ? ", signed in as " + c.user : ", signed in")
      : "\u2717 " + c.name + " (" + (c.error || "not ok") + ")"),
    "Server:",
  ];
}

function replyLines(reply) {
  if (!reply || !reply.ok) {
    return [
      "The helper reported a problem: " + ((reply && reply.error) || "no answer"),
      "Details: ~/Library/Logs/slack-mcp/token-host.log",
    ];
  }
  const lines = reply.results.map(resultLine);
  if (!reply.results.length) lines.push("The server has no workspace that uses browser tokens.");
  if (reply.results.some((r) => r.status === "invalid" || r.status === "not_signed_in")) {
    lines.push("If you have just signed in, reload your Slack tab and press the button again.");
  }
  if (reply.unused_teams.length) {
    lines.push("Not used by the server: " + reply.unused_teams
      .map((t) => (t.domain ? t.name + " (" + t.domain + ")" : t.name))
      .join(", "));
  }
  return lines;
}

button.addEventListener("click", async () => {
  button.disabled = true;
  show(["Working. This can take a minute. It keeps going if you close this window."]);
  try {
    const answer = await chrome.runtime.sendMessage({ type: "send" });
    show([
      ...checkLines(answer.checks),
      ...(answer.error ? [answer.error] : replyLines(answer.reply)),
    ]);
  } catch (e) {
    show(["The extension failed: " + e.message]);
  } finally {
    button.disabled = false;
  }
});
