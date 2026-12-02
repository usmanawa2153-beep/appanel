"use strict";
/* API: keys for scripts, CI and the appanel command line. */

function apiView(view) {
  const body = h("div");
  view.append(ui.pageHead("API", "Control this panel from scripts, CI or the command line with an API key."), body);
  const base = location.origin + location.pathname.replace(/\/+$/, "");
  const field = (label, el, hint) => h("label", { class: "field" }, h("span", {}, label), el, hint ? h("small", { class: "muted" }, hint) : null);
  const code = (t) => h("pre", { class: "log" }, t);
  const when = (s) => (s && !s.startsWith("0001") ? new Date(s).toLocaleString() : "never");

  async function load() {
    let d;
    try { d = await api.get("api/keys"); } catch (x) { body.replaceChildren(h("div", { class: "msg err" }, x.message)); return; }
    const name = h("input", { type: "text", placeholder: "CI deploy", autocomplete: "off", maxlength: "60" });
    const scope = h("select", {}, h("option", { value: "full" }, "Full access"), h("option", { value: "read" }, "Read only"));
    const err = h("div");
    const create = h("button", { class: "btn primary", onclick: async () => {
      err.replaceChildren(); create.disabled = true;
      try {
        const r = await api.post("api/keys", { name: name.value, scope: scope.value });
        await ui.secret("Your new API key", "Copy it now. It is shown only once and cannot be recovered; if you lose it, make a new one.", r.key);
        load();
      } catch (x) { err.replaceChildren(h("div", { class: "msg err" }, x.message)); } finally { create.disabled = false; }
    } }, "Create key");

    const list = d.keys.length
      ? h("div", { class: "card flush" }, h("div", { class: "card-head" }, h("h2", {}, "Your keys")),
        d.keys.map((k) => h("div", { class: "pitem" },
          h("div", { class: "what" }, h("b", {}, k.name), h("span", {}, `${k.prefix}…  created ${when(k.created_at)}, last used ${when(k.last_used)}`)),
          h("span", { class: "chip " + (k.scope === "read" ? "" : "warn") }, k.scope === "read" ? "Read only" : "Full access"),
          h("button", { class: "btn sm danger", onclick: async () => {
            if (!(await ui.confirm(`Revoke “${k.name}”? Anything using it will stop working.`, { ok: "Revoke", danger: true }))) return;
            try { await api.del("api/keys/" + k.id); ui.toast("Key revoked"); load(); } catch (x) { ui.toast(x.message, "err"); }
          } }, "Revoke"))))
      : null;

    body.replaceChildren(...[
      h("div", { class: "card" }, h("h2", {}, "New key"),
        h("div", { class: "grid2" }, field("Name", name, "So you remember what uses it."), field("Access", scope, "Read only can look but not change anything.")),
        err, h("div", { class: "row" }, create)),
      list,
      h("div", { class: "card" }, h("h2", {}, "Use it"),
        h("p", { class: "muted" }, "Send the key in an Authorization header. Keys cannot change passwords, 2FA, keys, alert settings or open the terminal; those need you signed in."),
        code(`curl -H "Authorization: Bearer apk_…" ${base}/api/system\n\ncurl -X POST -H "Authorization: Bearer apk_…" ${base}/api/deploy/ID/restart`),
        h("p", { class: "muted" }, "Or with the command line on any computer (download the appanel binary from the releases page):"),
        code(`appanel connect --url ${base} --key apk_…\nappanel status\nappanel apps\nappanel apps restart my-app\nappanel api /api/sites`)),
      mcpCard(),
    ].filter(Boolean));
  }
  body.append(ui.skeleton(3));
  load();
}

/* MCP: let Claude and other AI clients manage the panel. */
function mcpCard() {
  const card = h("div", { class: "card" }, h("h2", {}, "MCP for AI assistants"), ui.skeleton(2));
  const copyable = (title, text) => h("div", {}, h("div", { class: "row between" }, h("b", {}, title),
    h("button", { class: "btn sm", onclick: async () => { try { await navigator.clipboard.writeText(text); ui.toast("Copied"); } catch { ui.toast("Copy is blocked here. Select the text instead.", "err"); } } }, "Copy")),
    h("pre", { class: "log" }, text));
  api.get("api/mcp").then((m) => {
    if (!m.available) {
      card.replaceChildren(h("h2", {}, "MCP for AI assistants"), h("div", { class: "msg err" }, m.reason),
        h("p", { class: "muted" }, "MCP lets Claude, Cursor and other AI tools manage this server. It only works on a domain over HTTPS so your key never travels in the clear."),
        h("a", { class: "btn", href: "#/settings" }, "Open Settings"));
      return;
    }
    const U = m.url, K = "apk_YOUR_KEY";
    card.replaceChildren(h("h2", {}, "MCP for AI assistants"),
      h("p", { class: "muted" }, "Connect Claude, Cursor or any MCP client to this server. It signs in with one of your API keys above, so use a read-only key if the assistant should only look. Each tool call uses that key's own permissions."),
      h("p", {}, h("b", {}, "Easiest: "), "add the server address below as a custom connector in Claude (Settings, Connectors) or any client that supports OAuth. You sign in here, approve, and can disconnect it any time from Account. No key to copy."),
      copyable("Server address", U),
      h("p", { class: "muted" }, "Prefer a fixed key? Create one above and use these instead."),
      copyable("Claude Code", `claude mcp add --transport http appanel ${U} --header "Authorization: Bearer ${K}"`),
      copyable("Claude Desktop (claude_desktop_config.json)", JSON.stringify({ mcpServers: { appanel: { command: "npx", args: ["-y", "mcp-remote", U, "--header", "Authorization: Bearer " + K] } } }, null, 2)),
      copyable("Cursor, Windsurf and other clients that accept a URL", JSON.stringify({ mcpServers: { appanel: { url: U, headers: { Authorization: "Bearer " + K } } } }, null, 2)),
      copyable("Test from a terminal", `curl -s ${U} -H "Authorization: Bearer ${K}" -H "Content-Type: application/json" -d '{"jsonrpc":"2.0","id":1,"method":"tools/list"}'`),
      h("h3", {}, "Tools the assistant gets"),
      h("div", { class: "checks" }, m.tools.map((t) => h("div", { class: "check" }, h("span", { class: "sig" }), h("div", { class: "what" }, h("b", {}, t.name), h("span", {}, t.description))))));
  }).catch((x) => card.replaceChildren(h("h2", {}, "MCP for AI assistants"), h("div", { class: "msg err" }, x.message)));
  return card;
}
