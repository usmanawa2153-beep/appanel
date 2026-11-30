"use strict";
/* App deploy: run Node.js, Python and Docker apps with a process manager. */

const KIND_LABEL = { node: "Node.js", python: "Python", docker: "Docker" };
const STATE_CHIP = { running: ["ok", "Running"], stopped: ["", "Stopped"], failed: ["bad", "Failing"], unknown: ["warn", "Unknown"] };

function statusChip(st) {
  const [cls, text] = STATE_CHIP[st.state] || STATE_CHIP.unknown;
  return h("span", { class: "chip " + cls, title: st.detail || "" }, text);
}

function parseEnv(text) {
  const env = {};
  for (const raw of text.split("\n")) {
    const line = raw.trim();
    if (!line || line.startsWith("#")) continue;
    const i = line.indexOf("=");
    if (i < 1) throw new Error(`Line “${line.slice(0, 40)}” needs the form NAME=value`);
    env[line.slice(0, i).trim()] = line.slice(i + 1);
  }
  return env;
}

/* Long tasks run as background jobs on the server (a single request would be
   cut off by proxies after about 100 seconds), so poll until the job ends.
   onTick(job, seconds) gets the live log in job.log. */
async function runJob(path, payload, onTick) {
  const { job } = await api.post(path + (path.includes("?") ? "&" : "?") + "async=1", payload || {});
  const t0 = Date.now();
  for (;;) {
    await new Promise((r) => setTimeout(r, 1500));
    let j;
    try { j = await api.get("api/jobs/" + job); }
    catch (x) { if (x.status === 404) throw new Error("The panel restarted while this was running. Check the Activity tab."); continue; }
    if (onTick) onTick(j, Math.round((Date.now() - t0) / 1000));
    if (j.state === "running") continue;
    if (j.state === "failed") { const e = new Error(j.error || "Failed"); e.log = j.log; throw e; }
    return j.result || {};
  }
}
const mmss = (s) => `${Math.floor(s / 60)}:${String(s % 60).padStart(2, "0")}`;
const lastStep = (j, s) => `${(j.steps && j.steps[j.steps.length - 1]) || "Working"}… ${mmss(s)}`;
/* Shows the live log in a <pre>, following the end unless the reader scrolled up. */
function showLog(pre, text) {
  const atEnd = pre.scrollHeight - pre.scrollTop - pre.clientHeight < 40;
  pre.hidden = !text; pre.textContent = text || "";
  if (atEnd) pre.scrollTop = pre.scrollHeight;
}
const envText = (env) => Object.keys(env).sort().map((k) => `${k}=${env[k]}`).join("\n");

function showFailure(title, x) {
  ui.modal({ title, body: h("div", {}, h("div", { class: "msg err" }, x.message), x.log ? h("pre", { class: "log" }, x.log) : null),
    actions: (close) => [h("button", { class: "btn primary", onclick: () => close(null) }, "Close")] });
}

/* ---- list ---- */
function deployListView(view) {
  const body = h("div");
  view.append(ui.pageHead("App deploy", "Run Node.js, Python and Docker apps. They restart on their own if they crash.",
    h("div", { class: "row" },
      h("button", { class: "btn", onclick: () => oneClickDialog(load) }, icon("zap", "sm"), "One-click apps"),
      h("button", { class: "btn primary", onclick: () => newAppDialog(load) }, "New app"))), body);

  async function load() {
    let data;
    try { data = await api.get("api/deploy"); } catch (x) { body.replaceChildren(h("div", { class: "msg err" }, x.message)); return; }
    const rt = h("div", { class: "card flush" },
      h("div", { class: "card-head" }, h("h2", {}, "Runtimes")),
      h("div", {}, data.runtimes.map((r) => h("div", { class: "pitem" },
        h("div", { class: "what" }, h("b", {}, r.label), h("span", {}, r.installed ? (r.version || "Installed") : "Not installed")),
        r.installed ? h("span", { class: "chip ok" }, "Ready")
          : h("button", { class: "btn sm", onclick: async (e) => {
            if (!(await ui.confirm(`Install ${r.label} with apt? This can take a few minutes.`, { ok: "Install", danger: false }))) return;
            watchModal(`Install ${r.label}`, (tick) => runJob("api/deploy-runtimes/" + r.name, {}, tick), load);
          } }, "Install")))));
    const apps = data.apps.length
      ? h("div", { class: "card flush" }, h("div", { class: "card-head" }, h("h2", {}, "Your apps")),
        data.apps.map((a) => h("div", { class: "pitem" },
          h("div", { class: "what" }, h("b", {}, a.name),
            h("span", {}, [KIND_LABEL[a.kind], a.domain || `port ${a.port}`, a.kind === "docker" ? a.image : null].filter(Boolean).join(", "))),
          statusChip(a.status),
          h("button", { class: "btn sm", onclick: () => go("/deploy/" + a.id) }, "Manage"))))
      : h("div", { class: "card" }, ui.empty("box", "No apps yet", "Deploy a Node.js or Python project from Git, or run any Docker image.",
        h("button", { class: "btn primary", onclick: () => newAppDialog(load) }, "New app")));
    body.replaceChildren(apps, rt);
  }
  body.append(ui.skeleton(3));
  load();
  state.timer = setInterval(load, 8000);
}

