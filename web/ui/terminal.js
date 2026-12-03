"use strict";
/* A small terminal emulator for the web terminal.
   Covers a shell session (colours, cursor movement, readline redraws) and
   full-screen programs (vim, nano, htop, less, top): alternate screen,
   scroll regions, application cursor keys, bracketed paste, line drawing,
   cursor and device queries. No mouse, no wide (CJK) characters.
   All output is written with textContent, never innerHTML. */

const LINE_DRAW = { q: "─", x: "│", l: "┌", k: "┐", m: "└", j: "┘", t: "├", u: "┤", v: "┴", w: "┬", n: "┼", a: "▒", "`": "◆", o: "⎺", s: "⎽", f: "°", g: "±", h: "▒", y: "≤", z: "≥", "~": "·" };

const ANSI16 = ["#2b303b", "#e06c75", "#98c379", "#e5c07b", "#61afef", "#c678dd", "#56b6c2", "#abb2bf",
  "#5c6370", "#ff7b86", "#b5e890", "#f5d78e", "#7cc4ff", "#d98cf0", "#6fd2de", "#ffffff"];

function color256(n) {
  if (n < 16) return ANSI16[n];
  if (n < 232) {
    n -= 16;
    const f = (v) => (v ? 55 + v * 40 : 0);
    return `rgb(${f(Math.floor(n / 36))},${f(Math.floor(n / 6) % 6)},${f(n % 6)})`;
  }
  const v = 8 + (n - 232) * 10;
  return `rgb(${v},${v},${v})`;
}

const MAX_LINES = 2000;
const LINE_HEIGHT = 18;

class WebTerminal {
  constructor(host, send) {
    this.host = host;
    this.send = send;
    this.onResize = null;
    this.cols = 80;
    this.rows = 24;
    this.lines = [this.blank()];
    this.els = [];
    this.r = 0;
    this.c = 0;
    this.pen = { fg: null, bg: null, bold: false, dim: false, italic: false, ul: false, inv: false };
    this.styles = new Map([["", this.pen]]);
    this.penKey = "";
    this.dec = new TextDecoder("utf-8");
    this.state = 0; // 0 text, 1 ESC, 2 CSI, 3 OSC, 4 OSC+ESC, 5 skip-one
    this.csi = "";
    this.alt = false;       // alternate screen active
    this.saved = null;      // the normal screen while the alternate one is shown
    this.curSaved = null;   // ESC 7
    this.region = null;     // [top, bottom] scroll region, alternate screen only
    this.appCursor = false; // DECCKM: arrows send ESC O x
    this.bracketed = false; // bracketed paste
    this.curHidden = false;
    this.lineDraw = false;  // ESC ( 0
    this.dirty = new Set();
    this.full = true;
    this.raf = 0;
    this.lastCur = -1;
    this.scroller = host;
    this.probe = null;
    this.bindInput();
  }

  blank() { return { ch: [], st: [] }; }

  /* ---------- sizing ---------- */
  fit() {
    if (!this.probe) {
      this.probe = document.createElement("span");
      this.probe.className = "term-probe";
      this.probe.textContent = "XXXXXXXXXX";
      this.host.append(this.probe);
    }
    const w = this.probe.getBoundingClientRect().width / 10 || 8;
    const cs = getComputedStyle(this.host);
    const innerW = this.host.clientWidth - parseFloat(cs.paddingLeft) - parseFloat(cs.paddingRight);
    const innerH = this.host.clientHeight - parseFloat(cs.paddingTop) - parseFloat(cs.paddingBottom);
    const cols = Math.max(20, Math.floor(innerW / w) - 1);
    const rows = Math.max(5, Math.floor(innerH / LINE_HEIGHT));
    if (cols !== this.cols || rows !== this.rows) {
      this.cols = cols; this.rows = rows;
      if (this.alt) this.fitAlt();
      if (this.onResize) this.onResize(cols, rows);
    }
  }

