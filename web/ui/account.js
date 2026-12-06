/* Account: who you are, and the AI apps connected to your sign-in. */
function accountView(view) {
  const body = h("div");
  view.append(ui.pageHead("Account", "Your sign-in and the apps you have connected to it."), body);
  const when = (s) => (s && !s.startsWith("0001") ? new Date(s).toLocaleString() : "never");

  async function load() {
    let d;
    try { d = await api.get("api/oauth/grants"); } catch (x) { body.replaceChildren(h("div", { class: "msg err" }, x.message)); return; }
    const me = state.user;
    const grants = d.grants.length
      ? h("div", { class: "card flush" }, h("div", { class: "card-head" }, h("h2", {}, "Connected apps")),
        d.grants.map((g) => h("div", { class: "pitem" },
          h("div", { class: "what" }, h("b", {}, g.client), h("span", {}, `Connected ${when(g.created_at)}, last used ${when(g.last_used)}`)),
          h("span", { class: "chip " + (g.scope === "read" ? "" : "warn") }, g.scope === "read" ? "Read only" : "Can make changes"),
          h("button", { class: "btn sm danger", onclick: async () => {
            if (!(await ui.confirm(`Disconnect “${g.client}”? It loses access right away and has to ask you again to reconnect.`, { ok: "Disconnect", danger: true }))) return;
            try { await api.del("api/oauth/grants/" + g.id); ui.toast("Disconnected " + g.client); load(); } catch (x) { ui.toast(x.message, "err"); }
          } }, "Disconnect"))))
      : ui.empty("plug", "No apps connected", "When you let Claude or another AI app connect to this panel, it shows up here and you can disconnect it at any time.");
    body.replaceChildren(
      h("div", { class: "card" }, h("h2", {}, me.username),
        h("p", { class: "muted" }, `Role: ${(ROLE_INFO[me.role] || ["Admin"])[0]}. ${(ROLE_INFO[me.role] || ROLE_INFO.admin)[1]}`),
        h("a", { class: "btn", href: "#/settings" }, "Password and two-factor")),
      grants);
  }
  body.append(ui.skeleton(2));
  load();
}

/* The page an AI app sends you to: approve or refuse its request to connect. */
function authorizeView() {
  const q = route().q;
  const card = h("div", { class: "card" }, ui.skeleton(3));
  const msg = h("div");
  // Apps often ask for every scope the panel lists ("mcp mcp:read"). Only an app
  // that asks for read access and nothing more starts with the box ticked; the
  // person decides either way.
  const asked = (q.get("scope") || "").split(/[\s+]+/).filter(Boolean);
  const readOnly = h("input", { type: "checkbox", id: "ro" });
  readOnly.checked = asked.includes("mcp:read") && !asked.includes("mcp");
  const done = async (deny) => {
    try {
      const r = await api.post("api/oauth/approve", {
        client_id: q.get("client_id"), redirect_uri: q.get("redirect_uri"), code_challenge: q.get("code_challenge"),
        state: q.get("state") || "", read_only: readOnly.checked, deny,
      });
      card.replaceChildren(h("h1", {}, deny ? "Request declined" : "Connected"), h("p", { class: "lede" }, "Taking you back to the app…"));
      location.href = r.redirect;
    } catch (x) { msg.replaceChildren(h("div", { class: "msg err" }, x.message)); }
  };
  api.get("api/oauth/authorize-info?" + new URLSearchParams({ client_id: q.get("client_id") || "", redirect_uri: q.get("redirect_uri") || "", code_challenge: q.get("code_challenge") || "" })).then((i) => {
    card.replaceChildren(
      h("img", { class: "logo", src: "favicon.svg", alt: "" }),
      h("h1", {}, `Connect ${i.client_name}?`),
      h("p", { class: "lede" }, `${i.client_name} wants to manage this server as ${i.username} (${(ROLE_INFO[i.role] || [i.role])[0]}). You can disconnect it any time from Account.`),
      msg,
      h("p", { class: "muted" }, "After you approve, you are sent to ", h("b", {}, i.redirect_host), ". Only continue if you started this from an app you trust."),
      h("label", { class: "check-row" }, readOnly, h("span", {}, "Read only: it can look but not change anything")),
      h("div", { class: "row" },
        h("button", { class: "btn primary", onclick: () => done(false) }, "Allow"),
        h("button", { class: "btn", onclick: () => done(true) }, "Decline")));
  }).catch((x) => card.replaceChildren(h("h1", {}, "Can't connect"), h("div", { class: "msg err" }, x.message)));
  return h("div", { class: "auth auth-solo" }, h("div", { class: "auth-panel" }, card));
}
