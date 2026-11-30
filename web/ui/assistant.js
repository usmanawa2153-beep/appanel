"use strict";
/* Assistant: ask an AI about errors, logs and server setup. */

const AI_PROVIDERS = {
  anthropic: { label: "Anthropic (Claude)", model: "claude-sonnet-5-5", needsKey: true },
  openai: { label: "OpenAI", model: "gpt-4o-mini", needsKey: true },
  custom: { label: "Custom (OpenAI-compatible)", model: "", needsKey: false },
};

/* Plain text with fenced ``` blocks turned into code boxes. */
function renderReply(text) {
  const out = [];
  text.split(/```[a-zA-Z0-9]*\n?/).forEach((part, i) => {
    if (!part.trim()) return;
    if (i % 2 === 1) {
      const pre = h("pre", { class: "log" }, part.replace(/\n$/, ""));
      out.push(h("div", { class: "codebox" }, pre,
        h("button", { class: "btn sm", onclick: async (e) => { try { await navigator.clipboard.writeText(pre.textContent); e.currentTarget.textContent = "Copied"; } catch { ui.toast("Copy failed", "err"); } } }, "Copy")));
    } else out.push(h("p", { class: "ai-text" }, part.trim()));
  });
  return out;
}

function assistantView(view) {
  const body = h("div");
  view.append(ui.pageHead("Assistant", "Ask about an error, a log or a setting. It sees only what you attach, with passwords and tokens hidden."), body);
  const askJob = state.askJob; state.askJob = null;
  const history = [];

  const field = (label, el, hint) => h("label", { class: "field" }, h("span", {}, label), el, hint ? h("small", { class: "muted" }, hint) : null);

  async function load() {
    let cfg, apps = [], jobs = [];
    try { cfg = await api.get("api/ai"); } catch (x) { body.replaceChildren(h("div", { class: "msg err" }, x.message)); return; }
    try { apps = (await api.get("api/deploy")).apps; } catch { /* optional */ }
    try { jobs = (await api.get("api/jobs")).jobs; } catch { /* optional */ }

    /* ---- provider ---- */
    const notice = h("div");
    const say = (m, ok) => notice.replaceChildren(...(m ? [h("div", { class: "msg " + (ok ? "ok" : "err") }, m)] : []));
    const prov = h("select", {}, Object.entries(AI_PROVIDERS).map(([v, p]) => h("option", { value: v }, p.label)));
    prov.value = cfg.provider || "anthropic";
    const model = h("input", { type: "text", value: cfg.model || AI_PROVIDERS[prov.value].model, autocomplete: "off", spellcheck: "false" });
    const baseUrl = h("input", { type: "text", value: cfg.base_url || "", placeholder: "http://127.0.0.1:11434/v1", autocomplete: "off", spellcheck: "false" });
    const key = h("input", { type: "password", autocomplete: "off", placeholder: cfg.key_set ? "Saved. Type a new one to replace it." : "API key" });
    const baseField = field("Address", baseUrl, "Any server with an OpenAI-style /chat/completions: OpenRouter, Ollama, LM Studio, vLLM, a company gateway.");
    const keyField = field("API key", key);
    const sync = () => { baseField.hidden = prov.value !== "custom"; keyField.querySelector("small")?.remove(); keyField.append(h("small", { class: "muted" }, prov.value === "custom" ? "Optional for a local model." : "Stored on this server and never shown again.")); };
    prov.addEventListener("change", () => { if (!model.value || Object.values(AI_PROVIDERS).some((p) => p.model === model.value)) model.value = AI_PROVIDERS[prov.value].model; sync(); });
    sync();
    const save = async () => { await api.call("PUT", "api/ai", { provider: prov.value, model: model.value, base_url: baseUrl.value, api_key: key.value }); };
    const saveBtn = h("button", { class: "btn primary", onclick: async () => {
      saveBtn.disabled = true;
      try { await save(); say("Saved.", true); load(); } catch (x) { say(x.message); } finally { saveBtn.disabled = false; }
    } }, "Save");
    const testBtn = h("button", { class: "btn", onclick: async () => {
      testBtn.disabled = true; testBtn.textContent = "Testing…";
      try { await save(); const r = await api.post("api/ai/test"); say("The model answered: " + r.reply, true); }
      catch (x) { say(x.message); } finally { testBtn.disabled = false; testBtn.textContent = "Save and test"; }
    } }, "Save and test");
    const provCard = h("div", { class: "card", hidden: cfg.ready },
      h("div", { class: "card-head" }, h("h2", {}, "AI provider")),
      h("p", { class: "muted" }, "Pick where the answers come from. What you ask, and the logs you attach (passwords and tokens are hidden first), are sent to that provider."),
      h("div", { class: "grid2" }, field("Provider", prov), field("Model", model, "The exact model name your provider uses.")),
      baseField, keyField, notice,
      h("div", { class: "row" }, saveBtn, testBtn,
        cfg.key_set || cfg.ready ? h("button", { class: "btn sm danger", onclick: async () => {
          if (!(await ui.confirm("Remove the AI provider and its key?", { ok: "Remove", danger: true }))) return;
          try { await api.call("PUT", "api/ai", { clear: true }); load(); } catch (x) { say(x.message); }
        } }, "Remove") : ""));

    /* ---- chat ---- */
    const list = h("div", { class: "ai-list" });
    const ctxType = h("select", {}, h("option", { value: "" }, "No attachment"), h("option", { value: "system" }, "Server status"),
      h("option", { value: "app" }, "An app's logs"), h("option", { value: "job" }, "An install or deploy from Activity"));
    const appSel = h("select", {}, apps.map((a) => h("option", { value: a.id }, a.name)));
    const jobSel = h("select", {}, jobs.map((j) => h("option", { value: j.id }, `${j.title} (${j.state})`)));
    const syncCtx = () => { appSel.hidden = ctxType.value !== "app" || !apps.length; jobSel.hidden = ctxType.value !== "job" || !jobs.length; };
    ctxType.addEventListener("change", syncCtx);
    if (askJob && jobs.some((j) => j.id === askJob)) { ctxType.value = "job"; jobSel.value = askJob; }
    syncCtx();
    const input = h("textarea", { rows: "3", placeholder: "What do you want to know? For example: why does my app crash on start?" });
    if (askJob) input.value = "Why did this fail, and how do I fix it?";
    const ask = h("button", { class: "btn primary" }, "Ask");
    const bubble = (role, content) => h("div", { class: "ai-msg " + role }, h("b", {}, role === "user" ? "You" : "Assistant"), ...(role === "user" ? [h("p", { class: "ai-text" }, content)] : renderReply(content)));
    async function send() {
      const q = input.value.trim();
      if (!q) return;
      const type = ctxType.value;
      const id = type === "app" ? appSel.value : type === "job" ? jobSel.value : "";
      if ((type === "app" || type === "job") && !id) { ui.toast("Nothing to attach there yet", "err"); return; }
      history.push({ role: "user", content: q });
      list.append(bubble("user", q)); input.value = ""; ask.disabled = true; ask.textContent = "Thinking…";
      const wait = h("div", { class: "muted" }, "Thinking…"); list.append(wait);
      try {
        const r = await api.post("api/ai/chat", { messages: history.slice(-19), context: { type, id } });
        history.push({ role: "assistant", content: r.reply });
        wait.replaceWith(bubble("assistant", r.reply));
      } catch (x) {
        history.pop();
        wait.replaceWith(h("div", { class: "msg err" }, x.message));
        input.value = q;
      } finally { ask.disabled = false; ask.textContent = "Ask"; }
    }
    ask.addEventListener("click", send);
    input.addEventListener("keydown", (e) => { if (e.key === "Enter" && (e.ctrlKey || e.metaKey)) { e.preventDefault(); send(); } });
    const chatCard = h("div", { class: "card", hidden: !cfg.ready },
      h("div", { class: "card-head" }, h("h2", {}, "Ask"),
        h("button", { class: "btn sm", onclick: () => { provCard.hidden = !provCard.hidden; } }, "Provider: " + (AI_PROVIDERS[cfg.provider] || {}).label + ", " + cfg.model)),
      list,
      h("div", { class: "row" }, h("span", { class: "muted" }, "Attach"), ctxType, appSel, jobSel),
      input, h("div", { class: "row" }, ask, h("button", { class: "btn", onclick: () => { history.length = 0; list.replaceChildren(); } }, "Clear"), h("small", { class: "muted" }, "Ctrl+Enter to send")));
    body.replaceChildren(chatCard, provCard);
    if (askJob && cfg.ready) input.focus();
  }
  body.append(ui.skeleton(3));
  load();
}