/* ---- one-click apps ---- */
async function oneClickDialog(done) {
  let presets;
  try { presets = (await api.get("api/deploy-presets")).presets; } catch (x) { ui.toast(x.message, "err"); return; }
  const p = presets[0];
  const field = (label, el, hint) => h("label", { class: "field" }, h("span", {}, label), el, hint ? h("small", { class: "muted" }, hint) : null);
  const name = h("input", { type: "text", value: p.id, autocomplete: "off", spellcheck: "false" });
  const domain = h("input", { type: "text", placeholder: "go.example.com", autocomplete: "off", spellcheck: "false" });
  const inputs = p.fields.map((f) => ({ f, el: h("input", { type: f.secret ? "password" : "text", autocomplete: "off" }) }));
  const err = h("div", { class: "msg err", hidden: true });
  const logBox = h("pre", { class: "log", hidden: true });
  return ui.modal({
    title: p.label, wide: true,
    body: h("div", {}, h("p", { class: "muted" }, p.about),
      field("App name", name, "Used for the folder, the service and the database."),
      field("Domain", domain, "Optional now. Needs a DNS record pointing at this server."),
      h("h3", {}, "Your settings"),
      h("p", { class: "muted" }, "Only these are asked. The database, the secret key, the address and the upload folder are created for you."),
      inputs.map(({ f, el }) => field(f.label + (f.required ? "" : " (optional)"), el, f.help)), err, logBox),
    actions: (close) => {
      const go2 = h("button", { class: "btn primary", onclick: async () => {
        err.hidden = true; logBox.hidden = true;
        const values = {}; inputs.forEach(({ f, el }) => { if (el.value.trim()) values[f.key] = el.value.trim(); });
        go2.disabled = true; go2.textContent = "Starting…";
        try {
          const r = await runJob("api/deploy-presets/" + p.id, { name: name.value, domain: domain.value, values }, (j, s) => { go2.textContent = lastStep(j, s); showLog(logBox, j.log); });
          close(true); done();
          ui.modal({ title: p.label + " is running", body: h("div", {}, h("p", {}, r.after || ""), r.warning ? h("div", { class: "msg warn" }, r.warning) : null),
            actions: (c2) => [h("button", { class: "btn primary", onclick: () => { c2(null); if (r.id) go("/deploy/" + r.id); } }, "Open the app")] });
        } catch (x) {
          err.textContent = x.message; err.hidden = false;
          if (x.log) { logBox.textContent = x.log; logBox.hidden = false; }
          go2.disabled = false; go2.textContent = "Deploy";
        }
      } }, "Deploy");
      return [h("button", { class: "btn", onclick: () => close(null) }, "Cancel"), go2];
    },
  });
}

