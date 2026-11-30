"use strict";
/* Activity: every install and deploy, with its live log. */

const JOB_CHIP = { running: ["warn", "Running"], done: ["ok", "Done"], failed: ["bad", "Failed"] };

function jobChip(j) {
  const [cls, text] = JOB_CHIP[j.state] || ["", j.state];
  return h("span", { class: "chip " + cls }, text);
}
function jobTime(j) {
  const end = j.ended && !j.ended.startsWith("0001") ? new Date(j.ended) : new Date();
  const sec = Math.max(0, Math.round((end - new Date(j.started)) / 1000));
  return mmss(sec);
}

function activityView(view, id) {
  if (id) return activityDetail(view, id);
  const body = h("div");
  view.append(ui.pageHead("Activity", "Installs and deploys, with a live log of every download and command."), body);
  async function load() {
    let d;
    try { d = await api.get("api/jobs"); } catch (x) { body.replaceChildren(h("div", { class: "msg err" }, x.message)); return; }
    body.replaceChildren(d.jobs.length
      ? h("div", { class: "card flush" }, d.jobs.map((j) => h("div", { class: "pitem" },
        h("div", { class: "what" }, h("b", {}, j.title),
          h("span", {}, `${new Date(j.started).toLocaleTimeString()}, ${jobTime(j)}${j.steps && j.steps.length ? ", " + j.steps[j.steps.length - 1] : ""}`)),
        jobChip(j), h("button", { class: "btn sm", onclick: () => go("/activity/" + j.id) }, j.state === "running" ? "Watch live" : "View log"))))
      : h("div", { class: "card" }, ui.empty("clock", "Nothing has run yet", "When you install Node.js, MySQL, PHP, WordPress or deploy an app, you can follow it here in real time.")));
  }
  body.append(ui.skeleton(3));
  load();
  state.timer = setInterval(load, 3000);
}

function activityDetail(view, id) {
  const head = h("div"), steps = h("div", { class: "muted" }), pre = h("pre", { class: "log live" });
  view.append(h("p", {}, h("a", { href: "#/activity" }, "← All activity")), head, h("div", { class: "card" }, steps, pre));
  async function tick() {
    let j;
    try { j = await api.get("api/jobs/" + id); }
    catch (x) { head.replaceChildren(h("div", { class: "msg err" }, x.status === 404 ? "This job is gone (the panel restarted or it is older than an hour)." : x.message)); return; }
    head.replaceChildren(...[ui.pageHead(j.title, `Started ${new Date(j.started).toLocaleTimeString()}, ${jobTime(j)}`, jobChip(j)),
      j.error ? h("div", { class: "msg err" }, j.error) : null,
      j.state === "failed" ? h("div", { class: "row" }, h("button", { class: "btn", onclick: () => { state.askJob = j.id; go("/assistant"); } }, icon("wrench", "sm"), "Ask the assistant why")) : null].filter(Boolean));
    steps.replaceChildren(...(j.steps || []).map((s, i) => h("div", {}, (i === j.steps.length - 1 && j.state === "running" ? "▶ " : "✓ ") + s)));
    showLog(pre, j.log || "Waiting for output…");
    if (j.state === "running") state.timer = setTimeout(tick, 1000);
  }
  tick();
  state.timer = setTimeout(tick, 1000);
}

/* A live-log dialog for one job, started by startFn (which returns runJob's promise). */
function watchModal(title, run, onDone) {
  const pre = h("pre", { class: "log live" }), status = h("p", { class: "muted" }, "Starting…");
  let close2;
  ui.modal({ title, wide: true, body: h("div", {}, status, pre),
    actions: (close) => { close2 = close; return [h("button", { class: "btn", onclick: () => close(null) }, "Hide (keeps running, see Activity)")]; } });
  run((j, s) => { status.textContent = lastStep(j, s); showLog(pre, j.log); })
    .then((r) => { ui.toast(title + " finished"); if (close2) close2(true); if (onDone) onDone(r); })
    .catch((x) => { status.textContent = x.message; status.className = "msg err"; if (x.log) showLog(pre, x.log); });
}