  /* ---------- input ---------- */
  bindInput() {
    const h = this.host;
    h.addEventListener("keydown", (e) => {
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "c" && String(getSelection()).length) return; // copy
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "v") return; // paste event handles it
      const s = keyToString(e, this.appCursor);
      if (s == null) return;
      e.preventDefault();
      this.type(s);
    });
    h.addEventListener("paste", (e) => {
      e.preventDefault();
      const t = (e.clipboardData && e.clipboardData.getData("text")) || "";
      if (t) this.type(t.replace(/\r?\n/g, "\r"));
    });
    h.addEventListener("click", () => { if (!String(getSelection()).length) h.focus(); });
  }

  type(s) { this.send(new TextEncoder().encode(s)); }

  /* ---------- output ---------- */
  write(bytes) {
    const text = this.dec.decode(bytes, { stream: true });
    for (const ch of text) this.put(ch);
    this.schedule();
  }

  notice(text) { this.write(new TextEncoder().encode("\r\n" + text + "\r\n")); }

  put(ch) {
    const code = ch.codePointAt(0);
    switch (this.state) {
      case 0:
        if (code === 0x1b) this.state = 1;
        else if (code === 0x0a || code === 0x0b || code === 0x0c) this.lineFeed();
        else if (code === 0x0d) this.c = 0;
        else if (code === 0x08) this.c = Math.max(0, this.c - 1);
        else if (code === 0x09) this.c = Math.min(this.cols - 1, (this.c + 8) & ~7);
        else if (code >= 0x20 && code !== 0x7f) this.putChar(ch);
        return;
      case 1:
        if (ch === "[") { this.state = 2; this.csi = ""; }
        else if (ch === "]") this.state = 3;
        else if (ch === "(") this.state = 6;
        else if (ch === ")" || ch === "#") this.state = 5;
        else {
          this.state = 0;
          if (ch === "7") this.curSaved = [this.r - this.top(), this.c];
          else if (ch === "8" && this.curSaved) this.moveTo(this.curSaved[0], this.curSaved[1]);
          else if (ch === "D") this.index();
          else if (ch === "M") this.reverseIndex();
          else if (ch === "E") { this.c = 0; this.index(); }
        }
        return;
      case 2:
        if (code >= 0x40 && code <= 0x7e) { this.state = 0; this.runCSI(ch, this.csi); }
        else if (this.csi.length < 64) this.csi += ch;
        return;
      case 3:
        if (code === 0x07) this.state = 0;
        else if (code === 0x1b) this.state = 4;
        return;
      case 4:
        this.state = 0; // ESC \ terminates the OSC string
        return;
      case 6: // ESC ( x : choose the G0 character set
        this.lineDraw = ch === "0";
        this.state = 0;
        return;
      default:
        this.state = 0;
    }
  }

  /* ---------- screen model ---------- */
  blankRows(n) { return Array.from({ length: n }, () => this.blank()); }

  enterAlt() {
    if (this.alt) return;
    this.saved = { lines: this.lines, r: this.r, c: this.c, cur: this.curSaved };
    this.alt = true;
    this.lines = this.blankRows(this.rows);
    this.r = 0; this.c = 0; this.region = null; this.full = true;
    this.scroller.scrollTop = 0;
  }

  leaveAlt() {
    if (!this.alt) return;
    this.alt = false;
    this.lines = this.saved.lines; this.r = this.saved.r; this.c = this.saved.c; this.curSaved = this.saved.cur;
    this.saved = null; this.region = null; this.full = true; this.curHidden = false;
  }

  fitAlt() {
    while (this.lines.length < this.rows) this.lines.push(this.blank());
    this.lines.length = this.rows;
    this.r = Math.min(this.r, this.rows - 1);
    this.region = null; this.full = true;
  }

  regionBounds() { return this.alt && this.region ? this.region : [0, this.rows - 1]; }

  // Absolute row index of screen row y (0 based).
  moveTo(y, x) {
    this.dirty.add(this.r);
    this.r = this.top() + Math.max(0, Math.min(this.alt ? this.rows - 1 : 1e9, y));
    this.ensureRow(this.r);
    this.c = Math.max(0, Math.min(this.cols - 1, x));
    this.dirty.add(this.r);
  }

  scrollUp(n, from, to) { // lines move up inside [from, to]
    for (let i = 0; i < n; i++) { this.lines.splice(from, 1); this.lines.splice(to, 0, this.blank()); }
    for (let i = from; i <= to; i++) this.dirty.add(i);
  }

  scrollDown(n, from, to) {
    for (let i = 0; i < n; i++) { this.lines.splice(to, 1); this.lines.splice(from, 0, this.blank()); }
    for (let i = from; i <= to; i++) this.dirty.add(i);
  }

  index() { this.lineFeed(); }

  reverseIndex() {
    const [top] = this.regionBounds();
    if (this.alt && this.r === top) this.scrollDown(1, top, this.regionBounds()[1]);
    else if (this.r > this.top()) { this.dirty.add(this.r); this.r--; this.dirty.add(this.r); }
  }

  ensureRow(r) { while (this.lines.length <= r) this.lines.push(this.blank()); }

  lineFeed() {
    if (this.alt) {
      const [top, bottom] = this.regionBounds();
      if (this.r === bottom) { this.scrollUp(1, top, bottom); return; }
      this.dirty.add(this.r);
      if (this.r < this.rows - 1) this.r++;
      this.dirty.add(this.r);
      return;
    }
    this.dirty.add(this.r);
    this.r++;
    this.ensureRow(this.r);
    if (this.lines.length > MAX_LINES) {
      this.lines.shift();
      this.r--;
      this.full = true;
    }
  }

  putChar(ch) {
    if (this.c >= this.cols) { this.c = 0; this.lineFeed(); }
    this.ensureRow(this.r);
    const ln = this.lines[this.r];
    while (ln.ch.length < this.c) { ln.ch.push(" "); ln.st.push(""); }
    ln.ch[this.c] = this.lineDraw && LINE_DRAW[ch] ? LINE_DRAW[ch] : ch;
    ln.st[this.c] = this.penKey;
    this.c++;
    this.dirty.add(this.r);
  }

  top() { return this.alt ? 0 : Math.max(0, this.lines.length - this.rows); }

  runCSI(final, raw) {
    if (raw[0] === "?" && (final === "h" || final === "l")) { this.setModes(raw.slice(1), final === "h"); return; }
    if (raw[0] === ">" && final === "c") { this.type("\x1b[>0;0;0c"); return; }
    if (raw[0] === "?" || raw[0] === ">" || raw[0] === "=") return;
    const p = raw === "" ? [] : raw.split(";").map((x) => (x === "" ? 0 : parseInt(x, 10) || 0));
    const n = Math.max(1, p[0] || 1);
    this.ensureRow(this.r);
    const ln = this.lines[this.r];
    switch (final) {
      case "m": this.sgr(p.length ? p : [0]); break;
      case "A": this.dirty.add(this.r); this.r = Math.max(0, this.r - n); this.dirty.add(this.r); break;
      case "B": this.dirty.add(this.r); this.r += n; if (this.alt) this.r = Math.min(this.r, this.rows - 1); this.ensureRow(this.r); this.dirty.add(this.r); break;
      case "C": this.c = Math.min(this.cols - 1, this.c + n); this.dirty.add(this.r); break;
      case "D": this.c = Math.max(0, this.c - n); this.dirty.add(this.r); break;
      case "G": this.c = Math.min(this.cols - 1, n - 1); this.dirty.add(this.r); break;
      case "d": this.moveTo(n - 1, this.c); break;
      case "H": case "f": this.moveTo(Math.max(1, p[0] || 1) - 1, Math.max(1, p[1] || 1) - 1); break;
      case "K": {
        const mode = p[0] || 0;
        if (mode === 0) { ln.ch.length = Math.min(ln.ch.length, this.c); ln.st.length = ln.ch.length; }
        else if (mode === 1) { for (let i = 0; i <= this.c && i < ln.ch.length; i++) { ln.ch[i] = " "; ln.st[i] = ""; } }
        else { ln.ch = []; ln.st = []; }
        this.dirty.add(this.r);
        break;
      }
      case "J": {
        const mode = p[0] || 0;
        if (this.alt) {
          if (mode === 2 || mode === 3) this.lines = this.blankRows(this.rows);
          else if (mode === 0) {
            ln.ch.length = Math.min(ln.ch.length, this.c); ln.st.length = ln.ch.length;
            for (let i = this.r + 1; i < this.rows; i++) this.lines[i] = this.blank();
          } else {
            for (let i = 0; i < this.r; i++) this.lines[i] = this.blank();
            for (let i = 0; i <= this.c && i < ln.ch.length; i++) { ln.ch[i] = " "; ln.st[i] = ""; }
          }
          this.full = true;
        } else if (mode === 2 || mode === 3) {
          this.lines = [this.blank()]; this.r = 0; this.full = true;
        } else if (mode === 0) {
          ln.ch.length = Math.min(ln.ch.length, this.c); ln.st.length = ln.ch.length;
          this.lines.length = this.r + 1; this.full = true;
        } else {
          for (let i = 0; i < this.r; i++) this.lines[i] = this.blank();
          for (let i = 0; i <= this.c && i < ln.ch.length; i++) { ln.ch[i] = " "; ln.st[i] = ""; }
          this.full = true;
        }
        break;
      }
      case "n":
        if (p[0] === 6) this.type(`\x1b[${this.r - this.top() + 1};${this.c + 1}R`);
        else if (p[0] === 5) this.type("\x1b[0n");
        break;
      case "c": if (!p[0]) this.type("\x1b[?1;2c"); break;
      case "E": this.moveTo(this.r - this.top() + n, 0); break;
      case "F": this.moveTo(this.r - this.top() - n, 0); break;
      case "s": this.curSaved = [this.r - this.top(), this.c]; break;
      case "u": if (this.curSaved) this.moveTo(this.curSaved[0], this.curSaved[1]); break;
      case "r": // scroll region
        if (this.alt) {
          const t = Math.max(1, p[0] || 1) - 1, b = Math.min(this.rows, p[1] || this.rows) - 1;
          this.region = t < b ? [t, b] : null;
          this.moveTo(0, 0);
        }
        break;
      case "S": { const [a, b] = this.regionBounds(); if (this.alt) this.scrollUp(n, a, b); break; }
      case "T": { const [a, b] = this.regionBounds(); if (this.alt) this.scrollDown(n, a, b); break; }
      case "L": { // insert lines at the cursor
        const [, b] = this.regionBounds();
        if (this.alt && this.r <= b) this.scrollDown(Math.min(n, b - this.r + 1), this.r, b);
        break;
      }
      case "M": { // delete lines at the cursor
        const [, b] = this.regionBounds();
        if (this.alt && this.r <= b) this.scrollUp(Math.min(n, b - this.r + 1), this.r, b);
        break;
      }
      case "P": ln.ch.splice(this.c, n); ln.st.splice(this.c, n); this.dirty.add(this.r); break;
      case "@": {
        while (ln.ch.length < this.c) { ln.ch.push(" "); ln.st.push(""); }
        ln.ch.splice(this.c, 0, ...Array(n).fill(" "));
        ln.st.splice(this.c, 0, ...Array(n).fill(""));
        this.dirty.add(this.r);
        break;
      }
      case "X": for (let i = this.c; i < this.c + n && i < ln.ch.length; i++) { ln.ch[i] = " "; } this.dirty.add(this.r); break;
      default: break; // everything else is ignored
    }
  }

  setModes(raw, on) {
    for (const m of raw.split(";")) {
      switch (parseInt(m, 10)) {
        case 1: this.appCursor = on; break;
        case 25: this.curHidden = !on; this.dirty.add(this.r); break;
        case 47: case 1047: case 1049: on ? this.enterAlt() : this.leaveAlt(); break;
        case 2004: this.bracketed = on; break;
        default: break; // mouse, focus reporting, wrap and the rest are ignored
      }
    }
  }

  sgr(p) {
    const pen = { ...this.pen };
    for (let i = 0; i < p.length; i++) {
      const v = p[i];
      if (v === 0) Object.assign(pen, { fg: null, bg: null, bold: false, dim: false, italic: false, ul: false, inv: false });
      else if (v === 1) pen.bold = true;
      else if (v === 2) pen.dim = true;
      else if (v === 3) pen.italic = true;
      else if (v === 4) pen.ul = true;
      else if (v === 7) pen.inv = true;
      else if (v === 22) { pen.bold = false; pen.dim = false; }
      else if (v === 23) pen.italic = false;
      else if (v === 24) pen.ul = false;
      else if (v === 27) pen.inv = false;
      else if (v >= 30 && v <= 37) pen.fg = ANSI16[v - 30];
      else if (v >= 90 && v <= 97) pen.fg = ANSI16[v - 90 + 8];
      else if (v >= 40 && v <= 47) pen.bg = ANSI16[v - 40];
      else if (v >= 100 && v <= 107) pen.bg = ANSI16[v - 100 + 8];
      else if (v === 39) pen.fg = null;
      else if (v === 49) pen.bg = null;
      else if (v === 38 || v === 48) {
        const key = v === 38 ? "fg" : "bg";
        if (p[i + 1] === 5 && p[i + 2] != null) { pen[key] = color256(p[i + 2] & 255); i += 2; }
        else if (p[i + 1] === 2 && p[i + 4] != null) { pen[key] = `rgb(${p[i + 2] & 255},${p[i + 3] & 255},${p[i + 4] & 255})`; i += 4; }
      }
    }
    this.pen = pen;
    this.penKey = [pen.fg, pen.bg, +pen.bold, +pen.dim, +pen.italic, +pen.ul, +pen.inv].join("|");
    if (this.penKey === "|||0|0|0|0") this.penKey = "";
    if (!this.styles.has(this.penKey)) this.styles.set(this.penKey, pen);
  }

  /* ---------- rendering ---------- */
  schedule() {
    if (!this.raf) this.raf = requestAnimationFrame(() => { this.raf = 0; this.render(); });
  }

  render() {
    const stick = !this.alt && this.scroller.scrollHeight - this.scroller.scrollTop - this.scroller.clientHeight < LINE_HEIGHT * 2;
    if (this.full) {
      for (const el of this.els) el.remove();
      this.els = [];
      for (let i = 0; i < this.lines.length; i++) this.dirty.add(i);
      this.full = false;
    }
    if (this.lastCur >= 0) this.dirty.add(this.lastCur);
    this.dirty.add(this.r);
    while (this.els.length > this.lines.length) this.els.pop().remove();
    // New rows only ever appear at the end, so appending in index order keeps the DOM ordered.
    for (let i = 0; i < this.lines.length; i++) {
      if (this.els[i]) continue;
      const row = this.buildRow(i);
      this.host.append(row);
      this.els[i] = row;
      this.dirty.delete(i);
    }
    for (const i of this.dirty) {
      if (i >= this.lines.length) continue;
      const row = this.buildRow(i);
      this.els[i].replaceWith(row);
      this.els[i] = row;
    }
    this.dirty.clear();
    this.lastCur = this.r;
    if (stick) this.scroller.scrollTop = this.scroller.scrollHeight;
  }

  buildRow(i) {
    const row = document.createElement("div");
    row.className = "term-row";
    const ln = this.lines[i];
    const cur = i === this.r && !this.curHidden ? this.c : -1;
    const len = Math.max(ln.ch.length, cur + 1);
    let run = "", runKey = null, runCur = false;
    const flush = () => {
      if (!run) return;
      const span = document.createElement("span");
      span.textContent = run;
      if (runCur) span.className = "cur";
      else if (runKey) this.applyStyle(span, this.styles.get(runKey));
      row.append(span);
      run = "";
    };
    for (let x = 0; x < len; x++) {
      const ch = ln.ch[x] === undefined ? " " : ln.ch[x];
      const key = ln.st[x] || "";
      const isCur = x === cur;
      if (isCur !== runCur || key !== runKey) { flush(); runKey = key; runCur = isCur; }
      run += ch;
    }
    flush();
    return row;
  }

  applyStyle(span, pen) {
    if (!pen) return;
    let fg = pen.fg, bg = pen.bg;
    if (pen.inv) { const t = fg; fg = bg || "#0d1017"; bg = t || "#d7dae0"; }
    if (fg) span.style.color = fg;
    if (bg) span.style.backgroundColor = bg;
    if (pen.bold) span.style.fontWeight = "700";
    if (pen.dim) span.style.opacity = "0.65";
    if (pen.italic) span.style.fontStyle = "italic";
    if (pen.ul) span.style.textDecoration = "underline";
  }
}

