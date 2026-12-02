/* Team: create accounts and choose what each person can do. Admin only. */
const ROLE_INFO = {
  admin: ["Admin", "Everything, including the terminal, files, firewall, API keys and team."],
  editor: ["Editor", "Websites, apps, databases, DNS and backups. No terminal, file manager, cron jobs, firewall changes or panel settings."],
  viewer: ["Viewer", "Read-only access to the dashboard, websites, DNS, databases and backups."],
};

/* Pages each role can open. Admin sees everything. */
const ROLE_PAGES = {
  editor: ["/dashboard", "/websites", "/wordpress", "/apps", "/deploy", "/activity", "/dns", "/databases", "/firewall", "/backups", "/settings", "/account"],
  viewer: ["/dashboard", "/websites", "/activity", "/dns", "/databases", "/firewall", "/backups", "/settings", "/account"],
};
const roleCan = (path) => {
  const role = (state.user && state.user.role) || "admin";
  return role === "admin" || ROLE_PAGES[role].some((p) => path.startsWith(p));
};

function usersView(view) {
  const body = h("div");
  view.append(ui.pageHead("Team", "Give other people their own sign-in with just the access they need.",
    h("button", { class: "btn primary", onclick: () => addUser() }, "Add person")), body);

  const roleSelect = (value) => {
    const sel = h("select", {}, ...Object.entries(ROLE_INFO).map(([k, [n]]) => h("option", { value: k, selected: k === value }, n)));
    return sel;
  };
  const roleHelp = h("div", { class: "muted small" });

  async function addUser() {
    const name = h("input", { type: "text", autocomplete: "off", spellcheck: "false" });
    const pw = h("input", { type: "text", autocomplete: "off", spellcheck: "false" });
    const gen = () => { const a = new Uint8Array(14); crypto.getRandomValues(a); pw.value = btoa(String.fromCharCode(...a)).replace(/[+/=]/g, "x").slice(0, 16); };
    gen();
    const role = roleSelect("editor");
    const help = () => { roleHelp.textContent = ROLE_INFO[role.value][1]; };
    role.addEventListener("change", help); help();
    const err = h("div");
    const res = await ui.modal({
      title: "Add a person",
      body: h("div", {}, err,
        h("label", { class: "field" }, h("span", {}, "Username"), name),
        h("label", { class: "field" }, h("span", {}, "Role"), role, roleHelp),
        h("label", { class: "field" }, h("span", {}, "Password (they can change it after signing in)"), pw)),
      actions: (done) => [
        h("button", { class: "btn", onclick: () => done(null) }, "Cancel"),
        h("button", { class: "btn primary", onclick: async () => {
          try { await api.post("api/users", { username: name.value, password: pw.value, role: role.value }); done({ name: name.value, pw: pw.value }); }
          catch (x) { err.replaceChildren(h("div", { class: "msg err" }, x.message)); }
        } }, "Add person")],
    });
    if (res) { ui.toast("Added " + res.name); await ui.secret("Share these with " + res.name, "Send them the username and password. The password is not shown again.", `Username: ${res.name}\nPassword: ${res.pw}`); load(); }
  }

  async function edit(u) {
    const role = roleSelect(u.role);
    const pw = h("input", { type: "text", placeholder: "Leave empty to keep it", autocomplete: "off", spellcheck: "false" });
    const help = () => { roleHelp.textContent = ROLE_INFO[role.value][1]; };
    role.addEventListener("change", help); help();
    const err = h("div");
    const ok = await ui.modal({
      title: u.username,
      body: h("div", {}, err,
        h("label", { class: "field" }, h("span", {}, "Role"), role, roleHelp),
        h("label", { class: "field" }, h("span", {}, "Set a new password (signs them out everywhere)"), pw)),
      actions: (done) => [
        h("button", { class: "btn", onclick: () => done(null) }, "Cancel"),
        h("button", { class: "btn primary", onclick: async () => {
          try { await api.put("api/users/" + u.id, { role: role.value, password: pw.value }); done(true); }
          catch (x) { err.replaceChildren(h("div", { class: "msg err" }, x.message)); }
        } }, "Save changes")],
    });
    if (ok) { ui.toast("Saved"); load(); }
  }

  async function remove(u) {
    if (!await ui.confirm(`Remove ${u.username}? They are signed out right away and their API keys stop working.`)) return;
    try { await api.del("api/users/" + u.id); ui.toast("Removed " + u.username); load(); }
    catch (x) { ui.toast(x.message, "err"); }
  }

  async function load() {
    let d;
    try { d = await api.get("api/users"); } catch (x) { body.replaceChildren(h("div", { class: "msg err" }, x.message)); return; }
    body.replaceChildren(h("div", { class: "card flush table-wrap" }, h("table", { class: "files" },
      h("thead", {}, h("tr", {}, ...["Person", "Role", "Two-factor", "Added", ""].map((t) => h("th", {}, t)))),
      h("tbody", {}, d.users.map((u) => h("tr", {},
        h("td", {}, h("b", {}, u.username), u.self ? h("span", { class: "badge" }, "You") : null),
        h("td", {}, h("span", { class: "badge " + (u.role === "admin" ? "ok" : "") }, ROLE_INFO[u.role][0])),
        h("td", { class: "muted" }, u.totp_enabled ? "On" : "Off"),
        h("td", { class: "muted" }, new Date(u.created_at).toLocaleDateString()),
        h("td", { class: "act" }, h("div", { class: "row" },
          h("button", { class: "btn sm", onclick: () => edit(u) }, "Edit"),
          u.self ? null : h("button", { class: "btn sm danger", onclick: () => remove(u) }, "Remove")))))))),
      h("div", { class: "card" }, h("h2", {}, "What each role can do"),
        ...Object.values(ROLE_INFO).map(([n, t]) => h("p", {}, h("b", {}, n + ": "), t))));
  }
  load();
}