/* ---- new app ---- */
function newAppDialog(done) {
  let kind = "node";
  const f = {
    name: h("input", { type: "text", placeholder: "my-app", autocomplete: "off", spellcheck: "false" }),
    repo: h("input", { type: "text", placeholder: "https://github.com/you/project.git (optional)" }),
    branch: h("input", { type: "text", placeholder: "main (optional)" }),
    install: h("input", { type: "text", placeholder: "Default: npm install, or a venv + requirements.txt" }),
    start: h("input", { type: "text" }),
    image: h("input", { type: "text", placeholder: "nginx:alpine" }),
    cport: h("input", { type: "number", min: "1", max: "65535", placeholder: "80" }),
    data: h("input", { type: "text", placeholder: "/data (optional, kept in a Docker volume)" }),
    env: h("textarea", { rows: "4", placeholder: "NODE_ENV=production\nAPI_KEY=…", spellcheck: "false" }),
  };
  const field = (label, el, hint) => h("label", { class: "field" }, h("span", {}, label), el, hint ? h("small", { class: "muted" }, hint) : null);
  const codeBox = h("div"), dockerBox = h("div");
  const tabs = h("div", { class: "tabs" });
  const err = h("div", { class: "msg err", hidden: true });
  const logBox = h("pre", { class: "log", hidden: true });

  function draw() {
    tabs.replaceChildren(...["node", "python", "docker"].map((k) => h("button", { type: "button", class: kind === k ? "on" : "", onclick: () => { kind = k; draw(); } }, KIND_LABEL[k])));
    codeBox.hidden = kind === "docker"; dockerBox.hidden = kind !== "docker";
    f.start.placeholder = kind === "node" ? "npm start" : "gunicorn app:app -b 127.0.0.1:$PORT";
  }
  codeBox.append(field("Git repository", f.repo, "Leave empty to upload your files with the File manager later, then press Redeploy."), field("Branch", f.branch),
    field("Install command", f.install), field("Start command", f.start, "Your app must listen on the PORT environment variable."));
  dockerBox.append(field("Image", f.image), field("Container port", f.cport, "The port the app listens on inside the container."), field("Data folder", f.data));

  return ui.modal({
    title: "New app", wide: true,
    body: h("div", {}, tabs, field("Name", f.name, "Lowercase letters, digits and dashes."), codeBox, dockerBox,
      field("Environment variables", f.env, "One NAME=value per line."), err, logBox),
    actions: (close) => {
      draw();
      const go2 = h("button", { class: "btn primary", onclick: async () => {
        err.hidden = true; logBox.hidden = true;
        let env;
        try { env = parseEnv(f.env.value); } catch (x) { err.textContent = x.message; err.hidden = false; return; }
        const payload = { name: f.name.value, kind, env };
        if (kind === "docker") Object.assign(payload, { image: f.image.value, container_port: Number(f.cport.value) || 0, data_path: f.data.value });
        else Object.assign(payload, { repo: f.repo.value, branch: f.branch.value, install_cmd: f.install.value, start_cmd: f.start.value });
        go2.disabled = true; go2.textContent = "Deploying…";
        try {
          const r = await runJob("api/deploy", payload, (j, sec) => { go2.textContent = lastStep(j, sec); showLog(logBox, j.log); });
          ui.toast("App deployed"); close(true); done(); go("/deploy/" + r.app.id);
        }
        catch (x) {
          err.textContent = x.message; err.hidden = false;
          if (x.log) { logBox.textContent = x.log; logBox.hidden = false; }
          go2.disabled = false; go2.textContent = "Deploy";
        }
      } }, "Deploy");
      return [h("button", { class: "btn", onclick: () => close(null) }, "Cancel"), go2];
    },
  });
}

