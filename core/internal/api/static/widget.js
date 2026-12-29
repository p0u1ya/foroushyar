(function () {
  "use strict";
  var script = document.currentScript || document.querySelector("script[data-foroushyar-key]");
  if (!script) return;
  var key = script.getAttribute("data-foroushyar-key") || script.getAttribute("data-key");
  if (!key) return;
  var apiBase = "";
  try { apiBase = new URL(script.src, window.location.href).origin; } catch (e) { apiBase = ""; }
  if (window.FOROUSHYAR_API_BASE) apiBase = window.FOROUSHYAR_API_BASE.replace(/\/$/, "");

  var storageKey = "fy_session_" + key;
  var sessionId = "";
  try { sessionId = localStorage.getItem(storageKey) || ""; } catch (e) {}
  if (!sessionId) {
    var bytes = new Uint8Array(16);
    (window.crypto || window.msCrypto).getRandomValues(bytes);
    sessionId = "w" + Array.prototype.map.call(bytes, function (b) { return ("0" + b.toString(16)).slice(-2); }).join("");
    try { localStorage.setItem(storageKey, sessionId); } catch (e) {}
  }

  var state = {
    open: false, loaded: false, config: null, messages: [], afterSeq: 0,
    sending: false, awaitingAfter: 0, pollTimer: null, unread: 0, pollBusy: false
  };

  var host = document.createElement("div");
  host.setAttribute("dir", "rtl");
  host.style.cssText = "position:fixed;inset:auto;z-index:2147483000;";
  document.body.appendChild(host);
  var shadow = host.attachShadow({ mode: "open" });

  var css = [
    ":host{all:initial}",
    "*{box-sizing:border-box}",
    ".fy-root{position:fixed;left:20px;bottom:20px;z-index:2147483000;font-family:Vazirmatn,'Vazir',Tahoma,'Segoe UI',sans-serif;direction:rtl}",
    ".fy-launcher{width:60px;height:60px;border-radius:22px;border:0;cursor:pointer;background:linear-gradient(145deg,#1d2b3a,#0f1a26);color:#fff;display:flex;align-items:center;justify-content:center;box-shadow:0 14px 34px rgba(15,26,38,.32);transition:transform .18s ease}",
    ".fy-launcher:hover{transform:translateY(-2px)}",
    ".fy-launcher svg{width:27px;height:27px}",
    ".fy-badge{position:absolute;top:-5px;right:-5px;min-width:21px;height:21px;padding:0 6px;border-radius:11px;background:#e8a33d;color:#1a1305;font-size:12px;font-weight:800;display:none;align-items:center;justify-content:center;box-shadow:0 2px 8px rgba(0,0,0,.2)}",
    ".fy-panel{position:fixed;left:20px;bottom:20px;width:372px;height:min(600px,calc(100vh - 40px));background:#fbf7f0;border-radius:22px;overflow:hidden;display:none;flex-direction:column;box-shadow:0 28px 70px rgba(15,26,38,.28);border:1px solid rgba(15,26,38,.08);animation:fy-in .2s ease}",
    ".fy-panel.fy-open{display:flex}",
    "@keyframes fy-in{from{opacity:0;transform:translateY(10px) scale(.98)}to{opacity:1;transform:none}}",
    ".fy-head{background:#12202e;color:#fff;padding:16px 18px;display:flex;align-items:center;gap:12px}",
    ".fy-avatar{width:40px;height:40px;border-radius:14px;background:#e8a33d;color:#1a1305;display:flex;align-items:center;justify-content:center;font-weight:900;font-size:18px;flex:0 0 auto}",
    ".fy-head-t{flex:1;min-width:0}",
    ".fy-title{font-size:15px;font-weight:800;white-space:nowrap;overflow:hidden;text-overflow:ellipsis}",
    ".fy-sub{font-size:11.5px;color:#b9c6d2;margin-top:2px;display:flex;align-items:center;gap:6px}",
    ".fy-dot{width:7px;height:7px;border-radius:50%;background:#58c08a;display:inline-block}",
    ".fy-close{background:rgba(255,255,255,.08);border:0;color:#fff;width:32px;height:32px;border-radius:10px;cursor:pointer;font-size:18px;line-height:1}",
    ".fy-close:hover{background:rgba(255,255,255,.16)}",
    ".fy-body{flex:1;overflow-y:auto;padding:16px 14px 8px;background:radial-gradient(circle at 100% 0,#fff 0,#fbf7f0 55%);scroll-behavior:smooth}",
    ".fy-row{display:flex;margin-bottom:10px}",
    ".fy-row.fy-me{justify-content:flex-start}",
    ".fy-row.fy-them{justify-content:flex-end}",
    ".fy-bubble{max-width:82%;padding:10px 13px;border-radius:16px;font-size:13.5px;line-height:1.9;white-space:pre-wrap;word-break:break-word;box-shadow:0 2px 8px rgba(18,32,46,.05)}",
    ".fy-them .fy-bubble{background:#fff;color:#1f2a37;border:1px solid #eee5d7;border-top-right-radius:5px}",
    ".fy-me .fy-bubble{background:#1d2b3a;color:#fff;border-top-left-radius:5px}",
    ".fy-bubble a{color:#b56d12;font-weight:700;text-decoration:underline}",
    ".fy-me .fy-bubble a{color:#ffd48a}",
    ".fy-meta{font-size:10.5px;color:#9aa3ad;margin-top:5px;text-align:left;direction:ltr}",
    ".fy-typing{display:flex;gap:4px;align-items:center;padding:11px 14px;background:#fff;border:1px solid #eee5d7;border-radius:16px;border-top-right-radius:5px;width:max-content}",
    ".fy-typing i{width:6px;height:6px;border-radius:50%;background:#9aa3ad;animation:fy-bounce 1s infinite}",
    ".fy-typing i:nth-child(2){animation-delay:.15s}.fy-typing i:nth-child(3){animation-delay:.3s}",
    "@keyframes fy-bounce{0%,60%,100%{transform:translateY(0);opacity:.4}30%{transform:translateY(-4px);opacity:1}}",
    ".fy-notice{text-align:center;font-size:11.5px;color:#8a6a3a;background:#fff3df;border-radius:10px;padding:6px 10px;margin:4px auto 12px;width:max-content;max-width:92%}",
    ".fy-foot{border-top:1px solid #eee5d7;background:#fff;padding:10px 12px 9px}",
    ".fy-form{display:flex;align-items:flex-end;gap:8px}",
    ".fy-input{flex:1;resize:none;border:1px solid #e3d9ca;border-radius:14px;padding:10px 12px;font:inherit;font-size:13.5px;line-height:1.7;max-height:92px;min-height:42px;outline:none;background:#fdfbf8;color:#1f2a37}",
    ".fy-input:focus{border-color:#e8a33d;box-shadow:0 0 0 3px rgba(232,163,61,.16)}",
    ".fy-send{width:42px;height:42px;border-radius:13px;border:0;background:#e8a33d;color:#1a1305;cursor:pointer;display:flex;align-items:center;justify-content:center;flex:0 0 auto;transition:filter .15s}",
    ".fy-send:hover{filter:brightness(.95)}.fy-send:disabled{opacity:.45;cursor:not-allowed}",
    ".fy-send svg{width:19px;height:19px;transform:scaleX(-1)}",
    ".fy-brand{font-size:10px;color:#a39a8c;text-align:center;margin-top:6px}",
    ".fy-err{font-size:12px;color:#b42318;background:#fee4e2;border-radius:10px;padding:6px 10px;margin-bottom:8px;text-align:center}",
    "@media (max-width:480px){.fy-panel{left:0;bottom:0;width:100%;height:100dvh;border-radius:0}.fy-root.fy-panel-open .fy-launcher{display:none}}"
  ].join("");

  shadow.innerHTML =
    "<style>" + css + "</style>" +
    '<div class="fy-root" id="root">' +
      '<button class="fy-launcher" id="launcher" aria-label="گفتگو با پشتیبانی">' +
        '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M21 11.5a8.4 8.4 0 0 1-9 8.4 8.9 8.9 0 0 1-3.8-.9L3 20.5l1.6-4.9A8.3 8.3 0 0 1 3.6 11.5a8.4 8.4 0 0 1 9-8.4 8.4 8.4 0 0 1 8.4 8.4Z"/><path d="M8.5 11.5h.01M12 11.5h.01M15.5 11.5h.01"/></svg>' +
        '<span class="fy-badge" id="badge">0</span>' +
      '</button>' +
      '<section class="fy-panel" id="panel" role="dialog" aria-label="گفتگوی آنلاین">' +
        '<header class="fy-head">' +
          '<div class="fy-avatar" id="avatar">ف</div>' +
          '<div class="fy-head-t"><div class="fy-title" id="title">پشتیبانی آنلاین</div><div class="fy-sub"><span class="fy-dot"></span><span id="sub">معمولاً چند لحظه‌ای پاسخ می‌دهیم</span></div></div>' +
          '<button class="fy-close" id="close" aria-label="بستن">×</button>' +
        '</header>' +
        '<div class="fy-body" id="body"></div>' +
        '<div class="fy-foot">' +
          '<div class="fy-err" id="err" style="display:none"></div>' +
          '<form class="fy-form" id="form">' +
            '<textarea class="fy-input" id="input" rows="1" maxlength="2000" placeholder="پیام خود را بنویسید…" aria-label="متن پیام"></textarea>' +
            '<button class="fy-send" id="send" type="submit" aria-label="ارسال"><svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M22 2 11 13"/><path d="M22 2 15 22l-4-9-9-4Z"/></svg></button>' +
          '</form>' +
          '<div class="fy-brand">قدرت‌گرفته از فروش‌یار</div>' +
        '</div>' +
      '</section>' +
    '</div>';

  var $ = function (id) { return shadow.getElementById(id); };
  var root = $("root"), panel = $("panel"), launcher = $("launcher"), body = $("body"), input = $("input"),
      form = $("form"), sendBtn = $("send"), errBox = $("err"), badge = $("badge");

  function setError(msg) {
    if (!msg) { errBox.style.display = "none"; errBox.textContent = ""; return; }
    errBox.style.display = "block"; errBox.textContent = msg;
  }

  function linkify(el, text) {
    var parts = String(text).split(/(https?:\/\/[^\s]+)/g);
    parts.forEach(function (part) {
      if (/^https?:\/\//.test(part)) {
        var a = document.createElement("a");
        a.href = part; a.target = "_blank"; a.rel = "noopener noreferrer"; a.textContent = part;
        el.appendChild(a);
      } else if (part) {
        el.appendChild(document.createTextNode(part));
      }
    });
  }

  function timeLabel(iso) {
    try {
      return new Date(iso).toLocaleTimeString("fa-IR", { hour: "2-digit", minute: "2-digit" });
    } catch (e) { return ""; }
  }

  function nearBottom() { return body.scrollHeight - body.scrollTop - body.clientHeight < 120; }

  function render() {
    var stick = nearBottom() || state.messages.length === 0;
    body.innerHTML = "";
    if (!state.messages.length && state.config) {
      var g = document.createElement("div");
      g.className = "fy-row fy-them";
      var gb = document.createElement("div");
      gb.className = "fy-bubble";
      gb.textContent = state.config.greeting;
      g.appendChild(gb); body.appendChild(g);
    }
    state.messages.forEach(function (m) {
      var row = document.createElement("div");
      row.className = "fy-row " + (m.direction === "inbound" ? "fy-me" : "fy-them");
      var bubble = document.createElement("div");
      bubble.className = "fy-bubble";
      if (m.direction === "inbound") { bubble.textContent = m.content; }
      else { linkify(bubble, m.content); }
      row.appendChild(bubble);
      if (m.direction === "outbound") {
        var meta = document.createElement("div");
        meta.className = "fy-meta";
        meta.textContent = timeLabel(m.created_at);
        bubble.appendChild(meta);
      }
      body.appendChild(row);
    });
    if (state.awaitingAfter && state.messages.some(function (m) { return m.direction === "outbound" && m.seq > state.awaitingAfter; })) {
      state.awaitingAfter = 0;
    }
    if (state.awaitingAfter) {
      var typingRow = document.createElement("div");
      typingRow.className = "fy-row fy-them";
      var typing = document.createElement("div");
      typing.className = "fy-typing";
      typing.innerHTML = "<i></i><i></i><i></i>";
      typingRow.appendChild(typing); body.appendChild(typingRow);
    }
    if (state.messages.length && state.messages[state.messages.length - 1].direction === "outbound" && state.messages[state.messages.length - 1].sender === "human") {
      var n = document.createElement("div");
      n.className = "fy-notice"; n.textContent = "گفتگو به همکار انسانی سپرده شد؛ پاسخ ایشان را همین‌جا می‌بینید.";
      body.insertBefore(n, body.firstChild);
    }
    if (stick) body.scrollTop = body.scrollHeight;
  }

  function schedulePoll(delay) {
    if (state.pollTimer) clearTimeout(state.pollTimer);
    if (!state.open) return;
    state.pollTimer = setTimeout(poll, delay || 1500);
  }

  function poll() {
    if (!state.open || state.pollBusy) return;
    state.pollBusy = true;
    fetch(apiBase + "/api/public/webchat/" + encodeURIComponent(key) + "/messages?session_id=" + encodeURIComponent(sessionId) + "&after=" + state.afterSeq, { cache: "no-store" })
      .then(function (r) { if (!r.ok) throw new Error("poll"); return r.json(); })
      .then(function (data) {
        state.pollBusy = false;
        if (!data || !data.messages) return;
        var hadNew = false;
        data.messages.forEach(function (m) {
          if (m.seq > state.afterSeq) {
            state.messages.push(m); state.afterSeq = m.seq; hadNew = true;
            if (!state.open && m.direction === "outbound") { state.unread += 1; }
          }
        });
        if (state.messages.length > 120) state.messages = state.messages.slice(-120);
        if (hadNew) render();
        if (state.unread > 0 && !state.open) { badge.textContent = String(state.unread); badge.style.display = "flex"; }
        if (state.open) schedulePoll(1500);
      })
      .catch(function () { state.pollBusy = false; if (state.open) schedulePoll(3500); });
  }

  function open() {
    state.open = true; state.unread = 0; badge.style.display = "none";
    panel.classList.add("fy-open"); root.classList.add("fy-panel-open");
    if (!state.loaded) {
      state.loaded = true;
      fetch(apiBase + "/api/public/webchat/" + encodeURIComponent(key), { cache: "no-store" })
        .then(function (r) { if (!r.ok) throw new Error("config"); return r.json(); })
        .then(function (cfg) {
          state.config = cfg;
          $("title").textContent = cfg.business_name || "پشتیبانی آنلاین";
          $("avatar").textContent = (cfg.business_name || "ف").trim().charAt(0);
          render();
        })
        .catch(function () { state.config = { greeting: "سلام! چطور می‌توانم کمکتان کنم؟" }; render(); });
    }
    render();
    poll();
    setTimeout(function () { try { input.focus(); } catch (e) {} }, 120);
  }

  function close() {
    state.open = false; panel.classList.remove("fy-open"); root.classList.remove("fy-panel-open");
    if (state.pollTimer) clearTimeout(state.pollTimer);
  }

  function autoGrow() {
    input.style.height = "auto";
    input.style.height = Math.min(input.scrollHeight, 92) + "px";
  }

  function randomId() {
    var b = new Uint8Array(12);
    (window.crypto || window.msCrypto).getRandomValues(b);
    return "c" + Array.prototype.map.call(b, function (x) { return ("0" + x.toString(16)).slice(-2); }).join("");
  }

  function send(text) {
    if (state.sending) return;
    text = text.trim();
    if (!text) return;
    state.sending = true; sendBtn.disabled = true; setError("");
    fetch(apiBase + "/api/public/webchat/" + encodeURIComponent(key) + "/messages", {
      method: "POST", headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ session_id: sessionId, text: text, client_message_id: randomId() })
    }).then(function (r) {
      return r.json().then(function (data) { return { ok: r.ok, data: data }; });
    }).then(function (res) {
      state.sending = false; sendBtn.disabled = false;
      if (!res.ok) { setError((res.data && res.data.error && res.data.error.message) || "ارسال پیام ناموفق بود"); return; }
      input.value = ""; autoGrow();
      if (res.data.queued) { state.awaitingAfter = res.data.seq || state.afterSeq + 1; }
      render();
      poll();
    }).catch(function () {
      state.sending = false; sendBtn.disabled = false; setError("ارتباط برقرار نشد؛ اتصال اینترنت را بررسی کنید");
    });
  }

  launcher.addEventListener("click", function () { state.open ? close() : open(); });
  $("close").addEventListener("click", close);
  form.addEventListener("submit", function (e) { e.preventDefault(); send(input.value); });
  input.addEventListener("input", autoGrow);
  input.addEventListener("keydown", function (e) {
    if (e.key === "Enter" && !e.shiftKey && !e.isComposing) { e.preventDefault(); send(input.value); }
  });

  // Light background poll for unread agent replies while the widget is closed.
  setInterval(function () { if (!state.open && state.loaded) poll(); }, 20000);
})();