const KEYS = {
  Enter: "\r", Backspace: "\x7f", Tab: "\t", Escape: "\x1b",
  ArrowUp: "\x1b[A", ArrowDown: "\x1b[B", ArrowRight: "\x1b[C", ArrowLeft: "\x1b[D",
  Home: "\x1b[H", End: "\x1b[F", Delete: "\x1b[3~", Insert: "\x1b[2~", PageUp: "\x1b[5~", PageDown: "\x1b[6~",
};

const FKEYS = { F1: "\x1bOP", F2: "\x1bOQ", F3: "\x1bOR", F4: "\x1bOS", F5: "\x1b[15~", F6: "\x1b[17~", F7: "\x1b[18~", F8: "\x1b[19~", F9: "\x1b[20~", F10: "\x1b[21~", F11: "\x1b[23~", F12: "\x1b[24~" };
const ARROWS = { ArrowUp: "A", ArrowDown: "B", ArrowRight: "C", ArrowLeft: "D", Home: "H", End: "F" };

function keyToString(e, appCursor) {
  const k = e.key;
  if (e.metaKey) return null;
  if (FKEYS[k]) return FKEYS[k];
  if (k === "Tab" && e.shiftKey) return "\x1b[Z";
  if (ARROWS[k]) {
    const mod = 1 + (e.shiftKey ? 1 : 0) + (e.altKey ? 2 : 0) + (e.ctrlKey ? 4 : 0);
    if (mod > 1) return `\x1b[1;${mod}${ARROWS[k]}`;
    return (appCursor ? "\x1bO" : "\x1b[") + ARROWS[k];
  }
  if (e.ctrlKey && !e.altKey && k.length === 1) {
    const c = k.toLowerCase().charCodeAt(0);
    if (c >= 97 && c <= 122) return String.fromCharCode(c - 96);
    if (k === "[") return "\x1b";
    if (k === "\\") return "\x1c";
    if (k === "]") return "\x1d";
    if (k === " " || k === "@") return "\0";
    return null;
  }
  if (KEYS[k] !== undefined) return KEYS[k];
  if ([...k].length === 1 && !e.ctrlKey) return e.altKey ? "\x1b" + k : k;
  return null;
}