/* ---- detail ---- */
function deployDetailView(view, id) {
  const head = h("div"), tabsBar = h("div", { class: "tabs", role: "tablist" }), body = h("div");
  view.append(head, tabsBar, body);
  let app = null, tab = "overview", logTimer = null;
  state.onLeave = () => { if (logTimer) clearInterval(logTimer); };

  async function run(btn, working, fn, done) {
    if (btn) btn.disabled = true;
    ui.toast(working, "info");
    try { const r = await fn(); ui.toast(done); return r || true; }
    catch (x) { ui.toast(x.message, "err"); if (x.log) await ui.secret("Output", "The command output:", x.log); return null; }
    finally { if (btn) btn.disabled = false; }
  }

  function drawHead() {
    const act = (action, label, working, done, cls = "") => h("button", { class: "btn " + cls, onclick: async (e) => {
      if (await run(e.currentTarget, working, () => api.post(`api/deploy/${id}/${action}`), done)) await load(false);
    } }, label);
    head.replaceChildren(
      h("div", { class: "row" }, h("a", { class: "btn ghost sm", href: "#/deploy" }, "← App deploy")),
      ui.pageHead(app.name, `${KIND_LABEL[app.kind]}${app.domain ? ", " + app.domain : ""}`,
        statusChip(app.status),
        app.status.state === "running" ? act("restart", "Restart", "Restarting…", "Restarted") : act("start", "Start", "Starting…", "Started", "primary"),
        app.status.state === "running" ? act("stop", "Stop", "Stopping…", "Stopped") : null,
        act("redeploy", app.kind === "docker" ? "Pull and redeploy" : "Redeploy", "Redeploying…", "Redeployed")));
  }

  function drawTabs() {
    tabsBar.replaceChildren(...[["overview", "Overview"], ["logs", "Logs"], ["env", "Environment"], ["settings", "Settings"]].map(([k, l]) =>
      h("button", { class: tab === k ? "on" : "", role: "tab", "aria-selected": String(tab === k), onclick: () => { tab = k; drawTabs(); drawBody(); } }, l)));
  }

  function drawBody() {
    if (logTimer) { clearInterval(logTimer); logTimer = null; }
    if (!app) { body.replaceChildren(ui.skeleton(4)); return; }
    ({ overview: overviewTab, logs: logsTab, env: envTab, settings: settingsTab })[tab](body);
  }

  async function load(redraw = true) {
    try { app = await api.get("api/deploy/" + id); }
    catch (x) { body.replaceChildren(h("div", { class: "msg err" }, x.message)); return; }
    drawHead(); if (redraw) { drawTabs(); drawBody(); }
  }

  function overviewTab(el) {
    const dom = h("input", { type: "text", placeholder: "app.example.com", autocomplete: "off", spellcheck: "false" });
    const domainCard = app.domain
      ? h("div", { class: "card" }, h("h2", {}, "Domain"),
        h("p", {}, h("a", { href: (app.ssl ? "https://" : "http://") + app.domain, target: "_blank", rel: "noopener noreferrer" }, app.domain), app.ssl ? " (HTTPS)" : " (HTTP, add SSL on the Websites page)"),
        h("button", { class: "btn danger", onclick: async (e) => {
          if (!(await ui.confirm(`Remove ${app.domain} from this app? The app keeps running on its local port.`, { ok: "Remove domain" }))) return;
          if (await run(e.currentTarget, "Removing the domain…", () => api.del(`api/deploy/${id}/domain`), "Domain removed")) load();
        } }, "Remove domain"))
      : h("div", { class: "card" }, h("h2", {}, "Put it on a domain"),
        h("p", { class: "muted" }, "Nginx will send visitors of this domain to your app. Point the domain’s DNS at this server first."),
        h("div", { class: "searchbar" }, dom, h("button", { class: "btn primary", onclick: async (e) => {
          if (await run(e.currentTarget, "Setting up the domain…", () => api.post(`api/deploy/${id}/domain`, { domain: dom.value }), "Domain added")) load();
        } }, "Add domain")));
    const st = app.status;
    el.replaceChildren(h("div", { class: "split" },
      h("div", {}, h("div", { class: "card" }, h("h2", {}, "Status"),
        h("dl", { class: "kv" },
          h("dt", {}, "State"), h("dd", {}, st.state + (st.detail ? ` (${st.detail})` : "")),
          st.since ? [h("dt", {}, "Running since"), h("dd", {}, st.since)] : null,
          h("dt", {}, "Restarts"), h("dd", {}, String(st.restarts || 0)),
          h("dt", {}, "Local address"), h("dd", { class: "mono" }, "127.0.0.1:" + app.port))), domainCard),
      h("div", {}, h("div", { class: "card" }, h("h2", {}, "Details"),
        h("dl", { class: "kv" },
          h("dt", {}, "Type"), h("dd", {}, KIND_LABEL[app.kind]),
          app.kind === "docker" ? [h("dt", {}, "Image"), h("dd", { class: "mono" }, app.image), h("dt", {}, "Container port"), h("dd", {}, String(app.container_port)), app.data_path ? [h("dt", {}, "Data folder"), h("dd", { class: "mono" }, app.data_path)] : null]
            : [h("dt", {}, "Folder"), h("dd", { class: "mono" }, app.dir), app.repo ? [h("dt", {}, "Repository"), h("dd", { class: "mono" }, app.repo)] : null, h("dt", {}, "Start command"), h("dd", { class: "mono" }, app.start_cmd)]),
        app.kind !== "docker" && !app.repo ? h("p", { class: "muted" }, "No repository: upload your files to the folder above with the File manager, then press Redeploy.") : null))));
  }

  function logsTab(el) {
    const pre = h("pre", { class: "log" }, "Loading…");
    const lines = h("select", {}, [100, 200, 500, 1000].map((n) => h("option", { value: String(n), selected: n === 200 }, `Last ${n} lines`)));
    let live = true;
    const toggle = ui.switch(true, (v) => { live = v; });
    async function refresh() {
      try {
        const r = await api.get(`api/deploy/${id}/logs?lines=${lines.value}`);
        const atBottom = pre.scrollTop + pre.clientHeight >= pre.scrollHeight - 30;
        pre.textContent = r.logs.trim() || "No output yet.";
        if (atBottom) pre.scrollTop = pre.scrollHeight;
      } catch (x) { pre.textContent = x.message; }
    }
    lines.addEventListener("change", refresh);
    el.replaceChildren(h("div", { class: "card" }, h("div", { class: "card-head" }, h("h2", {}, "Logs"),
      h("div", { class: "row" }, lines, h("span", { class: "muted" }, "Live"), toggle, h("button", { class: "btn sm", onclick: refresh }, icon("refresh", "sm"), "Refresh"))), pre));
    refresh().then(() => { pre.scrollTop = pre.scrollHeight; });
    logTimer = setInterval(() => { if (live && !document.hidden) refresh(); }, 3000);
  }

  function envTab(el) {
    const ta = h("textarea", { rows: "12", spellcheck: "false" }, "Loading…");
    const save = h("button", { class: "btn primary", disabled: true }, "Save and restart");
    el.replaceChildren(h("div", { class: "card" }, h("h2", {}, "Environment variables"),
      h("p", { class: "muted" }, "One NAME=value per line. Saving restarts the app. PORT is set for you."), ta, h("div", { class: "row" }, save)));
    api.get(`api/deploy/${id}/env`).then((r) => { ta.value = envText(r.env); save.disabled = false; }).catch((x) => { ta.value = x.message; });
    save.addEventListener("click", async () => {
      let env;
      try { env = parseEnv(ta.value); } catch (x) { ui.toast(x.message, "err"); return; }
      if (await run(save, "Saving and restarting…", () => api.put("api/deploy/" + id, { env, env_set: true }), "Saved, app restarted")) load(false);
    });
  }

  function settingsTab(el) {
    const form = h("div", { class: "card" }, h("h2", {}, "Settings"));
    const save = h("button", { class: "btn primary" }, "Save and restart");
    let collect;
    if (app.kind === "docker") {
      const img = h("input", { type: "text", value: app.image }), cp = h("input", { type: "number", value: String(app.container_port) });
      form.append(h("label", { class: "field" }, h("span", {}, "Image"), img), h("label", { class: "field" }, h("span", {}, "Container port"), cp));
      collect = () => ({ image: img.value, container_port: Number(cp.value) });
    } else {
      const sc = h("input", { type: "text", value: app.start_cmd || "" }), ic = h("input", { type: "text", value: app.install_cmd || "", placeholder: "Default" });
      form.append(h("label", { class: "field" }, h("span", {}, "Start command"), sc), h("label", { class: "field" }, h("span", {}, "Install command"), ic));
      collect = () => ({ start_cmd: sc.value, install_cmd: ic.value });
    }
    form.append(h("div", { class: "row" }, save));
    save.addEventListener("click", async () => {
      if (await run(save, "Saving and restarting…", () => api.put("api/deploy/" + id, collect()), "Saved, app restarted")) load(false);
    });
    const danger = h("div", { class: "card" }, h("h2", {}, "Delete app"),
      h("p", { class: "muted" }, app.kind === "docker" ? "Removes the container, its data volume and its domain." : "Stops the service and removes it and its domain. You can also delete the code folder."),
      h("div", { class: "row" }, h("button", { class: "btn danger", onclick: async (e) => {
        if (!(await ui.confirm(`Delete “${app.name}”? This cannot be undone.`, { ok: "Delete app" }))) return;
        const files = app.kind !== "docker" && (await ui.confirm(`Also delete the code folder ${app.dir}?`, { ok: "Delete files too", danger: true }));
        if (await run(e.currentTarget, "Deleting…", () => api.del(`api/deploy/${id}${files ? "?files=1" : ""}`), "App deleted")) go("/deploy");
      } }, "Delete app")));
    el.replaceChildren(form, danger);
  }

  body.replaceChildren(ui.skeleton(4));
  load();
  state.timer = setInterval(() => { if (app) api.get("api/deploy/" + id).then((a) => { app = a; drawHead(); }).catch(() => {}); }, 8000);
}

function deployView(view, id) { return id ? deployDetailView(view, id) : deployListView(view); }
