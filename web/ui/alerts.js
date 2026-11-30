"use strict";
/* Alerts: Telegram and email notices when the server needs attention. */

function alertsView(view) {
  const body = h("div");
  view.append(ui.pageHead("Alerts", "Get a message on Telegram or by email when something needs attention, and again when it is fixed."), body);

  const field = (label, el, hint) => h("label", { class: "field" }, h("span", {}, label), el, hint ? h("small", { class: "muted" }, hint) : null);
  const num = (v, min, max) => h("input", { type: "number", min: String(min), max: String(max), value: String(v ?? 0) });
  const txt = (v, ph, type) => h("input", { type: type || "text", value: v || "", placeholder: ph || "", autocomplete: "off", spellcheck: "false" });

  async function load() {
    let a;
    try { a = await api.get("api/alerts"); } catch (x) { body.replaceChildren(h("div", { class: "msg err" }, x.message)); return; }
    const notice = h("div");
    const say = (m, ok) => notice.replaceChildren(m ? h("div", { class: "msg " + (ok ? "ok" : "err") }, m) : "");

    const f = {
      tgToken: txt("", a.telegram_token_set ? "Saved. Type a new one to replace it." : "123456789:AAH…", "password"),
      tgChat: txt(a.telegram_chat_id, "123456789"),
      host: txt(a.smtp_host, "smtp.example.com"),
      port: num(a.smtp_port, 1, 65535),
      sec: h("select", {}, [["starttls", "STARTTLS (port 587)"], ["ssl", "SSL/TLS (port 465)"], ["none", "None (port 25, not safe over the internet)"]]
        .map(([v, t]) => h("option", { value: v }, t))),
      user: txt(a.smtp_user, "login name"),
      pass: txt("", a.smtp_pass_set ? "Saved. Type a new one to replace it." : "password", "password"),
      from: txt(a.email_from, "panel@example.com"),
      to: txt(a.email_to, "you@example.com"),
      cpu: num(a.cpu_percent, 0, 100), mem: num(a.mem_percent, 0, 100), disk: num(a.disk_percent, 0, 100),
      ssl: num(a.ssl_days, 0, 90), repeat: num(a.repeat_hours, 1, 168),
    };
    f.sec.value = a.smtp_security;
    let appDown = a.app_down, backupFail = a.backup_fail;

    const payload = () => ({
      telegram_token: f.tgToken.value, telegram_chat_id: f.tgChat.value,
      smtp_host: f.host.value, smtp_port: Number(f.port.value) || 0, smtp_security: f.sec.value, smtp_user: f.user.value, smtp_pass: f.pass.value,
      email_from: f.from.value, email_to: f.to.value,
      cpu_percent: Number(f.cpu.value) || 0, mem_percent: Number(f.mem.value) || 0, disk_percent: Number(f.disk.value) || 0,
      ssl_days: Number(f.ssl.value) || 0, app_down: appDown, backup_fail: backupFail, repeat_hours: Number(f.repeat.value) || 6,
    });
    async function save(extra) {
      const r = await api.call("PUT", "api/alerts", { ...payload(), ...(extra || {}) });
      return r;
    }
    const saveBtn = h("button", { class: "btn primary", onclick: async () => {
      saveBtn.disabled = true;
      try { await save(); say("Saved.", true); load(); } catch (x) { say(x.message); } finally { saveBtn.disabled = false; }
    } }, "Save changes");
    const testBtn = (channel, ready) => h("button", { class: "btn sm", onclick: async (e) => {
      const b = e.currentTarget; b.disabled = true; b.textContent = "Sending…";
      try { await save(); await api.post("api/alerts/test/" + channel); say("Test message sent. Check your " + (channel === "telegram" ? "Telegram" : "inbox") + ".", true); }
      catch (x) { say(x.message); } finally { b.disabled = false; b.textContent = "Send a test message"; }
    } }, "Send a test message");
    const row = (title, sub, ctl) => h("div", { class: "pitem" }, h("div", { class: "what" }, h("b", {}, title), h("span", {}, sub)), ctl);

    body.replaceChildren(...[
      notice,
      a.last_error ? h("div", { class: "msg err" }, "The last alert could not be delivered: " + a.last_error) : null,
      h("div", { class: "card" },
        h("div", { class: "card-head" }, h("h2", {}, "Telegram"), a.telegram_ready ? h("span", { class: "chip ok" }, "Ready") : h("span", { class: "chip" }, "Not set up")),
        h("p", { class: "muted" }, "Create a bot with @BotFather and copy its token. Send your bot any message, then open https://api.telegram.org/bot<token>/getUpdates to find your chat ID."),
        h("div", { class: "grid2" }, field("Bot token", f.tgToken), field("Chat ID", f.tgChat)),
        h("div", { class: "row" }, testBtn("telegram"),
          ...(a.telegram_token_set ? [h("button", { class: "btn sm", onclick: async () => { try { await save({ clear_telegram: true }); load(); } catch (x) { say(x.message); } } }, "Remove Telegram")] : []))),
      h("div", { class: "card" },
        h("div", { class: "card-head" }, h("h2", {}, "Email"), a.email_ready ? h("span", { class: "chip ok" }, "Ready") : h("span", { class: "chip" }, "Not set up")),
        h("p", { class: "muted" }, "Any SMTP account works (your hosting mail, Gmail with an app password, Brevo, Mailgun…)."),
        h("div", { class: "grid2" }, field("Mail server", f.host), field("Port", f.port),
          field("Security", f.sec), field("Login", f.user), field("Password", f.pass),
          field("From address", f.from, "Leave empty to use the login."), field("Send alerts to", f.to)),
        h("div", { class: "row" }, testBtn("email"))),
      h("div", { class: "card flush" },
        h("div", { class: "card-head" }, h("h2", {}, "What to watch")),
        h("div", { class: "pitem" }, h("div", { class: "what" }, h("b", {}, "CPU"), h("span", {}, "Alert when use stays at or above this for 5 minutes. 0 turns it off.")), h("div", { class: "row" }, f.cpu, "%")),
        h("div", { class: "pitem" }, h("div", { class: "what" }, h("b", {}, "Memory"), h("span", {}, "Same, for memory in use. 0 turns it off.")), h("div", { class: "row" }, f.mem, "%")),
        h("div", { class: "pitem" }, h("div", { class: "what" }, h("b", {}, "Disk"), h("span", {}, "Alert when the main disk is this full. 0 turns it off.")), h("div", { class: "row" }, f.disk, "%")),
        h("div", { class: "pitem" }, h("div", { class: "what" }, h("b", {}, "SSL certificates"), h("span", {}, "Alert this many days before a certificate expires. 0 turns it off.")), h("div", { class: "row" }, f.ssl, "days")),
        row("Apps that keep failing", "Tell me when a deployed app crashes or is not running.", ui.switch(appDown, (v) => { appDown = v; })),
        row("Backup failures", "Tell me when the nightly backup reports a problem.", ui.switch(backupFail, (v) => { backupFail = v; })),
        h("div", { class: "pitem" }, h("div", { class: "what" }, h("b", {}, "Reminders"), h("span", {}, "If a problem is still there, remind me every this many hours.")), h("div", { class: "row" }, f.repeat, "hours"))),
      h("div", { class: "row" }, saveBtn)].filter(Boolean));
  }
  body.append(ui.skeleton(3));
  load();
}
