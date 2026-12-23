// The name the popup suggests for a Slack workspace that the server does not
// have yet. popup.html loads this file; scripts/extension_test.js requires it.
"use strict";

// The first part of the domain ("arca-fko4122" gives "arca"), or of the team
// name when the domain is unknown, with "-2", "-3" and so on when it is taken.
// The result matches the server's rule: ^[a-z0-9][a-z0-9_-]{0,31}$.
function guessName(domain, teamName, taken) {
  const first = (text) => String(text || "")
    .toLowerCase()
    .replace(/[^a-z0-9_]+/g, "-")
    .replace(/^[_-]+/, "")
    .split("-")[0];
  const base = (first(domain) || first(teamName) || "workspace").slice(0, 32);
  const used = new Set(taken);
  let name = base;
  for (let n = 2; used.has(name); n++) {
    const suffix = "-" + n;
    name = base.slice(0, 32 - suffix.length) + suffix;
  }
  return name;
}

if (typeof module !== "undefined") module.exports = { guessName };
