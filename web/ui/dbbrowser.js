"use strict";
/* Database browser: tables, rows and an SQL console for one database. */

function dbBrowserView(view, engine, name) {
  const base = `api/databases/${engine}/${name}`;
  const body = h("div");
  view.append(h("p", {}, h("a", { href: "#/databases" }, "← Databases")),
    ui.pageHead(name, engine === "mysql" ? "MariaDB / MySQL database" : "PostgreSQL database"), body);
  const human = (n) => n < 1024 ? n + " B" : n < 1048576 ? (n / 1024).toFixed(1) + " KB" : n < 1073741824 ? (n / 1048576).toFixed(1) + " MB" : (n / 1073741824).toFixed(2) + " GB";

  /* A result grid. NULL is shown dimmed. */
  function grid(res) {
    if (!res.columns.length) return h("p", { class: "muted" }, res.note || "No rows.");
    return h("div", { class: "grid-scroll" }, h("table", { class: "table dbgrid" },
      h("thead", {}, h("tr", {}, res.columns.map((c) => h("th", {}, c)))),
      h("tbody", {}, res.rows.length
        ? res.rows.map((r) => h("tr", {}, res.columns.map((_, i) => r[i] === null || r[i] === undefined
          ? h("td", { class: "null" }, "NULL")
          : h("td", { class: "mono", title: r[i] }, r[i].length > 160 ? r[i].slice(0, 160) + "…" : r[i]))))
        : h("tr", {}, h("td", { class: "muted", colspan: String(res.columns.length) }, "No rows")))));
  }

  const tabs = h("div", { class: "tabs" });
  const panel = h("div");
  body.append(tabs, panel);
  let current = "tables";
  const tab = (id, label) => h("button", { class: current === id ? "on" : "", onclick: () => { current = id; draw(); } }, label);

  async function tables() {
    panel.replaceChildren(ui.skeleton(3));
    let t;
    try { t = (await api.get(base + "/tables")).tables; } catch (x) { panel.replaceChildren(h("div", { class: "msg err" }, x.message)); return; }
    if (!t.length) { panel.replaceChildren(h("div", { class: "card" }, ui.empty("database", "No tables yet", "Create them with your app or in the SQL tab."))); return; }
    panel.replaceChildren(h("div", { class: "card flush" }, t.map((x) => h("div", { class: "pitem" },
      h("div", { class: "what" }, h("b", { class: "mono" }, x.name), h("span", {}, `${x.rows.toLocaleString()} rows, ${human(x.bytes)}`)),
      h("button", { class: "btn sm", onclick: () => rows(x.name, 1) }, "Browse")))));
  }

  async function rows(table, page) {
    panel.replaceChildren(ui.skeleton(3));
    let r;
    try { r = await api.get(`${base}/tables/${encodeURIComponent(table)}?page=${page}`); } catch (x) { panel.replaceChildren(h("div", { class: "msg err" }, x.message)); return; }
    const pages = Math.max(1, Math.ceil((r.total || 0) / 50));
    panel.replaceChildren(h("div", { class: "card" },
      h("div", { class: "card-head" }, h("h2", { class: "mono" }, table),
        h("div", { class: "row" }, h("button", { class: "btn sm", onclick: tables }, "All tables"),
          h("button", { class: "btn sm", disabled: page <= 1, onclick: () => rows(table, page - 1) }, "Previous"),
          h("span", { class: "muted" }, `Page ${page}${r.total ? " of about " + pages : ""}`),
          h("button", { class: "btn sm", disabled: r.rows.length < 50, onclick: () => rows(table, page + 1) }, "Next"))),
      grid(r)));
  }

  function sqlTab() {
    const ta = h("textarea", { rows: "6", class: "mono", spellcheck: "false", placeholder: "SELECT * FROM users WHERE id = 1" });
    const out = h("div");
    const run = h("button", { class: "btn primary" }, "Run");
    async function go1() {
      if (!ta.value.trim()) return;
      run.disabled = true; run.textContent = "Running…"; out.replaceChildren();
      try {
        const r = await api.post(base + "/query", { sql: ta.value });
        out.replaceChildren(...[grid(r), r.truncated ? h("p", { class: "muted" }, "Showing the first 500 rows. Add a WHERE or LIMIT to narrow it.") : null].filter(Boolean));
      } catch (x) { out.replaceChildren(h("div", { class: "msg err" }, x.message)); }
      finally { run.disabled = false; run.textContent = "Run"; }
    }
    run.addEventListener("click", go1);
    ta.addEventListener("keydown", (e) => { if (e.key === "Enter" && (e.ctrlKey || e.metaKey)) { e.preventDefault(); go1(); } });
    panel.replaceChildren(h("div", { class: "card" },
      h("p", { class: "muted" }, "One statement at a time. Changes are applied immediately and cannot be undone, so back up first if the data matters."),
      ta, h("div", { class: "row" }, run, h("small", { class: "muted" }, "Ctrl+Enter to run")), out));
  }

  function draw() {
    tabs.replaceChildren(tab("tables", "Tables"), tab("sql", "SQL"));
    if (current === "tables") tables(); else sqlTab();
  }
  draw();
}
