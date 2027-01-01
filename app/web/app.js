(() => {
  const $ = (sel, root = document) => root.querySelector(sel);
  const $$ = (sel, root = document) => Array.from(root.querySelectorAll(sel));

  const MOODS = {
    great: "😄",
    good: "🙂",
    okay: "😐",
    meh: "😕",
    rough: "😣",
  };

  const state = {
    tab: "home",
    taskFilter: "open",
    clipKind: "all",
    peopleRel: "all",
    noteMood: "all",
    noteAuthor: "all",
    vaultEncrypted: null,
    debtFilter: "open",
    moneyMonth: new Date().toISOString().slice(0, 7),
    moneyKind: "all",
    moneyView: "tx", // tx or subs
    calMonth: new Date().toISOString().slice(0, 7),
    calSelected: todayISO(),
    bmStatus: "unread",
    settingsTab: "general",
    fileFilter: "all",
    fileQuery: "",
    pendingAutoCall: null,
    chatRoomId: 0,
    chatShowArchived: false,
    chatOnlyPinned: false,
    chatQuery: "",
    chatPendingFile: null,
    chatES: null,
    owner: "",
    chatUnread: {},
    chatReplyTo: null,
    chatBurnMode: false,
    chatReadState: {},
    chatSender: (() => {
      const saved = (localStorage.getItem("portal_chat_sender") || "").trim();
      return (saved && saved !== "Desktop" && saved !== "Phone") ? saved : "";
    })(),
    qrKind: "all",
    qrStatus: "active",
    activePersonId: null,
    personTab: "timeline",
    people: [],
    currency: "IDR",
    searchTimer: null,
    revealedSecrets: new Set(),
    gPrefix: false,
    limitsSkewMs: 0,
    limitRefreshDone: new Set(),
  };

  function esc(s) {
    return String(s ?? "")
      .replace(/&/g, "&amp;")
      .replace(/</g, "&lt;")
      .replace(/>/g, "&gt;")
      .replace(/"/g, "&quot;")
      .replace(/'/g, "&#39;");
  }

  function safeHref(url) {
    const t = String(url || "").trim();
    return /^(https?:\/\/|smb:\/\/|mailto:|tel:)/i.test(t) ? t : "";
  }

  // XSS-safe lightweight markdown: escapes HTML FIRST, then adds safe formatting
  function renderMD(raw) {
    if (!raw) return "";
    const blocks = [];
    let text = String(raw).replace(/\r\n/g, "\n");
    text = text.replace(/```([\s\S]*?)```/g, (_, code) => {
      const idx = blocks.length;
      blocks.push(`<pre>${esc(code.replace(/^\n/, ""))}</pre>`);
      return `\x00BLK${idx}\x00`;
    });

    const lines = text.split("\n");
    const out = [];
    let inList = false;
    for (let ln of lines) {
      if (/^\x00BLK\d+\x00$/.test(ln.trim())) {
        if (inList) { out.push("</ul>"); inList = false; }
        const idx = Number(ln.trim().replace(/\x00BLK(\d+)\x00/, "$1"));
        out.push(blocks[idx]);
        continue;
      }
      if (/^#{1,3}\s+/.test(ln)) {
        if (inList) { out.push("</ul>"); inList = false; }
        const lvl = Math.min(3, ln.match(/^#+/)[0].length);
        out.push(`<h${lvl}>${inlineMD(ln.replace(/^#{1,3}\s+/, ""))}</h${lvl}>`);
        continue;
      }
      if (/^[-*]\s+\[[ xX]\]\s+/.test(ln)) {
        if (!inList) { out.push("<ul>"); inList = true; }
        const checked = /^[-*]\s+\[[xX]\]/.test(ln);
        out.push(`<li style="list-style:none;margin-left:-14px">${checked ? "☑" : "☐"} ${inlineMD(ln.replace(/^[-*]\s+\[[ xX]\]\s+/, ""))}</li>`);
        continue;
      }
      if (/^[-*]\s+/.test(ln)) {
        if (!inList) { out.push("<ul>"); inList = true; }
        out.push(`<li>${inlineMD(ln.replace(/^[-*]\s+/, ""))}</li>`);
        continue;
      }
      if (inList) { out.push("</ul>"); inList = false; }
      if (ln.trim() === "") {
        out.push("");
      } else {
        out.push(`<p>${inlineMD(ln)}</p>`);
      }
    }
    if (inList) out.push("</ul>");
    return out.join("");
  }

  function inlineMD(line) {
    let s = esc(line);
    s = s.replace(/`([^`]+)`/g, "<code>$1</code>");
    s = s.replace(/\*\*([^*]+)\*\*/g, "<strong>$1</strong>");
    s = s.replace(/\*([^*]+)\*/g, "<em>$1</em>");
    s = s.replace(/\[([^\]]+)\]\((https?:\/\/[^\s)]+)\)/g, `<a href="$2" target="_blank" rel="noopener noreferrer">$1</a>`);
    s = s.replace(/(^|\s)(https?:\/\/[^\s<]+)/g, `$1<a href="$2" target="_blank" rel="noopener noreferrer">$2</a>`);
    // [[wikilinks]]: [[Title]], [[note:Title]], [[person:Name]], [[task:ID]], [[clip:handle]]
    s = s.replace(/\[\[([^\]\n]{1,80})\]\]/g, (_, raw) => {
      const inner = raw.trim();
      if (!inner) return `[[${raw}]]`;
      let kind = "note";
      let target = inner;
      const m = inner.match(/^(note|person|task|clip):(.+)$/i);
      if (m) {
        kind = m[1].toLowerCase();
        target = m[2].trim();
      }
      const icon = kind === "person" ? "👤 " : kind === "task" ? "✓ " : kind === "clip" ? "🔑 " : "";
      return `<a class="wikilink" data-wikilink-type="${esc(kind)}" data-wikilink-target="${esc(target)}">${icon}${esc(target)}</a>`;
    });
    return s;
  }

  function toast(msg) {
    const el = $("#toast");
    el.textContent = msg;
    el.classList.remove("hidden");
    clearTimeout(toast._t);
    toast._t = setTimeout(() => el.classList.add("hidden"), 2200);
  }

  function todayISO(offsetDays = 0) {
    const d = new Date();
    d.setDate(d.getDate() + offsetDays);
    const off = d.getTimezoneOffset() * 60000;
    return new Date(d.getTime() - off).toISOString().slice(0, 10);
  }

  function fmtBytes(b) {
    const n = Number(b || 0);
    if (n < 1024) return `${n} B`;
    if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`;
    if (n < 1024 * 1024 * 1024) return `${(n / 1024 / 1024).toFixed(1)} MB`;
    return `${(n / 1024 / 1024 / 1024).toFixed(2)} GB`;
  }

  function fmtMoney(amount, currency) {
    const n = Number(amount || 0);
    const cur = currency || state.currency || "IDR";
    try {
      return `${cur} ${n.toLocaleString(undefined, { maximumFractionDigits: 2 })}`;
    } catch (_) {
      return `${cur} ${n}`;
    }
  }

  function fmtUptime(sec) {
    const s = Number(sec || 0);
    const d = Math.floor(s / 86400);
    const h = Math.floor((s % 86400) / 3600);
    const m = Math.floor((s % 3600) / 60);
    if (d > 0) return `${d}d ${h}h ${m}m`;
    if (h > 0) return `${h}h ${m}m`;
    return `${m}m ${s % 60}s`;
  }

  function initials(name) {
    return String(name || "?")
      .trim()
      .split(/\s+/)
      .slice(0, 2)
      .map((w) => w[0]?.toUpperCase() || "")
      .join("") || "?";
  }

  function avatarHTML(p, lg = false) {
    const cls = lg ? "avatar lg" : "avatar";
    if (p.avatar_file_id) {
      return `<div class="${cls}" style="background:${esc(p.avatar_color || "#58a6ff")}"><img src="/api/files/${p.avatar_file_id}/raw" alt="${esc(p.name)}" /></div>`;
    }
    return `<div class="${cls}" style="background:${esc(p.avatar_color || "#58a6ff")}">${esc(initials(p.name))}</div>`;
  }

  async function copyText(text) {
    try {
      if (navigator.clipboard && window.isSecureContext) {
        await navigator.clipboard.writeText(text);
        toast("Copied!");
        return true;
      }
    } catch (_) {}
    const ta = document.createElement("textarea");
    ta.value = text;
    ta.setAttribute("readonly", "");
    ta.style.position = "fixed";
    ta.style.left = "-9999px";
    document.body.appendChild(ta);
    ta.select();
    ta.setSelectionRange(0, text.length);
    let ok = false;
    try { ok = document.execCommand("copy"); } catch (_) {}
    document.body.removeChild(ta);
    toast(ok ? "Copied!" : "Copy failed — select manually");
    return ok;
  }

  async function api(path, opts = {}) {
    const init = {
      method: opts.method || "GET",
      headers: {},
      credentials: "same-origin",
    };
    if (opts.formData) {
      init.body = opts.formData;
    } else if (opts.body !== undefined) {
      init.headers["Content-Type"] = "application/json";
      init.body = JSON.stringify(opts.body);
    }
    const res = await fetch(path, init);
    if (res.status === 401 && !path.startsWith("/api/auth/")) {
      showLogin();
      throw new Error("Unauthorized");
    }
    const data = await res.json().catch(() => ({}));
    if (!res.ok) throw new Error(data.error || `Request failed (${res.status})`);
    return data;
  }

  function renderTags(tags) {
    if (!tags) return "";
    return tags
      .split(",")
      .map((t) => t.trim())
      .filter(Boolean)
      .map((t) => `<span class="tag">#${esc(t)}</span>`)
      .join("");
  }

  function openModal(title, html, onMount) {
    $("#modal-title").textContent = title;
    const body = $("#modal-body");
    body.innerHTML = html;
    $("#modal-backdrop").classList.remove("hidden");
    try { if (!(history.state && history.state.sudutOverlay)) history.pushState({ ...(history.state || {}), sudutOverlay: true }, ""); } catch {}
    if (onMount) onMount(body);
  }
  function closeModal() {
    $("#modal-backdrop").classList.add("hidden");
    $("#modal-body").innerHTML = "";
  }

  function showTopNotif(text, onClick) {
    let el = $("#top-notif");
    if (!el) {
      el = document.createElement("div");
      el.id = "top-notif";
      el.className = "top-notif hidden";
      document.body.appendChild(el);
    }
    el.innerHTML = `<span class="notif-txt">${esc(text)}</span>`;
    el.classList.remove("hidden");
    el.onclick = () => {
      el.classList.add("hidden");
      if (onClick) onClick();
    };
    clearTimeout(el._t);
    el._t = setTimeout(() => el.classList.add("hidden"), 4500);
  }

  let globalChatES = null;
  let globalChatHandler = null;
  let globalCallUI = null;
  let activeCallRoomId = 0;
  function getCallUI() {
    if (!globalCallUI && window.PortalCall) {
      globalCallUI = window.PortalCall.create({
        getActor: () => state.owner || state.chatSender || "Owner",
        sendSignal: (payload) => api(`/api/chat/rooms/${activeCallRoomId || state.chatRoomId}/signal`, { method: "POST", body: payload }),
        sendAck: (roomId, msgId, alertSender) => api("/api/chat/messages", {
          method: "POST",
          body: {
            room_id: roomId || activeCallRoomId || state.chatRoomId,
            sender: state.owner || state.chatSender || "Owner",
            body: `✓ Acknowledged (${alertSender || "Agent"})`,
            reply_to_id: msgId || null,
          },
        }),
        getICE: () => api("/api/chat/ice"),
        onToast: (m) => toast(m),
      });
    }
    return globalCallUI;
  }
  function ensureGlobalChatStream() {
    if (globalChatES) return;
    const es = new EventSource("/api/chat/stream");
    globalChatES = es;
    es.onopen = () => {
      const dot = $("#chat-live-dot"), txt = $("#chat-live-text");
      if (dot) dot.classList.add("up");
      if (txt) txt.textContent = "live";
    };
    es.onerror = () => {
      const dot = $("#chat-live-dot"), txt = $("#chat-live-text");
      if (dot) dot.classList.remove("up");
      if (txt) txt.textContent = "reconnecting…";
    };
    es.onmessage = (evt) => {
      let ev;
      try { ev = JSON.parse(evt.data); } catch { return; }
      if (ev.type === "call_signal") {
        if (ev.signal?.kind === "ring" && ev.room_id) activeCallRoomId = ev.room_id;
        getCallUI()?.handleSignal(ev);
        return;
      }
      if (ev.type === "message_created" && ev.message) {
        const myName = (state.chatSender || state.owner || "").toLowerCase();
        const fromMe = myName && (ev.message.sender || "").toLowerCase() === myName;
        const onThisRoom = state.tab === "chat" && ev.room_id === state.chatRoomId;
        if (!fromMe && (!onThisRoom || document.hidden)) {
          state.chatUnread[ev.room_id] = (state.chatUnread[ev.room_id] || 0) + 1;
          updateChatTitleBadge();
          const preview = (ev.message.body || (ev.message.file ? `[${ev.message.file.orig_name || "media"}]` : "")).slice(0, 70);
          showTopNotif(`💬 ${ev.message.sender}: ${preview}`, () => {
            state.chatRoomId = ev.room_id;
            switchTab("chat");
          });
        }
      }
      if (state.tab === "chat" && globalChatHandler) {
        globalChatHandler(ev);
      }
    };
  }

  function showLogin() {
    if (globalChatES) { try { globalChatES.close(); } catch {} globalChatES = null; }
    $("#app-view").classList.add("hidden");
    $("#login-view").classList.remove("hidden");
    setTimeout(() => $("#login-password").focus(), 40);
  }
  function showApp() {
    $("#login-view").classList.add("hidden");
    $("#app-view").classList.remove("hidden");
    ensureGlobalChatStream();
    switchTab(state.tab);
  }

  const VALID_TABS = new Set(["home", "calendar", "limits", "people", "person-detail", "notes", "clips", "bookmarks", "qr", "tasks", "money", "debts", "chat", "files", "settings"]);
  function tabToPath(tab, opts = {}) {
    if (tab === "home") return "/";
    if (tab === "person-detail") {
      const pid = opts.personId || state.activePersonId;
      return pid ? `/people/${pid}` : "/people";
    }
    if (tab === "chat") {
      const rid = opts.roomId || state.chatRoomId;
      return rid ? `/chat/${rid}` : "/chat";
    }
    return `/${tab}`;
  }
  function parseRouteFromURL() {
    const qp = new URLSearchParams(location.search);
    if (qp.get("tab")) {
      const t = qp.get("tab");
      return {
        tab: VALID_TABS.has(t) ? t : "home",
        roomId: Number(qp.get("room")) || 0,
        personId: Number(qp.get("person")) || 0,
      };
    }
    const segs = location.pathname.replace(/^\/+|\/+$/g, "").split("/").filter(Boolean);
    if (!segs.length) return { tab: "home", roomId: 0, personId: 0 };
    if (segs[0] === "people" && segs[1] && /^\d+$/.test(segs[1])) {
      return { tab: "person-detail", roomId: 0, personId: Number(segs[1]) };
    }
    if (segs[0] === "chat") {
      return { tab: "chat", roomId: segs[1] && /^\d+$/.test(segs[1]) ? Number(segs[1]) : 0, personId: 0 };
    }
    return { tab: VALID_TABS.has(segs[0]) ? segs[0] : "home", roomId: 0, personId: 0 };
  }

  function switchTab(tab, opts = {}) {
    if (!VALID_TABS.has(tab)) tab = "home";
    state.tab = tab;
    if (tab !== "chat") {
      globalChatHandler = null;
      try { state.chatES.close(); } catch {}
      state.chatES = null;
    }
    if (tab !== "person-detail") state.activePersonId = null;
    else if (opts.personId) state.activePersonId = Number(opts.personId);
    if (tab === "chat" && opts.roomId) state.chatRoomId = Number(opts.roomId);
    if (!opts.fromPop) {
      const nextPath = tabToPath(tab, opts);
      if (location.pathname !== nextPath || location.search) {
        try {
          if (opts.replace) history.replaceState({ tab, personId: state.activePersonId, roomId: state.chatRoomId }, "", nextPath);
          else history.pushState({ tab, personId: state.activePersonId, roomId: state.chatRoomId }, "", nextPath);
        } catch {}
      }
    }
    document.body.classList.toggle("chat-active", tab === "chat");
    $$("[data-tab], [data-sheet-tab]").forEach((b) => {
      const target = tab === "person-detail" ? "people" : tab;
      const key = b.dataset.tab || b.dataset.sheetTab;
      b.classList.toggle("active", key === target);
    });
    const moreTabs = new Set(["calendar", "notes", "clips", "bookmarks", "files", "qr", "limits", "money", "debts", "settings"]);
    $("#mobile-more-btn")?.classList.toggle("active", moreTabs.has(tab));
    const titles = {
      home: "Today", calendar: "Calendar", limits: "AI Limits", people: "People", "person-detail": "Profile",
      notes: "Journal", clips: "Clips", bookmarks: "Bookmarks", qr: "QR Saver", tasks: "Tasks",
      money: "Money", debts: "Debts / IOUs", chat: "Chat", files: "Files", settings: "Settings",
    };
    $("#page-title").textContent = titles[tab] || "Sudut";
    if (tab === "home") renderHome();
    else if (tab === "calendar") renderCalendar();
    else if (tab === "limits") renderLimits();
    else if (tab === "people") renderPeople();
    else if (tab === "person-detail") renderPersonPage(opts.personId || state.activePersonId);
    else if (tab === "notes") renderNotes();
    else if (tab === "clips") renderClips();
    else if (tab === "bookmarks") renderBookmarks();
    else if (tab === "qr") renderQR();
    else if (tab === "tasks") renderTasks();
    else if (tab === "money") renderMoney();
    else if (tab === "debts") renderDebts();
    else if (tab === "chat") renderChat();
    else if (tab === "files") renderFiles();
    else if (tab === "settings") renderSettings();
  }

  function compactClipRowHTML(c) {
    const isSecret = c.is_secret || c.kind === "secret";
    const preview = isSecret
      ? "••••••••••••••••"
      : String(c.content || "").replace(/\s+/g, " ").trim().slice(0, 140);
    return `
      <div class="card compact-clip${c.pinned ? " pinned" : ""}">
        <div class="compact-clip-main">
          <div class="compact-clip-title">${c.pinned ? "📌 " : ""}${isSecret ? "🔒 " : ""}${esc(c.title || c.kind)} <span class="badge low" style="margin-left:4px">${esc(c.kind)}</span></div>
          <div class="small muted compact-clip-snippet${(c.kind === "cmd" || c.kind === "code") && !isSecret ? " mono" : ""}">${esc(preview)}${!isSecret && String(c.content || "").length > 140 ? "…" : ""}</div>
        </div>
        <div class="card-actions">
          <button class="btn sm primary" data-copy-clip="${c.id}">Copy</button>
          <button class="btn sm ghost" data-edit-clip="${c.id}">Edit</button>
        </div>
      </div>`;
  }

  function clipCardHTML(c) {
    const isSecret = c.is_secret || c.kind === "secret";
    const revealed = state.revealedSecrets.has(c.id);
    const href = !isSecret && c.kind === "link" ? safeHref(c.content) : "";
    let bodyHTML;
    if (isSecret && !revealed) {
      bodyHTML = `<div class="clip-body secret">••••••••••••••••</div>`;
    } else if (href) {
      bodyHTML = `<div class="clip-body"><a href="${esc(href)}" target="_blank" rel="noopener noreferrer">${esc(c.content)}</a></div>`;
    } else {
      const monoCls = c.kind === "cmd" || c.kind === "code" ? " mono" : "";
      bodyHTML = `<div class="clip-body${monoCls}">${esc(c.content)}</div>`;
    }
    return `
      <div class="card${c.pinned ? " pinned" : ""}">
        <div class="card-head">
          <div>
            <p class="card-title">${c.pinned ? "📌 " : ""}${isSecret ? "🔒 " : ""}${esc(c.title || c.kind)}${isSecret && c.handle ? `<span class="handle-pill" data-copy-handle="${esc(c.handle)}" title="Copy secret handle">@${esc(c.handle)}</span>` : ""}</p>
            <div class="small muted">${esc(c.kind)}${c.copy_count ? ` · copied ×${c.copy_count}` : ""} · ${esc((c.updated_at || "").slice(0, 16).replace("T", " "))}</div>
          </div>
          <div class="card-actions">
            ${isSecret ? `<button class="btn sm ghost" data-reveal-clip="${c.id}">${revealed ? "Hide" : "Show"}</button>` : `<button class="btn sm ghost" data-qr-clip="${c.id}" title="Show QR">QR</button>`}
            <button class="btn sm primary" data-copy-clip="${c.id}">Copy</button>
            <button class="btn sm ghost" data-edit-clip="${c.id}">Edit</button>
          </div>
        </div>
        ${bodyHTML}
        <div>${renderTags(c.tags)}</div>
      </div>`;
  }

  function taskRowHTML(t) {
    const now = new Date();
    const hhmm = `${String(now.getHours()).padStart(2, "0")}:${String(now.getMinutes()).padStart(2, "0")}`;
    const isOverdue = !t.done && t.due_date && (
      t.due_date < todayISO() || (t.due_date === todayISO() && t.due_time && t.due_time < hhmm)
    );
    const dueLabel = [t.due_date, t.due_time].filter(Boolean).join(" ");
    const dueBadge = dueLabel
      ? `<span class="badge ${isOverdue ? "high" : "warn"}">${isOverdue ? "Overdue · " : ""}${esc(dueLabel)}</span>`
      : "";
    const prioBadge = t.priority === "high" ? `<span class="badge high">High</span>` : t.priority === "low" ? `<span class="badge low">Low</span>` : "";
    const recBadge = t.recurrence && t.recurrence !== "none" ? `<span class="badge">↻ ${esc(t.recurrence)}</span>` : "";
    const personBadge = t.person_name ? `<span class="tag" data-jump-person="${t.person_id}" style="cursor:pointer">@${esc(t.person_name)}</span>` : "";
    return `
      <div class="task-row${t.done ? " done" : ""}">
        <input type="checkbox" ${t.done ? "checked" : ""} data-toggle-task="${t.id}" />
        <div class="task-main">
          <div class="task-title">${esc(t.title)}</div>
          ${t.notes ? `<div class="small muted">${esc(t.notes)}</div>` : ""}
          <div class="row" style="gap:4px;margin-top:3px">${dueBadge}${prioBadge}${recBadge}${personBadge}</div>
        </div>
        <div class="row" style="gap:4px;flex-shrink:0">
          <button type="button" class="btn sm ghost" data-share-task="${t.id}" title="Share task">Share</button>
          <button type="button" class="btn sm ghost" data-edit-task="${t.id}">Edit</button>
        </div>
      </div>`;
  }

  function habitDotsHTML(h) {
    const set = new Set(h.recent || []);
    const dots = [];
    for (let i = 13; i >= 0; i--) {
      const ds = todayISO(-i);
      dots.push(`<span class="habit-dot${set.has(ds) ? " on" : ""}" title="${ds}"></span>`);
    }
    return dots.join("");
  }

  function shortMime(m) {
    const s = String(m || "").toLowerCase();
    if (s.includes("android.package-archive")) return "APK";
    if (s.includes("wordprocessingml")) return "DOCX";
    if (s.includes("spreadsheetml")) return "XLSX";
    if (s.includes("presentationml")) return "PPTX";
    if (s.includes("epub+zip")) return "EPUB";
    if (s.includes("java-archive")) return "JAR";
    if (s === "application/pdf") return "PDF";
    if (s === "application/zip") return "ZIP";
    if (s === "application/octet-stream") return "FILE";
    return s.split(";")[0] || "file";
  }

  function fileRowHTML(f, withDelete = true, opts = {}) {
    const isImg = (f.mime_type || "").startsWith("image/");
    const thumb = isImg
      ? `<img class="file-thumb" src="/api/files/${f.id}/raw" alt="${esc(f.orig_name)}" loading="lazy" decoding="async" style="cursor:zoom-in" data-zoom-file="/api/files/${f.id}/raw" data-zoom-name="${esc(f.orig_name)}" />`
      : `<div class="file-thumb" style="display:grid;place-items:center;font-size:18px;color:var(--muted)">📄</div>`;
    const folderLabel = opts.folderLabel || f.folder || "";
    const folderChip = folderLabel ? `<span class="file-folder-chip">📁 ${esc(folderLabel)}</span>` : "";
    return `
      <div class="card row file-card">
        ${thumb}
        <div class="file-info">
          <div class="card-title file-name">${esc(f.orig_name)}</div>
          <div class="small muted file-meta">${fmtBytes(f.size_bytes)} · ${esc(shortMime(f.mime_type))} · ${esc((f.created_at || "").slice(0, 10))} ${folderChip}</div>
          ${f.notes ? `<div class="small muted file-meta">${esc(f.notes)}</div>` : ""}
        </div>
        <div class="card-actions file-actions">
          ${opts.withMove ? `<button type="button" class="btn sm" data-move-file="${f.id}" title="Move to folder / rename / edit note">📁 Move</button>` : ""}
          <button type="button" class="btn sm" data-share-file="${f.id}" title="${f.size_bytes > 20 * 1024 * 1024 ? "Public links capped at 20 MB" : "Share embed link"}">🔗 Share</button>
          <a class="btn sm" href="/api/files/${f.id}/raw?dl=1">Download</a>
          ${withDelete ? `<button class="btn sm danger" data-del-file="${f.id}">✕</button>` : ""}
        </div>
      </div>`;
  }

  // AI LIMIT RESET SCHEDULER (configurable provider + rolling window + weekly reset)
  const AI_LIMIT_PRESETS = [
    { name: "Claude", hours: 5 },
    { name: "ChatGPT", hours: 3 },
    { name: "Gemini", hours: 5 },
    { name: "Cursor", hours: 24 },
    { name: "GitHub Copilot", hours: 24 },
    { name: "Perplexity", hours: 4 },
  ];
  const DOW_SHORT = ["", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun"];
  const DOW_LONG = ["Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday", "Sunday"];

  function fmtWhen(iso) {
    if (!iso) return "";
    const d = new Date(iso);
    if (isNaN(d.getTime())) return "";
    return d.toLocaleString(undefined, { weekday: "short", day: "numeric", month: "short", hour: "2-digit", minute: "2-digit" });
  }

  function fmtDur(sec, style = "full") {
    sec = Math.max(0, Math.ceil(Number(sec) || 0));
    const d = Math.floor(sec / 86400); sec -= d * 86400;
    const h = Math.floor(sec / 3600); sec -= h * 3600;
    const m = Math.floor(sec / 60); const s = sec - m * 60;
    const ss = String(s).padStart(2, "0");
    if (style === "hms") return `${h}h ${String(m).padStart(2, "0")}m ${ss}s`;
    if (d > 0) return `${d}d ${h}h ${String(m).padStart(2, "0")}m`;
    if (h > 0) return `${h}h ${String(m).padStart(2, "0")}m ${ss}s`;
    return `${m}m ${ss}s`;
  }

  function tickCountdowns() {
    const now = Date.now() + (state.limitsSkewMs || 0);
    $$("[data-until]").forEach((node) => {
      const targetMs = Date.parse(node.dataset.until);
      if (isNaN(targetMs)) return;
      const left = Math.ceil((targetMs - now) / 1000);
      if (left > 0) {
        node.textContent = fmtDur(left, node.dataset.untilFmt || "full");
        return;
      }
      node.textContent = node.dataset.untilDone || "now";
      if (node.dataset.autoRefresh && !state.limitRefreshDone.has(node.dataset.until)) {
        state.limitRefreshDone.add(node.dataset.until);
        setTimeout(() => {
          if (state.tab === "home") renderHome();
          else if (state.tab === "limits") renderLimits();
        }, 900);
      }
    });
  }

  function limitsCardHTML(l) {
    if (!l) return "";
    const provider = l.provider || "AI Quota";
    const winH = Number(l.window_hours || 5);
    let weekly;
    if (l.weekly_configured) {
      weekly = `
        <div class="limit-big" data-until="${esc(l.weekly_reset_at)}" data-until-done="Reset now" data-auto-refresh="1">…</div>
        <div class="small muted">Next reset ${esc(fmtWhen(l.weekly_reset_at))} · every ${esc(DOW_SHORT[l.weekly_day] || "")} ${esc(l.weekly_time)}</div>`;
    } else {
      weekly = `
        <div class="limit-big muted" style="font-size:18px">Not set</div>
        <div class="small muted">Set the weekly reset day &amp; time once — it repeats weekly.</div>`;
    }
    let five;
    if (l.five_hour_active) {
      five = `
        <div class="limit-big ok" data-until="${esc(l.five_hour_reset_at)}" data-until-fmt="hms" data-until-done="Window clear" data-auto-refresh="1">…</div>
        <div class="small muted">Started ${esc(fmtWhen(l.five_hour_started_at))} · resets ${esc(fmtWhen(l.five_hour_reset_at))}</div>`;
    } else if (l.five_hour_expired) {
      five = `
        <div class="limit-big ok">Ready</div>
        <div class="small muted">Last window ended ${esc(fmtWhen(l.five_hour_reset_at))}</div>`;
    } else {
      five = `
        <div class="limit-big muted" style="font-size:18px">Idle</div>
        <div class="small muted">Tap when you start a session or hit the ${winH}h cap.</div>`;
    }
    return `
      <div class="card">
        <div class="section-head"><h3>⏳ ${esc(provider)} Reset Schedule</h3><button class="btn sm ghost" data-goto="limits">Configure →</button></div>
        <div class="grid cols-2">
          <div class="limit-box">
            <div class="row-between"><span class="small muted">Weekly limit resets</span><span class="badge">weekly</span></div>
            ${weekly}
          </div>
          <div class="limit-box">
            <div class="row-between"><span class="small muted">${winH}-hour limit window</span><span class="badge ${l.five_hour_active ? "ok" : "low"}">${l.five_hour_active ? "active" : l.five_hour_expired ? "clear" : "idle"}</span></div>
            ${five}
            <div class="row" style="margin-top:4px">
              <button class="btn sm primary" data-limit-start>${l.five_hour_active ? `↻ Restart ${winH}h window` : `▶ Start ${winH}h window`}</button>
              <button class="btn sm ghost" data-limit-manual>✎ Manual</button>
              ${l.five_hour_active || l.five_hour_expired ? `<button class="btn sm ghost" data-limit-clear>Clear</button>` : ""}
            </div>
          </div>
        </div>
      </div>`;
  }

  function limitEventHTML(ev) {
    const kindLabel = ev.kind === "weekly" ? "Weekly" : ev.kind === "config" ? "Config" : "Window";
    const actionLabel = ev.action === "start" ? "window started" : ev.action === "manual" ? "window set manually" : ev.action === "clear" ? "window cleared" : ev.action === "schedule" ? "schedule updated" : ev.action === "config" ? "tracker updated" : ev.action;
    const resetLine = ev.reset_at
      ? `<div class="small muted">${ev.action === "schedule" ? "Next reset" : "Resets"}: ${esc(fmtWhen(ev.reset_at))}${ev.note ? ` · ${esc(ev.note)}` : ""}</div>`
      : ev.note ? `<div class="small muted">${esc(ev.note)}</div>` : "";
    return `
      <div class="timeline-item ${ev.kind === "weekly" ? "gift" : "chat"}">
        <strong>${esc(kindLabel)}</strong> <span class="small muted">${esc(actionLabel)} · ${esc(fmtWhen(ev.at))}</span>
        ${resetLine}
      </div>`;
  }

  function toLocalInput(ms) {
    const d = new Date(ms);
    const p = (n) => String(n).padStart(2, "0");
    return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}T${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}`;
  }

  function parseLocalInput(v) {
    const m = String(v || "").match(/^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2})(?::(\d{2}))?/);
    if (!m) return NaN;
    return new Date(Number(m[1]), Number(m[2]) - 1, Number(m[3]), Number(m[4]), Number(m[5]), Number(m[6] || 0)).getTime();
  }

  async function openFiveHourModal(onDone) {
    let l;
    try {
      l = await api("/api/limits");
    } catch (err) { toast(err.message); return; }
    state.limitsSkewMs = Date.parse(l.server_now) - Date.now();
    const winH = Number(l.window_hours || 5);
    const WINDOW_MS = winH * 3600 * 1000;
    const nowMs = () => Date.now() + (state.limitsSkewMs || 0);
    const initialStartMs = l.five_hour_active && l.five_hour_started_at ? Date.parse(l.five_hour_started_at) : nowMs();

    openModal(`Set ${winH}h window manually`, `
      <form id="f5-form" class="form-stack">
        <div class="small muted">Forgot when your session started? Enter the start time <em>or</em> how much time is left — both stay in sync. The reset is always start + ${winH} hours.</div>
        <label>Window started at
          <input type="datetime-local" id="f5-start" step="1" value="${esc(toLocalInput(initialStartMs))}" />
        </label>
        <div class="form-row">
          <label>Hours left <input type="number" id="f5-h" min="0" max="${winH}" step="1" value="0" /></label>
          <label>Minutes left <input type="number" id="f5-m" min="0" max="59" step="1" value="0" /></label>
        </div>
        <div class="small muted" id="f5-preview"></div>
        <div class="modal-actions">
          <button type="button" class="btn ghost" id="f5-cancel">Cancel</button>
          <button type="submit" class="btn primary">Save ${winH}h anchor</button>
        </div>
      </form>`, (root) => {
      const startEl = $("#f5-start", root);
      const hEl = $("#f5-h", root);
      const mEl = $("#f5-m", root);
      const prev = $("#f5-preview", root);

      const paint = (resetMs, valid, msg) => {
        if (!valid) { prev.innerHTML = `<span style="color:var(--warn)">${esc(msg || "Enter a valid start time or time left.")}</span>`; return; }
        const leftMs = resetMs - nowMs();
        if (leftMs <= 0) { prev.innerHTML = `<span style="color:var(--warn)">That time has already passed — pick a later start or more time left.</span>`; return; }
        prev.innerHTML = `Resets <strong>${esc(fmtWhen(new Date(resetMs).toISOString()))}</strong> · <strong>${esc(fmtDur(Math.ceil(leftMs / 1000), "hms"))}</strong> left`;
      };

      const setLeftInputs = (leftMs) => {
        const totalMin = Math.max(0, Math.ceil(leftMs / 60000));
        const h = Math.min(winH, Math.floor(totalMin / 60));
        const m = totalMin >= winH * 60 ? 0 : totalMin % 60;
        hEl.value = h;
        mEl.value = m;
      };

      const fromStart = () => {
        const ms = parseLocalInput(startEl.value);
        if (isNaN(ms)) { paint(0, false); return; }
        const resetMs = ms + WINDOW_MS;
        const leftMs = resetMs - nowMs();
        if (leftMs <= 0) { hEl.value = 0; mEl.value = 0; paint(resetMs, false); return; }
        if (ms > nowMs() + 60000) { setLeftInputs(WINDOW_MS); paint(resetMs, false, "Start time can't be in the future."); return; }
        setLeftInputs(Math.min(leftMs, WINDOW_MS));
        paint(resetMs, true);
      };

      const fromLeft = () => {
        const h = Number(hEl.value || 0);
        const m = Number(mEl.value || 0);
        if (!Number.isFinite(h) || !Number.isFinite(m) || h < 0 || m < 0 || m > 59 || h > winH || (h === winH && m > 0)) {
          paint(0, false, `Time left must be between 1 minute and ${winH} hours.`);
          return;
        }
        const leftMs = (h * 60 + m) * 60000;
        if (leftMs <= 0) { paint(0, false, "Time left must be at least 1 minute."); return; }
        const startMs = nowMs() - (WINDOW_MS - leftMs);
        startEl.value = toLocalInput(startMs);
        paint(nowMs() + leftMs, true);
      };

      fromStart();
      startEl.oninput = fromStart;
      hEl.oninput = fromLeft;
      mEl.oninput = fromLeft;
      $("#f5-cancel", root).onclick = closeModal;
      $("#f5-form", root).onsubmit = async (e) => {
        e.preventDefault();
        const ms = parseLocalInput(startEl.value);
        if (isNaN(ms)) { toast("Invalid start time"); return; }
        if (ms + WINDOW_MS <= nowMs()) { toast(`That ${winH}-hour window already ended`); return; }
        if (ms > nowMs() + 60000) { toast("Start time can't be in the future"); return; }
        try {
          await api("/api/limits/five-hour", { method: "POST", body: { action: "set", started_at: new Date(ms).toISOString() } });
          closeModal();
          toast(`${winH}h anchor saved`);
          if (onDone) onDone();
        } catch (err) { toast(err.message); }
      };
    });
  }

  function bindLimitActions(root, refresh) {
    $$("[data-limit-start]", root).forEach((b) => (b.onclick = async () => {
      try {
        await api("/api/limits/five-hour", { method: "POST", body: { action: "start" } });
        toast("Session window started");
        refresh();
      } catch (err) { toast(err.message); }
    }));
    $$("[data-limit-manual]", root).forEach((b) => (b.onclick = () => openFiveHourModal(refresh)));
    $$("[data-limit-clear]", root).forEach((b) => (b.onclick = async () => {
      try {
        await api("/api/limits/five-hour", { method: "POST", body: { action: "clear" } });
        toast("Window cleared");
        refresh();
      } catch (err) { toast(err.message); }
    }));
  }

  // HOME / TODAY
  async function renderHome() {
    const el = $("#content");
    el.innerHTML = `<div class="empty">Loading…</div>`;
    const data = await api("/api/overview");
    if (data.limits && data.limits.server_now) state.limitsSkewMs = Date.parse(data.limits.server_now) - Date.now();
    state.currency = (data.settings && data.settings.currency) || "IDR";
    const s = data.stats || {};
    const clipMap = new Map((data.clips || []).map((c) => [c.id, c]));
    const taskMap = new Map((data.open_tasks || []).map((t) => [t.id, t]));
    const debtTotals = data.debt_totals || [];
    const primaryDebt = debtTotals[0];
    const debtDisplay = primaryDebt
      ? `${primaryDebt.net >= 0 ? "+" : ""}${fmtMoney(primaryDebt.net, primaryDebt.currency)}`
      : "0";

    const money = data.money || {};
    const moneyNet = Number(money.net || 0);
    const moneyDisplay = `${moneyNet >= 0 ? "+" : ""}${fmtMoney(moneyNet, money.currency || state.currency)}`;

    const ownerSet = Boolean(data.settings?.owner && data.settings.owner !== "Me");
    const hasPeople = Number(s.people || 0) > 0;
    const hasActivity = ((data.clips || []).length > 0 || Number(s.tasks_open || 0) > 0);
    const notifGranted = typeof Notification !== "undefined" && Notification.permission === "granted";
    const onboardDoneCount = [ownerSet, hasPeople, hasActivity, notifGranted].filter(Boolean).length;
    const showOnboard = data.settings?.onboarding_done !== "1" && onboardDoneCount < 4;
    const onboardHTML = showOnboard ? `
      <div class="card onboard-card">
        <div class="section-head">
          <div>
            <h3 style="margin:0">Welcome to Sudut · Getting started (${onboardDoneCount}/4)</h3>
            <div class="small muted">Quick checklist to make this corner yours.</div>
          </div>
          <button type="button" class="btn xs ghost" id="onboard-dismiss">Dismiss</button>
        </div>
        <div class="onboard-list">
          <div class="onboard-step${ownerSet ? " done" : ""}">
            <span class="onboard-step-info"><span class="onboard-check">${ownerSet ? "✓" : "1"}</span><span>Set your display name</span></span>
            ${ownerSet ? "" : `<button type="button" class="btn xs primary" id="ob-name">Set</button>`}
          </div>
          <div class="onboard-step${hasPeople ? " done" : ""}">
            <span class="onboard-step-info"><span class="onboard-check">${hasPeople ? "✓" : "2"}</span><span>Add a person or Invite QR</span></span>
            ${hasPeople ? "" : `<button type="button" class="btn xs" id="ob-people">Open</button>`}
          </div>
          <div class="onboard-step${hasActivity ? " done" : ""}">
            <span class="onboard-step-info"><span class="onboard-check">${hasActivity ? "✓" : "3"}</span><span>Save a first clip or task</span></span>
            ${hasActivity ? "" : `<button type="button" class="btn xs" id="ob-clip">Focus</button>`}
          </div>
          <div class="onboard-step${notifGranted ? " done" : ""}">
            <span class="onboard-step-info"><span class="onboard-check">${notifGranted ? "✓" : "4"}</span><span>Enable chat alerts</span></span>
            ${notifGranted ? "" : `<button type="button" class="btn xs" id="ob-push">Setup</button>`}
          </div>
        </div>
      </div>` : "";

    el.innerHTML = `
      ${onboardHTML}
      <div class="card quick-box">
        <div class="section-head"><h3>Quick Clip / Paste Shelf</h3><span class="small muted">${esc(data.today)} · Journal streak: ${s.journal_streak ?? 0}d</span></div>
        <form id="quick-clip-form" class="quick-box">
          <div class="quick-row"><textarea id="qc-text" placeholder="Paste text, link, command, or secret to grab on your other device…" required></textarea></div>
          <div class="quick-row">
            <input id="qc-title" type="text" placeholder="Optional title" />
            <input id="qc-tags" type="text" placeholder="tags, comma, separated" />
            <label class="check-label small" style="padding:0 4px"><input id="qc-secret" type="checkbox" /> Secret</label>
            <button type="submit" class="btn primary">Save</button>
          </div>
        </form>
      </div>

      <div class="grid cols-5">
        <div class="card stat-card ${s.catchup_due > 0 ? "alert" : ""}" data-goto="people"><div class="num">${s.people ?? 0}</div><div class="lbl">People${s.catchup_due > 0 ? ` (${s.catchup_due} due)` : ""}</div></div>
        <div class="card stat-card" data-goto="notes"><div class="num">${s.journal_streak ?? 0}d</div><div class="lbl">Journal streak</div></div>
        <div class="card stat-card ${s.tasks_due > 0 ? "alert" : ""}" data-goto="tasks"><div class="num">${s.tasks_open ?? 0}</div><div class="lbl">Open tasks${s.tasks_due > 0 ? ` (${s.tasks_due} due)` : ""}</div></div>
        <div class="card stat-card ${moneyNet >= 0 ? "ok" : "danger"}" data-goto="money"><div class="num" style="font-size:16px">${esc(moneyDisplay)}</div><div class="lbl">Month net (${money.tx_count ?? 0} tx)</div></div>
        <div class="card stat-card ${primaryDebt ? (primaryDebt.net >= 0 ? "ok" : "danger") : ""}" data-goto="debts"><div class="num" style="font-size:16px">${esc(debtDisplay)}</div><div class="lbl">Net IOUs (${s.debts_open ?? 0} open)</div></div>
      </div>

      ${limitsCardHTML(data.limits)}

      ${(data.upcoming_bills || []).length ? `
        <div class="card">
          <div class="section-head"><h3>Upcoming Bills (14d)</h3><button class="btn sm ghost" id="home-bills-btn">Subscriptions →</button></div>
          <div class="grid cols-2">
            ${data.upcoming_bills.slice(0, 4).map((b) => `
              <div class="row-between" style="padding:6px 8px;background:var(--surface-2);border-radius:8px">
                <div>
                  <strong>${esc(b.name)}</strong> <span class="badge ${b.days_until <= 0 ? "high" : "warn"}">${b.days_until < 0 ? `${-b.days_until}d overdue` : b.days_until === 0 ? "Due today" : `in ${b.days_until}d`}</span>
                  <div class="small muted">${esc(fmtMoney(b.amount, b.currency))} · ${esc(b.cycle)} · ${esc(b.next_due)}</div>
                </div>
                <button class="btn xs ok" data-pay-bill="${b.id}">Paid</button>
              </div>`).join("")}
          </div>
        </div>` : ""}

      ${(data.qr_codes || []).length ? `
        <div class="card">
          <div class="section-head"><h3>Active QR Codes</h3><button class="btn sm ghost" data-goto="qr">QR Saver →</button></div>
          <div class="grid cols-2">
            ${data.qr_codes.slice(0, 4).map((q) => qrCardHTML(q)).join("")}
          </div>
        </div>` : ""}

      ${(data.habits || []).length ? `
        <div class="card">
          <div class="section-head"><h3>Daily Habits</h3><button class="btn sm ghost" data-goto="settings">Manage →</button></div>
          <div class="habit-strip">
            ${data.habits.map((h) => `
              <div class="habit-card${h.done_today ? " done" : ""}" data-toggle-habit="${h.id}">
                <div class="row-between">
                  <strong>${esc(h.icon)} ${esc(h.name)}</strong>
                  <span class="small muted">${h.streak > 0 ? `🔥 ${h.streak}d` : h.done_today ? "✓" : ""}</span>
                </div>
                <div class="habit-dots">${habitDotsHTML(h)}</div>
              </div>`).join("")}
          </div>
        </div>` : ""}

      <div class="grid cols-2">
        <div class="card">
          <div class="section-head"><h3>Upcoming Birthdays & Dates</h3><button class="btn sm ghost" data-goto="people">People →</button></div>
          ${(data.events || []).length
            ? data.events.slice(0, 6).map((ev) => `
                <div class="timeline-item ${ev.kind === "birthday" ? "gift" : "chat"}" style="cursor:pointer" data-jump-person="${ev.person_id}">
                  <strong>${ev.kind === "birthday" ? "🎂" : "📅"} ${esc(ev.name)}</strong> <span class="small muted">· ${esc(ev.label)}</span>
                  <div class="small muted">${esc(ev.date)} · ${ev.days_away === 0 ? "Today!" : `in ${ev.days_away}d`}</div>
                </div>`).join("")
            : `<div class="small muted">No upcoming dates in the next 45 days.</div>`}
        </div>

        <div class="card">
          <div class="section-head"><h3>Time to Catch Up</h3><button class="btn sm ghost" id="home-overdue-btn">Overdue →</button></div>
          ${(data.catchups || []).length
            ? data.catchups.map((p) => `
                <div class="row-between" style="padding:6px 0;border-bottom:1px solid var(--border)">
                  <div class="row" style="cursor:pointer" data-jump-person="${p.id}">
                    ${avatarHTML(p)}
                    <div>
                      <strong>${esc(p.name)}</strong>
                      <div class="small muted">${p.days_since_talk != null ? `${p.days_since_talk}d ago` : "Never logged"} · every ${p.touch_every_days}d</div>
                    </div>
                  </div>
                  <button class="btn sm ok" data-quick-log="${p.id}">Log</button>
                </div>`).join("")
            : `<div class="small muted">All caught up! Set "Stay in touch every N days" on a person's profile to get reminders here.</div>`}
        </div>
      </div>

      <div class="grid cols-2">
        <div class="card">
          <div class="section-head"><h3>Open Tasks</h3><button class="btn sm primary" id="home-new-task">+ Task</button></div>
          <div class="grid">
            ${(data.open_tasks || []).length
              ? data.open_tasks.slice(0, 5).map(taskRowHTML).join("")
              : `<div class="small muted">All clear!</div>`}
          </div>
        </div>

        <div class="card">
          <div class="section-head"><h3>Today's Journal</h3><button class="btn sm primary" id="home-new-note">+ Entry</button></div>
          ${(data.today_notes || []).length
            ? data.today_notes.slice(0, 3).map((n) => `
                <div class="timeline-item" style="cursor:pointer" data-goto="notes">
                  <strong>${n.mood ? esc(MOODS[n.mood] || "") + " " : ""}${esc(n.title || "Entry")}</strong>
                  <div class="md-body small note-clamp">${renderMD(n.body)}</div>
                </div>`).join("")
            : `<div class="small muted">Nothing written yet for ${esc(data.today)}.</div>`}
        </div>
      </div>

      <div>
        <div class="section-head"><h3>Latest Clips</h3><button class="btn sm ghost" data-goto="clips">All →</button></div>
        <div class="grid cols-2">
          ${(data.clips || []).length ? data.clips.slice(0, 4).map(compactClipRowHTML).join("") : `<div class="card empty">No clips saved yet.</div>`}
        </div>
      </div>
    `;

    $$("[data-goto]", el).forEach((b) => (b.onclick = () => switchTab(b.dataset.goto)));
    if ($("#onboard-dismiss")) $("#onboard-dismiss").onclick = async () => {
      await api("/api/settings", { method: "PUT", body: { onboarding_done: "1" } }).catch(() => {});
      renderHome();
    };
    if ($("#ob-name")) $("#ob-name").onclick = () => { state.settingsTab = "general"; switchTab("settings"); };
    if ($("#ob-people")) $("#ob-people").onclick = () => switchTab("people");
    if ($("#ob-clip")) $("#ob-clip").onclick = () => $("#qc-text")?.focus();
    if ($("#ob-push")) $("#ob-push").onclick = () => { state.chatToolsOpen = true; switchTab("chat"); };
    $("#home-overdue-btn").onclick = () => { state.peopleRel = "overdue"; switchTab("people"); };
    if ($("#home-bills-btn")) $("#home-bills-btn").onclick = () => { state.moneyView = "subs"; switchTab("money"); };
    $$("[data-pay-bill]", el).forEach((b) => {
      b.onclick = async () => {
        const res = await api(`/api/subscriptions/${b.dataset.payBill}/pay`, { method: "POST" });
        toast(res.money_tx ? `Paid & logged to Money! Next: ${res.subscription.next_due}` : `Paid! Next: ${res.subscription.next_due}`);
        renderHome();
      };
    });
    $("#home-new-task").onclick = () => openTaskModal(null, renderHome);
    $("#home-new-note").onclick = () => openNoteModal(null, renderHome);
    $$("[data-toggle-habit]", el).forEach((c) => {
      c.onclick = async () => {
        await api(`/api/habits/${c.dataset.toggleHabit}/toggle`, { method: "POST", body: { date: todayISO() } });
        renderHome();
      };
    });
    $$("[data-jump-person]", el).forEach((n) => {
      n.onclick = () => { state.personTab = "timeline"; switchTab("person-detail", { personId: Number(n.dataset.jumpPerson) }); };
    });
    $$("[data-quick-log]", el).forEach((b) => {
      b.onclick = () => openInteractionModal(Number(b.dataset.quickLog), null, renderHome);
    });
    $("#quick-clip-form").onsubmit = async (e) => {
      e.preventDefault();
      await api("/api/clips", {
        method: "POST",
        body: {
          title: $("#qc-title").value,
          content: $("#qc-text").value,
          tags: $("#qc-tags").value,
          is_secret: $("#qc-secret").checked,
        },
      });
      toast("Clip saved");
      renderHome();
    };
    bindClipActions(el, clipMap, renderHome);
    bindTaskActions(el, taskMap, renderHome);
    bindQRActions(el, new Map((data.qr_codes || []).map((q) => [q.id, q])), renderHome);
    bindLimitActions(el, renderHome);
    tickCountdowns();
  }

  // LIMITS
  async function renderLimits() {
    const el = $("#content");
    el.innerHTML = `<div class="empty">Loading…</div>`;
    const l = await api("/api/limits");
    state.limitsSkewMs = Date.parse(l.server_now) - Date.now();
    const provider = l.provider || "AI Quota";
    const winH = Number(l.window_hours || 5);
    const selDay = l.weekly_configured ? l.weekly_day : 1;
    const selTime = l.weekly_configured ? l.weekly_time : "07:00";
    const dayOpts = DOW_LONG.map((name, i) => `<option value="${i + 1}" ${selDay === i + 1 ? "selected" : ""}>${name}</option>`).join("");

    let weeklyStatus;
    if (l.weekly_configured) {
      weeklyStatus = `
        <div class="limit-box">
          <div class="row-between"><span class="small muted">Time until weekly reset</span><span class="badge">${esc(DOW_SHORT[l.weekly_day])} ${esc(l.weekly_time)}</span></div>
          <div class="limit-big" data-until="${esc(l.weekly_reset_at)}" data-until-done="Reset now" data-auto-refresh="1">…</div>
          <div class="small muted">Next reset: <strong>${esc(fmtWhen(l.weekly_reset_at))}</strong><br/>Previous reset: ${esc(fmtWhen(l.weekly_prev_reset_at))}</div>
        </div>`;
    } else {
      weeklyStatus = `<div class="limit-box"><div class="small muted">No weekly schedule yet — pick the day and time your ${esc(provider)} weekly limit resets.</div></div>`;
    }

    let fiveStatus;
    if (l.five_hour_active) {
      fiveStatus = `
        <div class="row-between"><span class="small muted">Time until ${winH}-hour reset</span><span class="badge ok">active</span></div>
        <div class="limit-big ok" data-until="${esc(l.five_hour_reset_at)}" data-until-fmt="hms" data-until-done="Window clear" data-auto-refresh="1">…</div>
        <div class="small muted">Started: <strong>${esc(fmtWhen(l.five_hour_started_at))}</strong><br/>Resets: <strong>${esc(fmtWhen(l.five_hour_reset_at))}</strong></div>`;
    } else if (l.five_hour_expired) {
      fiveStatus = `
        <div class="row-between"><span class="small muted">${winH}-hour window</span><span class="badge ok">clear</span></div>
        <div class="limit-big ok">Ready</div>
        <div class="small muted">Last window ended: ${esc(fmtWhen(l.five_hour_reset_at))}</div>`;
    } else {
      fiveStatus = `
        <div class="row-between"><span class="small muted">${winH}-hour window</span><span class="badge low">idle</span></div>
        <div class="limit-big muted" style="font-size:18px">Not started</div>
        <div class="small muted">Tap the button when you start a session or hit the ${winH}-hour cap; the reset is ${winH} hours later.</div>`;
    }

    const events = l.events || [];
    el.innerHTML = `
      <div class="card form-stack">
        <div class="section-head"><h3 style="margin:0">AI Provider &amp; Window</h3><span class="badge">${esc(provider)} · ${winH}h</span></div>
        <div class="limit-presets">
          ${AI_LIMIT_PRESETS.map((pr) => `<button type="button" class="pill${provider === pr.name && winH === pr.hours ? " active" : ""}" data-preset-name="${esc(pr.name)}" data-preset-hrs="${pr.hours}">${esc(pr.name)} (${pr.hours}h)</button>`).join("")}
        </div>
        <form id="limit-cfg-form" class="quick-row">
          <input name="provider" id="lim-provider-in" value="${esc(provider)}" maxlength="40" placeholder="Custom AI name (e.g. Claude Pro)" required />
          <label class="row small muted" style="gap:6px;flex-wrap:nowrap">Window
            <input name="window_hours" id="lim-hours-in" type="number" min="1" max="72" value="${winH}" style="width:74px" required />
            hrs
          </label>
          <button class="btn primary sm" type="submit">Save Tracker</button>
        </form>
      </div>

      <div class="grid cols-2">
        <div class="card form-stack">
          <h3>⏳ Weekly limit schedule</h3>
          ${weeklyStatus}
          <form id="weekly-form" class="form-stack">
            <div class="form-row">
              <label>Reset day <select name="day">${dayOpts}</select></label>
              <label>Reset time <input type="time" name="time" value="${esc(selTime)}" required /></label>
            </div>
            <div class="row">
              <button class="btn primary sm" type="submit">Save weekly schedule</button>
              <span class="small muted">Repeats every week · server time</span>
            </div>
          </form>
        </div>

        <div class="card form-stack">
          <h3>⚡ ${winH}-hour limit window</h3>
          <div class="limit-box">${fiveStatus}</div>
          <div class="row">
            <button class="btn primary sm" data-limit-start>${l.five_hour_active ? `↻ Restart ${winH}h window now` : `▶ Start ${winH}h window now`}</button>
            <button class="btn ghost sm" data-limit-manual>✎ Set started / time left</button>
            <button class="btn ghost sm" data-limit-clear>Clear window</button>
          </div>
          <div class="small muted">Manual reset timer for any AI subscription — it counts down from the anchor you set (no live API key or scraping needed).</div>
        </div>
      </div>

      <div class="card">
        <div class="section-head"><h3>Reset history</h3><span class="small muted">${events.length} recent</span></div>
        ${events.length ? events.map(limitEventHTML).join("") : `<div class="small muted">No events yet.</div>`}
      </div>
    `;

    $$("[data-preset-name]", el).forEach((b) => (b.onclick = async () => {
      try {
        await api("/api/limits/config", { method: "PUT", body: { provider: b.dataset.presetName, window_hours: Number(b.dataset.presetHrs) } });
        toast(`Switched tracker to ${b.dataset.presetName} (${b.dataset.presetHrs}h)`);
        renderLimits();
      } catch (err) { toast(err.message); }
    }));
    $("#limit-cfg-form").onsubmit = async (e) => {
      e.preventDefault();
      try {
        await api("/api/limits/config", { method: "PUT", body: { provider: $("#lim-provider-in").value.trim(), window_hours: Number($("#lim-hours-in").value) } });
        toast("AI limit tracker saved");
        renderLimits();
      } catch (err) { toast(err.message); }
    };
    $("#weekly-form").onsubmit = async (e) => {
      e.preventDefault();
      const fd = new FormData(e.target);
      try {
        await api("/api/limits/weekly", { method: "PUT", body: { day: Number(fd.get("day")), time: String(fd.get("time")).slice(0, 5) } });
        toast("Weekly schedule saved");
        renderLimits();
      } catch (err) { toast(err.message); }
    };
    bindLimitActions(el, renderLimits);
    tickCountdowns();
  }

  // CLIPS
  async function renderClips(query = "") {
    const el = $("#content");
    const params = new URLSearchParams();
    if (query) params.set("q", query);
    if (state.clipKind && state.clipKind !== "all") params.set("kind", state.clipKind);
    const items = await api("/api/clips" + (params.toString() ? `?${params}` : ""));
    if (state.clipKind === "secret") {
      try {
        const meta = await api("/api/secrets");
        state.vaultEncrypted = !!meta.vault_encrypted;
      } catch { /* ignore */ }
    }
    const map = new Map(items.map((c) => [c.id, c]));
    el.innerHTML = `
      <div class="subtabs">
        <button class="active" data-goto-clips>Clips</button>
        <button data-goto-bm>Bookmarks / Read Later</button>
      </div>
      <div class="toolbar">
        <input id="clip-search" type="search" placeholder="Filter clips…" value="${esc(query)}" />
        <button id="new-clip-btn" class="btn primary">+ New Clip</button>
      </div>
      <div class="pills">
        ${["all", "text", "link", "cmd", "code", "secret"].map((k) => `<button class="pill${state.clipKind === k ? " active" : ""}" data-kind="${k}">${k}</button>`).join("")}
      </div>
      ${state.clipKind === "secret" ? `<div class="vault-hint">${state.vaultEncrypted ? "🔐 Vault AES-256-GCM at rest active · values stay masked in UI and referenced only by <code>@handle</code>." : "🛡 UI masked · set <code>PORTAL_VAULT_KEY</code> on the server to encrypt secret clips with AES-256-GCM at rest."}</div>` : ""}
      <div class="grid cols-2">
        ${items.length ? items.map(clipCardHTML).join("") : `<div class="card empty">No clips here.</div>`}
      </div>
    `;
    $$("[data-goto-bm]", el).forEach((b) => (b.onclick = () => switchTab("bookmarks")));
    $$("[data-kind]", el).forEach((b) => (b.onclick = () => { state.clipKind = b.dataset.kind; renderClips($("#clip-search").value); }));
    $("#new-clip-btn").onclick = () => openClipModal(null, () => renderClips($("#clip-search").value));
    $("#clip-search").oninput = (e) => {
      clearTimeout(state.searchTimer);
      state.searchTimer = setTimeout(() => renderClips(e.target.value), 180);
    };
    bindClipActions(el, map, () => renderClips($("#clip-search").value));
  }

  function bindClipActions(root, map, refresh) {
    $$("[data-copy-clip]", root).forEach((b) => {
      b.onclick = async () => {
        const c = map.get(Number(b.dataset.copyClip));
        if (!c) return;
        const ok = await copyText(c.content);
        if (ok) api(`/api/clips/${c.id}/copied`, { method: "POST" }).catch(() => {});
      };
    });
    $$("[data-reveal-clip]", root).forEach((b) => {
      b.onclick = () => {
        const id = Number(b.dataset.revealClip);
        if (state.revealedSecrets.has(id)) state.revealedSecrets.delete(id);
        else state.revealedSecrets.add(id);
        refresh();
      };
    });
    $$("[data-qr-clip]", root).forEach((b) => {
      b.onclick = () => {
        const c = map.get(Number(b.dataset.qrClip));
        if (c) openQRScanModal({ title: c.title || c.kind, payload: c.content, kind: "clip" }, null);
      };
    });
    $$("[data-edit-clip]", root).forEach((b) => {
      b.onclick = () => {
        const c = map.get(Number(b.dataset.editClip));
        if (c) openClipModal(c, refresh);
      };
    });
    $$("[data-copy-handle]", root).forEach((b) => {
      b.onclick = async (e) => {
        e.stopPropagation();
        await copyText(b.dataset.copyHandle);
        toast(`Copied handle: ${b.dataset.copyHandle}`);
      };
    });
  }

  function openClipModal(clip, onDone) {
    const c = clip || { title: "", handle: "", content: "", kind: "", tags: "", pinned: false, is_secret: false };
    openModal(
      clip ? "Edit Clip" : "New Clip",
      `<form id="m-form" class="form-stack">
        <div class="form-row">
          <label>Title <input name="title" value="${esc(c.title)}" placeholder="Optional short label" /></label>
          <label>Secret handle <input name="handle" value="${esc(c.handle || "")}" placeholder="e.g. prod_api_key (optional)" pattern="[a-zA-Z0-9_-]{0,48}" /></label>
        </div>
        <label>Content <textarea name="content" required placeholder="Paste snippet, link, command, or secret…">${esc(c.content)}</textarea></label>
        <div class="form-row">
          <label>Kind
            <select name="kind">
              <option value="" ${c.kind === "" ? "selected" : ""}>Auto-detect</option>
              <option value="text" ${c.kind === "text" ? "selected" : ""}>Text</option>
              <option value="link" ${c.kind === "link" ? "selected" : ""}>Link</option>
              <option value="cmd" ${c.kind === "cmd" ? "selected" : ""}>Command</option>
              <option value="code" ${c.kind === "code" ? "selected" : ""}>Code</option>
              <option value="secret" ${c.kind === "secret" ? "selected" : ""}>Secret (masked)</option>
            </select>
          </label>
          <label>Tags <input name="tags" value="${esc(c.tags)}" placeholder="server, ssh, wifi" /></label>
        </div>
        <div class="row">
          <label class="check-label"><input type="checkbox" name="pinned" ${c.pinned ? "checked" : ""} /> Pin to top</label>
          <label class="check-label"><input type="checkbox" name="is_secret" ${c.is_secret ? "checked" : ""} /> Mask value on screen</label>
        </div>
        <div class="modal-actions">
          ${clip ? `<button type="button" id="m-del" class="btn danger">Delete</button>` : ""}
          <button type="submit" class="btn primary">Save</button>
        </div>
      </form>`,
      (root) => {
        $("#m-form", root).onsubmit = async (e) => {
          e.preventDefault();
          const fd = new FormData(e.target);
          const payload = {
            title: fd.get("title"),
            handle: fd.get("handle"),
            content: fd.get("content"),
            kind: fd.get("kind"),
            tags: fd.get("tags"),
            pinned: fd.get("pinned") === "on",
            is_secret: fd.get("is_secret") === "on" || fd.get("kind") === "secret",
          };
          if (clip) await api(`/api/clips/${clip.id}`, { method: "PUT", body: payload });
          else await api("/api/clips", { method: "POST", body: payload });
          closeModal();
          toast(clip ? "Clip updated" : "Clip saved");
          onDone();
        };
        const del = $("#m-del", root);
        if (del) del.onclick = async () => {
          if (!confirm("Delete this clip?")) return;
          await api(`/api/clips/${clip.id}`, { method: "DELETE" });
          closeModal();
          toast("Clip deleted");
          onDone();
        };
      }
    );
  }

  // BOOKMARKS / READ LATER
  async function renderBookmarks(query = "") {
    const el = $("#content");
    const params = new URLSearchParams({ status: state.bmStatus });
    if (query) params.set("q", query);
    const items = await api(`/api/bookmarks?${params}`);
    const map = new Map(items.map((x) => [x.id, x]));
    el.innerHTML = `
      <div class="subtabs">
        <button data-goto-clips>Clips</button>
        <button class="active">Bookmarks / Read Later</button>
      </div>
      <form id="bm-quick-form" class="card quick-row">
        <input id="bm-url" type="text" placeholder="Paste URL (auto-fetches title)…" required />
        <input id="bm-title" type="text" placeholder="Optional title" style="max-width:220px" />
        <input id="bm-tags" type="text" placeholder="tags" style="max-width:140px" />
        <button type="submit" class="btn primary">Save</button>
      </form>
      <div class="toolbar">
        <div class="pills">
          ${["unread", "read", "all"].map((s) => `<button class="pill${state.bmStatus === s ? " active" : ""}" data-bms="${s}">${s}</button>`).join("")}
        </div>
        <input id="bm-search" type="search" placeholder="Filter bookmarks…" value="${esc(query)}" style="max-width:240px" />
      </div>
      <div class="grid">
        ${items.length
          ? items.map((b) => {
              const href = safeHref(b.url);
              return `
                <div class="card${b.pinned ? " pinned" : ""}" style="${b.read ? "opacity:0.6" : ""}">
                  <div class="card-head">
                    <div style="min-width:0">
                      <p class="card-title">${b.pinned ? "📌 " : ""}${href ? `<a href="${esc(href)}" target="_blank" rel="noopener noreferrer" style="color:var(--accent);text-decoration:none">${esc(b.title)} ↗</a>` : esc(b.title)}</p>
                      <div class="small muted mono" style="overflow:hidden;text-overflow:ellipsis;white-space:nowrap">${esc(b.url)}</div>
                    </div>
                    <div class="card-actions">
                      <button class="btn xs ghost" data-bm-qr="${b.id}">QR</button>
                      <button class="btn xs ghost" data-bm-copy="${b.id}">Copy</button>
                      <button class="btn xs ${b.read ? "ghost" : "ok"}" data-bm-read="${b.id}">${b.read ? "Unread" : "Read"}</button>
                      <button class="btn xs ghost" data-bm-edit="${b.id}">Edit</button>
                    </div>
                  </div>
                  ${b.description ? `<div class="small muted" style="margin-top:4px">${esc(b.description)}</div>` : ""}
                  <div>${renderTags(b.tags)}</div>
                </div>`;
            }).join("")
          : `<div class="card empty">No bookmarks saved here.</div>`}
      </div>
    `;
    $$("[data-goto-clips]", el).forEach((b) => (b.onclick = () => switchTab("clips")));
    $$("[data-bms]", el).forEach((b) => (b.onclick = () => { state.bmStatus = b.dataset.bms; renderBookmarks($("#bm-search").value); }));
    $("#bm-search").oninput = (e) => {
      clearTimeout(state.searchTimer);
      state.searchTimer = setTimeout(() => renderBookmarks(e.target.value), 180);
    };
    $("#bm-quick-form").onsubmit = async (e) => {
      e.preventDefault();
      toast("Saving bookmark…");
      try {
        await api("/api/bookmarks", { method: "POST", body: { url: $("#bm-url").value, title: $("#bm-title").value, tags: $("#bm-tags").value } });
        toast("Bookmark saved!");
        renderBookmarks($("#bm-search").value);
      } catch (err) { toast(err.message); }
    };
    $$("[data-bm-copy]", el).forEach((b) => (b.onclick = () => copyText(map.get(Number(b.dataset.bmCopy)).url)));
    $$("[data-bm-qr]", el).forEach((b) => {
      b.onclick = () => {
        const bm = map.get(Number(b.dataset.bmQr));
        openQRScanModal({ title: bm.title, payload: bm.url, kind: "bookmark" }, null);
      };
    });
    $$("[data-bm-read]", el).forEach((b) => (b.onclick = async () => {
      const bm = map.get(Number(b.dataset.bmRead));
      await api(`/api/bookmarks/${bm.id}`, { method: "PUT", body: { ...bm, read: !bm.read } });
      renderBookmarks($("#bm-search").value);
    }));
    $$("[data-bm-edit]", el).forEach((b) => (b.onclick = () => openBookmarkModal(map.get(Number(b.dataset.bmEdit)), () => renderBookmarks($("#bm-search").value))));
  }

  function openBookmarkModal(bm, onDone) {
    openModal(
      "Edit Bookmark",
      `<form id="m-form" class="form-stack">
        <label>URL <input name="url" value="${esc(bm.url)}" required /></label>
        <div class="row" style="gap:6px"><button type="button" id="bm-refetch" class="btn sm">↻ Fetch Title</button></div>
        <label>Title <input id="bm-ed-title" name="title" value="${esc(bm.title)}" required /></label>
        <label>Description <textarea id="bm-ed-desc" name="description">${esc(bm.description)}</textarea></label>
        <label>Tags <input name="tags" value="${esc(bm.tags)}" /></label>
        <div class="row">
          <label class="check-label"><input type="checkbox" name="pinned" ${bm.pinned ? "checked" : ""} /> Pin</label>
          <label class="check-label"><input type="checkbox" name="read" ${bm.read ? "checked" : ""} /> Read</label>
        </div>
        <div class="modal-actions">
          <button type="button" id="m-del" class="btn danger">Delete</button>
          <button type="submit" class="btn primary">Save</button>
        </div>
      </form>`,
      (root) => {
        $("#bm-refetch", root).onclick = async () => {
          try {
            const u = $("[name=url]", root).value;
            const meta = await api("/api/bookmarks/fetch-meta", { method: "POST", body: { url: u } });
            if (meta.title) $("#bm-ed-title", root).value = meta.title;
            if (meta.description) $("#bm-ed-desc", root).value = meta.description;
            toast("Metadata fetched!");
          } catch (err) { toast(err.message); }
        };
        $("#m-form", root).onsubmit = async (e) => {
          e.preventDefault();
          const fd = new FormData(e.target);
          await api(`/api/bookmarks/${bm.id}`, { method: "PUT", body: { url: fd.get("url"), title: fd.get("title"), description: fd.get("description"), tags: fd.get("tags"), pinned: fd.get("pinned") === "on", read: fd.get("read") === "on" } });
          closeModal();
          toast("Updated");
          onDone();
        };
        $("#m-del", root).onclick = async () => {
          if (!confirm("Delete this bookmark?")) return;
          await api(`/api/bookmarks/${bm.id}`, { method: "DELETE" });
          closeModal();
          onDone();
        };
      }
    );
  }

  // GLOBAL CALENDAR
  async function renderCalendar() {
    const el = $("#content");
    const m = state.calMonth;
    const data = await api(`/api/calendar?month=${encodeURIComponent(m)}`);
    const events = data.events || [];
    const byDate = new Map();
    for (const ev of events) {
      if (!byDate.has(ev.date)) byDate.set(ev.date, []);
      byDate.get(ev.date).push(ev);
    }

    const [y, mon] = m.split("-").map(Number);
    const first = new Date(y, mon - 1, 1);
    const startPad = (first.getDay() + 6) % 7; // Monday=0
    const daysInMonth = new Date(y, mon, 0).getDate();
    const today = todayISO();

    const cells = [];
    for (let i = 0; i < startPad; i++) cells.push(`<div class="cal-cell empty"></div>`);
    for (let d = 1; d <= daysInMonth; d++) {
      const ds = `${m}-${String(d).padStart(2, "0")}`;
      const list = byDate.get(ds) || [];
      const dots = list.slice(0, 8).map((ev) => `<span class="cal-dot ${esc(ev.kind)}" title="${esc(ev.title)}"></span>`).join("");
      cells.push(`
        <div class="cal-cell${ds === today ? " today" : ""}${ds === state.calSelected ? " selected" : ""}" data-cal-day="${ds}">
          <span class="cal-num">${d}</span>
          <div class="cal-dots">${dots}</div>
        </div>`);
    }

    const selList = byDate.get(state.calSelected) || [];
    const kindIcon = { birthday: "🎂", date: "📅", task: "✓", bill: "💳", note: "✎", interaction: "💬" };

    el.innerHTML = `
      <div class="toolbar">
        <div class="row" style="gap:6px">
          <button class="btn sm" id="cal-prev">◀</button>
          <strong class="mono" style="min-width:74px;text-align:center">${esc(m)}</strong>
          <button class="btn sm" id="cal-next">▶</button>
          <button class="btn sm ghost" id="cal-today">Today</button>
        </div>
        <div class="row small muted" style="gap:8px">
          <span><span class="cal-dot birthday" style="display:inline-block"></span> Bday</span>
          <span><span class="cal-dot bill" style="display:inline-block"></span> Bill</span>
          <span><span class="cal-dot task" style="display:inline-block"></span> Task</span>
          <span><span class="cal-dot note" style="display:inline-block"></span> Note</span>
          <span><span class="cal-dot interaction" style="display:inline-block"></span> Log</span>
        </div>
      </div>

      <div class="card">
        <div class="cal-grid">
          ${["Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun"].map((w) => `<div class="cal-dow">${w}</div>`).join("")}
          ${cells.join("")}
        </div>
      </div>

      <div class="card">
        <div class="section-head"><h3>${esc(state.calSelected)}${state.calSelected === today ? " · Today" : ""}</h3><span class="small muted">${selList.length} item(s)</span></div>
        ${selList.length
          ? selList.map((ev) => `
              <div class="timeline-item" style="${ev.person_id ? "cursor:pointer" : ""}" ${ev.person_id ? `data-jump-person="${ev.person_id}"` : ""}>
                <strong>${kindIcon[ev.kind] || "•"} ${esc(ev.title)}</strong> <span class="badge">${esc(ev.kind)}</span>${ev.done ? ` <span class="badge ok">done</span>` : ""}
                ${ev.sub ? `<div class="small muted">${esc(ev.sub)}</div>` : ""}
              </div>`).join("")
          : `<div class="small muted">Nothing on ${esc(state.calSelected)}.</div>`}
      </div>
    `;

    $("#cal-prev").onclick = () => { state.calMonth = shiftMonth(state.calMonth, -1); renderCalendar(); };
    $("#cal-next").onclick = () => { state.calMonth = shiftMonth(state.calMonth, 1); renderCalendar(); };
    $("#cal-today").onclick = () => { state.calMonth = today.slice(0, 7); state.calSelected = today; renderCalendar(); };
    $$("[data-cal-day]", el).forEach((c) => (c.onclick = () => { state.calSelected = c.dataset.calDay; renderCalendar(); }));
    $$("[data-jump-person]", el).forEach((n) => (n.onclick = () => { state.personTab = "timeline"; switchTab("person-detail", { personId: Number(n.dataset.jumpPerson) }); }));
  }

  // QR SAVER (Parking tickets, passes, WiFi, vouchers)
  function qrIcon(kind) {
    return { parking: "🅿", ticket: "🎟", wifi: "📶", voucher: "🏷", loyalty: "★", other: "▣" }[kind] || "▣";
  }

  function qrCardHTML(q) {
    const thumb = q.payload
      ? `<img class="qr-thumb" src="/api/qr/${q.id}/png?size=220" alt="${esc(q.title)}" loading="lazy" data-scan-qr="${q.id}" />`
      : q.file_id
        ? `<img class="qr-thumb photo" src="/api/files/${q.file_id}/raw" alt="${esc(q.title)}" loading="lazy" data-scan-qr="${q.id}" />`
        : `<div class="qr-thumb" style="display:grid;place-items:center;color:#555;font-size:24px" data-scan-qr="${q.id}">▣</div>`;
    return `
      <div class="card qr-card${q.pinned ? " pinned" : ""}" style="${q.used ? "opacity:0.55" : ""}">
        ${thumb}
        <div style="flex:1;min-width:0">
          <p class="card-title" style="cursor:pointer" data-scan-qr="${q.id}">${q.pinned ? "📌 " : ""}${qrIcon(q.kind)} ${esc(q.title)}</p>
          <div class="small muted">${esc(q.kind)}${q.expires_on ? ` · exp ${esc(q.expires_on)}` : ""}${q.used ? " · used" : ""}${q.file_id ? " · 📷 photo" : ""}</div>
          ${q.payload ? `<div class="small muted mono" style="overflow:hidden;text-overflow:ellipsis;white-space:nowrap;margin-top:2px">${esc(q.payload)}</div>` : ""}
          <div class="row" style="gap:6px;margin-top:6px">
            <button class="btn xs primary" data-scan-qr="${q.id}">Scan</button>
            <button class="btn xs ghost" data-toggle-qr-used="${q.id}">${q.used ? "Restore" : "Used"}</button>
            <button class="btn xs ghost" data-edit-qr="${q.id}">Edit</button>
          </div>
        </div>
      </div>`;
  }

  function bindQRActions(root, map, refresh) {
    $$("[data-scan-qr]", root).forEach((el) => {
      el.onclick = () => {
        const q = map.get(Number(el.dataset.scanQr));
        if (q) openQRScanModal(q, refresh);
      };
    });
    $$("[data-toggle-qr-used]", root).forEach((b) => {
      b.onclick = async () => {
        const q = map.get(Number(b.dataset.toggleQrUsed));
        if (!q) return;
        await api(`/api/qr/${q.id}`, { method: "PUT", body: { ...q, used: !q.used } });
        toast(q.used ? "Restored" : "Marked used");
        refresh();
      };
    });
    $$("[data-edit-qr]", root).forEach((b) => {
      b.onclick = () => {
        const q = map.get(Number(b.dataset.editQr));
        if (q) openQRModal(q, refresh);
      };
    });
  }

  function openQRScanModal(q, onDone) {
    const hasQR = Boolean(q.payload);
    const hasPhoto = Boolean(q.file_id);
    const qrSrc = q.id
      ? `/api/qr/${q.id}/png?size=640`
      : `/api/qr/render?size=640&text=${encodeURIComponent(q.payload || "")}`;
    const dlSrc = qrSrc + "&dl=1";
    let showPhoto = !hasQR && hasPhoto;

    openModal(
      q.title || "QR Code",
      `<div class="form-stack">
        <div class="qr-scan-stage">
          <img id="qr-stage-img" class="${showPhoto ? "photo" : ""}" src="${showPhoto ? `/api/files/${q.file_id}/raw` : qrSrc}" alt="${esc(q.title)}" />
          <div class="small" style="color:#444;text-align:center;word-break:break-all;max-width:100%">
            ${hasQR ? esc(q.payload) : "Ticket photo"}
          </div>
          ${hasQR ? `<div class="small" style="color:#777">Tip: turn up screen brightness for parking/mall scanners</div>` : ""}
        </div>
        ${q.notes ? `<div class="small muted">${esc(q.notes)}</div>` : ""}
        <div class="row-between" style="flex-wrap:wrap;gap:6px">
          <div class="row" style="gap:6px">
            ${hasQR && hasPhoto ? `<button class="btn sm" id="qr-flip-btn">Show Photo</button>` : ""}
            ${hasQR ? `<button class="btn sm" id="qr-copy-btn">Copy Text</button>` : ""}
            ${hasQR ? `<a class="btn sm" href="${dlSrc}">↓ PNG</a>` : ""}
          </div>
          ${q.id && onDone ? `<button class="btn sm ${q.used ? "ghost" : "ok"}" id="qr-used-btn">${q.used ? "Restore" : "Mark Used"}</button>` : ""}
        </div>
      </div>`,
      (root) => {
        if ($("#qr-copy-btn", root)) $("#qr-copy-btn", root).onclick = () => copyText(q.payload);
        if ($("#qr-flip-btn", root)) $("#qr-flip-btn", root).onclick = (e) => {
          showPhoto = !showPhoto;
          const img = $("#qr-stage-img", root);
          img.classList.toggle("photo", showPhoto);
          img.src = showPhoto ? `/api/files/${q.file_id}/raw` : qrSrc;
          e.target.textContent = showPhoto ? "Show QR" : "Show Photo";
        };
        if ($("#qr-used-btn", root)) $("#qr-used-btn", root).onclick = async () => {
          await api(`/api/qr/${q.id}`, { method: "PUT", body: { ...q, used: !q.used } });
          closeModal();
          toast(q.used ? "Restored" : "Marked used");
          onDone();
        };
      }
    );
  }

  async function tryDecodeQRFromFile(file) {
    if (!("BarcodeDetector" in window)) return null;
    try {
      const detector = new BarcodeDetector({ formats: ["qr_code"] });
      const bmp = await createImageBitmap(file);
      const codes = await detector.detect(bmp);
      bmp.close?.();
      return codes && codes.length ? codes[0].rawValue : null;
    } catch (_) {
      return null;
    }
  }

  async function renderQR(query = "") {
    const el = $("#content");
    const params = new URLSearchParams({ status: state.qrStatus });
    if (state.qrKind !== "all") params.set("kind", state.qrKind);
    if (query) params.set("q", query);
    const items = await api(`/api/qr?${params}`);
    const map = new Map(items.map((x) => [x.id, x]));

    el.innerHTML = `
      <form id="quick-qr-form" class="card quick-box">
        <div class="section-head"><h3>Quick Save QR / Parking Ticket</h3><span class="small muted">Paste text, build WiFi QR, or snap a ticket photo</span></div>
        <div class="quick-row">
          <input id="qqr-title" placeholder="Label (e.g. Mall Parking B2)" />
          <select id="qqr-kind" style="max-width:130px">
            <option value="parking">🅿 Parking</option>
            <option value="ticket">🎟 Ticket</option>
            <option value="wifi">📶 WiFi</option>
            <option value="voucher">🏷 Voucher</option>
            <option value="loyalty">★ Loyalty</option>
            <option value="other">▣ Other</option>
          </select>
        </div>
        <div class="quick-row">
          <input id="qqr-payload" placeholder="QR payload / ticket code / URL…" />
          <button type="button" class="btn sm" id="qqr-photo-btn">📷 Photo / Scan</button>
          <input type="file" id="qqr-photo-input" accept="image/*" capture="environment" class="hidden" />
          <button type="submit" class="btn primary">Save</button>
        </div>
      </form>

      <div class="toolbar">
        <input id="qr-search" type="search" placeholder="Search saved QRs…" value="${esc(query)}" />
        <button id="new-qr-btn" class="btn primary">+ Detailed / WiFi</button>
      </div>
      <div class="pills">
        ${["active", "used", "all"].map((s) => `<button class="pill${state.qrStatus === s ? " active" : ""}" data-qs="${s}">${s}</button>`).join("")}
        <span style="width:8px"></span>
        ${["all", "parking", "ticket", "wifi", "voucher", "loyalty", "other"].map((k) => `<button class="pill${state.qrKind === k ? " active" : ""}" data-qk="${k}">${k}</button>`).join("")}
      </div>

      <div class="grid cols-2">
        ${items.length ? items.map(qrCardHTML).join("") : `<div class="card empty">No QR codes saved here yet.</div>`}
      </div>
    `;

    let pendingFileId = null;
    $("#qqr-photo-btn").onclick = () => $("#qqr-photo-input").click();
    $("#qqr-photo-input").onchange = async (e) => {
      const f = e.target.files[0];
      if (!f) return;
      try {
        const decoded = await tryDecodeQRFromFile(f);
        if (decoded) {
          $("#qqr-payload").value = decoded;
          toast("QR decoded from photo!");
        }
        const fd = new FormData();
        fd.append("file", f);
        fd.append("entity_type", "inbox");
        fd.append("notes", "QR ticket photo");
        const up = await api("/api/files", { method: "POST", formData: fd });
        pendingFileId = up.id;
        $("#qqr-photo-btn").textContent = decoded ? "✓ Decoded + Photo" : "✓ Photo attached";
        if (!decoded) toast("Photo attached (browser can't auto-decode — paste code if needed)");
      } catch (err) {
        toast(err.message || "Photo upload failed");
      }
    };

    $("#quick-qr-form").onsubmit = async (e) => {
      e.preventDefault();
      try {
        await api("/api/qr", {
          method: "POST",
          body: {
            title: $("#qqr-title").value,
            kind: $("#qqr-kind").value,
            payload: $("#qqr-payload").value,
            file_id: pendingFileId,
          },
        });
        toast("QR saved!");
        renderQR($("#qr-search").value);
      } catch (err) { toast(err.message); }
    };

    $$("[data-qs]", el).forEach((b) => (b.onclick = () => { state.qrStatus = b.dataset.qs; renderQR($("#qr-search").value); }));
    $$("[data-qk]", el).forEach((b) => (b.onclick = () => { state.qrKind = b.dataset.qk; renderQR($("#qr-search").value); }));
    $("#new-qr-btn").onclick = () => openQRModal(null, () => renderQR($("#qr-search").value));
    $("#qr-search").oninput = (e) => {
      clearTimeout(state.searchTimer);
      state.searchTimer = setTimeout(() => renderQR(e.target.value), 180);
    };
    bindQRActions(el, map, () => renderQR($("#qr-search").value));
  }

  function openQRModal(item, onDone) {
    const q = item || { title: "", payload: "", kind: "parking", expires_on: "", notes: "", file_id: null, pinned: false, used: false };
    let fileId = q.file_id || null;
    openModal(
      item ? "Edit QR" : "Save QR / Build WiFi QR",
      `<form id="m-form" class="form-stack">
        <div class="form-row">
          <label>Title <input name="title" value="${esc(q.title)}" placeholder="e.g. Senayan City Parking" required /></label>
          <label>Category
            <select name="kind" id="qrm-kind">
              ${["parking", "ticket", "wifi", "voucher", "loyalty", "other"].map((k) => `<option value="${k}" ${q.kind === k ? "selected" : ""}>${k}</option>`).join("")}
            </select>
          </label>
        </div>
        <div id="wifi-builder" class="card" style="padding:10px;background:var(--surface-2);display:${q.kind === "wifi" ? "flex" : "none"};flex-direction:column;gap:8px">
          <div class="small muted">WiFi QR Generator</div>
          <div class="form-row-3">
            <input id="wf-ssid" placeholder="SSID name" />
            <input id="wf-pass" placeholder="Password" />
            <select id="wf-sec"><option value="WPA">WPA/WPA2</option><option value="WEP">WEP</option><option value="nopass">Open</option></select>
          </div>
          <button type="button" class="btn sm" id="wf-build">Fill WiFi Payload</button>
        </div>
        <label>QR Payload / Text / URL <textarea name="payload" id="qrm-payload" placeholder="Paste code, URL, or use Photo/WiFi builder…">${esc(q.payload)}</textarea></label>
        <div class="row" style="gap:8px;align-items:center">
          <button type="button" class="btn sm" id="qrm-photo-btn">📷 ${fileId ? "Replace Photo" : "Attach / Scan Photo"}</button>
          <input type="file" id="qrm-photo-input" accept="image/*" class="hidden" />
          <span id="qrm-photo-status" class="small muted">${fileId ? "Photo attached" : ""}</span>
        </div>
        <div class="form-row">
          <label>Expires / Date <input type="date" name="expires_on" value="${esc(q.expires_on)}" /></label>
          <label>Notes <input name="notes" value="${esc(q.notes)}" placeholder="Floor B2, pillar D4…" /></label>
        </div>
        <div class="row">
          <label class="check-label"><input type="checkbox" name="pinned" ${q.pinned ? "checked" : ""} /> Pin to Today</label>
          <label class="check-label"><input type="checkbox" name="used" ${q.used ? "checked" : ""} /> Mark Used</label>
        </div>
        <div class="modal-actions">
          ${item ? `<button type="button" id="m-del" class="btn danger">Delete</button>` : ""}
          <button type="submit" class="btn primary">Save</button>
        </div>
      </form>`,
      (root) => {
        $("#qrm-kind", root).onchange = (e) => {
          $("#wifi-builder", root).style.display = e.target.value === "wifi" ? "flex" : "none";
        };
        $("#wf-build", root).onclick = () => {
          const escW = (v) => String(v || "").replace(/([\\;,:"])/g, "\\$1");
          const ssid = escW($("#wf-ssid", root).value);
          const pass = escW($("#wf-pass", root).value);
          const sec = $("#wf-sec", root).value;
          if (!ssid) { toast("Enter WiFi SSID"); return; }
          $("#qrm-payload", root).value = `WIFI:T:${sec};S:${ssid};P:${sec === "nopass" ? "" : pass};;`;
          toast("WiFi payload generated!");
        };
        $("#qrm-photo-btn", root).onclick = () => $("#qrm-photo-input", root).click();
        $("#qrm-photo-input", root).onchange = async (e) => {
          const f = e.target.files[0];
          if (!f) return;
          try {
            const decoded = await tryDecodeQRFromFile(f);
            if (decoded) {
              $("#qrm-payload", root).value = decoded;
              toast("QR decoded from photo!");
            }
            const fd = new FormData();
            fd.append("file", f);
            fd.append("entity_type", "inbox");
            fd.append("notes", "QR ticket photo");
            const up = await api("/api/files", { method: "POST", formData: fd });
            fileId = up.id;
            $("#qrm-photo-status", root).textContent = decoded ? "Decoded + photo attached" : "Photo attached";
          } catch (err) { toast(err.message); }
        };
        $("#m-form", root).onsubmit = async (e) => {
          e.preventDefault();
          const fd = new FormData(e.target);
          const payload = {
            title: fd.get("title"), kind: fd.get("kind"), payload: fd.get("payload"),
            expires_on: fd.get("expires_on"), notes: fd.get("notes"), file_id: fileId,
            pinned: fd.get("pinned") === "on", used: fd.get("used") === "on",
          };
          try {
            if (item) await api(`/api/qr/${item.id}`, { method: "PUT", body: payload });
            else await api("/api/qr", { method: "POST", body: payload });
            closeModal();
            toast(item ? "QR updated" : "QR saved");
            onDone();
          } catch (err) { toast(err.message); }
        };
        const del = $("#m-del", root);
        if (del) del.onclick = async () => {
          if (!confirm("Delete this QR?")) return;
          await api(`/api/qr/${item.id}`, { method: "DELETE" });
          closeModal();
          toast("Deleted");
          onDone();
        };
      }
    );
  }

  // NOTES / JOURNAL
  async function renderNotes(query = "") {
    const el = $("#content");
    const params = new URLSearchParams();
    if (query) params.set("q", query);
    if (state.noteMood && state.noteMood !== "all") params.set("mood", state.noteMood);
    if (state.noteAuthor && state.noteAuthor !== "all") params.set("author", state.noteAuthor);
    const items = await api("/api/notes" + (params.toString() ? `?${params}` : ""));
    const map = new Map(items.map((n) => [n.id, n]));
    const groups = new Map();
    for (const n of items) {
      if (!groups.has(n.note_date)) groups.set(n.note_date, []);
      groups.get(n.note_date).push(n);
    }
    let bodyHTML = "";
    for (const [date, list] of groups.entries()) {
      bodyHTML += `<div class="date-group-head">${esc(date)}${date === todayISO() ? " · Today" : ""}</div><div class="grid">`;
      bodyHTML += list
        .map(
          (n) => `
          <div class="card${n.pinned ? " pinned" : ""}">
            <div class="card-head">
              <div>
                <p class="card-title">${n.pinned ? "📌 " : ""}${n.mood ? esc(MOODS[n.mood] || "") + " " : ""}${esc(n.title || "Journal Entry")}${n.created_by ? `<span class="ai-tag" title="Logged by ${esc(n.created_by)}">AI</span>` : ""}</p>
                <div class="small muted">${n.mood ? esc(n.mood) : ""}${n.energy ? ` · Energy ${n.energy}/5` : ""}${n.created_by ? ` · ${esc(n.created_by)}` : ""}</div>
              </div>
              <div class="card-actions">
                <button class="btn sm ghost" data-share-note="${n.id}">Share</button>
                <button class="btn sm ghost" data-copy-note="${n.id}">Copy</button>
                <button class="btn sm ghost" data-edit-note="${n.id}">Edit</button>
              </div>
            </div>
            <div class="md-body">${renderMD(n.body)}</div>
            <div>${renderTags(n.tags)}</div>
          </div>`
        )
        .join("");
      bodyHTML += `</div>`;
    }

    el.innerHTML = `
      <div class="toolbar">
        <input id="note-search" type="search" placeholder="Search journal…" value="${esc(query)}" />
        <button id="new-note-btn" class="btn primary">+ Journal Entry</button>
      </div>
      <div class="pills" style="margin-bottom:6px">
        ${[["all", "All"], ["human", "My Notes"], ["bot", "AI Logs"], ["pinned", "📌 Pinned"]].map(([k, lbl]) => `<button class="pill${state.noteAuthor === k ? " active" : ""}" data-note-author="${k}">${lbl}</button>`).join("")}
      </div>
      <div class="pills">
        <button class="pill${state.noteMood === "all" ? " active" : ""}" data-mood="all">All moods</button>
        ${Object.entries(MOODS).map(([k, emo]) => `<button class="pill${state.noteMood === k ? " active" : ""}" data-mood="${k}">${emo} ${k}</button>`).join("")}
      </div>
      ${bodyHTML || `<div class="card empty">No journal entries yet. Supports Markdown (**bold**, - lists, - [ ] tasks, [[wikilinks]], \`code\`).</div>`}
    `;
    $$("[data-note-author]", el).forEach((b) => (b.onclick = () => { state.noteAuthor = b.dataset.noteAuthor; renderNotes($("#note-search").value); }));
    $$("[data-mood]", el).forEach((b) => (b.onclick = () => { state.noteMood = b.dataset.mood; renderNotes($("#note-search").value); }));
    $("#new-note-btn").onclick = () => openNoteModal(null, () => renderNotes($("#note-search").value));
    $("#note-search").oninput = (e) => {
      clearTimeout(state.searchTimer);
      state.searchTimer = setTimeout(() => renderNotes(e.target.value), 180);
    };
    $$("[data-share-note]", el).forEach((b) => (b.onclick = () => openItemShareModal("note", map.get(Number(b.dataset.shareNote)))));
    $$("[data-copy-note]", el).forEach((b) => (b.onclick = () => copyText(map.get(Number(b.dataset.copyNote)).body)));
    $$("[data-edit-note]", el).forEach((b) => (b.onclick = () => openNoteModal(map.get(Number(b.dataset.editNote)), () => renderNotes($("#note-search").value))));
  }

  function openNoteModal(note, onDone) {
    const n = note || { note_date: todayISO(), title: "", body: "", tags: "", mood: "", energy: 0, pinned: false };
    openModal(
      note ? "Edit Journal Entry" : "New Journal Entry",
      `<form id="m-form" class="form-stack">
        <div class="form-row-3">
          <label>Date <input type="date" name="note_date" value="${esc(n.note_date)}" required /></label>
          <label>Mood
            <select name="mood">
              <option value="" ${n.mood === "" ? "selected" : ""}>None</option>
              ${Object.entries(MOODS).map(([k, emo]) => `<option value="${k}" ${n.mood === k ? "selected" : ""}>${emo} ${k}</option>`).join("")}
            </select>
          </label>
          <label>Energy (0–5) <input type="number" name="energy" min="0" max="5" value="${Number(n.energy || 0)}" /></label>
        </div>
        <div class="form-row">
          <label>Title <input name="title" value="${esc(n.title)}" placeholder="Optional heading" /></label>
          <label>Tags <input name="tags" value="${esc(n.tags)}" placeholder="daily, idea, reflection" /></label>
        </div>
        <label>Body (Markdown &amp; [[wikilinks]] supported) <textarea name="body" style="min-height:170px" placeholder="Write your note… (# heading, **bold**, [[Other Note]], [[person:Alex]], [[clip:handle]])">${esc(n.body)}</textarea></label>
        <label class="check-label"><input type="checkbox" name="pinned" ${n.pinned ? "checked" : ""} /> Pin entry</label>
        ${note ? `<div id="note-backlinks-slot" class="backlinks-row hidden"></div>` : ""}
        <div class="modal-actions">
          ${note ? `<button type="button" id="m-share-note" class="btn">Share</button><button type="button" id="m-del" class="btn danger">Delete</button>` : ""}
          <button type="submit" class="btn primary">Save</button>
        </div>
      </form>`,
      (root) => {
        if (note) {
          api(`/api/notes/${note.id}/backlinks`).then((bls) => {
            const slot = $("#note-backlinks-slot", root);
            if (!slot || !Array.isArray(bls) || !bls.length) return;
            slot.classList.remove("hidden");
            slot.innerHTML = `<span>Linked from:</span>` + bls.map((b) => `<button type="button" class="wikilink" data-open-backlink="${b.id}">${esc(b.title || b.note_date)}</button>`).join("");
            $$("[data-open-backlink]", slot).forEach((btn) => {
              btn.onclick = async () => {
                try {
                  const full = await api(`/api/notes/${btn.dataset.openBacklink}`);
                  openNoteModal(full, onDone);
                } catch (err) { toast(err.message); }
              };
            });
          }).catch(() => {});
        }
        const snBtn = $("#m-share-note", root);
        if (snBtn) snBtn.onclick = () => openItemShareModal("note", note);
        $("#m-form", root).onsubmit = async (e) => {
          e.preventDefault();
          const fd = new FormData(e.target);
          const payload = {
            note_date: fd.get("note_date"),
            mood: fd.get("mood"),
            energy: Number(fd.get("energy") || 0),
            title: fd.get("title"),
            body: fd.get("body"),
            tags: fd.get("tags"),
            pinned: fd.get("pinned") === "on",
          };
          if (note) await api(`/api/notes/${note.id}`, { method: "PUT", body: payload });
          else await api("/api/notes", { method: "POST", body: payload });
          closeModal();
          toast(note ? "Entry updated" : "Entry saved");
          onDone();
        };
        const del = $("#m-del", root);
        if (del) del.onclick = async () => {
          if (!confirm("Delete this journal entry?")) return;
          await api(`/api/notes/${note.id}`, { method: "DELETE" });
          closeModal();
          toast("Deleted");
          onDone();
        };
      }
    );
  }

  async function openPeersModal(inviteInfo = null) {
    const [peers, me] = await Promise.all([
      api("/api/peers").catch(() => []),
      api("/api/auth/me").catch(() => ({})),
    ]);
    const defaultBase = me?.public_url || location.origin;
    const isLocalPeerURL = (u) => {
      try {
        const parsed = new URL(u);
        const h = parsed.hostname.toLowerCase();
        if (parsed.protocol !== "https:") return "uses plain HTTP — browsers block calls/push and external peers expect HTTPS.";
        if (h === "localhost" || h.endsWith(".local") || h.endsWith(".lan") ||
          /^127\./.test(h) || /^10\./.test(h) || /^192\.168\./.test(h) ||
          /^172\.(1[6-9]|2\d|3[01])\./.test(h) || /^100\.(6[4-9]|[7-9]\d|1[01]\d|12[0-7])\./.test(h)) {
          return "points to a local/private address — friends outside your LAN won't be able to reach this Sudut without a public HTTPS URL or tunnel.";
        }
        return "";
      } catch { return ""; }
    };
    const peerUrlWarn = isLocalPeerURL(defaultBase);
    const pairCode = inviteInfo?.pair_code || "";
    const qrSrc = pairCode ? `/api/qr/render?size=640&text=${encodeURIComponent(pairCode)}` : "";
    openModal("Add Friend / Connect", `
      <div class="form-stack">
        <div class="row" style="gap:6px">
          <button type="button" class="btn xs" id="sw-to-guest" style="flex:1">👤 Guest (no Sudut)</button>
          <button type="button" class="btn xs primary" id="sw-to-peer" style="flex:1">🌐 Has Sudut (Peer)</button>
        </div>
        <p class="small muted" style="margin:0">Connect two independent <strong>Sudut</strong> nodes with HMAC-SHA256 signed webhooks, direct media (≤20 MB), and offline retry queue.</p>
        <div id="peer-url-warn" class="alert-box small" style="display:${peerUrlWarn ? "block" : "none"}">⚠ Your URL ${esc(peerUrlWarn)}</div>
        ${pairCode ? `
          <div class="token-once" style="display:flex;flex-direction:column;gap:8px;align-items:center;text-align:center">
            <img src="${qrSrc}" alt="Peer Pairing QR" style="width:170px;height:170px;background:#fff;border-radius:10px;padding:6px" />
            <button type="button" class="btn xs primary" id="copy-peer-code">Copy Pairing Code</button>
            <code class="small mono" style="word-break:break-all;max-height:70px;overflow:auto">${esc(pairCode)}</code>
          </div>` : ""}
        <form id="peer-invite-form" class="form-row">
          <input name="base_url" value="${esc(defaultBase)}" placeholder="Your public URL (https://...)" required />
          <button type="submit" class="btn sm primary">Create Pairing Code</button>
        </form>
        <form id="peer-pair-form" class="form-stack" style="padding:10px;background:var(--surface-2);border-radius:10px">
          <strong class="small">Pair with Friend's Sudut</strong>
          <textarea name="pair_code" placeholder="Paste sudut-pair://... code" style="min-height:58px" required></textarea>
          <div class="form-row">
            <input name="base_url" value="${esc(defaultBase)}" placeholder="Your public URL" required />
            <button type="submit" class="btn sm primary">Connect Peer</button>
          </div>
        </form>
        <div class="grid" style="gap:6px">
          ${peers.length ? peers.map((p) => `
            <div class="row-between" style="padding:7px 9px;background:var(--surface-2);border-radius:8px;gap:8px">
              <span class="small">
                <strong>${esc(p.name)}</strong>
                · <span style="color:${p.status === "active" ? "var(--ok)" : p.status === "pending" ? "var(--warn)" : "var(--danger)"}">${esc(p.status)}</span>
                ${p.birthday ? ` · 🎂 ${esc(p.birthday)}` : ""}
                ${p.pending_queue > 0 ? ` · <span class="badge warn">${p.pending_queue} queued</span>` : ""}
              </span>
              <span class="row" style="gap:4px">
                ${p.status === "active" && p.room_id ? `<button type="button" class="btn xs" data-open-peer-room="${p.room_id}">Chat</button>` : ""}
                ${p.status === "active" ? `<button type="button" class="btn xs" data-sync-peer="${p.id}">Sync Card</button>` : ""}
                ${p.status !== "revoked" ? `<button type="button" class="btn xs danger" data-del-peer="${p.id}">✕</button>` : ""}
              </span>
            </div>`).join("") : `<div class="small muted">No paired Sudut nodes yet.</div>`}
        </div>
      </div>
    `);
    if ($("#sw-to-guest")) $("#sw-to-guest").onclick = () => openFriendInviteModal();
    if ($("#copy-peer-code")) $("#copy-peer-code").onclick = () => copyText(pairCode);
    const warnEl = $("#peer-url-warn");
    const syncPeerWarn = (val) => {
      if (!warnEl) return;
      const msg = isLocalPeerURL(val);
      warnEl.textContent = msg ? `⚠ Your URL ${msg}` : "";
      warnEl.style.display = msg ? "block" : "none";
    };
    $$('input[name="base_url"]', $("#modal-body") || document).forEach((inp) => {
      inp.oninput = () => syncPeerWarn(inp.value.trim());
    });
    $("#peer-invite-form").onsubmit = async (e) => {
      e.preventDefault();
      const fd = new FormData(e.target);
      try {
        const res = await api("/api/peers/invite", { method: "POST", body: { base_url: fd.get("base_url") } });
        toast("Pairing code generated!");
        openPeersModal(res);
      } catch (err) { toast(err.message); }
    };
    $("#peer-pair-form").onsubmit = async (e) => {
      e.preventDefault();
      const fd = new FormData(e.target);
      try {
        const res = await api("/api/peers/pair", { method: "POST", body: { pair_code: fd.get("pair_code"), base_url: fd.get("base_url") } });
        toast(`Paired with ${res.name}!`);
        openPeersModal();
      } catch (err) { toast(err.message); }
    };
    $$("[data-open-peer-room]").forEach((b) => (b.onclick = () => {
      closeModal();
      state.chatRoomId = Number(b.dataset.openPeerRoom);
      switchTab("chat");
    }));
    $$("[data-sync-peer]").forEach((b) => (b.onclick = async () => {
      try { await api(`/api/peers/${b.dataset.syncPeer}/sync-card`, { method: "POST" }); toast("Card sync queued!"); }
      catch (err) { toast(err.message); }
    }));
    $$("[data-del-peer]").forEach((b) => (b.onclick = async () => {
      if (confirm("Disconnect this peer node?")) { await api(`/api/peers/${b.dataset.delPeer}`, { method: "DELETE" }); openPeersModal(); }
    }));
  }

  async function openFriendInviteModal(createdInfo = null) {
    const [invites, me] = await Promise.all([
      api("/api/friend-invites").catch(() => []),
      api("/api/auth/me").catch(() => ({})),
    ]);
    const publicBase = (createdInfo?.public_url || me?.public_url || location.origin).replace(/\/+$/, "");
    const fullUrl = createdInfo ? (createdInfo.url || `${publicBase}${createdInfo.url_path}`) : "";
    const qrSrc = fullUrl ? `/api/qr/render?size=640&text=${encodeURIComponent(fullUrl)}` : "";
    openModal("Add Friend / Connect", `
      <div class="form-stack">
        <div class="row" style="gap:6px">
          <button type="button" class="btn xs primary" id="sw-to-guest" style="flex:1">👤 Guest (no Sudut)</button>
          <button type="button" class="btn xs" id="sw-to-peer" style="flex:1">🌐 Has Sudut (Peer)</button>
        </div>
        <p class="small muted" style="margin:0">For friends <strong>without</strong> Sudut: scanning this QR adds them to <strong>People</strong> and creates a private <strong>1:1 DM room</strong> locked to their name.</p>
        ${fullUrl ? `
          <div class="token-once" style="display:flex;flex-direction:column;gap:10px;align-items:center;text-align:center">
            <img src="${qrSrc}" alt="Friend Invite QR" style="width:210px;height:210px;background:#fff;border-radius:10px;padding:6px" />
            <div class="row" style="gap:6px;flex-wrap:wrap;justify-content:center">
              <button type="button" class="btn xs primary" id="copy-inv-url">Copy Link</button>
              <button type="button" class="btn xs" id="fs-inv-qr">Fullscreen QR</button>
            </div>
            <code class="small mono" style="word-break:break-all">${esc(fullUrl)}</code>
          </div>` : ""}
        <form id="inv-create-form" class="form-stack">
          <div class="form-row">
            <label>Label <input name="label" placeholder="e.g. Coffee meetup, Hangout" /></label>
            <label>Optional Passcode <input type="text" name="password" placeholder="Leave blank = QR only" /></label>
          </div>
          <div class="form-row" style="align-items:center">
            <label>Max Uses
              <select name="max_uses">
                <option value="1">1 (one-time friend add)</option>
                <option value="5">5 friends</option>
                <option value="10">10 friends</option>
                <option value="0">Unlimited</option>
              </select>
            </label>
            <label>Expires
              <select name="expires_hours">
                <option value="24">24 hours</option>
                <option value="1">1 hour</option>
                <option value="168">7 days</option>
                <option value="0">Never</option>
              </select>
            </label>
          </div>
          <div class="row-between">
            <label class="check-label small"><input type="checkbox" name="allow_media" checked /> Allow media (20 MB)</label>
            <button type="submit" class="btn primary sm">Generate Invite QR</button>
          </div>
        </form>
        <div class="grid" style="gap:6px">
          ${invites.length ? invites.map((v) => `
            <div class="row-between" style="padding:6px 8px;background:var(--surface-2);border-radius:8px;gap:8px">
              <span class="small" style="display:flex;flex-wrap:wrap;gap:5px;align-items:center">
                <strong>${esc(v.label || "Invite QR")}</strong>
                ${v.has_pass ? "🔒" : ""} ${v.allow_media ? "📎" : "📝"}
                <span class="badge">${v.used_count}/${v.max_uses === 0 ? "∞" : v.max_uses}</span>
                · ${v.revoked ? `<span style="color:var(--danger)">revoked</span>` : v.exhausted ? `<span style="color:var(--warn)">used up</span>` : v.expired ? `<span style="color:var(--warn)">expired</span>` : `<span style="color:var(--ok)">active</span>`}
                ${v.expires_at ? `<span class="muted">(${esc(v.expires_at.slice(0, 16).replace("T", " "))})</span>` : `<span class="muted">(no expiry)</span>`}
              </span>
              ${!v.revoked ? `<button type="button" class="btn xs danger" data-revoke-inv="${v.id}">Revoke</button>` : ""}
            </div>`).join("") : `<div class="small muted">No invite QRs yet.</div>`}
        </div>
      </div>
    `);
    if ($("#sw-to-peer")) $("#sw-to-peer").onclick = () => openPeersModal();
    if ($("#copy-inv-url")) $("#copy-inv-url").onclick = () => copyText(fullUrl);
    if ($("#fs-inv-qr")) $("#fs-inv-qr").onclick = () => {
      const ov = document.createElement("div");
      ov.style.cssText = "position:fixed;inset:0;background:#fff;z-index:9999;display:flex;flex-direction:column;align-items:center;justify-content:center;gap:14px;padding:20px;cursor:pointer";
      ov.innerHTML = `<img src="${qrSrc}" style="width:min(85vw,380px);height:min(85vw,380px)" alt="Scan to connect" /><div style="color:#111;font-weight:600;font-size:16px">Scan to connect &amp; chat</div><div style="color:#666;font-size:12px">Tap anywhere to close</div>`;
      ov.onclick = () => ov.remove();
      document.body.appendChild(ov);
    };
    $("#inv-create-form").onsubmit = async (e) => {
      e.preventDefault();
      const fd = new FormData(e.target);
      try {
        const created = await api("/api/friend-invites", {
          method: "POST",
          body: {
            label: fd.get("label") || "",
            password: fd.get("password") || "",
            max_uses: Number(fd.get("max_uses") ?? 1),
            expires_hours: Number(fd.get("expires_hours") || 0),
            allow_media: !!fd.get("allow_media"),
          },
        });
        toast("Invite QR generated!");
        openFriendInviteModal(created);
      } catch (err) { toast(err.message); }
    };
    $$("[data-revoke-inv]").forEach((b) => (b.onclick = async () => {
      if (confirm("Revoke this Invite QR immediately?")) {
        await api(`/api/friend-invites/${b.dataset.revokeInv}`, { method: "DELETE" });
        openFriendInviteModal();
      }
    }));
  }

  // PEOPLE LIST
  function contactLinkHTML(val, label = "") {
    const raw = String(val || "").trim();
    if (!raw) return "";
    const low = String(label || "").toLowerCase();
    if (/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(raw)) {
      return `<a class="contact-link" href="mailto:${esc(raw)}">${esc(raw)}</a>`;
    }
    const digits = raw.replace(/[^\d+]/g, "");
    if (digits.replace(/\+/g, "").length >= 7 && (low.includes("wa") || low.includes("whatsapp"))) {
      const wa = digits.replace(/^\+/, "").replace(/^0/, "62");
      return `<a class="contact-link" href="https://wa.me/${esc(wa)}" target="_blank" rel="noopener noreferrer">${esc(raw)} ↗</a>`;
    }
    if (digits.replace(/\+/g, "").length >= 7 && /^[+\d\s\-()]+$/.test(raw)) {
      return `<a class="contact-link" href="tel:${esc(digits)}">${esc(raw)}</a>`;
    }
    const href = safeHref(raw);
    if (href) return `<a class="contact-link" href="${esc(href)}" target="_blank" rel="noopener noreferrer">${esc(raw)} ↗</a>`;
    return esc(raw);
  }

  async function openPersonChat(personId, autoCallMode = null) {
    try {
      const res = await api(`/api/people/${personId}/dm`, { method: "POST" });
      state.chatRoomId = res.room_id;
      state.pendingAutoCall = autoCallMode;
      switchTab("chat");
    } catch (err) {
      toast(err.message || "Couldn't open chat");
    }
  }

  async function renderPeople(query = "") {
    const el = $("#content");
    const params = new URLSearchParams();
    if (query) params.set("q", query);
    if (state.peopleRel && state.peopleRel !== "all") params.set("relation", state.peopleRel);
    const items = await api("/api/people" + (params.toString() ? `?${params}` : ""));
    if (!query && state.peopleRel === "all") state.people = items;
    el.innerHTML = `
      <div class="toolbar">
        <input id="people-search" type="search" placeholder="Search name, company, city, likes, tags…" value="${esc(query)}" />
        <button id="people-card-btn" class="btn" title="Share Birthday & Gift Wishlist Card">🎂 Share Card</button>
        <button id="people-peers-btn" class="btn" title="Sudut-to-Sudut Peer Pairing">🌐 Peers</button>
        <button id="people-invite-qr-btn" class="btn" title="Show Friend Invite QR">🤝 Invite QR</button>
        <button id="new-person-btn" class="btn primary">+ Person</button>
      </div>
      <div class="pills">
        ${["all", "overdue", "family", "partner", "friend", "work", "acquaintance", "other"].map((r) => `<button class="pill${state.peopleRel === r ? " active" : ""}" data-rel="${r}">${r}</button>`).join("")}
      </div>
      <div class="grid cols-2">
        ${items.length
          ? items.map((p) => `
              <div class="card person-card${p.pinned ? " pinned" : ""}" data-open-person="${p.id}">
                ${avatarHTML(p)}
                <div class="person-meta">
                  <div class="row-between">
                    <p class="card-title">${p.pinned ? "★ " : ""}${esc(p.name)}${p.nickname ? ` <span class="muted small">(${esc(p.nickname)})</span>` : ""}${p.is_peer ? ` <span title="Peered Sudut node">🌐</span>` : ""}</p>
                    ${p.catchup_overdue ? `<span class="badge warn">Catch up</span>` : p.last_talked ? `<span class="badge ok">${esc(p.last_talked)}</span>` : ""}
                  </div>
                  <div class="small muted">${esc(p.relation)}${p.company || p.role ? ` · ${esc([p.role, p.company].filter(Boolean).join(" @ "))}` : ""}${p.location ? ` · ${esc(p.location)}` : ""}</div>
                  ${p.birthday ? `<div class="small muted">🎂 ${esc(p.birthday)}</div>` : ""}
                  <div>${renderTags(p.tags)}</div>
                  <div class="person-actions">
                    <button type="button" class="btn xs${p.chat_room_id ? " ok" : ""}" data-person-chat="${p.id}" title="${p.chat_room_id ? "Open chat" : "Start DM room"}">💬 ${p.chat_room_id ? "Chat" : "DM"}</button>
                    <button type="button" class="btn xs" data-person-call="${p.id}" title="Voice call">📞</button>
                    <button type="button" class="btn xs" data-person-video="${p.id}" title="Video call">📹</button>
                  </div>
                </div>
              </div>`).join("")
          : `<div class="card empty">No people here yet.<div style="margin-top:10px;display:flex;gap:8px;justify-content:center;flex-wrap:wrap"><button type="button" class="btn sm primary" id="empty-add-person">+ Add first person</button><button type="button" class="btn sm" id="empty-import-vcf">Import .vcf contacts</button></div></div>`}
      </div>
    `;
    $$("[data-rel]", el).forEach((b) => (b.onclick = () => { state.peopleRel = b.dataset.rel; renderPeople($("#people-search").value); }));
    $("#new-person-btn").onclick = () => openPersonModal(null, () => renderPeople($("#people-search").value));
    if ($("#empty-add-person")) $("#empty-add-person").onclick = () => openPersonModal(null, () => renderPeople(""));
    if ($("#empty-import-vcf")) $("#empty-import-vcf").onclick = () => { state.settingsTab = "general"; switchTab("settings"); };
    $("#people-card-btn").onclick = () => openCardShareModal();
    $("#people-peers-btn").onclick = () => openPeersModal();
    $("#people-invite-qr-btn").onclick = () => openFriendInviteModal();
    $("#people-search").oninput = (e) => {
      clearTimeout(state.searchTimer);
      state.searchTimer = setTimeout(() => renderPeople(e.target.value), 180);
    };
    $$("[data-person-chat]", el).forEach((b) => (b.onclick = (e) => { e.stopPropagation(); openPersonChat(Number(b.dataset.personChat), null); }));
    $$("[data-person-call]", el).forEach((b) => (b.onclick = (e) => { e.stopPropagation(); openPersonChat(Number(b.dataset.personCall), "voice"); }));
    $$("[data-person-video]", el).forEach((b) => (b.onclick = (e) => { e.stopPropagation(); openPersonChat(Number(b.dataset.personVideo), "video"); }));
    $$("[data-open-person]", el).forEach((card) => {
      card.onclick = () => {
        state.personTab = "timeline";
        switchTab("person-detail", { personId: Number(card.dataset.openPerson) });
      };
    });
  }

  // FULL-PAGE PERSON PROFILE
  async function renderPersonPage(id) {
    state.activePersonId = id;
    const el = $("#content");
    const [data, allPeople] = await Promise.all([
      api(`/api/people/${id}`),
      api("/api/people"),
    ]);
    state.people = allPeople;
    const p = data.person;
    $("#page-title").textContent = p.name;

    const pt = state.personTab || "timeline";
    let tabBody = "";
    if (pt === "timeline") {
      tabBody = `
        <div class="row-between"><h3>Interaction Timeline (${data.interactions.length})</h3><button class="btn sm primary" id="pt-add-int">+ Log Interaction</button></div>
        ${data.interactions.length
          ? data.interactions.map((it) => `
              <div class="card timeline-item ${esc(it.kind)}" style="padding:10px 14px">
                <div class="row-between">
                  <div><span class="badge">${esc(it.kind)}</span> ${it.mood ? esc(MOODS[it.mood] || "") : ""} <span class="small muted">${esc(it.happened_on)}</span></div>
                  <div class="card-actions">
                    <button class="btn xs ghost" data-edit-int="${it.id}">Edit</button>
                    <button class="btn xs danger" data-del-int="${it.id}">✕</button>
                  </div>
                </div>
                <div style="margin-top:4px;white-space:pre-wrap">${esc(it.summary)}</div>
              </div>`).join("")
          : `<div class="card empty">No interactions logged yet.</div>`}`;
    } else if (pt === "gifts") {
      tabBody = `
        <div class="row-between"><h3>Gifts & Ideas (${data.gifts.length})</h3><button class="btn sm primary" id="pt-add-gift">+ Gift Idea</button></div>
        <div class="grid cols-2">
          ${data.gifts.length
            ? data.gifts.map((g) => `
                <div class="card">
                  <div class="card-head">
                    <div>
                      <p class="card-title">${esc(g.name)}</p>
                      <div class="small muted"><span class="badge ${esc(g.status)}">${esc(g.status)}</span>${g.price ? ` · ${esc(fmtMoney(g.price, g.currency))}` : ""}</div>
                    </div>
                    <div class="card-actions">
                      <button class="btn xs ghost" data-edit-gift="${g.id}">Edit</button>
                      <button class="btn xs danger" data-del-gift="${g.id}">✕</button>
                    </div>
                  </div>
                  ${g.url && safeHref(g.url) ? `<a class="small" href="${esc(safeHref(g.url))}" target="_blank" rel="noopener noreferrer" style="color:var(--accent)">Open link ↗</a>` : ""}
                  ${g.notes ? `<div class="small muted" style="margin-top:4px">${esc(g.notes)}</div>` : ""}
                </div>`).join("")
            : `<div class="card empty">No gift ideas saved yet.</div>`}
        </div>`;
    } else if (pt === "debts") {
      tabBody = `
        <div class="row-between"><h3>Debts / IOUs (${data.debts.length})</h3><button class="btn sm primary" id="pt-add-debt">+ Debt / IOU</button></div>
        <div class="grid">
          ${data.debts.length
            ? data.debts.map((d) => `
                <div class="card row-between" style="${d.settled ? "opacity:0.55" : ""}">
                  <div>
                    <span class="badge ${esc(d.direction)}">${d.direction === "lent" ? "They owe me" : "I owe them"}</span>
                    <strong style="margin-left:6px">${esc(fmtMoney(d.amount, d.currency))}</strong>
                    ${d.settled ? `<span class="badge ok">Settled</span>` : ""}
                    <div class="small muted">${esc(d.happened_on)}${d.reason ? ` — ${esc(d.reason)}` : ""}</div>
                  </div>
                  <div class="card-actions">
                    <button class="btn sm ${d.settled ? "ghost" : "ok"}" data-settle-debt="${d.id}">${d.settled ? "Reopen" : "Settle"}</button>
                    <button class="btn sm danger" data-del-debt="${d.id}">✕</button>
                  </div>
                </div>`).join("")
            : `<div class="card empty">No debts/IOUs tracked.</div>`}
        </div>`;
    } else if (pt === "dates") {
      tabBody = `
        <div class="row-between"><h3>Important Dates (${data.dates.length})</h3><button class="btn sm primary" id="pt-add-date">+ Date</button></div>
        <div class="grid cols-2">
          ${p.birthday ? `<div class="card"><strong>🎂 Birthday</strong><div class="small muted">${esc(p.birthday)} · Yearly</div></div>` : ""}
          ${data.dates.map((d) => `
            <div class="card row-between">
              <div>
                <strong>📅 ${esc(d.label)}</strong>
                <div class="small muted">${esc(d.date_value)} · ${d.recurring ? "Yearly" : "One-off"}</div>
                ${d.notes ? `<div class="small muted">${esc(d.notes)}</div>` : ""}
              </div>
              <button class="btn sm danger" data-del-date="${d.id}">✕</button>
            </div>`).join("")}
        </div>
        ${!p.birthday && !data.dates.length ? `<div class="card empty">No dates saved yet.</div>` : ""}`;
    } else if (pt === "links") {
      tabBody = `
        <div class="grid cols-2">
          <div class="card">
            <div class="section-head"><h3>Contact Channels</h3><button class="btn sm primary" id="pt-add-contact">+ Contact</button></div>
            ${p.contact ? `<div class="row-between" style="padding:5px 0;border-bottom:1px solid var(--border)"><div><span class="badge">primary</span> ${contactLinkHTML(p.contact)}</div><button class="btn xs ghost" data-copy-val="${esc(p.contact)}">Copy</button></div>` : ""}
            ${data.contacts.map((c) => `
              <div class="row-between" style="padding:5px 0;border-bottom:1px solid var(--border)">
                <div><span class="badge">${esc(c.label)}</span> ${contactLinkHTML(c.value, c.label)}</div>
                <div class="card-actions">
                  <button class="btn xs ghost" data-copy-val="${esc(c.value)}">Copy</button>
                  <button class="btn xs danger" data-del-contact="${c.id}">✕</button>
                </div>
              </div>`).join("")}
            ${!p.contact && !data.contacts.length ? `<div class="small muted">No contact details yet.</div>` : ""}
          </div>
          <div class="card">
            <div class="section-head"><h3>Relationships</h3><button class="btn sm primary" id="pt-add-rel">+ Link</button></div>
            ${data.relationships.map((r) => `
              <div class="row-between" style="padding:5px 0;border-bottom:1px solid var(--border)">
                <div style="cursor:pointer" data-jump-person="${r.related_id}"><strong>${esc(r.related_name)}</strong> <span class="badge">${esc(r.kind)}</span>${r.notes ? `<div class="small muted">${esc(r.notes)}</div>` : ""}</div>
                <button class="btn xs danger" data-del-rel="${r.id}">✕</button>
              </div>`).join("")}
            ${!data.relationships.length ? `<div class="small muted">Link spouses, siblings, coworkers, mutual friends…</div>` : ""}
          </div>
        </div>`;
    } else if (pt === "tasks") {
      tabBody = `
        <div class="row-between"><h3>Linked Tasks (${data.tasks.length})</h3><button class="btn sm primary" id="pt-add-task">+ Follow-up</button></div>
        <div class="grid">${data.tasks.length ? data.tasks.map(taskRowHTML).join("") : `<div class="card empty">No follow-ups linked.</div>`}</div>`;
    } else if (pt === "files") {
      tabBody = `
        <div class="row-between"><h3>Attachments (${data.files.length})</h3></div>
        <div class="dropzone" id="person-dropzone">Tap or drop a file/photo to attach to ${esc(p.name)} (max 200 MB · streamed directly to storage)<input type="file" id="person-file-input" class="hidden" /></div>
        <div class="grid">${data.files.length ? data.files.map((f) => fileRowHTML(f)).join("") : ""}</div>`;
    }

    el.innerHTML = `
      <div class="toolbar">
        <button class="btn sm ghost" id="back-people">← People</button>
        <div style="flex:1"></div>
        <button class="btn sm" id="p-avatar-btn">📷 Photo</button>
        <button class="btn sm" id="p-edit-btn">Edit Profile</button>
        <input type="file" id="p-avatar-input" accept="image/*" class="hidden" />
      </div>

      <div class="card">
        <div class="profile-hero">
          ${avatarHTML(p, true)}
          <div class="profile-hero-info">
            <h2>${p.pinned ? "★ " : ""}${esc(p.name)}${p.nickname ? ` <span class="muted small">“${esc(p.nickname)}”</span>` : ""}</h2>
            <div class="row small muted" style="margin-top:4px">
              <span class="badge">${esc(p.relation)}</span>
              ${p.role || p.company ? `<span>${esc([p.role, p.company].filter(Boolean).join(" @ "))}</span>` : ""}
              ${p.location ? `<span>📍 ${esc(p.location)}</span>` : ""}
              ${p.last_talked ? `<span>Last talked: <strong>${esc(p.last_talked)}</strong>${p.days_since_talk != null ? ` (${p.days_since_talk}d ago)` : ""}</span>` : ""}
              ${p.touch_every_days > 0 ? `<span class="badge ${p.catchup_overdue ? "warn" : "ok"}">${p.catchup_overdue ? "Catch up due!" : `Every ${p.touch_every_days}d`}</span>` : ""}
            </div>
            <div>${renderTags(p.tags)}</div>
          </div>
          <div class="person-hero-actions">
            <button type="button" class="btn sm primary" id="p-chat-btn">💬 ${p.chat_room_id ? "Chat" : "Start DM"}</button>
            <button type="button" class="btn sm" id="p-call-btn" title="Voice call">📞 Call</button>
            <button type="button" class="btn sm" id="p-video-btn" title="Video call">📹 Video</button>
          </div>
        </div>

        ${p.how_met || p.likes || p.dislikes || p.allergies ? `
          <div class="fact-grid" style="margin-top:14px">
            ${p.how_met ? `<div class="fact-box"><div class="k">How we met</div><div>${esc(p.how_met)}</div></div>` : ""}
            ${p.likes ? `<div class="fact-box"><div class="k">Likes / Favorites</div><div>${esc(p.likes)}</div></div>` : ""}
            ${p.dislikes ? `<div class="fact-box"><div class="k">Dislikes</div><div>${esc(p.dislikes)}</div></div>` : ""}
            ${p.allergies ? `<div class="fact-box"><div class="k">Allergies / Watch</div><div>${esc(p.allergies)}</div></div>` : ""}
          </div>` : ""}
        ${p.notes ? `<div class="md-body" style="margin-top:12px;border-top:1px solid var(--border);padding-top:10px">${renderMD(p.notes)}</div>` : ""}
      </div>

      <div class="subtabs">
        ${[
          ["timeline", `Timeline (${data.interactions.length})`],
          ["gifts", `Gifts (${data.gifts.length})`],
          ["debts", `Debts (${data.debts.length})`],
          ["dates", `Dates (${data.dates.length + (p.birthday ? 1 : 0)})`],
          ["links", `Contacts & Links`],
          ["tasks", `Tasks (${data.tasks.length})`],
          ["files", `Files (${data.files.length})`],
        ].map(([k, lbl]) => `<button class="${pt === k ? "active" : ""}" data-pt="${k}">${esc(lbl)}</button>`).join("")}
      </div>

      <div class="grid">${tabBody}</div>
    `;

    $("#back-people").onclick = () => switchTab("people");
    $("#p-chat-btn").onclick = () => openPersonChat(id, null);
    $("#p-call-btn").onclick = () => openPersonChat(id, "voice");
    $("#p-video-btn").onclick = () => openPersonChat(id, "video");
    $("#p-edit-btn").onclick = () => openPersonModal(p, () => renderPersonPage(id));
    $("#p-avatar-btn").onclick = () => $("#p-avatar-input").click();
    $("#p-avatar-input").onchange = async (e) => {
      const f = e.target.files[0];
      if (!f) return;
      const fd = new FormData();
      fd.append("file", f);
      fd.append("entity_type", "person");
      fd.append("entity_id", String(id));
      fd.append("notes", "Avatar");
      try {
        const uploaded = await api("/api/files", { method: "POST", formData: fd });
        await api(`/api/people/${id}`, { method: "PUT", body: { ...p, avatar_file_id: uploaded.id } });
        toast("Photo updated");
        renderPersonPage(id);
      } catch (err) {
        toast(err.message || "Photo upload failed");
      }
    };

    $$("[data-pt]", el).forEach((b) => (b.onclick = () => { state.personTab = b.dataset.pt; renderPersonPage(id); }));
    $$("[data-jump-person]", el).forEach((n) => (n.onclick = () => { state.personTab = "timeline"; renderPersonPage(Number(n.dataset.jumpPerson)); }));
    $$("[data-copy-val]", el).forEach((b) => (b.onclick = () => copyText(b.dataset.copyVal)));

    // Sub-tab bindings
    if ($("#pt-add-int")) $("#pt-add-int").onclick = () => openInteractionModal(id, null, () => renderPersonPage(id));
    const intMap = new Map(data.interactions.map((x) => [x.id, x]));
    $$("[data-edit-int]", el).forEach((b) => (b.onclick = () => openInteractionModal(id, intMap.get(Number(b.dataset.editInt)), () => renderPersonPage(id))));
    $$("[data-del-int]", el).forEach((b) => (b.onclick = async () => { await api(`/api/interactions/${b.dataset.delInt}`, { method: "DELETE" }); renderPersonPage(id); }));

    if ($("#pt-add-gift")) $("#pt-add-gift").onclick = () => openGiftModal(id, null, () => renderPersonPage(id));
    const giftMap = new Map(data.gifts.map((x) => [x.id, x]));
    $$("[data-edit-gift]", el).forEach((b) => (b.onclick = () => openGiftModal(id, giftMap.get(Number(b.dataset.editGift)), () => renderPersonPage(id))));
    $$("[data-del-gift]", el).forEach((b) => (b.onclick = async () => { await api(`/api/gifts/${b.dataset.delGift}`, { method: "DELETE" }); renderPersonPage(id); }));

    if ($("#pt-add-debt")) $("#pt-add-debt").onclick = () => openDebtModal(id, () => renderPersonPage(id));
    const debtMap = new Map(data.debts.map((x) => [x.id, x]));
    $$("[data-settle-debt]", el).forEach((b) => (b.onclick = async () => {
      const d = debtMap.get(Number(b.dataset.settleDebt));
      await api(`/api/debts/${d.id}`, { method: "PUT", body: { ...d, settled: !d.settled } });
      renderPersonPage(id);
    }));
    $$("[data-del-debt]", el).forEach((b) => (b.onclick = async () => { await api(`/api/debts/${b.dataset.delDebt}`, { method: "DELETE" }); renderPersonPage(id); }));

    if ($("#pt-add-date")) $("#pt-add-date").onclick = () => openDateModal(id, () => renderPersonPage(id));
    $$("[data-del-date]", el).forEach((b) => (b.onclick = async () => { await api(`/api/dates/${b.dataset.delDate}`, { method: "DELETE" }); renderPersonPage(id); }));

    if ($("#pt-add-contact")) $("#pt-add-contact").onclick = () => openContactModal(id, () => renderPersonPage(id));
    $$("[data-del-contact]", el).forEach((b) => (b.onclick = async () => { await api(`/api/contacts/${b.dataset.delContact}`, { method: "DELETE" }); renderPersonPage(id); }));

    if ($("#pt-add-rel")) $("#pt-add-rel").onclick = () => openRelationshipModal(id, allPeople, () => renderPersonPage(id));
    $$("[data-del-rel]", el).forEach((b) => (b.onclick = async () => { await api(`/api/relationships/${b.dataset.delRel}`, { method: "DELETE" }); renderPersonPage(id); }));

    if ($("#pt-add-task")) $("#pt-add-task").onclick = () => openTaskModal({ title: "", notes: "", due_date: "", priority: "normal", recurrence: "none", person_id: id, done: false }, () => renderPersonPage(id));
    bindTaskActions(el, new Map(data.tasks.map((t) => [t.id, t])), () => renderPersonPage(id));

    if ($("#person-dropzone")) bindUploadDropzone($("#person-dropzone"), $("#person-file-input"), "person", id, () => renderPersonPage(id));
    $$("[data-del-file]", el).forEach((b) => (b.onclick = async () => { if (confirm("Delete file?")) { await api(`/api/files/${b.dataset.delFile}`, { method: "DELETE" }); renderPersonPage(id); } }));
  }

  function openPersonModal(person, onDone) {
    const p = person || {
      name: "", nickname: "", relation: "friend", contact: "", company: "", role: "",
      location: "", how_met: "", birthday: "", tags: "", likes: "", dislikes: "",
      allergies: "", notes: "", last_talked: "", touch_every_days: 0, avatar_color: "", pinned: false,
    };
    openModal(
      person ? `Edit ${person.name}` : "Add Person",
      `<form id="m-form" class="form-stack">
        <div class="form-row">
          <label>Name <input name="name" value="${esc(p.name)}" required /></label>
          <label>Nickname <input name="nickname" value="${esc(p.nickname)}" /></label>
        </div>
        <div class="form-row-3">
          <label>Relation
            <select name="relation">
              ${["friend", "family", "partner", "work", "acquaintance", "other"].map((r) => `<option value="${r}" ${p.relation === r ? "selected" : ""}>${r}</option>`).join("")}
            </select>
          </label>
          <label>Birthday <input name="birthday" value="${esc(p.birthday)}" placeholder="YYYY-MM-DD or MM-DD" /></label>
          <label>Catch up every (days) <input type="number" min="0" name="touch_every_days" value="${Number(p.touch_every_days || 0)}" /></label>
        </div>
        <div class="form-row">
          <label>Primary Contact <input name="contact" value="${esc(p.contact)}" placeholder="phone / @handle / email" /></label>
          <label>Location / City <input name="location" value="${esc(p.location)}" /></label>
        </div>
        <div class="form-row">
          <label>Company <input name="company" value="${esc(p.company)}" /></label>
          <label>Role / Job <input name="role" value="${esc(p.role)}" /></label>
        </div>
        <div class="form-row">
          <label>How we met <input name="how_met" value="${esc(p.how_met)}" /></label>
          <label>Last talked <input type="date" name="last_talked" value="${esc(p.last_talked)}" /></label>
        </div>
        <div class="form-row">
          <label>Likes / Favorites <input name="likes" value="${esc(p.likes)}" placeholder="coffee, bikes, ramen" /></label>
          <label>Dislikes <input name="dislikes" value="${esc(p.dislikes)}" /></label>
        </div>
        <div class="form-row">
          <label>Allergies / Watch out <input name="allergies" value="${esc(p.allergies)}" /></label>
          <label>Tags <input name="tags" value="${esc(p.tags)}" placeholder="college, tech, family" /></label>
        </div>
        <label>Notes (Markdown supported) <textarea name="notes">${esc(p.notes)}</textarea></label>
        <label class="check-label"><input type="checkbox" name="pinned" ${p.pinned ? "checked" : ""} /> Star / Pin</label>
        <div class="modal-actions">
          ${person ? `<button type="button" id="m-del" class="btn danger">Delete</button>` : ""}
          <button type="submit" class="btn primary">Save</button>
        </div>
      </form>`,
      (root) => {
        $("#m-form", root).onsubmit = async (e) => {
          e.preventDefault();
          const fd = new FormData(e.target);
          const payload = {
            name: fd.get("name"),
            nickname: fd.get("nickname"),
            relation: fd.get("relation"),
            birthday: fd.get("birthday"),
            touch_every_days: Number(fd.get("touch_every_days") || 0),
            contact: fd.get("contact"),
            location: fd.get("location"),
            company: fd.get("company"),
            role: fd.get("role"),
            how_met: fd.get("how_met"),
            last_talked: fd.get("last_talked"),
            likes: fd.get("likes"),
            dislikes: fd.get("dislikes"),
            allergies: fd.get("allergies"),
            tags: fd.get("tags"),
            notes: fd.get("notes"),
            avatar_color: p.avatar_color,
            avatar_file_id: p.avatar_file_id,
            pinned: fd.get("pinned") === "on",
          };
          if (person) await api(`/api/people/${person.id}`, { method: "PUT", body: payload });
          else await api("/api/people", { method: "POST", body: payload });
          closeModal();
          toast(person ? "Profile updated" : "Person added");
          onDone();
        };
        const del = $("#m-del", root);
        if (del) del.onclick = async () => {
          if (!confirm(`Delete ${person.name} and all their logs/gifts/debts?`)) return;
          await api(`/api/people/${person.id}`, { method: "DELETE" });
          closeModal();
          toast("Deleted");
          switchTab("people");
        };
      }
    );
  }

  function openInteractionModal(personId, item, onDone) {
    const it = item || { kind: "chat", happened_on: todayISO(), mood: "", summary: "" };
    openModal(
      item ? "Edit Interaction" : "Log Interaction",
      `<form id="m-form" class="form-stack">
        <div class="form-row-3">
          <label>Type
            <select name="kind">
              ${["chat", "met", "call", "video", "email", "gift", "note", "other"].map((k) => `<option value="${k}" ${it.kind === k ? "selected" : ""}>${k}</option>`).join("")}
            </select>
          </label>
          <label>Date <input type="date" name="happened_on" value="${esc(it.happened_on)}" /></label>
          <label>Vibe / Mood
            <select name="mood">
              <option value="">None</option>
              ${Object.entries(MOODS).map(([k, emo]) => `<option value="${k}" ${it.mood === k ? "selected" : ""}>${emo} ${k}</option>`).join("")}
            </select>
          </label>
        </div>
        <label>Summary <textarea name="summary" required placeholder="What did you talk about?">${esc(it.summary)}</textarea></label>
        <div class="modal-actions"><button type="submit" class="btn primary">Save</button></div>
      </form>`,
      (root) => {
        $("#m-form", root).onsubmit = async (e) => {
          e.preventDefault();
          const fd = new FormData(e.target);
          const payload = { kind: fd.get("kind"), happened_on: fd.get("happened_on"), mood: fd.get("mood"), summary: fd.get("summary") };
          if (item) await api(`/api/interactions/${item.id}`, { method: "PUT", body: payload });
          else await api(`/api/people/${personId}/interactions`, { method: "POST", body: payload });
          closeModal();
          toast("Interaction saved");
          onDone();
        };
      }
    );
  }

  function openGiftModal(personId, gift, onDone) {
    const g = gift || { name: "", status: "idea", price: "", currency: state.currency, url: "", notes: "" };
    openModal(
      gift ? "Edit Gift" : "Add Gift Idea",
      `<form id="m-form" class="form-stack">
        <label>Gift / Idea <input name="name" value="${esc(g.name)}" required /></label>
        <div class="form-row-3">
          <label>Status
            <select name="status">
              ${["idea", "planned", "given"].map((s) => `<option value="${s}" ${g.status === s ? "selected" : ""}>${s}</option>`).join("")}
            </select>
          </label>
          <label>Price <input type="number" step="any" name="price" value="${esc(g.price || "")}" /></label>
          <label>Currency <input name="currency" value="${esc(g.currency || state.currency)}" /></label>
        </div>
        <label>Link / URL <input name="url" value="${esc(g.url)}" placeholder="https://…" /></label>
        <label>Notes <textarea name="notes">${esc(g.notes)}</textarea></label>
        <div class="modal-actions"><button type="submit" class="btn primary">Save</button></div>
      </form>`,
      (root) => {
        $("#m-form", root).onsubmit = async (e) => {
          e.preventDefault();
          const fd = new FormData(e.target);
          const payload = { name: fd.get("name"), status: fd.get("status"), price: Number(fd.get("price") || 0), currency: fd.get("currency"), url: fd.get("url"), notes: fd.get("notes") };
          if (gift) await api(`/api/gifts/${gift.id}`, { method: "PUT", body: payload });
          else await api(`/api/people/${personId}/gifts`, { method: "POST", body: payload });
          closeModal();
          toast("Gift saved");
          onDone();
        };
      }
    );
  }

  function openDebtModal(personId, onDone) {
    openModal(
      "Add Debt / IOU",
      `<form id="m-form" class="form-stack">
        <div class="form-row-3">
          <label>Direction
            <select name="direction">
              <option value="lent">They owe me (lent)</option>
              <option value="owed">I owe them (borrowed)</option>
            </select>
          </label>
          <label>Amount <input type="number" step="any" min="0.01" name="amount" required /></label>
          <label>Currency <input name="currency" value="${esc(state.currency)}" /></label>
        </div>
        <div class="form-row">
          <label>Date <input type="date" name="happened_on" value="${todayISO()}" /></label>
          <label>Reason <input name="reason" placeholder="Dinner, loan, split bill…" /></label>
        </div>
        <div class="modal-actions"><button type="submit" class="btn primary">Save</button></div>
      </form>`,
      (root) => {
        $("#m-form", root).onsubmit = async (e) => {
          e.preventDefault();
          const fd = new FormData(e.target);
          await api(`/api/people/${personId}/debts`, {
            method: "POST",
            body: { direction: fd.get("direction"), amount: Number(fd.get("amount")), currency: fd.get("currency"), happened_on: fd.get("happened_on"), reason: fd.get("reason") },
          });
          closeModal();
          toast("IOU added");
          onDone();
        };
      }
    );
  }

  function openDateModal(personId, onDone) {
    openModal(
      "Add Important Date",
      `<form id="m-form" class="form-stack">
        <label>Label <input name="label" required placeholder="Anniversary, Graduation, Visa expiry…" /></label>
        <div class="form-row">
          <label>Date <input name="date_value" required placeholder="YYYY-MM-DD or MM-DD" /></label>
          <label class="check-label" style="margin-top:18px"><input type="checkbox" name="recurring" checked /> Repeats yearly</label>
        </div>
        <label>Notes <input name="notes" /></label>
        <div class="modal-actions"><button type="submit" class="btn primary">Save</button></div>
      </form>`,
      (root) => {
        $("#m-form", root).onsubmit = async (e) => {
          e.preventDefault();
          const fd = new FormData(e.target);
          await api(`/api/people/${personId}/dates`, {
            method: "POST",
            body: { label: fd.get("label"), date_value: fd.get("date_value"), recurring: fd.get("recurring") === "on", notes: fd.get("notes") },
          });
          closeModal();
          toast("Date saved");
          onDone();
        };
      }
    );
  }

  function openContactModal(personId, onDone) {
    openModal(
      "Add Contact Channel",
      `<form id="m-form" class="form-stack">
        <div class="form-row">
          <label>Label
            <select name="label">
              ${["phone", "whatsapp", "email", "instagram", "telegram", "github", "address", "other"].map((l) => `<option value="${l}">${l}</option>`).join("")}
            </select>
          </label>
          <label>Value <input name="value" required /></label>
        </div>
        <div class="modal-actions"><button type="submit" class="btn primary">Add</button></div>
      </form>`,
      (root) => {
        $("#m-form", root).onsubmit = async (e) => {
          e.preventDefault();
          const fd = new FormData(e.target);
          await api(`/api/people/${personId}/contacts`, { method: "POST", body: { label: fd.get("label"), value: fd.get("value") } });
          closeModal();
          toast("Contact added");
          onDone();
        };
      }
    );
  }

  function openRelationshipModal(personId, allPeople, onDone) {
    const others = allPeople.filter((x) => x.id !== personId);
    if (!others.length) { toast("Add another person first"); return; }
    openModal(
      "Link Relationship",
      `<form id="m-form" class="form-stack">
        <div class="form-row">
          <label>Related Person
            <select name="related_id">${others.map((o) => `<option value="${o.id}">${esc(o.name)}</option>`).join("")}</select>
          </label>
          <label>Kind
            <select name="kind">
              ${["spouse", "partner", "parent", "child", "sibling", "family", "friend", "coworker", "mentor", "other"].map((k) => `<option value="${k}">${k}</option>`).join("")}
            </select>
          </label>
        </div>
        <label>Notes <input name="notes" /></label>
        <div class="modal-actions"><button type="submit" class="btn primary">Link</button></div>
      </form>`,
      (root) => {
        $("#m-form", root).onsubmit = async (e) => {
          e.preventDefault();
          const fd = new FormData(e.target);
          await api(`/api/people/${personId}/relationships`, {
            method: "POST",
            body: { related_id: Number(fd.get("related_id")), kind: fd.get("kind"), notes: fd.get("notes") },
          });
          closeModal();
          toast("Relationship linked");
          onDone();
        };
      }
    );
  }

  // TASKS
  async function renderTasks() {
    const el = $("#content");
    const [items, people] = await Promise.all([
      api(`/api/tasks?filter=${encodeURIComponent(state.taskFilter)}`),
      api("/api/people"),
    ]);
    state.people = people;
    const map = new Map(items.map((t) => [t.id, t]));
    el.innerHTML = `
      <form id="quick-task-form" class="card quick-row">
        <input id="qt-title" type="text" placeholder="Quick add task…" required />
        <input id="qt-due" type="date" style="max-width:150px" />
        <input id="qt-time" type="time" style="max-width:118px" title="Due time (HH:MM)" />
        <button type="submit" class="btn primary">Add</button>
      </form>
      <div class="toolbar">
        <div class="pills">
          ${["open", "due", "done", "all"].map((f) => `<button class="pill${state.taskFilter === f ? " active" : ""}" data-filter="${f}">${f}</button>`).join("")}
        </div>
        <button id="new-task-btn" class="btn primary">+ Detailed Task</button>
      </div>
      <div class="grid">${items.length ? items.map(taskRowHTML).join("") : `<div class="card empty">No tasks here.</div>`}</div>
    `;
    $("#quick-task-form").onsubmit = async (e) => {
      e.preventDefault();
      await api("/api/tasks", { method: "POST", body: { title: $("#qt-title").value, due_date: $("#qt-due").value, due_time: $("#qt-time").value } });
      toast("Task added");
      renderTasks();
    };
    $$("[data-filter]", el).forEach((b) => (b.onclick = () => { state.taskFilter = b.dataset.filter; renderTasks(); }));
    $("#new-task-btn").onclick = () => openTaskModal(null, renderTasks);
    bindTaskActions(el, map, renderTasks);
    $$("[data-jump-person]", el).forEach((n) => (n.onclick = () => { state.personTab = "tasks"; switchTab("person-detail", { personId: Number(n.dataset.jumpPerson) }); }));
  }

  function bindTaskActions(root, map, refresh) {
    $$("[data-toggle-task]", root).forEach((cb) => {
      cb.onchange = async () => {
        const t = map.get(Number(cb.dataset.toggleTask));
        if (!t) return;
        const res = await api(`/api/tasks/${t.id}`, { method: "PUT", body: { ...t, done: cb.checked } });
        toast(res.spawned ? `Done! Next due ${res.spawned.due_date}` : cb.checked ? "Done!" : "Reopened");
        refresh();
      };
    });
    $$("[data-edit-task]", root).forEach((b) => {
      b.onclick = () => {
        const t = map.get(Number(b.dataset.editTask));
        if (t) openTaskModal(t, refresh);
      };
    });
    $$("[data-share-task]", root).forEach((b) => {
      b.onclick = () => {
        const t = map.get(Number(b.dataset.shareTask));
        if (t) openTaskShareModal(t);
      };
    });
  }

  function formatTaskShareText(t, linkUrl = "") {
    const due = [t.due_date, t.due_time].filter(Boolean).join(" ");
    const parts = [`${t.done ? "☑" : "☐"} ${t.title}`];
    if (due) parts[0] += ` — Due ${due}`;
    if (t.priority && t.priority !== "normal") parts[0] += ` (${t.priority})`;
    if (t.notes) parts.push(t.notes.trim());
    if (linkUrl) parts.push(linkUrl);
    return parts.join("\n");
  }

  async function openTaskShareModal(task, createdInfo = null) {
    const [shares, rooms, me] = await Promise.all([
      api(`/api/tasks/${task.id}/shares`).catch(() => []),
      api("/api/chat/rooms").catch(() => []),
      api("/api/auth/me").catch(() => ({})),
    ]);
    const publicBase = (createdInfo?.public_url || me?.public_url || location.origin).replace(/\/+$/, "");
    const fullUrl = createdInfo ? (createdInfo.url || `${publicBase}${createdInfo.url_path}`) : "";
    const qrSrc = fullUrl ? `/api/qr/render?size=480&text=${encodeURIComponent(fullUrl)}` : "";
    const shareText = formatTaskShareText(task, fullUrl);
    const activeShares = (shares || []).filter((s) => !s.revoked);
    const dueLabel = [task.due_date, task.due_time].filter(Boolean).join(" ");
    openModal(`Share Task`, `
      <div class="form-stack">
        <div style="padding:10px 12px;background:var(--surface-2);border:1px solid var(--border);border-radius:10px">
          <div style="font-weight:600">${esc(task.title)}</div>
          <div class="small muted">${dueLabel ? `Due ${esc(dueLabel)} · ` : ""}${esc(task.priority || "normal")}</div>
        </div>
        ${fullUrl ? `
          <div class="token-once" style="align-items:center;text-align:center">
            <img src="${qrSrc}" alt="Task share QR" style="width:150px;height:150px;border-radius:10px;background:#fff;padding:6px" />
            <code class="small mono" style="word-break:break-all">${esc(fullUrl)}</code>
            <div class="row" style="gap:6px;justify-content:center;flex-wrap:wrap">
              <button type="button" class="btn sm primary" id="ts-copy-link">Copy Link</button>
              <button type="button" class="btn sm" id="ts-copy-txt">Copy Text</button>
              ${navigator.share ? `<button type="button" class="btn sm" id="ts-native">Share…</button>` : ""}
            </div>
          </div>` : `
          <div class="row" style="gap:6px;flex-wrap:wrap">
            <button type="button" class="btn sm" id="ts-copy-txt">Copy Text</button>
            <a class="btn sm" href="/api/tasks/${task.id}/ics">📅 Export .ics</a>
            ${navigator.share ? `<button type="button" class="btn sm" id="ts-native">Share…</button>` : ""}
          </div>`}
        <form id="ts-chat-form" class="form-stack" style="gap:6px;padding-top:4px;border-top:1px solid var(--border)">
          <label>Send to Chat room
            <div class="quick-row">
              <select name="room_id">
                ${(rooms || []).map((r) => `<option value="${r.id}">${r.is_peer ? "🌐 " : ""}#${esc(r.name)}</option>`).join("")}
              </select>
              <button type="submit" class="btn sm primary">Send</button>
            </div>
          </label>
        </form>
        <form id="ts-link-form" class="form-stack" style="gap:6px;padding-top:4px;border-top:1px solid var(--border)">
          <div class="small muted">Create a shareable link (works without an account):</div>
          <label class="check-label small"><input type="checkbox" name="allow_edit" /> Allow other party to edit (title, due date/time, notes, done)</label>
          <div class="quick-row">
            <input name="label" placeholder="Label (optional, e.g. for Budi)" />
            <select name="expires_hours" style="max-width:130px">
              <option value="0">No expiry</option>
              <option value="24">24 hours</option>
              <option value="168">7 days</option>
              <option value="720">30 days</option>
            </select>
            <button type="submit" class="btn sm">Create Link</button>
          </div>
        </form>
        ${activeShares.length ? `
          <div class="grid" style="gap:5px">
            <div class="small muted">Active public links (${activeShares.length}):</div>
            ${activeShares.map((s) => `
              <div class="row-between" style="padding:5px 8px;background:var(--surface-2);border-radius:8px">
                <span class="small">
                  ${esc(s.label || "Shared link")}
                  <span class="badge ${s.allow_edit ? "ok" : "low"}" style="margin-left:4px">${s.allow_edit ? "can edit" : "view only"}</span>
                  ${s.expires_at ? ` · exp ${esc(s.expires_at.slice(0, 10))}` : ""}
                  ${s.last_edited_by ? ` · edited by ${esc(s.last_edited_by)}` : ""}
                </span>
                <button type="button" class="btn xs danger" data-revoke-ts="${s.id}">Revoke</button>
              </div>`).join("")}
          </div>` : ""}
      </div>
    `, (root) => {
      if ($("#ts-copy-link", root)) $("#ts-copy-link", root).onclick = () => copyText(fullUrl);
      if ($("#ts-copy-txt", root)) $("#ts-copy-txt", root).onclick = () => copyText(shareText);
      if ($("#ts-native", root)) $("#ts-native", root).onclick = () => navigator.share({ title: task.title, text: shareText, url: fullUrl || undefined }).catch(() => {});
      const chatForm = $("#ts-chat-form", root);
      if (chatForm) chatForm.onsubmit = async (e) => {
        e.preventDefault();
        const rid = Number(new FormData(e.target).get("room_id") || 0);
        if (!rid) { toast("No chat room available"); return; }
        await api("/api/chat/messages", {
          method: "POST",
          body: { room_id: rid, sender: state.chatSender || state.owner || "Me", body: shareText },
        });
        toast("Sent to chat!");
      };
      $("#ts-link-form", root).onsubmit = async (e) => {
        e.preventDefault();
        const fd = new FormData(e.target);
        const created = await api(`/api/tasks/${task.id}/shares`, {
          method: "POST",
          body: {
            label: String(fd.get("label") || ""),
            allow_edit: fd.get("allow_edit") === "on",
            expires_hours: Number(fd.get("expires_hours") || 0),
          },
        });
        toast("Share link created!");
        openTaskShareModal(task, created);
      };
      $$("[data-revoke-ts]", root).forEach((rb) => (rb.onclick = async () => {
        await api(`/api/task-shares/${rb.dataset.revokeTs}`, { method: "DELETE" });
        toast("Link revoked");
        openTaskShareModal(task, null);
      }));
    });
  }

  async function openItemShareModal(itemType, item, createdInfo = null) {
    if (!item) return;
    const isNote = itemType === "note";
    const [shares, rooms, me] = await Promise.all([
      api(`/api/item-shares?type=${encodeURIComponent(itemType)}&id=${item.id}`).catch(() => []),
      api("/api/chat/rooms").catch(() => []),
      api("/api/auth/me").catch(() => ({})),
    ]);
    const publicBase = (createdInfo?.public_url || me?.public_url || location.origin).replace(/\/+$/, "");
    const fullUrl = createdInfo ? (createdInfo.url || `${publicBase}${createdInfo.url_path}`) : "";
    const qrSrc = fullUrl ? `/api/qr/render?size=480&text=${encodeURIComponent(fullUrl)}` : "";
    const activeShares = (shares || []).filter((s) => !s.revoked);
    const title = isNote ? (item.title || "Journal Entry") : `${item.person_name || "IOU"} · ${fmtMoney(item.amount, item.currency)} (${item.direction === "lent" ? "owes me" : "I owe"})`;
    const shareText = isNote
      ? `${title}\n${item.body || ""}${fullUrl ? "\n" + fullUrl : ""}`
      : `IOU: ${item.person_name || ""} — ${item.direction === "lent" ? "owes me" : "I owe"} ${fmtMoney(item.amount, item.currency)}${item.reason ? ` (${item.reason})` : ""}${item.settled ? " [Settled]" : ""}${fullUrl ? "\n" + fullUrl : ""}`;

    openModal(`Share ${isNote ? "Note" : "IOU"}`, `
      <div class="form-stack">
        <div style="padding:10px 12px;background:var(--surface-2);border:1px solid var(--border);border-radius:10px">
          <div style="font-weight:600">${esc(title)}</div>
          ${!isNote && item.reason ? `<div class="small muted">${esc(item.reason)}</div>` : ""}
        </div>
        ${fullUrl ? `
          <div class="token-once" style="align-items:center;text-align:center">
            <img src="${qrSrc}" alt="Share QR" style="width:150px;height:150px;border-radius:10px;background:#fff;padding:6px" />
            <code class="small mono" style="word-break:break-all">${esc(fullUrl)}</code>
            <div class="row" style="gap:6px;justify-content:center;flex-wrap:wrap">
              <button type="button" class="btn sm primary" id="is-copy-link">Copy Link</button>
              <button type="button" class="btn sm" id="is-copy-txt">Copy Text</button>
              ${navigator.share ? `<button type="button" class="btn sm" id="is-native">Share…</button>` : ""}
            </div>
          </div>` : `
          <div class="row" style="gap:6px;flex-wrap:wrap">
            <button type="button" class="btn sm" id="is-copy-txt">Copy Text</button>
            ${navigator.share ? `<button type="button" class="btn sm" id="is-native">Share…</button>` : ""}
          </div>`}
        <form id="is-chat-form" class="form-stack" style="gap:6px;padding-top:4px;border-top:1px solid var(--border)">
          <label>Send to Chat room
            <div class="quick-row">
              <select name="room_id">
                ${(rooms || []).map((r) => `<option value="${r.id}">${r.is_peer ? "🌐 " : ""}#${esc(r.name)}</option>`).join("")}
              </select>
              <button type="submit" class="btn sm primary">Send</button>
            </div>
          </label>
        </form>
        <form id="is-link-form" class="form-stack" style="gap:6px;padding-top:4px;border-top:1px solid var(--border)">
          <div class="small muted">Create a shareable link (works without an account):</div>
          <label class="check-label small"><input type="checkbox" name="allow_edit" /> Allow other party to edit${isNote ? "" : " (amount, reason, date, settled — direction locked)"}</label>
          <div class="quick-row">
            <input name="label" placeholder="Label (optional, e.g. for Budi)" />
            <select name="expires_hours" style="max-width:130px">
              <option value="0">No expiry</option>
              <option value="24">24 hours</option>
              <option value="168">7 days</option>
              <option value="720">30 days</option>
            </select>
            <button type="submit" class="btn sm">Create Link</button>
          </div>
        </form>
        ${activeShares.length ? `
          <div class="grid" style="gap:5px">
            <div class="small muted">Active share links (${activeShares.length}):</div>
            ${activeShares.map((s) => `
              <div class="row-between" style="padding:5px 8px;background:var(--surface-2);border-radius:8px">
                <span class="small">
                  ${esc(s.label || "Shared link")}
                  <span class="badge ${s.allow_edit ? "ok" : "low"}" style="margin-left:4px">${s.allow_edit ? "can edit" : "view only"}</span>
                  ${s.expires_at ? ` · exp ${esc(s.expires_at.slice(0, 10))}` : ""}
                  ${s.last_edited_by ? ` · edited by ${esc(s.last_edited_by)}` : ""}
                </span>
                <button type="button" class="btn xs danger" data-revoke-is="${s.id}">Revoke</button>
              </div>`).join("")}
          </div>` : ""}
      </div>
    `, (root) => {
      if ($("#is-copy-link", root)) $("#is-copy-link", root).onclick = () => copyText(fullUrl);
      if ($("#is-copy-txt", root)) $("#is-copy-txt", root).onclick = () => copyText(shareText);
      if ($("#is-native", root)) $("#is-native", root).onclick = () => navigator.share({ title, text: shareText, url: fullUrl || undefined }).catch(() => {});
      const chatForm = $("#is-chat-form", root);
      if (chatForm) chatForm.onsubmit = async (e) => {
        e.preventDefault();
        const rid = Number(new FormData(e.target).get("room_id") || 0);
        if (!rid) { toast("No chat room available"); return; }
        await api("/api/chat/messages", {
          method: "POST",
          body: { room_id: rid, sender: state.chatSender || state.owner || "Me", body: shareText },
        });
        toast("Sent to chat!");
      };
      $("#is-link-form", root).onsubmit = async (e) => {
        e.preventDefault();
        const fd = new FormData(e.target);
        const created = await api("/api/item-shares", {
          method: "POST",
          body: {
            item_type: itemType,
            item_id: item.id,
            label: String(fd.get("label") || ""),
            allow_edit: fd.get("allow_edit") === "on",
            expires_hours: Number(fd.get("expires_hours") || 0),
          },
        });
        toast("Share link created!");
        openItemShareModal(itemType, item, created);
      };
      $$("[data-revoke-is]", root).forEach((rb) => (rb.onclick = async () => {
        await api(`/api/item-shares/${rb.dataset.revokeIs}`, { method: "DELETE" });
        toast("Link revoked");
        openItemShareModal(itemType, item, null);
      }));
    });
  }

  async function openTaskModal(task, onDone) {
    if (!state.people.length) state.people = await api("/api/people").catch(() => []);
    const isEdit = Boolean(task && task.id);
    const t = task || { title: "", notes: "", due_date: "", due_time: "", priority: "normal", recurrence: "none", person_id: null, done: false };
    openModal(
      isEdit ? "Edit Task" : "New Task",
      `<form id="m-form" class="form-stack">
        <label>Title <input name="title" value="${esc(t.title)}" required placeholder="Follow up with…" /></label>
        <div class="form-row">
          <label>Due Date <input type="date" id="task-due-input" name="due_date" value="${esc(t.due_date)}" /></label>
          <label>Due Time <input type="time" id="task-time-input" name="due_time" value="${esc(t.due_time || "")}" /></label>
        </div>
        <div class="form-row">
          <label>Priority
            <select name="priority">
              ${["low", "normal", "high"].map((p) => `<option value="${p}" ${t.priority === p ? "selected" : ""}>${p}</option>`).join("")}
            </select>
          </label>
          <label>Repeat
            <select name="recurrence">
              ${["none", "daily", "weekly", "monthly"].map((r) => `<option value="${r}" ${(t.recurrence || "none") === r ? "selected" : ""}>${r}</option>`).join("")}
            </select>
          </label>
        </div>
        <div class="pills">
          <button type="button" class="pill" data-qdue="0">Today</button>
          <button type="button" class="pill" data-qdue="1">Tomorrow</button>
          <button type="button" class="pill" data-qdue="7">+7 days</button>
          <button type="button" class="pill" data-qtime="09:00">09:00</button>
          <button type="button" class="pill" data-qtime="14:00">14:00</button>
          <button type="button" class="pill" data-qtime="20:00">20:00</button>
          <button type="button" class="pill" data-qdue="">Clear</button>
        </div>
        <label>Linked Person
          <select name="person_id">
            <option value="">None</option>
            ${state.people.map((p) => `<option value="${p.id}" ${t.person_id === p.id ? "selected" : ""}>${esc(p.name)}</option>`).join("")}
          </select>
        </label>
        <label>Notes <textarea name="notes">${esc(t.notes)}</textarea></label>
        <label class="check-label"><input type="checkbox" name="done" ${t.done ? "checked" : ""} /> Completed</label>
        <div class="modal-actions">
          ${isEdit ? `<button type="button" id="m-share" class="btn">Share</button><button type="button" id="m-del" class="btn danger">Delete</button>` : ""}
          <button type="submit" class="btn primary">Save</button>
        </div>
      </form>`,
      (root) => {
        $$("[data-qdue]", root).forEach((b) => {
          b.onclick = () => {
            $("#task-due-input", root).value = b.dataset.qdue === "" ? "" : todayISO(Number(b.dataset.qdue));
            if (b.dataset.qdue === "") $("#task-time-input", root).value = "";
          };
        });
        $$("[data-qtime]", root).forEach((b) => {
          b.onclick = () => {
            $("#task-time-input", root).value = b.dataset.qtime;
            if (!$("#task-due-input", root).value) $("#task-due-input", root).value = todayISO(0);
          };
        });
        const shBtn = $("#m-share", root);
        if (shBtn) shBtn.onclick = () => openTaskShareModal(t);
        $("#m-form", root).onsubmit = async (e) => {
          e.preventDefault();
          const fd = new FormData(e.target);
          const rawPid = fd.get("person_id");
          const payload = {
            title: fd.get("title"), notes: fd.get("notes"), due_date: fd.get("due_date"), due_time: fd.get("due_time"),
            priority: fd.get("priority"), recurrence: fd.get("recurrence"),
            person_id: rawPid ? Number(rawPid) : null, done: fd.get("done") === "on",
          };
          let res = null;
          if (isEdit) res = await api(`/api/tasks/${task.id}`, { method: "PUT", body: payload });
          else await api("/api/tasks", { method: "POST", body: payload });
          closeModal();
          toast(res && res.spawned ? `Done! Next due ${res.spawned.due_date}` : isEdit ? "Task updated" : "Task added");
          onDone();
        };
        const del = $("#m-del", root);
        if (del) del.onclick = async () => {
          if (!confirm("Delete this task?")) return;
          await api(`/api/tasks/${task.id}`, { method: "DELETE" });
          closeModal();
          toast("Deleted");
          onDone();
        };
      }
    );
  }

  // MONEY / PERSONAL FINANCE
  function shiftMonth(ym, delta) {
    const [y, m] = ym.split("-").map(Number);
    const d = new Date(y, m - 1 + delta, 1);
    return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, "0")}`;
  }

  async function renderMoney(query = "") {
    if (state.moneyView === "subs") {
      return renderSubscriptions();
    }
    const el = $("#content");
    const m = state.moneyMonth;
    const params = new URLSearchParams({ month: m });
    if (state.moneyKind !== "all") params.set("kind", state.moneyKind);
    if (query) params.set("q", query);
    const [items, sum, people] = await Promise.all([
      api(`/api/money?${params}`),
      api(`/api/money/summary?month=${encodeURIComponent(m)}&currency=${encodeURIComponent(state.currency)}`),
      api("/api/people"),
    ]);
    state.people = people;
    const map = new Map(items.map((x) => [x.id, x]));
    const maxCF = Math.max(1, ...(sum.history || []).flatMap((h) => [h.income, h.expense]));
    const budgetPct = sum.monthly_budget > 0 ? Math.min(100, (sum.expense / sum.monthly_budget) * 100) : 0;
    const budgetCls = budgetPct >= 100 ? "danger" : budgetPct >= 80 ? "warn" : "ok";

    el.innerHTML = `
      <div class="subtabs">
        <button class="active" data-mview="tx">Transactions</button>
        <button data-mview="subs">Subscriptions & Bills</button>
      </div>
      <div class="toolbar">
        <div class="row" style="gap:6px">
          <button class="btn sm" id="m-prev">◀</button>
          <strong class="mono" style="min-width:74px;text-align:center">${esc(m)}</strong>
          <button class="btn sm" id="m-next">▶</button>
        </div>
        <div style="flex:1"></div>
        <a class="btn sm" href="/api/money/export.csv?month=${encodeURIComponent(m)}">↓ CSV</a>
        <button class="btn sm primary" id="m-new-btn">+ Transaction</button>
      </div>

      <div class="grid cols-3">
        <div class="card">
          <div class="small muted">Income (${esc(m)})</div>
          <div style="font-size:20px;font-weight:700;color:var(--ok)">+${esc(fmtMoney(sum.income, sum.currency))}</div>
        </div>
        <div class="card">
          <div class="small muted">Expenses (${esc(m)})</div>
          <div style="font-size:20px;font-weight:700;color:var(--danger)">-${esc(fmtMoney(sum.expense, sum.currency))}</div>
        </div>
        <div class="card">
          <div class="small muted">Net Cashflow</div>
          <div style="font-size:20px;font-weight:700;color:${sum.net >= 0 ? "var(--ok)" : "var(--danger)"}">${sum.net >= 0 ? "+" : ""}${esc(fmtMoney(sum.net, sum.currency))}</div>
        </div>
      </div>

      ${sum.monthly_budget > 0 ? `
        <div class="card">
          <div class="row-between small" style="margin-bottom:6px">
            <span>Monthly Budget: <strong>${esc(fmtMoney(sum.monthly_budget, sum.currency))}</strong></span>
            <span>${sum.budget_left >= 0 ? `${esc(fmtMoney(sum.budget_left, sum.currency))} left` : `Over by ${esc(fmtMoney(-sum.budget_left, sum.currency))}`} (${budgetPct.toFixed(0)}%)</span>
          </div>
          <div class="bar-track"><div class="bar-fill ${budgetCls}" style="width:${budgetPct.toFixed(1)}%"></div></div>
        </div>` : ""}

      <form id="quick-text-money-form" class="card quick-row">
        <input id="qtm-input" type="text" placeholder='Smart entry: "pengeluaran indomart 20ribu", "parkir 5000", "pengeluaran harian kopi 15rb"…' required />
        <button type="submit" class="btn primary">Parse & Save</button>
      </form>

      <form id="quick-money-form" class="card quick-row">
        <select id="qm-kind" style="max-width:110px">
          <option value="expense">Expense</option>
          <option value="income">Income</option>
        </select>
        <input id="qm-amount" type="number" step="any" min="0.01" placeholder="Amount" style="max-width:130px" required />
        <input id="qm-cat" list="cat-list" placeholder="Category (Food, Bills…)" style="max-width:170px" />
        <input id="qm-acct" list="acct-list" placeholder="Account (Cash, Bank…)" style="max-width:150px" />
        <input id="qm-note" placeholder="Note…" />
        <button type="submit" class="btn primary">Add</button>
        <datalist id="cat-list"><option value="Food"><option value="Transport"><option value="Bills"><option value="Shopping"><option value="Health"><option value="Fun"><option value="Tech"><option value="Salary"><option value="Freelance"><option value="Transfer"></datalist>
        <datalist id="acct-list"><option value="Cash"><option value="Bank"><option value="E-Wallet"><option value="Savings"><option value="Card"></datalist>
      </form>

      <div class="grid cols-2">
        <div class="card">
          <div class="section-head"><h3>6-Month Cashflow</h3><span class="small muted">Green=In · Red=Out</span></div>
          <div class="cf-chart">
            ${(sum.history || []).map((h) => `
              <div class="cf-col" title="${esc(h.month)}: +${fmtMoney(h.income, sum.currency)} / -${fmtMoney(h.expense, sum.currency)}">
                <div class="cf-bars">
                  <div class="cf-bar inc" style="height:${Math.max(2, Math.round((h.income / maxCF) * 78))}px"></div>
                  <div class="cf-bar exp" style="height:${Math.max(2, Math.round((h.expense / maxCF) * 78))}px"></div>
                </div>
                <span class="cf-lbl">${esc(h.month.slice(5))}</span>
              </div>`).join("")}
          </div>
        </div>

        <div class="card">
          <div class="section-head"><h3>Spending by Category</h3><span class="small muted">${sum.by_category.length} cats</span></div>
          ${sum.by_category.length
            ? sum.by_category.slice(0, 6).map((c) => `
                <div style="margin-bottom:7px">
                  <div class="row-between small"><span>${esc(c.category)}</span><strong>${esc(fmtMoney(c.amount, sum.currency))} (${c.pct.toFixed(0)}%)</strong></div>
                  <div class="bar-track" style="margin-top:3px"><div class="bar-fill" style="width:${c.pct.toFixed(1)}%"></div></div>
                </div>`).join("")
            : `<div class="small muted">No expenses logged this month.</div>`}
        </div>
      </div>

      ${(sum.accounts || []).length ? `
        <div class="card">
          <div class="section-head"><h3>Account Balances (All-Time)</h3></div>
          <div class="grid cols-3">
            ${sum.accounts.map((a) => `
              <div class="fact-box">
                <div class="k">${esc(a.account)}</div>
                <div style="font-weight:700;color:${a.balance >= 0 ? "var(--ok)" : "var(--danger)"}">${a.balance >= 0 ? "+" : ""}${esc(fmtMoney(a.balance, sum.currency))}</div>
              </div>`).join("")}
          </div>
        </div>` : ""}

      <div class="toolbar">
        <div class="pills">
          ${["all", "expense", "income"].map((k) => `<button class="pill${state.moneyKind === k ? " active" : ""}" data-mk="${k}">${k}</button>`).join("")}
        </div>
        <input id="money-search" type="search" placeholder="Filter transactions…" value="${esc(query)}" style="max-width:240px" />
      </div>

      <div class="grid">
        ${items.length
          ? items.map((tx) => `
              <div class="card row-between" style="padding:10px 14px">
                <div>
                  <div class="row" style="gap:6px">
                    <span class="badge ${tx.kind === "income" ? "ok" : "high"}">${esc(tx.kind)}</span>
                    <strong>${esc(tx.category)}</strong>
                    <span class="small muted">· ${esc(tx.account)} · ${esc(tx.tx_date)}</span>
                    ${tx.person_name ? `<span class="tag">@${esc(tx.person_name)}</span>` : ""}
                  </div>
                  ${tx.note ? `<div class="small muted" style="margin-top:2px">${esc(tx.note)}</div>` : ""}
                </div>
                <div class="row" style="gap:8px">
                  <strong style="color:${tx.kind === "income" ? "var(--ok)" : "var(--danger)"}">${tx.kind === "income" ? "+" : "-"}${esc(fmtMoney(tx.amount, tx.currency))}</strong>
                  <button class="btn xs ghost" data-edit-tx="${tx.id}">Edit</button>
                </div>
              </div>`).join("")
          : `<div class="card empty">No transactions for ${esc(m)}.</div>`}
      </div>
    `;

    $$("[data-mview]", el).forEach((b) => (b.onclick = () => { state.moneyView = b.dataset.mview; renderMoney(); }));
    $("#m-prev").onclick = () => { state.moneyMonth = shiftMonth(state.moneyMonth, -1); renderMoney(); };
    $("#m-next").onclick = () => { state.moneyMonth = shiftMonth(state.moneyMonth, 1); renderMoney(); };
    $("#m-new-btn").onclick = () => openMoneyModal(null, () => renderMoney($("#money-search").value));
    $$("[data-mk]", el).forEach((b) => (b.onclick = () => { state.moneyKind = b.dataset.mk; renderMoney($("#money-search").value); }));
    $("#money-search").oninput = (e) => {
      clearTimeout(state.searchTimer);
      state.searchTimer = setTimeout(() => renderMoney(e.target.value), 180);
    };
    $("#quick-text-money-form").onsubmit = async (e) => {
      e.preventDefault();
      try {
        const res = await api("/api/money/quick", { method: "POST", body: { text: $("#qtm-input").value } });
        if (res.type === "auto_debet") {
          toast(`Auto-debet (${res.subscription.cycle}) created: ${res.subscription.name} ${fmtMoney(res.subscription.amount, res.subscription.currency)}`);
        } else {
          toast(`Saved: ${res.money_tx.note} ${fmtMoney(res.money_tx.amount, res.money_tx.currency)}`);
        }
        renderMoney();
      } catch (err) { toast(err.message); }
    };
    $("#quick-money-form").onsubmit = async (e) => {
      e.preventDefault();
      try {
        await api("/api/money", {
          method: "POST",
          body: {
            kind: $("#qm-kind").value,
            amount: Number($("#qm-amount").value),
            category: $("#qm-cat").value,
            account: $("#qm-acct").value,
            note: $("#qm-note").value,
            currency: state.currency,
            tx_date: todayISO(),
          },
        });
        toast("Saved!");
        renderMoney();
      } catch (err) { toast(err.message); }
    };
    $$("[data-edit-tx]", el).forEach((b) => (b.onclick = () => openMoneyModal(map.get(Number(b.dataset.editTx)), () => renderMoney($("#money-search").value))));
  }

  function openMoneyModal(tx, onDone) {
    const t = tx || { tx_date: todayISO(), kind: "expense", amount: "", currency: state.currency, category: "", account: "Cash", note: "", person_id: null, tags: "" };
    openModal(
      tx ? "Edit Transaction" : "New Transaction",
      `<form id="m-form" class="form-stack">
        <div class="form-row-3">
          <label>Type <select name="kind"><option value="expense" ${t.kind === "expense" ? "selected" : ""}>Expense</option><option value="income" ${t.kind === "income" ? "selected" : ""}>Income</option></select></label>
          <label>Amount <input type="number" step="any" min="0.01" name="amount" value="${esc(t.amount)}" required /></label>
          <label>Currency <input name="currency" value="${esc(t.currency || state.currency)}" /></label>
        </div>
        <div class="form-row-3">
          <label>Date <input type="date" name="tx_date" value="${esc(t.tx_date)}" required /></label>
          <label>Category <input name="category" value="${esc(t.category)}" placeholder="Food, Bills, Salary…" /></label>
          <label>Account <input name="account" value="${esc(t.account)}" placeholder="Cash, Bank, E-Wallet…" /></label>
        </div>
        <div class="form-row">
          <label>Person (optional)
            <select name="person_id">
              <option value="">None</option>
              ${state.people.map((p) => `<option value="${p.id}" ${t.person_id === p.id ? "selected" : ""}>${esc(p.name)}</option>`).join("")}
            </select>
          </label>
          <label>Tags <input name="tags" value="${esc(t.tags)}" placeholder="work, coffee" /></label>
        </div>
        <label>Note <input name="note" value="${esc(t.note)}" /></label>
        <div class="modal-actions">
          ${tx ? `<button type="button" id="m-del" class="btn danger">Delete</button>` : ""}
          <button type="submit" class="btn primary">Save</button>
        </div>
      </form>`,
      (root) => {
        $("#m-form", root).onsubmit = async (e) => {
          e.preventDefault();
          const fd = new FormData(e.target);
          const pid = fd.get("person_id");
          const payload = {
            kind: fd.get("kind"), amount: Number(fd.get("amount")), currency: fd.get("currency"),
            tx_date: fd.get("tx_date"), category: fd.get("category"), account: fd.get("account"),
            person_id: pid ? Number(pid) : null, tags: fd.get("tags"), note: fd.get("note"),
          };
          if (tx) await api(`/api/money/${tx.id}`, { method: "PUT", body: payload });
          else await api("/api/money", { method: "POST", body: payload });
          closeModal();
          toast(tx ? "Updated" : "Saved");
          onDone();
        };
        const del = $("#m-del", root);
        if (del) del.onclick = async () => {
          if (!confirm("Delete this transaction?")) return;
          await api(`/api/money/${tx.id}`, { method: "DELETE" });
          closeModal();
          toast("Deleted");
          onDone();
        };
      }
    );
  }

  // SUBSCRIPTIONS & RECURRING BILLS
  async function renderSubscriptions() {
    const el = $("#content");
    const data = await api("/api/subscriptions?all=1");
    const items = data.subscriptions || [];
    const burn = data.burn || [];
    const map = new Map(items.map((x) => [x.id, x]));
    el.innerHTML = `
      <div class="subtabs">
        <button data-mview="tx">Transactions</button>
        <button class="active" data-mview="subs">Subscriptions & Bills</button>
      </div>
      <div class="grid cols-3">
        ${burn.length
          ? burn.map((b) => `
              <div class="card">
                <div class="small muted">${esc(b.currency)} Recurring Burn (${b.count} active)</div>
                <div style="font-size:20px;font-weight:700;color:var(--warn)">${esc(fmtMoney(Math.round(b.monthly), b.currency))}/mo</div>
                <div class="small muted">~${esc(fmtMoney(Math.round(b.yearly), b.currency))}/yr</div>
              </div>`).join("")
          : `<div class="card"><div class="small muted">No active subscriptions yet.</div></div>`}
      </div>
      <div class="toolbar">
        <div class="small muted">Mark Paid advances next due date and optionally auto-logs an expense into Money.</div>
        <button id="new-sub-btn" class="btn primary">+ Subscription / Bill</button>
      </div>
      <div class="grid">
        ${items.length
          ? items.map((s) => `
              <div class="card row-between" style="${!s.active ? "opacity:0.5" : ""}">
                <div>
                  <div class="row" style="gap:6px">
                    <strong>${esc(s.name)}</strong>
                    <span class="badge">${esc(s.cycle)}</span>
                    ${s.auto_debet ? `<span class="badge ok">auto-debet</span>` : ""}
                    ${s.active && s.days_until != null ? `<span class="badge ${s.days_until <= 0 ? "high" : s.days_until <= 7 ? "warn" : "ok"}">${s.days_until < 0 ? `${-s.days_until}d overdue` : s.days_until === 0 ? "Due today" : `in ${s.days_until}d`}</span>` : ""}
                    ${!s.active ? `<span class="badge">paused</span>` : ""}
                  </div>
                  <div class="small muted">${esc(fmtMoney(s.amount, s.currency))} · Next: ${esc(s.next_due)} · ${esc(s.category)} / ${esc(s.account)}${s.auto_log_money ? " · auto-logs" : ""}</div>
                  ${s.notes ? `<div class="small muted">${esc(s.notes)}</div>` : ""}
                </div>
                <div class="card-actions">
                  ${s.active ? `<button class="btn sm ok" data-pay-sub="${s.id}">Mark Paid</button>` : ""}
                  <button class="btn sm ghost" data-edit-sub="${s.id}">Edit</button>
                </div>
              </div>`).join("")
          : `<div class="card empty">Add Netflix, VPS, domains, internet, phone plans, etc.</div>`}
      </div>
    `;
    $$("[data-mview]", el).forEach((b) => (b.onclick = () => { state.moneyView = b.dataset.mview; renderMoney(); }));
    $("#new-sub-btn").onclick = () => openSubModal(null, renderSubscriptions);
    $$("[data-pay-sub]", el).forEach((b) => (b.onclick = async () => {
      const res = await api(`/api/subscriptions/${b.dataset.paySub}/pay`, { method: "POST" });
      toast(res.money_tx ? `Paid & logged! Next due ${res.subscription.next_due}` : `Paid! Next due ${res.subscription.next_due}`);
      renderSubscriptions();
    }));
    $$("[data-edit-sub]", el).forEach((b) => (b.onclick = () => openSubModal(map.get(Number(b.dataset.editSub)), renderSubscriptions)));
  }

  function openSubModal(sub, onDone) {
    const s = sub || { name: "", amount: "", currency: state.currency, cycle: "monthly", next_due: todayISO(), category: "Bills", account: "Bank", auto_log_money: true, auto_debet: false, active: true, url: "", notes: "" };
    openModal(
      sub ? `Edit ${sub.name}` : "Add Subscription / Auto-Debet",
      `<form id="m-form" class="form-stack">
        <label>Name <input name="name" value="${esc(s.name)}" placeholder="Kopi harian, Transport, VPS, Internet…" required /></label>
        <div class="form-row-3">
          <label>Amount <input type="number" step="any" min="0.01" name="amount" value="${esc(s.amount)}" required /></label>
          <label>Currency <input name="currency" value="${esc(s.currency || state.currency)}" /></label>
          <label>Cycle <select name="cycle">${["daily", "weekly", "monthly", "yearly"].map((c) => `<option value="${c}" ${s.cycle === c ? "selected" : ""}>${c}</option>`).join("")}</select></label>
        </div>
        <div class="form-row-3">
          <label>Next Due <input type="date" name="next_due" value="${esc(s.next_due)}" required /></label>
          <label>Category <input name="category" value="${esc(s.category)}" /></label>
          <label>Account <input name="account" value="${esc(s.account)}" /></label>
        </div>
        <label>URL <input name="url" value="${esc(s.url)}" placeholder="https://…" /></label>
        <label>Notes <input name="notes" value="${esc(s.notes)}" /></label>
        <div class="row" style="flex-wrap:wrap">
          <label class="check-label"><input type="checkbox" name="auto_debet" ${s.auto_debet ? "checked" : ""} /> Auto-debet each cycle automatically</label>
          <label class="check-label"><input type="checkbox" name="auto_log_money" ${s.auto_log_money ? "checked" : ""} /> Auto-log on Mark Paid</label>
          <label class="check-label"><input type="checkbox" name="active" ${s.active ? "checked" : ""} /> Active</label>
        </div>
        <div class="modal-actions">
          ${sub ? `<button type="button" id="m-del" class="btn danger">Delete</button>` : ""}
          <button type="submit" class="btn primary">Save</button>
        </div>
      </form>`,
      (root) => {
        $("#m-form", root).onsubmit = async (e) => {
          e.preventDefault();
          const fd = new FormData(e.target);
          const payload = {
            name: fd.get("name"), amount: Number(fd.get("amount")), currency: fd.get("currency"),
            cycle: fd.get("cycle"), next_due: fd.get("next_due"), category: fd.get("category"),
            account: fd.get("account"), url: fd.get("url"), notes: fd.get("notes"),
            auto_debet: fd.get("auto_debet") === "on",
            auto_log_money: fd.get("auto_log_money") === "on", active: fd.get("active") === "on",
          };
          if (sub) await api(`/api/subscriptions/${sub.id}`, { method: "PUT", body: payload });
          else await api("/api/subscriptions", { method: "POST", body: payload });
          closeModal();
          toast(sub ? "Updated" : "Added");
          onDone();
        };
        const del = $("#m-del", root);
        if (del) del.onclick = async () => {
          if (!confirm("Delete this subscription?")) return;
          await api(`/api/subscriptions/${sub.id}`, { method: "DELETE" });
          closeModal();
          onDone();
        };
      }
    );
  }

  // DEBTS LEDGER
  async function renderDebts() {
    const el = $("#content");
    const [data, people] = await Promise.all([
      api(`/api/debts?filter=${encodeURIComponent(state.debtFilter)}`),
      api("/api/people"),
    ]);
    state.people = people;
    const map = new Map((data.debts || []).map((d) => [d.id, d]));
    el.innerHTML = `
      <div class="grid cols-3">
        ${(data.totals || []).length
          ? data.totals.map((t) => `
              <div class="card">
                <div class="small muted">${esc(t.currency)} Open Balance</div>
                <div style="font-size:20px;font-weight:700;color:${t.net >= 0 ? "var(--ok)" : "var(--danger)"}">${t.net >= 0 ? "+" : ""}${esc(fmtMoney(t.net, t.currency))}</div>
                <div class="small muted">Lent: ${esc(fmtMoney(t.lent, t.currency))} · Owed: ${esc(fmtMoney(t.owed, t.currency))}</div>
              </div>`).join("")
          : `<div class="card"><div class="small muted">Zero open IOUs — all square!</div></div>`}
      </div>
      <div class="toolbar">
        <div class="pills">
          <button class="pill${state.debtFilter === "open" ? " active" : ""}" data-df="open">open</button>
          <button class="pill${state.debtFilter === "all" ? " active" : ""}" data-df="all">all</button>
        </div>
        <button id="add-debt-top" class="btn primary">+ Debt / IOU</button>
      </div>
      <div class="grid">
        ${(data.debts || []).length
          ? data.debts.map((d) => `
              <div class="card row-between" style="${d.settled ? "opacity:0.55" : ""}">
                <div>
                  <strong style="cursor:pointer" data-jump-person="${d.person_id}">${esc(d.person_name)}</strong>
                  <span class="badge ${esc(d.direction)}" style="margin-left:4px">${d.direction === "lent" ? "owes me" : "I owe"}</span>
                  <strong style="margin-left:6px">${esc(fmtMoney(d.amount, d.currency))}</strong>
                  ${d.settled ? `<span class="badge ok">Settled</span>` : ""}
                  <div class="small muted">${esc(d.happened_on)}${d.reason ? ` — ${esc(d.reason)}` : ""}</div>
                </div>
                <div class="card-actions">
                  <button class="btn sm ghost" data-share-debt="${d.id}">Share</button>
                  <button class="btn sm ${d.settled ? "ghost" : "ok"}" data-settle="${d.id}">${d.settled ? "Reopen" : "Settle"}</button>
                  <button class="btn sm danger" data-del-d="${d.id}">✕</button>
                </div>
              </div>`).join("")
          : `<div class="card empty">No IOUs logged.</div>`}
      </div>
    `;
    $$("[data-df]", el).forEach((b) => (b.onclick = () => { state.debtFilter = b.dataset.df; renderDebts(); }));
    $$("[data-share-debt]", el).forEach((b) => (b.onclick = () => openItemShareModal("debt", map.get(Number(b.dataset.shareDebt)))));
    $$("[data-jump-person]", el).forEach((n) => (n.onclick = () => { state.personTab = "debts"; switchTab("person-detail", { personId: Number(n.dataset.jumpPerson) }); }));
    $$("[data-settle]", el).forEach((b) => (b.onclick = async () => {
      const d = map.get(Number(b.dataset.settle));
      await api(`/api/debts/${d.id}`, { method: "PUT", body: { ...d, settled: !d.settled } });
      renderDebts();
    }));
    $$("[data-del-d]", el).forEach((b) => (b.onclick = async () => { await api(`/api/debts/${b.dataset.delD}`, { method: "DELETE" }); renderDebts(); }));
    $("#add-debt-top").onclick = () => {
      if (!people.length) { toast("Add a person first"); return; }
      openModal(
        "Add Debt / IOU",
        `<form id="m-form" class="form-stack">
          <label>Person <select name="person_id">${people.map((p) => `<option value="${p.id}">${esc(p.name)}</option>`).join("")}</select></label>
          <div class="form-row-3">
            <label>Direction <select name="direction"><option value="lent">They owe me</option><option value="owed">I owe them</option></select></label>
            <label>Amount <input type="number" step="any" min="0.01" name="amount" required /></label>
            <label>Currency <input name="currency" value="${esc(state.currency)}" /></label>
          </div>
          <div class="form-row">
            <label>Date <input type="date" name="happened_on" value="${todayISO()}" /></label>
            <label>Reason <input name="reason" /></label>
          </div>
          <div class="modal-actions"><button type="submit" class="btn primary">Save</button></div>
        </form>`,
        (root) => {
          $("#m-form", root).onsubmit = async (e) => {
            e.preventDefault();
            const fd = new FormData(e.target);
            await api(`/api/people/${fd.get("person_id")}/debts`, {
              method: "POST",
              body: { direction: fd.get("direction"), amount: Number(fd.get("amount")), currency: fd.get("currency"), happened_on: fd.get("happened_on"), reason: fd.get("reason") },
            });
            closeModal();
            toast("IOU saved");
            renderDebts();
          };
        }
      );
    };
  }

  // FILES DROPZONE
  function bindUploadDropzone(zone, input, entityType, entityId, onDone, folder = "") {
    zone.onclick = () => input.click();
    const upload = async (file) => {
      if (!file) return;
      try {
        const fd = new FormData();
        fd.append("file", file);
        fd.append("entity_type", entityType);
        fd.append("entity_id", String(entityId || 0));
        if (folder) fd.append("folder", folder);
        toast(`Uploading ${file.name}…`);
        await api("/api/files", { method: "POST", formData: fd });
        toast("Uploaded!");
        onDone();
      } catch (err) {
        toast(err.message || "Upload failed");
      }
    };
    input.onchange = (e) => upload(e.target.files[0]);
    zone.ondragover = (e) => { e.preventDefault(); zone.classList.add("drag"); };
    zone.ondragleave = () => zone.classList.remove("drag");
    zone.ondrop = (e) => { e.preventDefault(); zone.classList.remove("drag"); upload(e.dataTransfer.files[0]); };
  }

  function hddBarHTML(hdd, label = "Storage") {
    if (!hdd || !hdd.total_bytes) return "";
    const pct = Math.min(100, (hdd.used_bytes / hdd.total_bytes) * 100);
    const cls = pct >= 90 ? "danger" : pct >= 75 ? "warn" : "ok";
    const pathSpan = hdd.path ? ` <span class="muted mono">${esc(hdd.path)}</span>` : "";
    return `
      <div class="card">
        <div class="row-between small" style="margin-bottom:6px">
          <span><strong>${esc(label)}</strong>${pathSpan}</span>
          <span>${fmtBytes(hdd.used_bytes)} / ${fmtBytes(hdd.total_bytes)} (${fmtBytes(hdd.free_bytes)} free)</span>
        </div>
        <div class="bar-track"><div class="bar-fill ${cls}" style="width:${pct.toFixed(1)}%"></div></div>
      </div>`;
  }

  // RELAY CHAT (cross-device live SSE + inline image/video/audio/file)
  function linkifyText(txt) {
    const raw = String(txt || "").trim();
    const loc = /^📍 Location \((-?\d+(?:\.\d+)?),\s*(-?\d+(?:\.\d+)?)\)(?:\s*±(\d+)m)?\n(https:\/\/maps\.google\.com\/\?q=-?\d+(?:\.\d+)?,-?\d+(?:\.\d+)?)$/.exec(raw);
    if (loc) {
      const lat = Number(loc[1]);
      const lng = Number(loc[2]);
      const href = safeHref(loc[4]);
      if (href && lat >= -90 && lat <= 90 && lng >= -180 && lng <= 180) {
        const sub = `${esc(loc[1])}, ${esc(loc[2])}${loc[3] ? ` · ±${esc(loc[3])}m` : ""}`;
        return `<a class="chat-loc-card" href="${esc(href)}" target="_blank" rel="noopener noreferrer"><span class="chat-loc-pin">📍</span><span class="chat-loc-info"><strong>Shared location</strong><span>${sub}</span></span><span class="chat-loc-go">Maps ↗</span></a>`;
      }
    }
    const escaped = esc(txt || "");
    return escaped.replace(/https?:\/\/[^\s<>"']+/g, (u) => {
      const href = safeHref(u);
      return href ? `<a href="${esc(href)}" target="_blank" rel="noopener noreferrer">${u}</a>` : u;
    });
  }

  function chatMediaHTML(f) {
    if (!f) return "";
    const url = `/api/files/${f.id}/raw`;
    const mime = (f.mime_type || "").toLowerCase();
    if (mime.startsWith("image/")) {
      return `<img class="chat-img" src="${url}" alt="${esc(f.orig_name)}" loading="lazy" decoding="async" data-zoom-img="${url}" data-zoom-name="${esc(f.orig_name)}" />`;
    }
    if (mime.startsWith("video/")) {
      return `<video class="chat-video" src="${url}" controls preload="metadata"></video><a class="small muted" href="${url}?dl=1">↓ ${esc(f.orig_name)} (${fmtBytes(f.size_bytes)})</a>`;
    }
    if (mime.startsWith("audio/")) {
      return `<audio class="chat-audio" src="${url}" controls preload="metadata"></audio><a class="small muted" href="${url}?dl=1">↓ ${esc(f.orig_name)} (${fmtBytes(f.size_bytes)})</a>`;
    }
    return `<a class="chat-file" href="${url}?dl=1"><span>📎</span><span><strong>${esc(f.orig_name)}</strong> <span class="muted">(${fmtBytes(f.size_bytes)})</span></span><span>↓</span></a>`;
  }

  function chatMsgHTML(m) {
    const mine = (m.sender || "").toLowerCase() === (state.chatSender || "").toLowerCase();
    const ts = (m.created_at || "").slice(0, 16).replace("T", " ");
    let maxOther = 0;
    for (const [k, v] of Object.entries(state.chatReadState || {})) {
      if (k.toLowerCase() !== (state.chatSender || "").toLowerCase() && v > maxOther) maxOther = v;
    }
    const seen = mine
      ? (m.id <= maxOther ? `<span class="seen-mark" title="Seen">✓✓</span>` : `<span class="sent-mark" title="Sent">✓</span>`)
      : "";
    if (m.burn_after_read && !mine && !(state.revealedBurn && state.revealedBurn.has(m.id))) {
      return `<div class="chat-row" data-msg-id="${m.id}"><div class="chat-bubble"><div class="chat-meta"><strong>${esc(m.sender || "Guest")}</strong>${m.is_bot ? `<span class="bot-badge" title="${esc(m.actor_token || "Automated")}">BOT</span>` : ""}<span>${esc(ts)}</span></div><button type="button" class="burn-mask" data-reveal-burn="${m.id}">🔥 Burn message — tap to reveal (auto-deletes in 15s)</button></div></div>`;
    }
    const rq = m.reply_preview ? `<div class="chat-reply-quote"><strong>${esc(m.reply_preview.sender)}:</strong> ${esc(m.reply_preview.body || (m.reply_preview.has_file ? "[media]" : ""))}</div>` : "";
    const rx = (m.reactions || []).length ? `<div class="chat-reacts">${m.reactions.map((r) => `<button type="button" class="chat-react-pill${(r.actors || []).some((a) => a.toLowerCase() === (state.chatSender || "").toLowerCase()) ? " me" : ""}" data-react-msg="${m.id}" data-emoji="${esc(r.emoji)}">${esc(r.emoji)} ${r.count}</button>`).join("")}</div>` : "";
    return `
      <div class="chat-row${mine ? " mine" : ""}" data-msg-id="${m.id}">
        <div class="chat-bubble">
          <div class="chat-meta">
            <strong>${esc(m.sender || "Me")}</strong>
            ${m.is_bot ? `<span class="bot-badge" title="${esc(m.actor_token ? `Sent via token: ${m.actor_token}` : "Automated bot / AI message")}">BOT</span>` : ""}
            <span>${esc(ts)}</span>
            ${m.burn_after_read ? `<span title="Burn after reading">🔥</span>` : ""}
            ${m.pinned ? `<span title="Pinned">📌</span>` : ""}
            ${seen}
          </div>
          ${rq}
          ${m.file ? chatMediaHTML(m.file) : ""}
          ${m.body ? `<div class="chat-body">${linkifyText(m.body)}</div>` : ""}
          ${rx}
          <div class="chat-actions">
            <button type="button" class="btn xs ghost" data-reply-msg="${m.id}">↩ Reply</button>
            ${["👍", "❤️", "😂"].map((em) => `<button type="button" class="btn xs ghost" data-react-msg="${m.id}" data-emoji="${em}">${em}</button>`).join("")}
            ${m.body ? `<button type="button" class="btn xs ghost" data-copy-msg="${m.id}">Copy</button>` : ""}
            <button type="button" class="btn xs ghost" data-pin-msg="${m.id}" data-pinned="${m.pinned ? "1" : "0"}">${m.pinned ? "Unpin" : "Pin"}</button>
            <button type="button" class="btn xs ghost" data-del-msg="${m.id}" style="color:var(--danger)">Delete</button>
          </div>
        </div>
      </div>`;
  }

  function updateChatTitleBadge() {
    const total = Object.values(state.chatUnread || {}).reduce((a, b) => a + (Number(b) || 0), 0);
    document.title = total > 0 ? `(${total}) Sudut` : "Sudut";
    $$('[data-tab="chat"]').forEach((btn) => {
      let b = $(".nav-badge", btn);
      if (total > 0) {
        if (!b) { b = document.createElement("span"); b.className = "nav-badge"; btn.appendChild(b); }
        b.textContent = String(total);
      } else if (b) {
        b.remove();
      }
    });
  }

  async function renderChat() {
    const el = $("#content");
    const [rooms, me, settings] = await Promise.all([
      api("/api/chat/rooms"),
      api("/api/auth/me").catch(() => ({})),
      api("/api/settings").catch(() => ({})),
    ]);
    if (me?.owner) {
      state.owner = me.owner;
      if (!state.chatSender) state.chatSender = me.owner;
    }
    if (!state.chatSender) state.chatSender = "Me";
    const bgFileId = settings?.chat_bg_file_id || "";
    const bgDim = settings?.chat_bg_dim || "0.65";
    const bgPublic = settings?.chat_bg_public !== "0";
    const activeRooms = rooms.filter((r) => !r.archived);
    const archivedRooms = rooms.filter((r) => r.archived);
    for (const r of rooms) {
      if (Number(r.unread_count || 0) > (Number(state.chatUnread[r.id]) || 0)) {
        state.chatUnread[r.id] = Number(r.unread_count);
      }
    }
    state.archivedRoomIds = new Set(archivedRooms.map((r) => r.id));
    state.activeRoomIds = new Set(activeRooms.map((r) => r.id));
    const selectedRoomObj = rooms.find((r) => r.id === state.chatRoomId);
    if (selectedRoomObj?.archived) state.chatShowArchived = true;
    const shownRooms = state.chatShowArchived
      ? archivedRooms
      : (activeRooms.length ? activeRooms : rooms);
    if (!rooms.some((r) => r.id === state.chatRoomId)) {
      const pool = activeRooms.length ? activeRooms : rooms;
      state.chatRoomId = pool.length ? pool[0].id : 0;
    }
    if (state.chatRoomId) state.chatUnread[state.chatRoomId] = 0;
    updateChatTitleBadge();
    const activeRoom = rooms.find((r) => r.id === state.chatRoomId);
    const archivedUnread = archivedRooms.reduce((sum, r) => sum + (Number(state.chatUnread[r.id]) || 0), 0);
    const activeUnread = activeRooms.reduce((sum, r) => sum + (Number(state.chatUnread[r.id]) || 0), 0);
    const effBgId = activeRoom?.bg_file_id ? String(activeRoom.bg_file_id) : bgFileId;
    const effBgDim = activeRoom?.bg_file_id ? (activeRoom.bg_dim || bgDim) : bgDim;
    const qs = new URLSearchParams({ room_id: String(state.chatRoomId), limit: "100" });
    if (state.chatOnlyPinned) qs.set("pinned", "1");
    if (state.chatQuery) qs.set("q", state.chatQuery);
    const [msgs, rs] = state.chatRoomId
      ? await Promise.all([
          api(`/api/chat/messages?${qs}`),
          api(`/api/chat/rooms/${state.chatRoomId}/read-state`).catch(() => ({})),
        ])
      : [[], {}];
    state.chatReadState = rs || {};
    if (!state.revealedBurn) state.revealedBurn = new Set();
    const msgMap = new Map(msgs.map((m) => [String(m.id), m]));

    el.innerHTML = `
      <div class="chat-shell">
        <div class="chat-head-bar">
          <div class="chat-rooms">
            <div class="chat-rooms-head">
              <span>Rooms</span>
              <button type="button" class="btn xs" id="chat-add-room-desk" title="New room">+ New</button>
            </div>
            <div class="chat-rooms-list">
              ${shownRooms.map((r) => `
                <span class="chat-room-chip${r.id === state.chatRoomId ? " active" : ""}" data-room-id="${r.id}" title="${esc(r.name)}">
                  <span class="chat-room-label">${r.is_peer ? `<span title="Peered Sudut node">🌐</span> ` : ""}${r.archived ? `<span title="Archived">🗄</span> ` : ""}#${esc(r.name)}</span>
                  <span class="chat-room-meta">
                    <span class="muted">(${r.msg_count})</span>
                    ${state.chatUnread[r.id] > 0 ? `<span class="chat-unread">${state.chatUnread[r.id]}</span>` : ""}
                    ${rooms.length > 1 ? `<span class="del-x" data-del-room="${r.id}" title="Delete room">✕</span>` : ""}
                  </span>
                </span>`).join("")}
              ${!state.chatShowArchived && archivedRooms.length ? `<button type="button" class="btn xs ghost" id="chat-toggle-archived" style="flex-shrink:0;justify-content:center">🗄 Archived${archivedUnread > 0 ? ` <span class="chat-unread" id="chat-arch-unread">${archivedUnread}</span>` : `<span class="chat-unread hidden" id="chat-arch-unread">0</span>`} <span class="muted">(${archivedRooms.length})</span></button>` : ""}
              ${state.chatShowArchived ? `<button type="button" class="btn xs ghost" id="chat-toggle-archived" style="flex-shrink:0;justify-content:center">← Active${activeUnread > 0 ? ` <span class="chat-unread" id="chat-act-unread">${activeUnread}</span>` : `<span class="chat-unread hidden" id="chat-act-unread">0</span>`} <span class="muted">(${activeRooms.length})</span></button>` : ""}
              <button type="button" class="btn xs" id="chat-add-room" title="New room" style="flex-shrink:0">+</button>
            </div>
          </div>
          <div class="chat-head-actions">
            <span class="chat-active-title">${activeRoom?.is_peer ? `<span title="Peered Sudut node">🌐</span> ` : ""}#${esc(activeRoom?.name || "Room")}</span>
            <span class="svc-pill" id="chat-live-pill"><span class="svc-dot" id="chat-live-dot"></span><span id="chat-live-text">connecting…</span></span>
            <button type="button" class="btn xs" id="chat-room-search-btn" title="Find a person or room to chat">🔍</button>
            <button type="button" class="btn xs" id="chat-call-btn" title="1:1 Voice call">📞</button>
            <button type="button" class="btn xs" id="chat-vid-btn" title="1:1 Video call">📹</button>
            <button type="button" class="btn xs chat-tools-btn${(state.chatOnlyPinned || state.chatQuery) ? " has-active" : ""}" id="chat-tools-toggle" title="Room tools & settings">⋯</button>
          </div>
        </div>
        <div class="chat-main">
          <div class="chat-tools-drawer${state.chatToolsOpen ? " open" : ""}" id="chat-tools-drawer">
            <button type="button" class="btn xs" id="chat-share-room" title="Share this room as a private chat-only link">🔗 Share</button>
            <button type="button" class="btn xs" id="chat-invite-qr" title="Show Friend Invite QR (adds to People + creates 1:1 DM room)">🤝 Invite QR</button>
            <button type="button" class="btn xs" id="chat-peers-btn" title="Pair with another Sudut node">🌐 Peers</button>
            <input id="chat-sender-input" value="${esc(state.chatSender)}" placeholder="Device name" style="width:110px;padding:4px 8px;font-size:12px" title="Your device sender label" />
            <input id="chat-search-input" type="search" value="${esc(state.chatQuery)}" placeholder="Filter…" style="width:120px;padding:4px 8px;font-size:12px" />
            <button type="button" class="btn xs${state.chatOnlyPinned ? " primary" : ""}" id="chat-pin-filter">📌 Pinned</button>
            <button type="button" class="btn xs" id="chat-gallery-btn" title="Room media gallery">🖼 Gallery</button>
            <button type="button" class="btn xs" id="chat-bg-btn" title="Set chat wallpaper from Files">🎨 BG</button>
            <select id="chat-ttl-sel" title="Disappearing messages timer" style="width:auto;flex:0 0 auto;padding:4px 8px;font-size:12px;border-radius:8px;background:var(--surface-2);border:1px solid var(--border);color:var(--text)">
              <option value="0"${!activeRoom?.ttl_seconds ? " selected" : ""}>⏱ Off</option>
              <option value="3600"${activeRoom?.ttl_seconds === 3600 ? " selected" : ""}>⏱ 1h</option>
              <option value="86400"${activeRoom?.ttl_seconds === 86400 ? " selected" : ""}>⏱ 24h</option>
              <option value="604800"${activeRoom?.ttl_seconds === 604800 ? " selected" : ""}>⏱ 7d</option>
            </select>
            <button type="button" class="btn xs" id="chat-push-btn" title="Lock-screen Web Push notifications">🔔 Push</button>
            ${activeRoom ? `<button type="button" class="btn xs" id="chat-webhook-btn" title="Outbound HMAC-signed webhook for AI / automations">⚡ Webhook</button>` : ""}
            ${activeRoom ? `<button type="button" class="btn xs" id="chat-archive-btn" title="${activeRoom.archived ? "Move back to active rooms" : "Hide this room into Archived"}">${activeRoom.archived ? "↩ Unarchive" : "🗄 Archive"}</button>` : ""}
          </div>

          <div class="chat-feed" id="chat-feed">
            ${msgs.length >= 100 ? `<div id="chat-load-older-wrap" style="text-align:center;padding:6px 0"><button type="button" class="btn xs ghost" id="chat-load-older-btn">↑ Load older messages</button></div>` : ""}
            ${msgs.length ? msgs.map((m) => chatMsgHTML(m)).join("") : `<div class="empty" style="margin:auto">No messages yet. Type, paste an image (<code>Ctrl+V</code>), or drop any file (up to 200 MB).</div>`}
          </div>
          <div id="chat-typing-line" class="typing-line"></div>

          <form class="chat-composer" id="chat-form">
            <div id="chat-reply-wrap">${state.chatReplyTo ? `<div class="chat-reply-bar"><span>Replying to <strong>${esc(state.chatReplyTo.sender)}</strong>: ${esc((state.chatReplyTo.body || "[media]").slice(0, 60))}</span><button type="button" class="btn xs ghost" id="chat-clear-reply">✕</button></div>` : ""}</div>
            <div id="chat-pending-wrap">${state.chatPendingFile ? `<span class="chat-pending">📎 ${esc(state.chatPendingFile.name)} (${fmtBytes(state.chatPendingFile.size)}) <button type="button" class="btn xs ghost" id="chat-clear-file">✕</button></span>` : ""}</div>
            <div class="chat-composer-row">
              <button type="button" class="btn sm" id="chat-attach-btn" title="Attach image, video, audio, or file">📎</button>
              <button type="button" class="btn sm" id="chat-mic-btn" title="Record voice note">🎙</button>
              <button type="button" class="btn sm" id="chat-loc-btn" title="Share current location (Google Maps)">📍</button>
              <button type="button" class="btn sm${state.chatBurnMode ? " burn-on" : ""}" id="chat-burn-btn" title="Burn after reading">🔥</button>
              <input type="file" id="chat-file-input" class="hidden" />
              <textarea id="chat-text-input" rows="1" placeholder="Message…"></textarea>
              <button type="submit" class="btn primary sm" id="chat-send-btn">Send</button>
            </div>
          </form>
        </div>
      </div>`;

    const feed = $("#chat-feed");
    const applyFeedBg = (fid, dim) => {
      if (fid) {
        feed.classList.add("has-bg");
        feed.style.backgroundImage = `linear-gradient(rgba(13,17,23,${dim}), rgba(13,17,23,${dim})), url("/api/files/${fid}/raw")`;
      } else {
        feed.classList.remove("has-bg");
        feed.style.backgroundImage = "";
      }
    };
    applyFeedBg(effBgId, effBgDim);
    feed.scrollTop = feed.scrollHeight;
    const sendOwnerRead = () => {
      if (!msgs.length || document.hidden || !state.chatRoomId) return;
      const last = msgs[msgs.length - 1];
      api(`/api/chat/rooms/${state.chatRoomId}/read`, { method: "POST", body: { actor: state.chatSender || state.owner || "Me", last_read_id: last.id } }).catch(() => {});
    };
    sendOwnerRead();

    $("#chat-tools-toggle").onclick = () => {
      state.chatToolsOpen = !state.chatToolsOpen;
      $("#chat-tools-drawer").classList.toggle("open", state.chatToolsOpen);
    };
    $("#chat-room-search-btn").onclick = () => {
      const renderList = (q) => {
        const needle = (q || "").trim().toLowerCase();
        const hits = rooms.filter((r) => !needle || (r.name || "").toLowerCase().includes(needle));
        if (!hits.length) return `<div class="small muted" style="padding:12px 4px;text-align:center">No rooms match "${esc(q)}"</div>`;
        return hits.map((r) => `
          <button type="button" class="chat-jump-item${r.id === state.chatRoomId ? " active" : ""}" data-jump-room="${r.id}">
            <span>${r.is_peer ? `<span title="Peered Sudut node">🌐</span> ` : ""}${r.archived ? `<span title="Archived">🗄</span> ` : ""}<strong>#${esc(r.name)}</strong> <span class="muted small">(${r.msg_count})</span></span>
            ${state.chatUnread[r.id] > 0 ? `<span class="chat-unread">${state.chatUnread[r.id]}</span>` : (r.id === state.chatRoomId ? `<span class="small muted">current</span>` : "")}
          </button>`).join("");
      };
      openModal("Jump to Chat", `
        <div class="form-stack">
          <input id="chat-jump-input" type="search" placeholder="Search friend or room name…" autocomplete="off" />
          <div id="chat-jump-list" class="chat-jump-list">${renderList("")}</div>
        </div>
      `);
      const bindJump = () => {
        $$("[data-jump-room]").forEach((b) => (b.onclick = () => {
          state.chatRoomId = Number(b.dataset.jumpRoom);
          closeModal();
          renderChat();
        }));
      };
      bindJump();
      const inp = $("#chat-jump-input");
      setTimeout(() => inp?.focus(), 40);
      inp.oninput = () => {
        $("#chat-jump-list").innerHTML = renderList(inp.value);
        bindJump();
      };
      inp.onkeydown = (e) => {
        if (e.key === "Enter") {
          const first = $("[data-jump-room]");
          if (first) first.click();
        }
      };
    };
    $("#chat-ttl-sel").onchange = async (e) => {
      const ttl = Number(e.target.value || 0);
      await api(`/api/chat/rooms/${state.chatRoomId}`, { method: "PATCH", body: { ttl_seconds: ttl } });
      toast(ttl > 0 ? `Auto-delete set (${e.target.selectedOptions[0].textContent})` : "Disappearing messages off");
    };
    $("#chat-burn-btn").onclick = () => {
      state.chatBurnMode = !state.chatBurnMode;
      $("#chat-burn-btn").classList.toggle("burn-on", state.chatBurnMode);
    };
    $("#chat-loc-btn").onclick = () => {
      const btn = $("#chat-loc-btn");
      if (!navigator.geolocation) { toast("Location isn't supported in this browser."); return; }
      if (window.isSecureContext === false) { toast("Location requires HTTPS."); return; }
      btn.disabled = true;
      btn.textContent = "⏳";
      navigator.geolocation.getCurrentPosition(
        async (pos) => {
          try {
            const lat = pos.coords.latitude.toFixed(6);
            const lng = pos.coords.longitude.toFixed(6);
            const acc = Number.isFinite(pos.coords.accuracy) && pos.coords.accuracy > 0 ? Math.round(pos.coords.accuracy) : 0;
            const body = `📍 Location (${lat}, ${lng})${acc ? ` ±${acc}m` : ""}\nhttps://maps.google.com/?q=${lat},${lng}`;
            await api("/api/chat/messages", {
              method: "POST",
              body: { room_id: state.chatRoomId, sender: state.chatSender || "Me", body, reply_to_id: state.chatReplyTo ? state.chatReplyTo.id : null, burn_after_read: state.chatBurnMode },
            });
            setReplyTo(null);
            state.chatBurnMode = false;
            $("#chat-burn-btn")?.classList.remove("burn-on");
          } catch (err) {
            toast(err.message || "Failed to send location.");
          } finally {
            btn.disabled = false;
            btn.textContent = "📍";
          }
        },
        (err) => {
          btn.disabled = false;
          btn.textContent = "📍";
          if (err?.code === 1) toast("Location permission denied.");
          else if (err?.code === 3) toast("Location request timed out.");
          else toast("Couldn't get current location.");
        },
        { enableHighAccuracy: true, timeout: 10000, maximumAge: 30000 }
      );
    };
    $("#chat-call-btn").onclick = () => { activeCallRoomId = state.chatRoomId; getCallUI()?.startCall(false); };
    $("#chat-vid-btn").onclick = () => { activeCallRoomId = state.chatRoomId; getCallUI()?.startCall(true); };
    if (state.pendingAutoCall) {
      const mode = state.pendingAutoCall;
      state.pendingAutoCall = null;
      setTimeout(() => getCallUI()?.startCall(mode === "video"), 250);
    }
    $("#chat-gallery-btn").onclick = async () => {
      const items = await api(`/api/chat/rooms/${state.chatRoomId}/media`).catch(() => []);
      openModal(`Media Gallery (#${activeRoom?.name || "Room"})`, `
        <div class="gallery-grid">
          ${items.length ? items.map((f) => {
            const u = `/api/files/${f.id}/raw`;
            const mm = (f.mime_type || "").toLowerCase();
            if (mm.startsWith("image/")) return `<a class="gallery-item" href="${u}" target="_blank"><img src="${u}" loading="lazy" /><span class="g-cap">${esc(f.orig_name)}</span></a>`;
            if (mm.startsWith("video/")) return `<a class="gallery-item" href="${u}" target="_blank"><video src="${u}" preload="metadata"></video><span class="g-cap">${esc(f.orig_name)}</span></a>`;
            return `<a class="gallery-item" href="${u}?dl=1" style="padding:18px 8px;text-align:center">📎<span class="g-cap">${esc(f.orig_name)}</span></a>`;
          }).join("") : `<div class="small muted">No media shared in this room yet.</div>`}
        </div>
      `);
    };
    $("#chat-push-btn").onclick = async () => {
      const pk = await api("/api/push/public-key").catch(() => ({ public_key: "", sub_count: 0 }));
      const supported = "serviceWorker" in navigator && "PushManager" in window && window.isSecureContext;
      openModal("Lock-Screen Web Push", `
        <div class="form-stack">
          <p class="small muted" style="margin:0">100% self-hosted VAPID push straight from your Sudut instance to this device (no Telegram or third-party bots).</p>
          <div class="small">Subscribed devices: <strong>${pk.sub_count || 0}</strong></div>
          ${supported ? `
            <div class="row" style="gap:8px;flex-wrap:wrap">
              <button type="button" class="btn primary sm" id="push-enable-btn">Enable on This Device</button>
              <button type="button" class="btn sm" id="push-test-btn">Send Test Ping</button>
              <button type="button" class="btn sm danger" id="push-off-btn">Disable Here</button>
            </div>` : `<div class="badge warn">Web Push requires HTTPS (open via <code>https://...</code> or install PWA on HTTPS).</div>`}
        </div>
      `);
      const urlB64ToBytes = (b64) => {
        const pad = "=".repeat((4 - (b64.length % 4)) % 4);
        const raw = atob((b64 + pad).replace(/-/g, "+").replace(/_/g, "/"));
        return Uint8Array.from([...raw].map((c) => c.charCodeAt(0)));
      };
      if ($("#push-enable-btn")) $("#push-enable-btn").onclick = async () => {
        try {
          const perm = await Notification.requestPermission();
          if (perm !== "granted") { toast("Notification permission denied"); return; }
          const reg = await navigator.serviceWorker.ready;
          const sub = await reg.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: urlB64ToBytes(pk.public_key) });
          await api("/api/push/subscribe", { method: "POST", body: Object.assign(sub.toJSON(), { label: state.chatSender || "Device" }) });
          toast("Push enabled!");
          $("#chat-push-btn").click();
        } catch (err) { toast(err.message || "Push failed"); }
      };
      if ($("#push-off-btn")) $("#push-off-btn").onclick = async () => {
        const reg = await navigator.serviceWorker.ready;
        const sub = await reg.pushManager.getSubscription();
        if (sub) {
          await api("/api/push/subscribe", { method: "DELETE", body: { endpoint: sub.endpoint } });
          await sub.unsubscribe();
          toast("Push disabled on this device");
          $("#chat-push-btn").click();
        }
      };
      if ($("#push-test-btn")) $("#push-test-btn").onclick = async () => {
        const res = await api("/api/push/test", { method: "POST" });
        toast(`Sent to ${res.sent || 0} device(s)`);
      };
    };

    $("#chat-bg-btn").onclick = async () => {
      const files = await api("/api/files").catch(() => []);
      const imgs = files.filter((f) => (f.mime_type || "").toLowerCase().startsWith("image/"));
      let selId = effBgId;
      let selDim = effBgDim;
      let selPub = bgPublic;
      openModal(`Chat Background (#${activeRoom?.name || "Room"})`, `
        <div class="form-stack">
          <p class="small muted" style="margin:0">Pick any image from <strong>Files</strong> for this room or all rooms.</p>
          <div class="form-row">
            <label>Apply to
              <select id="bg-scope">
                <option value="room"${activeRoom?.bg_file_id ? " selected" : ""}>This room only (#${esc(activeRoom?.name || "Room")})</option>
                <option value="global"${!activeRoom?.bg_file_id ? " selected" : ""}>All rooms (default)</option>
              </select>
            </label>
            <label class="small">Darkness overlay (<span id="bg-dim-val">${Math.round(Number(selDim) * 100)}%</span>)
              <input type="range" id="bg-dim-range" min="0" max="0.95" step="0.05" value="${esc(selDim)}" />
            </label>
          </div>
          ${imgs.length ? `
            <div class="bg-grid">
              ${imgs.map((f) => `<button type="button" class="bg-opt${String(f.id) === String(selId) ? " active" : ""}" data-bg-id="${f.id}" title="${esc(f.orig_name)}"><img src="/api/files/${f.id}/raw" alt="${esc(f.orig_name)}" loading="lazy" /></button>`).join("")}
            </div>` : `<div class="small muted">No image files uploaded yet.</div>`}
          <label class="check-label small"><input type="checkbox" id="bg-pub-chk"${selPub ? " checked" : ""} /> Also show wallpaper on shared guest rooms (after passcode)</label>
          <div class="row-between">
            <button type="button" class="btn sm danger" id="bg-clear-btn">Reset Selected</button>
            <button type="button" class="btn sm primary" id="bg-save-btn">Save Wallpaper</button>
          </div>
        </div>
      `);
      $$("[data-bg-id]").forEach((b) => (b.onclick = () => {
        selId = b.dataset.bgId;
        $$("[data-bg-id]").forEach((x) => x.classList.toggle("active", x === b));
        applyFeedBg(selId, selDim);
      }));
      $("#bg-dim-range").oninput = (e) => {
        selDim = e.target.value;
        $("#bg-dim-val").textContent = `${Math.round(Number(selDim) * 100)}%`;
        applyFeedBg(selId, selDim);
      };
      $("#bg-clear-btn").onclick = async () => {
        const scope = $("#bg-scope").value;
        if (scope === "room" && state.chatRoomId) {
          await api(`/api/chat/rooms/${state.chatRoomId}`, { method: "PATCH", body: { clear_bg: true, bg_dim: selDim } });
        } else {
          await api("/api/settings", { method: "PUT", body: { chat_bg_file_id: "", chat_bg_dim: selDim, chat_bg_public: "0" } });
        }
        closeModal();
        toast("Background reset");
        renderChat();
      };
      $("#bg-save-btn").onclick = async () => {
        const scope = $("#bg-scope").value;
        try {
          await api("/api/settings", { method: "PUT", body: { chat_bg_public: $("#bg-pub-chk").checked ? "1" : "0" } });
          if (scope === "room" && state.chatRoomId) {
            await api(`/api/chat/rooms/${state.chatRoomId}`, {
              method: "PATCH",
              body: selId ? { bg_file_id: Number(selId), bg_dim: String(selDim) } : { clear_bg: true, bg_dim: String(selDim) },
            });
          } else {
            await api("/api/settings", {
              method: "PUT",
              body: { chat_bg_file_id: selId ? String(selId) : "", chat_bg_dim: String(selDim) },
            });
          }
          closeModal();
          toast("Chat background saved!");
          renderChat();
        } catch (err) { toast(err.message); }
      };
    };

    const setReplyTo = (m) => {
      state.chatReplyTo = m || null;
      const wrap = $("#chat-reply-wrap");
      if (!wrap) return;
      wrap.innerHTML = m ? `<div class="chat-reply-bar"><span>Replying to <strong>${esc(m.sender)}</strong>: ${esc((m.body || "[media]").slice(0, 60))}</span><button type="button" class="btn xs ghost" id="chat-clear-reply">✕</button></div>` : "";
      if ($("#chat-clear-reply")) $("#chat-clear-reply").onclick = () => setReplyTo(null);
      if (m) $("#chat-text-input")?.focus();
    };
    if ($("#chat-clear-reply")) $("#chat-clear-reply").onclick = () => setReplyTo(null);

    const bindMsgActions = (root) => {
      $$("[data-reply-msg]", root).forEach((b) => (b.onclick = () => {
        const m = msgMap.get(b.dataset.replyMsg);
        if (m) setReplyTo(m);
      }));
      $$("[data-reveal-burn]", root).forEach((b) => (b.onclick = () => {
        const mid = Number(b.dataset.revealBurn);
        state.revealedBurn.add(mid);
        const m = msgMap.get(String(mid));
        if (m) {
          const row = $(`[data-msg-id="${mid}"]`, feed);
          if (row) { row.outerHTML = chatMsgHTML(m); bindMsgActions($(`[data-msg-id="${mid}"]`, feed)); }
          setTimeout(() => { api(`/api/chat/messages/${mid}/burn`, { method: "POST" }).catch(() => {}); }, 15000);
        }
      }));
      $$("[data-react-msg]", root).forEach((b) => (b.onclick = async () => {
        await api(`/api/chat/messages/${b.dataset.reactMsg}/react`, {
          method: "POST",
          body: { emoji: b.dataset.emoji, actor: state.chatSender || state.owner || "Me" },
        });
      }));
      $$("[data-copy-msg]", root).forEach((b) => (b.onclick = () => {
        const m = msgMap.get(b.dataset.copyMsg);
        if (m && m.body) copyText(m.body);
      }));
      $$("[data-pin-msg]", root).forEach((b) => (b.onclick = async () => {
        const pinned = b.dataset.pinned !== "1";
        await api(`/api/chat/messages/${b.dataset.pinMsg}`, { method: "PUT", body: { pinned } });
      }));
      $$("[data-del-msg]", root).forEach((b) => (b.onclick = async () => {
        if (confirm("Delete this message (and its attached media)?")) {
          await api(`/api/chat/messages/${b.dataset.delMsg}`, { method: "DELETE" });
        }
      }));
      $$("[data-zoom-img]", root).forEach((img) => (img.onclick = () => {
        openModal(img.dataset.zoomName || "Image", `<div style="text-align:center"><img src="${img.dataset.zoomImg}" style="max-width:100%;max-height:74vh;border-radius:8px" /><div style="margin-top:10px"><a class="btn sm primary" href="${img.dataset.zoomImg}?dl=1">↓ Download Original</a></div></div>`);
      }));
      $$(".chat-bubble", root).forEach((bub) => (bub.onclick = (e) => {
        if (e.target.closest("button, a, img, video, audio")) return;
        const row = bub.closest(".chat-row");
        if (!row) return;
        const wasOpen = row.classList.contains("show-acts");
        $$(".chat-row.show-acts", feed).forEach((x) => x.classList.remove("show-acts"));
        if (!wasOpen) row.classList.add("show-acts");
      }));
    };
    bindMsgActions(feed);

    // Infinite scroll-back pagination using ?before_id= (preserves scroll position)
    let hasMoreOlder = msgs.length >= 100;
    let loadingOlder = false;
    let oldestMsgId = msgs.length ? msgs[0].id : 0;
    const loadOlderMessages = async () => {
      if (!hasMoreOlder || loadingOlder || !oldestMsgId || !state.chatRoomId) return;
      loadingOlder = true;
      const btn = $("#chat-load-older-btn", feed);
      if (btn) { btn.disabled = true; btn.textContent = "Loading older…"; }
      try {
        const olderQS = new URLSearchParams({ room_id: String(state.chatRoomId), limit: "100", before_id: String(oldestMsgId) });
        if (state.chatOnlyPinned) olderQS.set("pinned", "1");
        if (state.chatQuery) olderQS.set("q", state.chatQuery);
        const older = await api(`/api/chat/messages?${olderQS}`);
        if (!older.length) {
          hasMoreOlder = false;
          $("#chat-load-older-wrap", feed)?.remove();
          return;
        }
        const prevHeight = feed.scrollHeight;
        const prevTop = feed.scrollTop;
        const holder = document.createElement("div");
        holder.style.display = "contents";
        for (const m of older) msgMap.set(String(m.id), m);
        holder.innerHTML = older.map((m) => chatMsgHTML(m)).join("");
        const wrap = $("#chat-load-older-wrap", feed);
        if (wrap) wrap.after(holder);
        else feed.prepend(holder);
        bindMsgActions(holder);
        feed.scrollTop = prevTop + (feed.scrollHeight - prevHeight);
        oldestMsgId = older[0].id;
        if (older.length < 100) {
          hasMoreOlder = false;
          $("#chat-load-older-wrap", feed)?.remove();
        } else if (btn) {
          btn.disabled = false;
          btn.textContent = "↑ Load older messages";
        }
      } catch (err) {
        if (btn) { btn.disabled = false; btn.textContent = "↑ Retry older messages"; }
        toast(err.message);
      } finally {
        loadingOlder = false;
      }
    };
    if ($("#chat-load-older-btn", feed)) $("#chat-load-older-btn", feed).onclick = loadOlderMessages;
    feed.addEventListener("scroll", () => {
      if (hasMoreOlder && !loadingOlder && feed.scrollTop < 120) loadOlderMessages();
    }, { passive: true });

    // Room switch / create / delete
    $$("[data-room-id]", el).forEach((chip) => (chip.onclick = (e) => {
      if (e.target.dataset.delRoom) return;
      state.chatRoomId = Number(chip.dataset.roomId);
      renderChat();
    }));
    $$("[data-del-room]", el).forEach((x) => (x.onclick = async (e) => {
      e.stopPropagation();
      if (confirm("Delete this room and all its messages/media?")) {
        await api(`/api/chat/rooms/${x.dataset.delRoom}`, { method: "DELETE" });
        renderChat();
      }
    }));
    const promptAddRoom = () => {
      openModal("New Room", `
        <form id="new-room-form" class="form-stack">
          <label>Room name
            <input name="name" placeholder="e.g. Reports, Family, Work" maxlength="48" required autofocus />
          </label>
          <div class="modal-actions">
            <button type="button" class="btn ghost" id="nr-cancel">Cancel</button>
            <button type="submit" class="btn primary">Create Room</button>
          </div>
        </form>`, (root) => {
        $("#nr-cancel", root).onclick = closeModal;
        $("#new-room-form", root).onsubmit = async (e) => {
          e.preventDefault();
          const name = String(new FormData(e.target).get("name") || "").trim();
          if (!name) return;
          try {
            const rm = await api("/api/chat/rooms", { method: "POST", body: { name } });
            closeModal();
            state.chatRoomId = rm.id;
            renderChat();
          } catch (err) { toast(err.message); }
        };
      });
    };
    if ($("#chat-toggle-archived")) $("#chat-toggle-archived").onclick = () => {
      state.chatShowArchived = !state.chatShowArchived;
      const pool = state.chatShowArchived ? archivedRooms : activeRooms;
      if (pool.length && !pool.some((r) => r.id === state.chatRoomId)) {
        state.chatRoomId = pool[0].id;
      }
      renderChat();
    };
    if ($("#chat-webhook-btn") && activeRoom) $("#chat-webhook-btn").onclick = () => openRoomWebhookModal(activeRoom);
    if ($("#chat-archive-btn") && activeRoom) $("#chat-archive-btn").onclick = async () => {
      const nextArchived = !activeRoom.archived;
      try {
        await api(`/api/chat/rooms/${activeRoom.id}`, { method: "PATCH", body: { archived: nextArchived } });
        toast(nextArchived ? `Archived #${activeRoom.name}` : `Unarchived #${activeRoom.name}`);
        if (nextArchived) {
          const fallback = activeRooms.find((r) => r.id !== activeRoom.id);
          if (fallback) { state.chatRoomId = fallback.id; state.chatShowArchived = false; }
        } else {
          state.chatShowArchived = false;
        }
        renderChat();
      } catch (err) { toast(err.message); }
    };
    $("#chat-add-room").onclick = promptAddRoom;
    if ($("#chat-add-room-desk")) $("#chat-add-room-desk").onclick = promptAddRoom;
    const openShareModal = async (createdInfo = null, editingId = null) => {
      const room = rooms.find((r) => r.id === state.chatRoomId);
      const [shares, me, people] = await Promise.all([
        api(`/api/chat/rooms/${state.chatRoomId}/shares`).catch(() => []),
        api("/api/auth/me").catch(() => ({})),
        api("/api/people").catch(() => []),
      ]);
      const publicBase = (createdInfo?.public_url || me?.public_url || location.origin).replace(/\/+$/, "");
      const fullUrl = createdInfo ? (createdInfo.url || `${publicBase}${createdInfo.url_path}`) : "";
      const personOpts = (sel = "prompt") => `
        <option value="prompt"${sel === "prompt" ? " selected" : ""}>Ask guest for name (required)</option>
        <option value="open"${sel === "open" ? " selected" : ""}>Allow anonymous "Guest"</option>
        <option value="custom"${sel === "custom" ? " selected" : ""}>Fixed custom name…</option>
        ${Array.isArray(people) && people.length ? `<optgroup label="From People (personal link)">${people.map((p) => {
          const disp = p.nickname ? `${p.name} (${p.nickname})` : p.name;
          const val = `person:${p.id}`;
          return `<option value="${val}"${sel === val ? " selected" : ""}>👤 ${esc(disp)}</option>`;
        }).join("")}</optgroup>` : ""}`;
      const curIdent = (s) => s.person_id ? `person:${s.person_id}` : s.bound_name ? "custom" : s.require_name ? "prompt" : "open";
      const identBadge = (s) => s.locked_name
        ? `<span class="badge" style="color:var(--ok);border-color:rgba(63,185,80,.4)">👤 ${esc(s.locked_name)} ✓</span>`
        : s.require_name
          ? `<span class="badge">🪪 Name req</span>`
          : `<span class="badge muted">🌐 Open</span>`;
      const parseIdent = (val, customName) => {
        if (val.startsWith("person:")) return { person_id: Number(val.slice(7)), clear_person: false, bound_name: "", require_name: true };
        if (val === "custom") return { person_id: null, clear_person: true, bound_name: String(customName || "").trim(), require_name: true };
        if (val === "open") return { person_id: null, clear_person: true, bound_name: "", require_name: false };
        return { person_id: null, clear_person: true, bound_name: "", require_name: true };
      };
      openModal(`Share #${room?.name || "Room"}`, `
        <div class="form-stack">
          <p class="small muted" style="margin:0">Guests get a <strong>chat-only</strong> page locked strictly to <strong>#${esc(room?.name || "Room")}</strong> — zero access to your other rooms, Money, People, Notes, Files, or Settings.${me?.public_url ? ` Links use <code>${esc(publicBase)}</code>.` : ""}</p>
          ${fullUrl ? `
            <div class="token-once">
              <div class="row-between"><strong class="small">Private link (shown once):</strong><button type="button" class="btn xs primary" id="copy-share-url">Copy Link</button></div>
              <code class="small mono" style="word-break:break-all">${esc(fullUrl)}</code>
            </div>` : ""}
          <form id="share-create-form" class="form-stack">
            <div class="form-row">
              <label>Identity
                <select name="identity" id="share-create-ident">${personOpts("prompt")}</select>
              </label>
              <label id="share-create-custom-wrap" style="display:none">Fixed Name <input name="bound_name" placeholder="e.g. Budi" /></label>
              <label>Label <input name="label" placeholder="Optional (auto from Person)" /></label>
            </div>
            <div class="form-row" style="align-items:center">
              <label>Optional Passcode <input type="text" name="password" placeholder="Leave blank = link only" /></label>
              <label>Expires
                <select name="expires_hours">
                  <option value="24">24 hours</option>
                  <option value="1">1 hour</option>
                  <option value="168">7 days</option>
                  <option value="0">Never</option>
                </select>
              </label>
            </div>
            <div class="row-between">
              <label class="check-label small"><input type="checkbox" name="allow_media" checked /> Allow media (20 MB)</label>
              <button type="submit" class="btn primary sm">Create Share Link</button>
            </div>
          </form>
          <div class="grid" style="gap:6px">
            ${shares.length ? shares.map((s) => editingId === s.id ? `
              <form id="share-edit-form" data-share-id="${s.id}" class="form-stack" style="padding:10px;background:var(--surface-2);border-radius:8px;border:1px solid var(--border)">
                <div class="form-row">
                  <label>Identity
                    <select name="identity" id="share-edit-ident">${personOpts(curIdent(s))}</select>
                  </label>
                  <label id="share-edit-custom-wrap" style="${curIdent(s) === "custom" ? "" : "display:none"}">Fixed Name <input name="bound_name" value="${esc(s.bound_name || "")}" /></label>
                </div>
                <div class="form-row">
                  <label>Label <input name="label" value="${esc(s.label || "")}" /></label>
                  <label>New Passcode <input type="text" name="password" placeholder="Blank = keep current" /></label>
                </div>
                <div class="form-row" style="align-items:center">
                  <label>Expiry
                    <select name="expires_hours">
                      <option value="keep">Keep current</option>
                      <option value="1">1 hour from now</option>
                      <option value="24">24 hours from now</option>
                      <option value="168">7 days from now</option>
                      <option value="0">Never</option>
                    </select>
                  </label>
                  <label class="check-label small" style="margin-top:18px"><input type="checkbox" name="allow_media" ${s.allow_media ? "checked" : ""} /> Allow media</label>
                </div>
                ${s.has_pass ? `<label class="check-label small"><input type="checkbox" name="clear_password" /> Remove passcode (link-only)</label>` : ""}
                <div class="row" style="gap:6px;justify-content:flex-end">
                  <button type="button" class="btn xs" id="cancel-edit-share">Cancel</button>
                  <button type="submit" class="btn xs primary">Save Changes</button>
                </div>
              </form>` : `
              <div class="row-between" style="padding:6px 8px;background:var(--surface-2);border-radius:8px;gap:8px">
                <span class="small" style="display:flex;flex-wrap:wrap;gap:5px;align-items:center">
                  <strong>${esc(s.label || "Link")}</strong>
                  ${identBadge(s)}
                  ${s.has_pass ? "🔒" : ""} ${s.allow_media ? "📎" : "📝"}
                  · ${s.revoked ? `<span style="color:var(--danger)">revoked</span>` : s.expired ? `<span style="color:var(--warn)">expired</span>` : `<span style="color:var(--ok)">active</span>`}
                  ${s.expires_at ? `<span class="muted">(${esc(s.expires_at.slice(0, 16).replace("T", " "))})</span>` : `<span class="muted">(no expiry)</span>`}
                </span>
                ${!s.revoked ? `<span class="row" style="gap:4px"><button type="button" class="btn xs" data-edit-share="${s.id}">Edit</button><button type="button" class="btn xs danger" data-revoke-share="${s.id}">Revoke</button></span>` : ""}
              </div>`).join("") : `<div class="small muted">No share links yet for this room.</div>`}
          </div>
        </div>
      `);
      const bindCustomToggle = (selId, wrapId) => {
        const sel = $(selId), wrap = $(wrapId);
        if (sel && wrap) sel.onchange = () => { wrap.style.display = sel.value === "custom" ? "" : "none"; };
      };
      bindCustomToggle("#share-create-ident", "#share-create-custom-wrap");
      bindCustomToggle("#share-edit-ident", "#share-edit-custom-wrap");
      if ($("#copy-share-url")) $("#copy-share-url").onclick = () => copyText(fullUrl);
      $("#share-create-form").onsubmit = async (e) => {
        e.preventDefault();
        const fd = new FormData(e.target);
        const ident = parseIdent(String(fd.get("identity") || "prompt"), fd.get("bound_name"));
        if (String(fd.get("identity")) === "custom" && !ident.bound_name) {
          toast("Enter a fixed name or pick a different Identity mode.");
          return;
        }
        try {
          const created = await api(`/api/chat/rooms/${state.chatRoomId}/shares`, {
            method: "POST",
            body: {
              label: fd.get("label") || "",
              password: fd.get("password") || "",
              expires_hours: Number(fd.get("expires_hours") || 0),
              allow_media: !!fd.get("allow_media"),
              person_id: ident.person_id,
              bound_name: ident.bound_name,
              require_name: ident.require_name,
            },
          });
          toast("Share link created — copy it now!");
          openShareModal(created);
        } catch (err) { toast(err.message); }
      };
      if ($("#cancel-edit-share")) $("#cancel-edit-share").onclick = () => openShareModal();
      if ($("#share-edit-form")) {
        $("#share-edit-form").onsubmit = async (e) => {
          e.preventDefault();
          const fd = new FormData(e.target);
          const id = e.target.dataset.shareId;
          const ident = parseIdent(String(fd.get("identity") || "prompt"), fd.get("bound_name"));
          if (String(fd.get("identity")) === "custom" && !ident.bound_name) {
            toast("Enter a fixed name or pick a different Identity mode.");
            return;
          }
          const body = {
            label: String(fd.get("label") || ""),
            allow_media: !!fd.get("allow_media"),
            clear_password: !!fd.get("clear_password"),
            clear_person: ident.clear_person,
            bound_name: ident.bound_name,
            require_name: ident.require_name,
          };
          if (ident.person_id) body.person_id = ident.person_id;
          const pw = String(fd.get("password") || "").trim();
          if (pw) body.password = pw;
          const exp = String(fd.get("expires_hours") || "keep");
          if (exp !== "keep") body.expires_hours = Number(exp);
          try {
            await api(`/api/chat/shares/${id}`, { method: "PATCH", body });
            toast("Share link updated");
            openShareModal();
          } catch (err) { toast(err.message); }
        };
      }
      $$("[data-edit-share]").forEach((b) => (b.onclick = () => openShareModal(null, Number(b.dataset.editShare))));
      $$("[data-revoke-share]").forEach((b) => (b.onclick = async () => {
        if (confirm("Revoke this link immediately?")) {
          await api(`/api/chat/shares/${b.dataset.revokeShare}`, { method: "DELETE" });
          openShareModal();
        }
      }));
    };
    $("#chat-share-room").onclick = () => openShareModal();
    $("#chat-invite-qr").onclick = () => openFriendInviteModal();
    $("#chat-peers-btn").onclick = () => openPeersModal();
    $("#chat-sender-input").onchange = (e) => {
      const v = e.target.value.trim() || "Me";
      state.chatSender = v;
      localStorage.setItem("portal_chat_sender", v);
      renderChat();
    };
    $("#chat-search-input").onkeydown = (e) => {
      if (e.key === "Enter") { state.chatQuery = e.target.value.trim(); renderChat(); }
    };
    $("#chat-pin-filter").onclick = () => {
      state.chatOnlyPinned = !state.chatOnlyPinned;
      renderChat();
    };

    // Pending file attach / paste / drag-and-drop
    const setPendingFile = (file) => {
      state.chatPendingFile = file;
      const wrap = $("#chat-pending-wrap");
      if (!wrap) return;
      wrap.innerHTML = file ? `<span class="chat-pending">📎 ${esc(file.name)} (${fmtBytes(file.size)}) <button type="button" class="btn xs ghost" id="chat-clear-file">✕</button></span>` : "";
      if ($("#chat-clear-file")) $("#chat-clear-file").onclick = () => setPendingFile(null);
    };
    if ($("#chat-clear-file")) $("#chat-clear-file").onclick = () => setPendingFile(null);
    $("#chat-attach-btn").onclick = () => $("#chat-file-input").click();
    $("#chat-file-input").onchange = (e) => {
      if (e.target.files && e.target.files[0]) setPendingFile(e.target.files[0]);
    };
    $("#chat-text-input").addEventListener("paste", (e) => {
      const items = e.clipboardData?.items || [];
      for (const it of items) {
        if (it.kind === "file") {
          const f = it.getAsFile();
          if (f) {
            const name = f.name && f.name !== "image.png" ? f.name : `paste-${Date.now()}.${(f.type.split("/")[1] || "png").replace("jpeg", "jpg")}`;
            setPendingFile(new File([f], name, { type: f.type }));
            toast(`Attached ${name}`);
            e.preventDefault();
            break;
          }
        }
      }
    });
    feed.ondragover = (e) => { e.preventDefault(); feed.classList.add("drag-over"); };
    feed.ondragleave = () => feed.classList.remove("drag-over");
    feed.ondrop = (e) => {
      e.preventDefault();
      feed.classList.remove("drag-over");
      if (e.dataTransfer?.files?.[0]) setPendingFile(e.dataTransfer.files[0]);
    };

    const sendBtn = $("#chat-send-btn");
    const textInput = $("#chat-text-input");
    if (navigator.mediaDevices?.getUserMedia && window.MediaRecorder) {
      let rec = null, chunks = [], timer = null, start = 0;
      const mic = $("#chat-mic-btn");
      mic.onclick = async () => {
        if (rec && rec.state === "recording") { rec.stop(); return; }
        try {
          const stream = await navigator.mediaDevices.getUserMedia({ audio: true });
          const mime = MediaRecorder.isTypeSupported("audio/webm;codecs=opus") ? "audio/webm;codecs=opus" : (MediaRecorder.isTypeSupported("audio/mp4") ? "audio/mp4" : "");
          rec = mime ? new MediaRecorder(stream, { mimeType: mime }) : new MediaRecorder(stream);
          chunks = []; start = Date.now();
          rec.ondataavailable = (ev) => { if (ev.data.size > 0) chunks.push(ev.data); };
          rec.onstop = () => {
            clearInterval(timer);
            mic.classList.remove("rec-on");
            mic.textContent = "🎙";
            stream.getTracks().forEach((t) => t.stop());
            const type = rec.mimeType || "audio/webm";
            const ext = type.includes("mp4") ? "m4a" : "webm";
            const blob = new Blob(chunks, { type });
            if (blob.size > 0) setPendingFile(new File([blob], `voice-${Date.now()}.${ext}`, { type }));
          };
          rec.start();
          mic.classList.add("rec-on");
          timer = setInterval(() => { mic.textContent = `⏹ ${Math.floor((Date.now() - start) / 1000)}s`; }, 500);
        } catch { toast("Microphone permission denied."); }
      };
    } else {
      $("#chat-mic-btn")?.classList.add("hidden");
    }
    let lastTypingSent = 0, typingTimer = null;
    textInput.oninput = () => {
      if (Date.now() - lastTypingSent > 2500) {
        lastTypingSent = Date.now();
        api(`/api/chat/rooms/${state.chatRoomId}/typing`, { method: "POST", body: { actor: state.chatSender || state.owner || "Me" } }).catch(() => {});
      }
    };
    textInput.onkeydown = (e) => {
      if (e.key === "Enter" && !e.shiftKey) {
        e.preventDefault();
        $("#chat-form").requestSubmit();
      }
    };
    $("#chat-form").onsubmit = async (e) => {
      e.preventDefault();
      const body = textInput.value.trim();
      const file = state.chatPendingFile;
      if (!body && !file) return;
      sendBtn.disabled = true;
      sendBtn.textContent = file ? "Uploading…" : "Sending…";
      try {
        if (file) {
          const fd = new FormData();
          fd.append("room_id", String(state.chatRoomId));
          fd.append("sender", state.chatSender || "Me");
          fd.append("body", body);
          if (state.chatReplyTo) fd.append("reply_to_id", String(state.chatReplyTo.id));
          if (state.chatBurnMode) fd.append("burn_after_read", "1");
          fd.append("file", file, file.name);
          const res = await fetch("/api/chat/messages", { method: "POST", body: fd, credentials: "same-origin" });
          if (!res.ok) {
            const d = await res.json().catch(() => ({}));
            throw new Error(d.error || `HTTP ${res.status}`);
          }
        } else {
          await api("/api/chat/messages", {
            method: "POST",
            body: { room_id: state.chatRoomId, sender: state.chatSender || "Me", body, reply_to_id: state.chatReplyTo ? state.chatReplyTo.id : null, burn_after_read: state.chatBurnMode },
          });
        }
        textInput.value = "";
        setPendingFile(null);
        setReplyTo(null);
        state.chatBurnMode = false;
        $("#chat-burn-btn")?.classList.remove("burn-on");
      } catch (err) {
        toast(err.message);
      } finally {
        sendBtn.disabled = false;
        sendBtn.textContent = "Send";
      }
    };

    // Reuse single global SSE stream so top notifications work across all tabs
    ensureGlobalChatStream();
    const setLive = (ok) => {
      const dot = $("#chat-live-dot");
      const txt = $("#chat-live-text");
      if (dot) dot.classList.toggle("up", ok);
      if (txt) txt.textContent = ok ? "live" : "reconnecting…";
    };
    setLive(globalChatES && globalChatES.readyState === 1);
    globalChatHandler = (ev) => {
      if (state.tab !== "chat") return;
      if (ev.type === "room_created" || ev.type === "room_deleted") {
        renderChat();
        return;
      }
      if (ev.type === "bg_updated" && (ev.room_id === 0 || ev.room_id === state.chatRoomId)) {
        renderChat();
        return;
      }
      if (ev.room_id !== state.chatRoomId) {
        if (ev.type === "message_created") {
          const chip = $(`[data-room-id="${ev.room_id}"]`, el);
          if (chip) {
            let b = $(".chat-unread", chip);
            const host = $(".chat-room-meta", chip) || chip;
            if (!b) { b = document.createElement("span"); b.className = "chat-unread"; host.appendChild(b); }
            b.textContent = String(state.chatUnread[ev.room_id] || 1);
          }
          // Update hidden Archived / Active toggle badge live when a message lands in the other group
          if (!state.chatShowArchived && state.archivedRoomIds?.has(ev.room_id)) {
            let sum = 0;
            for (const rid of state.archivedRoomIds) sum += Number(state.chatUnread[rid]) || 0;
            const ab = $("#chat-arch-unread", el);
            if (ab) {
              ab.textContent = String(sum);
              ab.classList.toggle("hidden", sum <= 0);
            }
          } else if (state.chatShowArchived && state.activeRoomIds?.has(ev.room_id)) {
            let sum = 0;
            for (const rid of state.activeRoomIds) sum += Number(state.chatUnread[rid]) || 0;
            const ab = $("#chat-act-unread", el);
            if (ab) {
              ab.textContent = String(sum);
              ab.classList.toggle("hidden", sum <= 0);
            }
          }
        }
        return;
      }
      if (ev.type === "call_signal") {
        if (ev.signal?.kind === "ring" && ev.room_id) activeCallRoomId = ev.room_id;
        getCallUI()?.handleSignal(ev);
        return;
      }
      if (ev.type === "message_created" && ev.message) {
        if (state.chatOnlyPinned && !ev.message.pinned) return;
        if (state.chatQuery && !(ev.message.body || "").toLowerCase().includes(state.chatQuery.toLowerCase()) && !(ev.message.file?.orig_name || "").toLowerCase().includes(state.chatQuery.toLowerCase())) return;
        const empty = $(".empty", feed);
        if (empty) empty.remove();
        if ($(`[data-msg-id="${ev.message.id}"]`, feed)) return;
        msgMap.set(String(ev.message.id), ev.message);
        const nearBottom = feed.scrollHeight - feed.scrollTop - feed.clientHeight < 140;
        feed.insertAdjacentHTML("beforeend", chatMsgHTML(ev.message));
        const newRow = $(`[data-msg-id="${ev.message.id}"]`, feed);
        if (newRow) bindMsgActions(newRow);
        if (nearBottom || (ev.message.sender || "").toLowerCase() === (state.chatSender || "").toLowerCase()) {
          feed.scrollTop = feed.scrollHeight;
        }
        if ((ev.message.sender || "").toLowerCase() !== (state.chatSender || "").toLowerCase() && !document.hidden) {
          api(`/api/chat/rooms/${state.chatRoomId}/read`, { method: "POST", body: { actor: state.chatSender || state.owner || "Me", last_read_id: ev.message.id } }).catch(() => {});
        }
      } else if (ev.type === "typing" && (ev.actor || "").toLowerCase() !== (state.chatSender || "").toLowerCase()) {
        const tl = $("#chat-typing-line");
        if (tl) tl.textContent = `${ev.actor} is typing…`;
        clearTimeout(typingTimer);
        typingTimer = setTimeout(() => { const t2 = $("#chat-typing-line"); if (t2) t2.textContent = ""; }, 4000);
      } else if (ev.type === "read" && (ev.actor || "").toLowerCase() !== (state.chatSender || "").toLowerCase()) {
        state.chatReadState[ev.actor] = Math.max(state.chatReadState[ev.actor] || 0, ev.last_read_id || 0);
        const maxSeen = ev.last_read_id || 0;
        $$(".chat-row.mine", feed).forEach((row) => {
          const mid = Number(row.dataset.msgId || 0);
          if (mid > 0 && mid <= maxSeen) {
            const sm = $(".sent-mark", row);
            if (sm) {
              sm.className = "seen-mark";
              sm.title = "Seen";
              sm.textContent = "✓✓";
            }
          }
        });
      } else if (ev.type === "message_updated" && ev.message) {
        msgMap.set(String(ev.message.id), ev.message);
        const existing = $(`[data-msg-id="${ev.message.id}"]`, feed);
        if (existing) {
          existing.outerHTML = chatMsgHTML(ev.message);
          const updated = $(`[data-msg-id="${ev.message.id}"]`, feed);
          if (updated) bindMsgActions(updated);
        }
      } else if (ev.type === "message_deleted") {
        const existing = $(`[data-msg-id="${ev.id}"]`, feed);
        if (existing) existing.remove();
      }
    };
  }

  async function openFileShareModal(file, createdInfo = null) {
    const [shares, me] = await Promise.all([
      api(`/api/files/${file.id}/shares`).catch(() => []),
      api("/api/auth/me").catch(() => ({})),
    ]);
    const publicBase = (createdInfo?.public_url || me?.public_url || location.origin).replace(/\/+$/, "");
    const fullUrl = createdInfo ? (createdInfo.url || `${publicBase}${createdInfo.url_path}`) : "";
    const qrSrc = fullUrl ? `/api/qr/render?size=640&text=${encodeURIComponent(fullUrl)}` : "";
    const tooBig = (file.size_bytes || 0) > 20 * 1024 * 1024;
    openModal(`Share ${file.orig_name}`, `
      <div class="form-stack">
        <p class="small muted" style="margin:0">${fmtBytes(file.size_bytes)} · ${esc(file.mime_type)} · Public embed links stream directly from storage (20 MB cap).</p>
        ${fullUrl ? `
          <div class="token-once" style="display:flex;flex-direction:column;gap:10px;align-items:center;text-align:center">
            <img src="${qrSrc}" alt="File QR" style="width:170px;height:170px;background:#fff;border-radius:10px;padding:6px" />
            <div class="row" style="gap:6px;flex-wrap:wrap;justify-content:center">
              <button type="button" class="btn xs primary" id="copy-fshare-url">Copy Embed Link</button>
            </div>
            <code class="small mono" style="word-break:break-all">${esc(fullUrl)}</code>
          </div>` : ""}
        ${tooBig ? `<div class="badge high">File exceeds 20 MB public share limit (${fmtBytes(file.size_bytes)})</div>` : `
          <form id="fshare-create-form" class="form-stack">
            <div class="form-row">
              <label>Label <input name="label" placeholder="Optional" /></label>
              <label>Optional Passcode <input type="text" name="password" placeholder="Blank = link only" /></label>
            </div>
            <div class="form-row">
              <label>Max Downloads
                <select name="max_downloads">
                  <option value="0">Unlimited</option>
                  <option value="1">1 download</option>
                  <option value="5">5 downloads</option>
                  <option value="10">10 downloads</option>
                </select>
              </label>
              <label>Expires
                <select name="expires_hours">
                  <option value="24">24 hours</option>
                  <option value="1">1 hour</option>
                  <option value="168">7 days</option>
                  <option value="0">Never</option>
                </select>
              </label>
            </div>
            <button type="submit" class="btn primary sm">Create Share Link</button>
          </form>`}
        <div class="grid" style="gap:6px">
          ${shares.length ? shares.map((s) => `
            <div class="row-between" style="padding:6px 8px;background:var(--surface-2);border-radius:8px;gap:8px">
              <span class="small" style="display:flex;flex-wrap:wrap;gap:5px;align-items:center">
                <strong>${esc(s.label || "File Link")}</strong>
                ${s.has_pass ? "🔒" : ""}
                <span class="badge">↓ ${s.download_count}/${s.max_downloads === 0 ? "∞" : s.max_downloads}</span>
                · ${s.revoked ? `<span style="color:var(--danger)">revoked</span>` : s.exhausted ? `<span style="color:var(--warn)">limit hit</span>` : s.expired ? `<span style="color:var(--warn)">expired</span>` : `<span style="color:var(--ok)">active</span>`}
                ${s.expires_at ? `<span class="muted">(${esc(s.expires_at.slice(0, 16).replace("T", " "))})</span>` : `<span class="muted">(no expiry)</span>`}
              </span>
              ${!s.revoked ? `<button type="button" class="btn xs danger" data-revoke-fshare="${s.id}">Revoke</button>` : ""}
            </div>`).join("") : `<div class="small muted">No share links yet for this file.</div>`}
        </div>
      </div>
    `);
    if ($("#copy-fshare-url")) $("#copy-fshare-url").onclick = () => copyText(fullUrl);
    if ($("#fshare-create-form")) {
      $("#fshare-create-form").onsubmit = async (e) => {
        e.preventDefault();
        const fd = new FormData(e.target);
        try {
          const created = await api(`/api/files/${file.id}/shares`, {
            method: "POST",
            body: {
              label: fd.get("label") || "",
              password: fd.get("password") || "",
              max_downloads: Number(fd.get("max_downloads") || 0),
              expires_hours: Number(fd.get("expires_hours") || 0),
            },
          });
          toast("File share link created!");
          openFileShareModal(file, created);
        } catch (err) { toast(err.message); }
      };
    }
    $$("[data-revoke-fshare]").forEach((b) => (b.onclick = async () => {
      if (confirm("Revoke this file link immediately?")) {
        await api(`/api/file-shares/${b.dataset.revokeFshare}`, { method: "DELETE" });
        openFileShareModal(file);
      }
    }));
  }

  async function openCardShareModal(createdInfo = null) {
    const [wishlist, cards, me] = await Promise.all([
      api("/api/wishlist").catch(() => []),
      api("/api/card-shares").catch(() => []),
      api("/api/auth/me").catch(() => ({})),
    ]);
    const publicBase = (createdInfo?.public_url || me?.public_url || location.origin).replace(/\/+$/, "");
    const fullUrl = createdInfo ? (createdInfo.url || `${publicBase}${createdInfo.url_path}`) : "";
    const qrSrc = fullUrl ? `/api/qr/render?size=640&text=${encodeURIComponent(fullUrl)}` : "";
    openModal("Birthday & Gift Wishlist Card", `
      <div class="form-stack">
        ${fullUrl ? `
          <div class="token-once" style="display:flex;flex-direction:column;gap:8px;align-items:center;text-align:center">
            <img src="${qrSrc}" style="width:160px;height:160px;background:#fff;border-radius:10px;padding:6px" alt="Card QR" />
            <button type="button" class="btn xs primary" id="copy-card-url">Copy Card Link</button>
            <code class="small mono" style="word-break:break-all">${esc(fullUrl)}</code>
          </div>` : ""}
        <form id="wish-add-form" class="form-stack">
          <strong class="small">🎁 Gift Wishlist Items</strong>
          <div class="form-row">
            <input name="title" placeholder="Gift idea (e.g. Mechanical keycaps)" required />
            <input name="price_hint" placeholder="Price hint (optional)" />
          </div>
          <div class="form-row">
            <input name="url" placeholder="Link (optional)" />
            <button type="submit" class="btn sm">+ Add Wish</button>
          </div>
        </form>
        <div class="grid" style="gap:5px">
          ${wishlist.map((w) => `
            <div class="row-between" style="padding:5px 8px;background:var(--surface-2);border-radius:8px">
              <span class="small"><strong>${esc(w.title)}</strong> ${w.price_hint ? `<span class="muted">· ${esc(w.price_hint)}</span>` : ""} ${w.reserved ? `<span class="badge ok">Reserved</span>` : ""}</span>
              <span class="row" style="gap:4px">
                ${w.reserved ? `<button type="button" class="btn xs" data-unres-wish="${w.id}">Clear</button>` : ""}
                <button type="button" class="btn xs danger" data-del-wish="${w.id}">✕</button>
              </span>
            </div>`).join("") || `<div class="small muted">No wishlist items yet.</div>`}
        </div>
        <hr style="border:none;border-top:1px solid var(--border);margin:4px 0" />
        <form id="card-create-form" class="form-stack">
          <strong class="small">Create Shareable Card Link</strong>
          <div class="form-row">
            <label>Display Name <input name="display_name" value="${esc(me?.owner || state.owner || "")}" /></label>
            <label>Birthday <input type="date" name="birthday" /></label>
          </div>
          <input name="bio" placeholder="Short bio / status (optional)" />
          <div class="form-row">
            <input name="likes" placeholder="Likes (coffee, sci-fi…)" />
            <input name="dislikes" placeholder="Dislikes / allergies" />
          </div>
          <div class="form-row">
            <input name="password" placeholder="Optional passcode" />
            <select name="expires_hours">
              <option value="0">Never expire</option>
              <option value="168">7 days</option>
              <option value="720">30 days</option>
            </select>
          </div>
          <div class="row-between">
            <span class="row" style="gap:10px">
              <label class="check-label small"><input type="checkbox" name="show_wishlist" checked /> Wishlist</label>
              <label class="check-label small"><input type="checkbox" name="hide_reserver" checked /> Surprise mode</label>
            </span>
            <button type="submit" class="btn primary sm">Create Card</button>
          </div>
        </form>
        <div class="grid" style="gap:5px">
          ${cards.map((c) => `
            <div class="row-between" style="padding:5px 8px;background:var(--surface-2);border-radius:8px">
              <span class="small"><strong>${esc(c.display_name)}</strong> ${c.birthday ? `🎂 ${esc(c.birthday)}` : ""} ${c.has_pass ? "🔒" : ""} · ${c.revoked ? `<span style="color:var(--danger)">revoked</span>` : `<span style="color:var(--ok)">active</span>`}</span>
              ${!c.revoked ? `<button type="button" class="btn xs danger" data-revoke-card="${c.id}">Revoke</button>` : ""}
            </div>`).join("")}
        </div>
      </div>
    `);
    if ($("#copy-card-url")) $("#copy-card-url").onclick = () => copyText(fullUrl);
    $("#wish-add-form").onsubmit = async (e) => {
      e.preventDefault();
      const fd = new FormData(e.target);
      await api("/api/wishlist", { method: "POST", body: { title: fd.get("title"), price_hint: fd.get("price_hint") || "", url: fd.get("url") || "" } });
      openCardShareModal(createdInfo);
    };
    $$("[data-del-wish]").forEach((b) => (b.onclick = async () => { await api(`/api/wishlist/${b.dataset.delWish}`, { method: "DELETE" }); openCardShareModal(createdInfo); }));
    $$("[data-unres-wish]").forEach((b) => (b.onclick = async () => { await api(`/api/wishlist/${b.dataset.unresWish}`, { method: "PATCH", body: { unreserve: true } }); openCardShareModal(createdInfo); }));
    $("#card-create-form").onsubmit = async (e) => {
      e.preventDefault();
      const fd = new FormData(e.target);
      try {
        const res = await api("/api/card-shares", {
          method: "POST",
          body: {
            display_name: fd.get("display_name") || "",
            birthday: fd.get("birthday") || "",
            bio: fd.get("bio") || "",
            likes: fd.get("likes") || "",
            dislikes: fd.get("dislikes") || "",
            password: fd.get("password") || "",
            expires_hours: Number(fd.get("expires_hours") || 0),
            show_wishlist: !!fd.get("show_wishlist"),
            hide_reserver: !!fd.get("hide_reserver"),
          },
        });
        toast("Share card created!");
        openCardShareModal(res);
      } catch (err) { toast(err.message); }
    };
    $$("[data-revoke-card]").forEach((b) => (b.onclick = async () => {
      if (confirm("Revoke this card link?")) { await api(`/api/card-shares/${b.dataset.revokeCard}`, { method: "DELETE" }); openCardShareModal(); }
    }));
  }

  async function openDropBoxModal(createdInfo = null) {
    const [boxes, me] = await Promise.all([
      api("/api/drop-boxes").catch(() => []),
      api("/api/auth/me").catch(() => ({})),
    ]);
    const publicBase = (createdInfo?.public_url || me?.public_url || location.origin).replace(/\/+$/, "");
    const fullUrl = createdInfo ? (createdInfo.url || `${publicBase}${createdInfo.url_path}`) : "";
    const qrSrc = fullUrl ? `/api/qr/render?size=640&text=${encodeURIComponent(fullUrl)}` : "";
    openModal("Secret Drop Box", `
      <div class="form-stack">
        <p class="small muted" style="margin:0">Give someone a one-way link to send text/links (to <strong>Clips</strong>) or files ≤20 MB (to <strong>Files</strong>) without creating an account.</p>
        ${fullUrl ? `
          <div class="token-once" style="display:flex;flex-direction:column;gap:8px;align-items:center;text-align:center">
            <img src="${qrSrc}" style="width:160px;height:160px;background:#fff;border-radius:10px;padding:6px" alt="Drop QR" />
            <button type="button" class="btn xs primary" id="copy-drop-url">Copy Drop Link</button>
            <code class="small mono" style="word-break:break-all">${esc(fullUrl)}</code>
          </div>` : ""}
        <form id="drop-create-form" class="form-stack">
          <div class="form-row">
            <input name="label" placeholder="Label (e.g. From Office PC)" />
            <input name="password" placeholder="Optional passcode" />
          </div>
          <div class="form-row">
            <select name="max_items">
              <option value="10">Max 10 drops</option>
              <option value="1">1 drop (one-time)</option>
              <option value="0">Unlimited</option>
            </select>
            <select name="expires_hours">
              <option value="24">24 hours</option>
              <option value="1">1 hour</option>
              <option value="168">7 days</option>
              <option value="0">Never</option>
            </select>
          </div>
          <div class="row-between">
            <label class="check-label small"><input type="checkbox" name="allow_files" checked /> Allow files (≤20 MB)</label>
            <button type="submit" class="btn primary sm">Create Drop Box</button>
          </div>
        </form>
        <div class="grid" style="gap:5px">
          ${boxes.map((d) => `
            <div class="row-between" style="padding:5px 8px;background:var(--surface-2);border-radius:8px">
              <span class="small"><strong>${esc(d.label || "Drop Box")}</strong> ${d.has_pass ? "🔒" : ""} <span class="badge">${d.used_count}/${d.max_items === 0 ? "∞" : d.max_items}</span> · ${d.revoked ? `<span style="color:var(--danger)">revoked</span>` : d.exhausted || d.expired ? `<span style="color:var(--warn)">closed</span>` : `<span style="color:var(--ok)">active</span>`}</span>
              ${!d.revoked ? `<button type="button" class="btn xs danger" data-revoke-drop="${d.id}">Revoke</button>` : ""}
            </div>`).join("") || `<div class="small muted">No drop boxes yet.</div>`}
        </div>
      </div>
    `);
    if ($("#copy-drop-url")) $("#copy-drop-url").onclick = () => copyText(fullUrl);
    $("#drop-create-form").onsubmit = async (e) => {
      e.preventDefault();
      const fd = new FormData(e.target);
      try {
        const res = await api("/api/drop-boxes", {
          method: "POST",
          body: { label: fd.get("label") || "", password: fd.get("password") || "", max_items: Number(fd.get("max_items") ?? 10), expires_hours: Number(fd.get("expires_hours") || 0), allow_files: !!fd.get("allow_files") },
        });
        toast("Drop box created!");
        openDropBoxModal(res);
      } catch (err) { toast(err.message); }
    };
    $$("[data-revoke-drop]").forEach((b) => (b.onclick = async () => {
      if (confirm("Revoke this drop box?")) { await api(`/api/drop-boxes/${b.dataset.revokeDrop}`, { method: "DELETE" }); openDropBoxModal(); }
    }));
  }

  function openFileLightbox(url, name) {
    const ov = document.createElement("div");
    ov.className = "file-preview-ov";
    ov.innerHTML = `<img src="${esc(url)}" alt="${esc(name || "Preview")}" />`;
    ov.onclick = () => ov.remove();
    document.body.appendChild(ov);
  }

  async function renderFiles() {
    const el = $("#content");
    const [items, health, rooms] = await Promise.all([
      api("/api/files"),
      api("/api/health"),
      api("/api/chat/rooms").catch(() => []),
    ]);
    const fileMap = new Map(items.map((f) => [f.id, f]));
    const roomMap = new Map((rooms || []).map((r) => [r.id, r.name]));
    const hasQuota = Number(health.storage_limit_bytes || 0) > 0;
    const maxMB = hasQuota
      ? Math.min(health.max_upload_mb || 200, Math.max(1, Math.floor(Number(health.storage_limit_bytes) / (1024 * 1024))))
      : (health.max_upload_mb || 200);
    const streamNote = hasQuota || !health.hdd?.path
      ? "Direct upload to private storage"
      : `Saved to ${esc(health.hdd.path)}/uploads/`;

    const effFolderOf = (f) => {
      const custom = String(f.folder || "").trim();
      if (custom) return custom;
      if (f.entity_type === "chat") {
        const rname = roomMap.get(Number(f.entity_id || 0));
        return rname ? `Chat/${rname}` : "Chat";
      }
      if (f.entity_type === "person") return "People";
      if (f.entity_type === "qr") return "QR";
      if (f.entity_type === "drop_box") return "Drop Box";
      return "Inbox";
    };

    const folderCounts = new Map();
    const customSet = new Set(state.customFileFolders || []);
    let chatTotal = 0;
    let inboxTotal = 0;
    const chatSubCounts = new Map();
    for (const f of items) {
      const ef = effFolderOf(f);
      folderCounts.set(ef, (folderCounts.get(ef) || 0) + 1);
      if (ef === "Inbox") inboxTotal++;
      if (ef === "Chat" || ef.startsWith("Chat/")) {
        chatTotal++;
        chatSubCounts.set(ef, (chatSubCounts.get(ef) || 0) + 1);
      } else if (ef !== "Inbox" && ef !== "People" && ef !== "QR" && ef !== "Drop Box") {
        customSet.add(ef);
      }
    }
    const customFolders = Array.from(customSet).sort((a, b) => a.localeCompare(b));
    const allFolderSuggestions = Array.from(new Set([
      "Inbox",
      ...customFolders,
      ...Array.from(chatSubCounts.keys()).sort((a, b) => a.localeCompare(b)),
      "People",
      "QR",
      "Drop Box",
    ]));

    const kindOf = (f) => {
      const m = (f.mime_type || "").toLowerCase();
      if (m.startsWith("image/")) return "image";
      if (m.startsWith("video/")) return "video";
      if (m.startsWith("audio/")) return "audio";
      return "doc";
    };
    const q = (state.fileQuery || "").trim().toLowerCase();
    const filt = state.fileFilter || "all";
    const curFolder = state.fileFolder || "__all__";
    const isCustomSelected = curFolder !== "__all__" && curFolder !== "Inbox" && curFolder !== "__chats__" && curFolder !== "People" && curFolder !== "QR" && curFolder !== "Drop Box" && !curFolder.startsWith("Chat/");
    const uploadTargetFolder = isCustomSelected ? curFolder : "";

    const shown = items.filter((f) => {
      if (filt !== "all" && kindOf(f) !== filt) return false;
      const ef = effFolderOf(f);
      if (curFolder === "__chats__") {
        if (ef !== "Chat" && !ef.startsWith("Chat/")) return false;
      } else if (curFolder !== "__all__" && ef !== curFolder) {
        return false;
      }
      if (q && !String(f.orig_name || "").toLowerCase().includes(q) && !String(f.notes || "").toLowerCase().includes(q) && !ef.toLowerCase().includes(q)) return false;
      return true;
    });

    const folderChips = [
      ["__all__", `All (${items.length})`],
      ["Inbox", `Inbox (${inboxTotal})`],
    ];
    if (chatTotal > 0 || curFolder === "__chats__" || curFolder.startsWith("Chat/")) {
      folderChips.push(["__chats__", `💬 Chats (${chatTotal})`]);
    }
    for (const sys of ["People", "QR", "Drop Box"]) {
      const cnt = folderCounts.get(sys) || 0;
      if (cnt > 0 || curFolder === sys) folderChips.push([sys, `${sys} (${cnt})`]);
    }
    for (const cf of customFolders) {
      folderChips.push([cf, `📁 ${cf} (${folderCounts.get(cf) || 0})`]);
    }

    const showChatSubs = curFolder === "__chats__" || curFolder.startsWith("Chat/");
    const chatSubList = Array.from(chatSubCounts.entries()).sort((a, b) => a[0].localeCompare(b[0]));

    el.innerHTML = `
      ${hddBarHTML(health.hdd, hasQuota ? "Workspace Storage" : "Persistent Storage")}
      <div class="toolbar">
        <input id="files-search" type="search" placeholder="Filter files by name, folder, or notes…" value="${esc(state.fileQuery || "")}" />
        <button id="files-new-folder-btn" class="btn">📁 + Folder</button>
        <button id="files-dropbox-btn" class="btn">📥 Drop Box</button>
      </div>
      <div class="pills" style="margin-bottom:6px">
        ${folderChips.map(([k, lbl]) => `<button type="button" class="pill${curFolder === k ? " active" : ""}" data-folder="${esc(k)}">${esc(lbl)}</button>`).join("")}
      </div>
      ${showChatSubs && chatSubList.length ? `
        <div class="pills" style="margin-bottom:6px;padding-left:6px">
          <button type="button" class="pill${curFolder === "__chats__" ? " active" : ""}" data-folder="__chats__">All Chats (${chatTotal})</button>
          ${chatSubList.map(([k, cnt]) => `<button type="button" class="pill${curFolder === k ? " active" : ""}" data-folder="${esc(k)}">#${esc(k.replace(/^Chat\//, ""))} (${cnt})</button>`).join("")}
        </div>` : ""}
      <div class="pills">
        ${[["all", "All types"], ["image", "Images"], ["doc", "Docs"], ["audio", "Audio"], ["video", "Video"]].map(([k, lbl]) => `<button type="button" class="pill${filt === k ? " active" : ""}" data-ff="${k}">${esc(lbl)}</button>`).join("")}
      </div>
      <div class="dropzone" id="main-dropzone">
        <strong>Drop a file or photo here</strong> — uploads to <strong>${esc(uploadTargetFolder || "Inbox")}</strong> (max ${maxMB} MB)<br />
        <span class="small muted">${streamNote} · public share links capped at 20 MB</span>
        <input type="file" id="main-file-input" class="hidden" />
      </div>
      <div class="grid">${shown.length ? shown.map((f) => fileRowHTML(f, true, { withMove: true, folderLabel: effFolderOf(f) })).join("") : `<div class="card empty">${items.length ? "No files in this folder/filter." : "No files uploaded yet."}</div>`}</div>
    `;
    bindUploadDropzone($("#main-dropzone"), $("#main-file-input"), "inbox", 0, renderFiles, uploadTargetFolder);
    $("#files-dropbox-btn").onclick = () => openDropBoxModal();
    $("#files-new-folder-btn").onclick = () => {
      openModal("New Folder", `
        <form id="new-folder-form" class="form-stack">
          <label>Folder name <span class="muted">(slash paths like Work/2026 allowed)</span>
            <input name="folder" placeholder="e.g. Receipts, Work/2026, Manuals" required autofocus />
          </label>
          <div class="row" style="justify-content:flex-end;gap:8px">
            <button type="submit" class="btn primary sm">Create &amp; Open</button>
          </div>
        </form>
      `);
      $("#new-folder-form").onsubmit = (e) => {
        e.preventDefault();
        const raw = String(new FormData(e.target).get("folder") || "").replace(/\\/g, "/").split("/").map((s) => s.trim()).filter((s) => s && s !== "." && s !== "..").join("/");
        if (!raw) { toast("Enter a valid folder name"); return; }
        state.customFileFolders = Array.from(new Set([...(state.customFileFolders || []), raw]));
        state.fileFolder = raw;
        closeModal();
        renderFiles();
      };
    };
    $("#files-search").oninput = (e) => {
      state.fileQuery = e.target.value;
      clearTimeout(state.searchTimer);
      state.searchTimer = setTimeout(renderFiles, 160);
    };
    $$("[data-folder]", el).forEach((b) => (b.onclick = () => { state.fileFolder = b.dataset.folder; renderFiles(); }));
    $$("[data-ff]", el).forEach((b) => (b.onclick = () => { state.fileFilter = b.dataset.ff; renderFiles(); }));
    $$("[data-zoom-file]", el).forEach((img) => (img.onclick = () => openFileLightbox(img.dataset.zoomFile, img.dataset.zoomName)));
    $$("[data-move-file]", el).forEach((b) => (b.onclick = () => {
      const f = fileMap.get(Number(b.dataset.moveFile));
      if (!f) return;
      const curEff = effFolderOf(f);
      openModal(`Organize File`, `
        <form id="move-file-form" class="form-stack">
          <label>File name
            <input name="orig_name" value="${esc(f.orig_name)}" required />
          </label>
          <label>Folder <span class="muted">(leave blank for default Inbox / Chat folder)</span>
            <input name="folder" list="folder-datalist" value="${esc(f.folder || "")}" placeholder="e.g. ${esc(curEff)}" />
            <datalist id="folder-datalist">
              ${allFolderSuggestions.map((fn) => `<option value="${esc(fn === "Inbox" ? "" : fn)}">${esc(fn)}</option>`).join("")}
            </datalist>
          </label>
          <div class="pills">
            <button type="button" class="pill" data-pick-folder="">Default (${esc(f.entity_type === "chat" ? "Chat room" : "Inbox")})</button>
            ${customFolders.map((fn) => `<button type="button" class="pill" data-pick-folder="${esc(fn)}">📁 ${esc(fn)}</button>`).join("")}
          </div>
          <label>Notes
            <input name="notes" value="${esc(f.notes || "")}" placeholder="Optional description…" />
          </label>
          <div class="row" style="justify-content:flex-end;gap:8px">
            <button type="submit" class="btn primary sm">Save</button>
          </div>
        </form>
      `);
      const form = $("#move-file-form");
      $$("[data-pick-folder]", form).forEach((pb) => (pb.onclick = () => { form.folder.value = pb.dataset.pickFolder; }));
      form.onsubmit = async (e) => {
        e.preventDefault();
        const fd = new FormData(e.target);
        try {
          await api(`/api/files/${f.id}`, {
            method: "PATCH",
            body: {
              folder: String(fd.get("folder") || ""),
              notes: String(fd.get("notes") || ""),
              orig_name: String(fd.get("orig_name") || ""),
            },
          });
          toast("File updated");
          closeModal();
          renderFiles();
        } catch (err) { toast(err.message); }
      };
    }));
    $$("[data-share-file]", el).forEach((b) => (b.onclick = () => {
      const f = fileMap.get(Number(b.dataset.shareFile));
      if (f) openFileShareModal(f);
    }));
    $$("[data-del-file]", el).forEach((b) => (b.onclick = async () => { if (confirm("Delete this file?")) { await api(`/api/files/${b.dataset.delFile}`, { method: "DELETE" }); renderFiles(); } }));
  }

  // SETTINGS, HEALTH, API TOKENS, BACKUPS, VCARD IMPORT
  async function renderSettings(newTokenInfo = null) {
    const el = $("#content");
    const [settings, health, habits, tokens, rc, exitVpn, audit] = await Promise.all([
      api("/api/settings"),
      api("/api/health"),
      api("/api/habits?all=1"),
      api("/api/tokens").catch(() => []),
      api("/api/backups/rclone/status").catch(() => ({ installed: false, remotes: [] })),
      api("/api/exit-vpn").catch(() => ({ installed: false })),
      api("/api/tokens/audit?limit=50").catch(() => []),
    ]);
    state.currency = settings.currency || "IDR";
    const sys = health.system || {};
    const hostRamPct = sys.mem_total_kb ? (((sys.mem_total_kb - sys.mem_avail_kb) / sys.mem_total_kb) * 100).toFixed(0) : null;
    const hasQuota = Number(health.storage_limit_bytes || 0) > 0;
    const showHost = !hasQuota || Boolean(sys.kernel || sys.mem_total_kb || (sys.services || []).length);
    const showRclone = Boolean(rc.installed || !hasQuota);
    const st = state.settingsTab || "general";

    let body = "";
    if (st === "general") {
      body = `
        <div class="grid cols-2">
          <div class="card form-stack">
            <h3>Profile &amp; Preferences</h3>
            <form id="pref-form" class="form-stack">
              <label>Display Name <input name="owner" value="${esc(settings.owner || "Me")}" /></label>
              <div class="form-row">
                <label>Default Currency <input name="currency" value="${esc(settings.currency || "IDR")}" /></label>
                <label>Monthly Budget (0 = off) <input type="number" step="any" min="0" name="monthly_budget" value="${esc(settings.monthly_budget || "0")}" /></label>
              </div>
              <button type="submit" class="btn primary sm">Save Preferences</button>
            </form>
          </div>
          <div class="card form-stack">
            <h3>Daily Habits</h3>
            <form id="habit-add-form" class="quick-row">
              <input name="icon" placeholder="🔥" style="max-width:58px" />
              <input name="name" placeholder="New habit…" required />
              <button type="submit" class="btn primary sm">Add</button>
            </form>
            <div class="grid" style="gap:6px">
              ${habits.map((h) => `
                <div class="row-between" style="padding:5px 8px;background:var(--surface-2);border-radius:8px">
                  <span>${esc(h.icon)} ${esc(h.name)} <span class="small muted">(streak ${h.streak}d)</span></span>
                  <button class="btn xs danger" data-del-habit="${h.id}">✕</button>
                </div>`).join("") || `<div class="small muted">No habits yet.</div>`}
            </div>
          </div>
        </div>
        <div class="grid cols-2">
          <div class="card form-stack">
            <h3>Ringtone &amp; Alert Sounds</h3>
            <p class="small muted" style="margin:0">Distinct custom chimes for incoming calls and urgent distress alerts (desktop &amp; web).</p>
            <div class="row" style="gap:8px;flex-wrap:wrap">
              <button type="button" class="btn sm" id="preview-call-ring">▶ Call tone</button>
              <button type="button" class="btn sm" id="preview-alert-ring">▶ Alert tone</button>
            </div>
            <label class="check-label small"><input type="checkbox" id="mute-ring-cb"${localStorage.getItem("sudut_ring_mute") === "1" ? " checked" : ""} /> Mute incoming ringtones</label>
          </div>
          <div class="card form-stack">
            <h3>Import Contacts (vCard <code>.vcf</code>)</h3>
            <p class="small muted" style="margin:0">Export contacts from Android or iPhone as a <code>.vcf</code> file and import them straight into People.</p>
            <div class="row">
              <input type="file" id="vcf-input" accept=".vcf,text/vcard" style="flex:1" />
              <button id="vcf-btn" class="btn primary sm">Import Contacts</button>
            </div>
          </div>
        </div>`;
    } else if (st === "security") {
      body = `
        <div class="card form-stack">
          <h3>Change Password</h3>
          <form id="pw-form" class="form-stack">
            <input type="password" name="current_password" placeholder="Current password" required />
            <input type="password" name="new_password" placeholder="New password (min 6 chars)" minlength="6" required />
            <button type="submit" class="btn primary sm">Update Password</button>
          </form>
          <div class="small muted">Updating your password signs out other active sessions.</div>
        </div>
        <div class="card form-stack">
          <h3>Apps &amp; Bot Tokens</h3>
          <p class="small muted" style="margin:0">Create scoped tokens for scripts, monitoring bots, or AI agents — restrict permissions and chat rooms, and review every action below.</p>
          ${newTokenInfo ? `
            <div class="token-once">
              <div class="row-between"><strong class="small">Save this token now (shown once):</strong><button class="btn xs primary" id="copy-new-tok">Copy Token</button></div>
              <code class="small mono" style="word-break:break-all">${esc(newTokenInfo.token)}</code>
              <div class="tok-meta-pills">
                ${newTokenInfo.is_bot ? `<span class="tok-pill bot">BOT</span>` : ""}
                <span class="tok-pill">${esc(newTokenInfo.scopes || "full")}</span>
                ${newTokenInfo.allowed_room_ids ? `<span class="tok-pill room">rooms: ${esc(newTokenInfo.allowed_room_ids)}</span>` : ""}
              </div>
              <code class="small mono muted" style="word-break:break-all">curl -H "Authorization: Bearer ${esc(newTokenInfo.token)}" ${esc(location.origin)}/api/health</code>
            </div>` : ""}
          <form id="tok-form" class="form-stack" style="gap:8px">
            <div class="quick-row">
              <input name="name" placeholder="Token label (e.g. monitor-bot, daily-agent)" required />
              <button type="submit" class="btn primary sm">Create Token</button>
            </div>
            <div class="tok-preset-row">
              <span class="small muted" style="align-self:center">Presets:</span>
              <button type="button" class="btn xs" data-tok-preset="full">Full access</button>
              <button type="button" class="btn xs" data-tok-preset="alert">Alert bot</button>
              <button type="button" class="btn xs" data-tok-preset="ai">AI assistant</button>
              <button type="button" class="btn xs" data-tok-preset="ro">Read-only</button>
            </div>
            <div class="tok-scope-grid">
              ${["full", "chat:read", "chat:write", "alert:send", "notes:read", "notes:write", "tasks:read", "tasks:write", "money:read", "money:write", "people:read", "people:write", "clips:read", "clips:write", "secrets:read"].map((sc) => `
                <label class="check-label small"><input type="checkbox" name="scope" value="${sc}"${sc === "full" ? " checked" : ""} /> <code>${sc}</code></label>`).join("")}
            </div>
            <div class="form-row">
              <label>Allowed room IDs <span class="muted">(optional, e.g. 2,5)</span> <input name="allowed_room_ids" placeholder="All rooms" /></label>
              <label class="check-label small" style="align-self:flex-end;padding-bottom:8px"><input type="checkbox" name="is_bot" checked /> Mark messages as <strong>BOT</strong></label>
            </div>
          </form>
          <div class="grid" style="gap:6px">
            ${tokens.length
              ? tokens.map((t) => {
                  const scList = (t.scopes || "full").split(",").map((x) => x.trim()).filter(Boolean);
                  return `
                  <div class="row-between" style="padding:7px 9px;background:var(--surface-2);border-radius:8px;align-items:flex-start">
                    <div class="small" style="min-width:0">
                      <div><strong>${esc(t.name)}</strong> <code class="mono muted">${esc(t.prefix)}…</code> ${t.last_used ? `· used ${esc(t.last_used.slice(0, 16).replace("T", " "))}` : "· never used"}</div>
                      <div class="tok-meta-pills">
                        ${t.is_bot ? `<span class="tok-pill bot">BOT</span>` : ""}
                        ${scList.map((sc) => `<span class="tok-pill">${esc(sc)}</span>`).join("")}
                        ${t.allowed_room_ids ? `<span class="tok-pill room">rooms: ${esc(t.allowed_room_ids)}</span>` : ""}
                      </div>
                    </div>
                    <button class="btn xs danger" data-del-tok="${t.id}">Revoke</button>
                  </div>`;
                }).join("")
              : `<div class="small muted">No tokens created yet.</div>`}
          </div>
          <details style="margin-top:4px">
            <summary class="small" style="cursor:pointer;font-weight:600">Recent AI &amp; Bot Activity (${audit.length})</summary>
            <div class="audit-list">
              ${audit.length
                ? audit.map((a) => `
                  <div class="audit-row">
                    <span><strong>${esc(a.token_name || "token")}</strong> · <code>${esc(a.action)}</code>${a.target_type ? ` <span class="muted">${esc(a.target_type)}${a.target_id ? `#${a.target_id}` : ""}</span>` : ""}</span>
                    <span class="muted mono">${esc((a.created_at || "").slice(0, 16).replace("T", " "))}</span>
                  </div>`).join("")
                : `<div class="small muted" style="padding:6px 0">No bot or AI actions recorded yet.</div>`}
            </div>
          </details>
        </div>`;
    } else if (st === "integrations") {
      body = `
        <div class="grid cols-2">
          <div class="card form-stack">
            <h3>Sudut-to-Sudut Peers</h3>
            <p class="small muted" style="margin:0">Pair with friends or another Sudut instance for direct encrypted chat, calls, alerts, and media up to 20 MB.</p>
            <button type="button" class="btn sm primary" id="set-peers-btn">Manage Peers</button>
          </div>
          <div class="card form-stack">
            <h3>Friend Invite QR</h3>
            <p class="small muted" style="margin:0">Let someone scan a QR or open a link to appear in People and start a private chat immediately.</p>
            <button type="button" class="btn sm" id="set-invite-btn">Manage Invite QRs</button>
          </div>
        </div>
        ${exitVpn.installed ? `
        <div class="card form-stack">
          <div class="row-between">
            <h3 style="margin:0">Exit Node VPN</h3>
            <span class="svc-pill"><span class="svc-dot up"></span>${exitVpn.mode === "wg" ? "WireGuard" : exitVpn.mode === "vless" ? "VLESS" : "Direct ISP"}</span>
          </div>
          <div class="small muted">
            Optional host <code>exit-mode</code> switcher.
            WG handshake: <strong>${exitVpn.wg_handshake_age >= 0 ? `${exitVpn.wg_handshake_age}s ago` : "—"}</strong> ·
            Xray: <strong>${exitVpn.xray_running ? "running" : "stopped"}</strong>
            ${exitVpn.exit_ip ? ` · Exit IP: <code class="mono">${esc(exitVpn.exit_ip)}</code>` : ""}
          </div>
          <div class="row" style="gap:8px;flex-wrap:wrap">
            <button type="button" class="btn sm ${exitVpn.mode === "wg" ? "primary" : ""}" data-exit-mode="wg">WireGuard</button>
            <button type="button" class="btn sm ${exitVpn.mode === "vless" ? "primary" : ""}" data-exit-mode="vless">VLESS</button>
            <button type="button" class="btn sm ${exitVpn.mode === "off" ? "primary" : ""}" data-exit-mode="off">Direct ISP</button>
            <button type="button" class="btn sm" id="exit-probe-btn">Check Exit IP</button>
          </div>
          <div class="small muted" id="exit-ip-result"></div>
        </div>` : ""}`;
    } else if (st === "about") {
      const apkHref = safeHref(health.apk_url || "");
      const apkVer = health.apk_version ? ` v${esc(health.apk_version)}` : "";
      body = `
        <div class="card form-stack">
          <div class="row" style="gap:14px;align-items:center">
            <img src="/icon-192.png" width="52" height="52" alt="Sudut" style="border-radius:14px;border:1px solid var(--border)" />
            <div>
              <h3 style="margin:0">Sudut <span class="badge">v${esc(health.version)}</span></h3>
              <div class="small muted">A quiet personal space — chat, calls, files, notes, and more.</div>
            </div>
          </div>
          <div class="fact-grid" style="margin-top:4px">
            <div class="fact-box"><div class="k">Version</div><div class="mono">v${esc(health.version)}</div></div>
            <div class="fact-box"><div class="k">Uptime</div><div>${fmtUptime(health.uptime_sec)}</div></div>
            <div class="fact-box"><div class="k">Source</div><div><a class="contact-link" href="https://github.com/finrod21/sudut/releases" target="_blank" rel="noopener noreferrer">Releases ↗</a></div></div>
          </div>
        </div>
        <div class="grid cols-2">
          <div class="card form-stack">
            <h3>Web App (PWA)</h3>
            <p class="small muted" style="margin:0">Install Sudut on your home screen or desktop for full-screen launch and quick access.</p>
            <div><button type="button" class="btn sm primary" id="about-pwa-install">${state.deferredInstallPrompt ? "Install App" : "How to Install"}</button></div>
            <div class="small muted hidden" id="about-pwa-hint"></div>
          </div>
          <div class="card form-stack">
            <h3>Android App (.apk)</h3>
            ${apkHref ? `
              <p class="small muted" style="margin:0">Direct APK download${apkVer} for Android devices. Enable <em>Install unknown apps</em> if prompted.</p>
              <div><a class="btn sm primary" href="${esc(apkHref)}" download="sudut.apk">↓ Download Android APK${apkVer}</a></div>
            ` : `
              <p class="small muted" style="margin:0">No Android APK is configured on this server yet. Use the Web App (PWA) install option alongside this card.</p>
            `}
          </div>
        </div>`;
    } else {
      body = `
        ${hddBarHTML(health.hdd, hasQuota ? "Workspace Storage" : "Persistent Storage")}
        <div class="grid cols-2">
          <div class="card form-stack">
            <h3>${hasQuota ? "Workspace Status" : "Server Health"}</h3>
            <div class="fact-grid">
              <div class="fact-box"><div class="k">Version</div><div>v${esc(health.version)}</div></div>
              ${showHost ? `
              <div class="fact-box"><div class="k">App RAM (RSS)</div><div>${(health.rss_kb / 1024).toFixed(1)} MB</div></div>
              <div class="fact-box"><div class="k">Host RAM Avail</div><div>${sys.mem_avail_kb ? `${(sys.mem_avail_kb / 1024).toFixed(0)} / ${(sys.mem_total_kb / 1024).toFixed(0)} MB${hostRamPct ? ` (${hostRamPct}% used)` : ""}` : "—"}</div></div>
              <div class="fact-box"><div class="k">CPU Temp</div><div>${sys.cpu_temp_c != null ? `${sys.cpu_temp_c.toFixed(1)} °C` : "—"}</div></div>
              <div class="fact-box"><div class="k">Load Avg</div><div class="mono">${esc(sys.load_avg || "—")}</div></div>
              <div class="fact-box"><div class="k">Sys Uptime</div><div>${fmtUptime(sys.sys_uptime_sec || health.uptime_sec)}</div></div>
              <div class="fact-box"><div class="k">Database</div><div>${fmtBytes(health.db_bytes)}</div></div>
              <div class="fact-box"><div class="k">Uploads / Backups</div><div>${fmtBytes(health.uploads_bytes)} / ${fmtBytes(health.backups_bytes)}</div></div>
              <div class="fact-box"><div class="k">Kernel / Arch</div><div class="small mono">${esc((sys.kernel || "").split("-")[0] || "—")} / ${esc(sys.arch || "—")}</div></div>` : `
              <div class="fact-box"><div class="k">Uptime</div><div>${fmtUptime(health.uptime_sec)}</div></div>
              <div class="fact-box"><div class="k">Database</div><div>${fmtBytes(health.db_bytes)}</div></div>
              <div class="fact-box"><div class="k">Uploads</div><div>${fmtBytes(health.uploads_bytes)}</div></div>
              <div class="fact-box"><div class="k">Backups</div><div>${fmtBytes(health.backups_bytes)}</div></div>`}
            </div>
            ${showHost && (sys.services || []).length ? `<div class="row" style="gap:6px;flex-wrap:wrap;margin-top:4px">${sys.services.map((s) => `<span class="svc-pill"><span class="svc-dot${s.running ? " up" : ""}"></span>${esc(s.name)}</span>`).join("")}</div>` : ""}
            ${showHost ? ((sys.storage_alerts || []).length
              ? `<div class="alert-box"><strong>⚠ Storage Alert:</strong><br/>${sys.storage_alerts.map((a) => esc(a)).join("<br/>")}</div>`
              : `<div class="ok-box">✓ Storage clean (mount rw, no recent I/O errors)</div>`) : ""}
          </div>
          <div class="card form-stack">
            <div class="row-between"><h3>Backups &amp; Export</h3><div class="row"><button id="backup-now-btn" class="btn sm primary">Backup Now</button><a class="btn sm" href="/api/export">↓ JSON Export</a></div></div>
            <div class="grid" style="gap:6px">
              ${(health.backups || []).length
                ? health.backups.map((b) => `
                    <div class="row-between" style="padding:5px 8px;background:var(--surface-2);border-radius:8px">
                      <span class="small mono">${esc(b.name)} (${fmtBytes(b.size_bytes)})</span>
                      <a class="btn xs" href="/api/backups/${encodeURIComponent(b.name)}">↓</a>
                    </div>`).join("")
                : `<div class="small muted">No backups yet.</div>`}
            </div>
            ${showRclone ? `
            <hr style="border:none;border-top:1px solid var(--border);margin:4px 0" />
            <h3 style="margin:0">Remote Backup Sync (rclone)</h3>
            <div class="small muted">${rc.installed ? (rc.remotes.length ? `Detected remotes: ${rc.remotes.map((r) => `<code>${esc(r)}</code>`).join(", ")}` : "rclone installed — configure a remote via <code>rclone config</code>.") : "rclone not found on PATH."}</div>
            <form id="rclone-form" class="form-stack">
              <input name="remote" value="${esc(rc.remote || "")}" placeholder="e.g. gdrive-crypt:sudut-backups" />
              <div class="row">
                <label class="check-label small"><input type="checkbox" name="sync_uploads" ${rc.sync_uploads ? "checked" : ""} /> Include uploads/</label>
                <label class="check-label small"><input type="checkbox" name="auto_sync" ${rc.auto_sync ? "checked" : ""} /> Auto-sync daily</label>
              </div>
              <div class="row">
                <button type="submit" class="btn sm">Save Target</button>
                <button type="button" id="rclone-sync-btn" class="btn sm primary" ${!rc.installed || !rc.remote ? "disabled" : ""}>${rc.running ? "Syncing…" : "Sync Now"}</button>
              </div>
            </form>
            ${rc.last_sync ? `<div class="small muted">Last sync: ${esc(rc.last_sync.slice(0, 19).replace("T", " "))} — ${esc(rc.last_status || "")}</div>` : ""}` : ""}
          </div>
        </div>`;
    }

    el.innerHTML = `
      <div class="subtabs">
        ${[["general", "General"], ["security", "Security & Tokens"], ["integrations", "Peers & Sharing"], ["data", "Data & Status"], ["about", "About"]].map(([k, lbl]) => `<button type="button" class="${st === k ? "active" : ""}" data-st="${k}">${esc(lbl)}</button>`).join("")}
      </div>
      ${body}
    `;

    $$("[data-st]", el).forEach((b) => (b.onclick = () => { state.settingsTab = b.dataset.st; renderSettings(); }));
    if ($("#about-pwa-install")) $("#about-pwa-install").onclick = async () => {
      if (state.deferredInstallPrompt) {
        state.deferredInstallPrompt.prompt();
        await state.deferredInstallPrompt.userChoice.catch(() => {});
        state.deferredInstallPrompt = null;
        renderSettings();
      } else {
        const hint = $("#about-pwa-hint");
        if (hint) {
          hint.textContent = "Chrome/Edge: use browser menu → Install app / Add to Home screen. iPhone Safari: Share → Add to Home Screen.";
          hint.classList.remove("hidden");
        }
      }
    };
    if ($("#set-peers-btn")) $("#set-peers-btn").onclick = () => openPeersModal();
    if ($("#preview-call-ring")) $("#preview-call-ring").onclick = () => { const a = new Audio("/ring-call.mp3"); a.volume = 0.65; a.play().catch(() => toast("Audio playback blocked by browser")); };
    if ($("#preview-alert-ring")) $("#preview-alert-ring").onclick = () => { const a = new Audio("/ring-alert.mp3"); a.volume = 0.85; a.play().catch(() => toast("Audio playback blocked by browser")); };
    if ($("#mute-ring-cb")) $("#mute-ring-cb").onchange = (e) => {
      localStorage.setItem("sudut_ring_mute", e.target.checked ? "1" : "0");
      toast(e.target.checked ? "Ringtones muted" : "Ringtones enabled");
    };
    if ($("#set-invite-btn")) $("#set-invite-btn").onclick = () => openFriendInviteModal();

    $$("[data-exit-mode]", el).forEach((b) => (b.onclick = async () => {
      const mode = b.dataset.exitMode;
      b.disabled = true;
      try {
        await api("/api/exit-vpn", { method: "POST", body: { mode } });
        toast(`Exit Node switched to ${mode.toUpperCase()}`);
        renderSettings();
      } catch (err) {
        toast(err.message);
        b.disabled = false;
      }
    }));
    if ($("#exit-probe-btn")) {
      $("#exit-probe-btn").onclick = async () => {
        const resEl = $("#exit-ip-result");
        resEl.textContent = "Checking exit IP…";
        try {
          const stProbe = await api("/api/exit-vpn?probe=1");
          resEl.textContent = stProbe.exit_ip ? `Active exit IP (${stProbe.mode}): ${stProbe.exit_ip}` : "Could not reach IP check endpoint.";
        } catch (err) {
          resEl.textContent = err.message;
        }
      };
    }

    if ($("#pref-form")) $("#pref-form").onsubmit = async (e) => {
      e.preventDefault();
      const fd = new FormData(e.target);
      const newOwner = String(fd.get("owner") || "").trim();
      await api("/api/settings", { method: "PUT", body: { owner: newOwner, currency: fd.get("currency"), monthly_budget: fd.get("monthly_budget") } });
      if (newOwner) {
        state.owner = newOwner;
        state.chatSender = newOwner;
        localStorage.setItem("portal_chat_sender", newOwner);
      }
      toast("Preferences saved");
      renderSettings();
    };
    if ($("#copy-new-tok")) $("#copy-new-tok").onclick = () => copyText(newTokenInfo.token);
    const tokForm = $("#tok-form");
    if (tokForm) {
      const scopeBoxes = $$('input[name="scope"]', tokForm);
      const applyPreset = (list) => scopeBoxes.forEach((cb) => { cb.checked = list.includes(cb.value); });
      const fullBox = scopeBoxes.find((cb) => cb.value === "full");
      scopeBoxes.forEach((cb) => (cb.onchange = () => {
        if (cb.value === "full" && cb.checked) scopeBoxes.forEach((x) => { if (x !== cb) x.checked = false; });
        else if (cb.value !== "full" && cb.checked && fullBox) fullBox.checked = false;
      }));
      $$("[data-tok-preset]", tokForm).forEach((b) => (b.onclick = () => {
        const p = b.dataset.tokPreset;
        if (p === "full") applyPreset(["full"]);
        else if (p === "alert") applyPreset(["chat:write", "alert:send"]);
        else if (p === "ai") applyPreset(["chat:read", "chat:write", "alert:send", "notes:read", "notes:write", "tasks:read", "tasks:write", "people:read", "clips:read"]);
        else if (p === "ro") applyPreset(["chat:read", "notes:read", "tasks:read", "money:read", "people:read", "clips:read"]);
      }));
      tokForm.onsubmit = async (e) => {
        e.preventDefault();
        const fd = new FormData(e.target);
        const picked = scopeBoxes.filter((cb) => cb.checked).map((cb) => cb.value);
        if (!picked.length) { toast("Pick at least one scope"); return; }
        try {
          const created = await api("/api/tokens", {
            method: "POST",
            body: {
              name: fd.get("name"),
              scopes: picked.join(","),
              allowed_room_ids: String(fd.get("allowed_room_ids") || "").trim(),
              is_bot: fd.get("is_bot") === "on",
            },
          });
          toast("Token created — copy it now!");
          renderSettings(created);
        } catch (err) { toast(err.message); }
      };
    }
    $$("[data-del-tok]", el).forEach((b) => (b.onclick = async () => { if (confirm("Revoke this token?")) { await api(`/api/tokens/${b.dataset.delTok}`, { method: "DELETE" }); renderSettings(); } }));
    if ($("#pw-form")) $("#pw-form").onsubmit = async (e) => {
      e.preventDefault();
      const fd = new FormData(e.target);
      try {
        await api("/api/auth/password", { method: "POST", body: { current_password: fd.get("current_password"), new_password: fd.get("new_password") } });
        e.target.reset();
        toast("Password updated!");
      } catch (err) { toast(err.message); }
    };
    if ($("#habit-add-form")) $("#habit-add-form").onsubmit = async (e) => {
      e.preventDefault();
      const fd = new FormData(e.target);
      await api("/api/habits", { method: "POST", body: { icon: fd.get("icon") || "●", name: fd.get("name") } });
      toast("Habit added");
      renderSettings();
    };
    $$("[data-del-habit]", el).forEach((b) => (b.onclick = async () => { if (confirm("Delete habit & history?")) { await api(`/api/habits/${b.dataset.delHabit}`, { method: "DELETE" }); renderSettings(); } }));
    if ($("#backup-now-btn")) $("#backup-now-btn").onclick = async () => { await api("/api/backups", { method: "POST" }); toast("Backup created"); renderSettings(); };
    const rcloneForm = $("#rclone-form");
    if (rcloneForm) rcloneForm.onsubmit = async (e) => {
      e.preventDefault();
      const fd = new FormData(e.target);
      try {
        await api("/api/backups/rclone/status", { method: "PUT", body: { remote: fd.get("remote"), sync_uploads: fd.get("sync_uploads") === "on", auto_sync: fd.get("auto_sync") === "on" } });
        toast("rclone target saved");
        renderSettings();
      } catch (err) { toast(err.message); }
    };
    const rcloneSyncBtn = $("#rclone-sync-btn");
    if (rcloneSyncBtn) rcloneSyncBtn.onclick = async () => {
      toast("Syncing backup via rclone…");
      try {
        const res = await api("/api/backups/rclone/sync", { method: "POST" });
        toast(`Sync done: ${res.status}`);
        renderSettings();
      } catch (err) { toast(err.message); renderSettings(); }
    };
    if ($("#vcf-btn")) $("#vcf-btn").onclick = async () => {
      const f = $("#vcf-input").files[0];
      if (!f) { toast("Pick a .vcf file first"); return; }
      const fd = new FormData();
      fd.append("file", f);
      try {
        const res = await api("/api/people/import-vcard", { method: "POST", formData: fd });
        toast(`Imported ${res.imported} of ${res.parsed} contacts`);
      } catch (err) {
        toast(err.message || "Import failed");
      }
    };
  }

  // GLOBAL SEARCH
  async function renderSearch(q) {
    if (!q.trim()) { switchTab(state.tab); return; }
    $("#page-title").textContent = "Search";
    const el = $("#content");
    const data = await api(`/api/search?q=${encodeURIComponent(q)}`);
    const clipMap = new Map((data.clips || []).map((c) => [c.id, c]));
    const taskMap = new Map((data.tasks || []).map((t) => [t.id, t]));
    const hasAny = data.clips.length || data.notes.length || data.people.length || data.tasks.length || data.interactions.length || data.gifts.length || (data.money || []).length || (data.qr_codes || []).length || (data.bookmarks || []).length || (data.files || []).length;
    el.innerHTML = `
      <div class="small muted">Results for “${esc(q)}”</div>
      ${(data.bookmarks || []).length ? `<h3>Bookmarks</h3><div class="grid">${data.bookmarks.map((b) => `<div class="card"><a href="${esc(safeHref(b.url))}" target="_blank" rel="noopener noreferrer" style="color:var(--accent)"><strong>${esc(b.title)} ↗</strong></a><div class="small muted mono">${esc(b.url)}</div></div>`).join("")}</div>` : ""}
      ${(data.files || []).length ? `<h3>Files</h3><div class="grid">${data.files.map((f) => fileRowHTML(f, false)).join("")}</div>` : ""}
      ${(data.qr_codes || []).length ? `<h3>QR Codes</h3><div class="grid cols-2">${data.qr_codes.map(qrCardHTML).join("")}</div>` : ""}
      ${data.people.length ? `<h3>People</h3><div class="grid cols-2">${data.people.map((p) => `<div class="card person-card" data-jump-person="${p.id}">${avatarHTML(p)}<div><strong>${esc(p.name)}</strong><div class="small muted">${esc(p.relation)}${p.company ? ` · ${esc(p.company)}` : ""}</div></div></div>`).join("")}</div>` : ""}
      ${data.interactions.length ? `<h3>Interactions</h3><div class="grid">${data.interactions.map((it) => `<div class="card" style="cursor:pointer" data-jump-person="${it.person_id}"><strong>${esc(it.person_name)}</strong> <span class="badge">${esc(it.kind)}</span> <span class="small muted">${esc(it.happened_on)}</span><div>${esc(it.summary)}</div></div>`).join("")}</div>` : ""}
      ${data.gifts.length ? `<h3>Gifts</h3><div class="grid cols-2">${data.gifts.map((g) => `<div class="card" style="cursor:pointer" data-jump-person="${g.person_id}"><strong>${esc(g.name)}</strong> <span class="badge ${esc(g.status)}">${esc(g.status)}</span><div class="small muted">For ${esc(g.person_name)}</div></div>`).join("")}</div>` : ""}
      ${(data.money || []).length ? `<h3>Money</h3><div class="grid">${data.money.map((tx) => `<div class="card row-between" style="cursor:pointer" data-jump-month="${esc((tx.tx_date || "").slice(0, 7))}"><div><span class="badge ${tx.kind === "income" ? "ok" : "high"}">${esc(tx.kind)}</span> <strong>${esc(tx.category)}</strong> <span class="small muted">· ${esc(tx.tx_date)} · ${esc(tx.note)}</span></div><strong style="color:${tx.kind === "income" ? "var(--ok)" : "var(--danger)"}">${tx.kind === "income" ? "+" : "-"}${esc(fmtMoney(tx.amount, tx.currency))}</strong></div>`).join("")}</div>` : ""}
      ${data.clips.length ? `<h3>Clips</h3><div class="grid cols-2">${data.clips.map(clipCardHTML).join("")}</div>` : ""}
      ${data.notes.length ? `<h3>Journal</h3><div class="grid">${data.notes.map((n) => `<div class="card" style="cursor:pointer" data-jump-notes="${esc(n.title || "")}"><strong>${esc(n.note_date)} · ${n.mood ? esc(MOODS[n.mood] || "") + " " : ""}${esc(n.title || "Entry")}</strong><div class="md-body">${renderMD(n.body)}</div></div>`).join("")}</div>` : ""}
      ${data.tasks.length ? `<h3>Tasks</h3><div class="grid">${data.tasks.map(taskRowHTML).join("")}</div>` : ""}
      ${!hasAny ? `<div class="card empty">Nothing found.</div>` : ""}
    `;
    bindClipActions(el, clipMap, () => renderSearch(q));
    bindTaskActions(el, taskMap, () => renderSearch(q));
    bindQRActions(el, new Map((data.qr_codes || []).map((x) => [x.id, x])), () => renderSearch(q));
    $$("[data-zoom-file]", el).forEach((img) => (img.onclick = () => openFileLightbox(img.dataset.zoomFile, img.dataset.zoomName)));
    $$("[data-jump-month]", el).forEach((row) => (row.onclick = () => { if (row.dataset.jumpMonth) state.moneyMonth = row.dataset.jumpMonth; state.moneyView = "tx"; $("#global-search").value = ""; switchTab("money"); }));
    $$("[data-jump-notes]", el).forEach((row) => (row.onclick = () => { $("#global-search").value = ""; switchTab("notes"); }));
    $$("[data-jump-person]", el).forEach((card) => (card.onclick = () => { state.personTab = "timeline"; switchTab("person-detail", { personId: Number(card.dataset.jumpPerson) }); }));
  }

  // INIT & SHORTCUTS
  async function openRoomWebhookModal(room) {
    let cur = { webhook_url: "", webhook_mention: "", has_secret: false };
    try { cur = await api(`/api/chat/rooms/${room.id}/webhook`); } catch { /* ignore */ }
    openModal(
      `Webhook · #${room.name}`,
      `<form id="wh-form" class="form-stack">
        <div class="small muted">Sends an HMAC-signed <code>POST</code> (header <code>X-Sudut-Signature-256</code>) whenever a <strong>non-bot</strong> message lands in this room — zero polling, loop-safe.</div>
        <label>Webhook URL <input type="url" name="webhook_url" value="${esc(cur.webhook_url || "")}" placeholder="https://your-agent.example/hook (blank disables)" /></label>
        <label>Only trigger on mention (optional) <input type="text" name="webhook_mention" value="${esc(cur.webhook_mention || "")}" placeholder="e.g. @ai (leave blank for every human message)" maxlength="48" /></label>
        <div class="small muted">${cur.has_secret ? "Signing secret is configured. Leave blank to keep it, or clear URL to disable." : "A fresh HMAC signing secret will be generated automatically when you save."}</div>
        <div id="wh-secret-box" class="hidden vault-hint" style="justify-content:space-between;flex-wrap:wrap"></div>
        <div class="modal-actions">
          ${cur.webhook_url ? `<button type="button" id="wh-disable" class="btn danger">Disable</button>` : ""}
          <button type="submit" class="btn primary">Save</button>
        </div>
      </form>`,
      (root) => {
        $("#wh-form", root).onsubmit = async (e) => {
          e.preventDefault();
          const fd = new FormData(e.target);
          try {
            const res = await api(`/api/chat/rooms/${room.id}/webhook`, {
              method: "PUT",
              body: { webhook_url: fd.get("webhook_url"), webhook_mention: fd.get("webhook_mention") },
            });
            if (res.webhook_secret) {
              const box = $("#wh-secret-box", root);
              box.classList.remove("hidden");
              box.innerHTML = `<span>Secret (shown once): <code>${esc(res.webhook_secret)}</code></span><button type="button" class="btn xs" id="wh-copy-sec">Copy</button>`;
              $("#wh-copy-sec", root).onclick = () => copyText(res.webhook_secret);
              toast("Webhook saved — copy signing secret now");
            } else {
              closeModal();
              toast(res.webhook_url ? "Webhook updated" : "Webhook disabled");
            }
          } catch (err) { toast(err.message); }
        };
        const dis = $("#wh-disable", root);
        if (dis) dis.onclick = async () => {
          await api(`/api/chat/rooms/${room.id}/webhook`, { method: "PUT", body: { webhook_url: "", webhook_mention: "" } });
          closeModal();
          toast("Webhook disabled");
        };
      }
    );
  }

  async function init() {
    document.addEventListener("click", (ev) => {
      const a = ev.target.closest?.("[data-wikilink-target]");
      if (!a) return;
      ev.preventDefault();
      const kind = a.dataset.wikilinkType || "note";
      const target = a.dataset.wikilinkTarget || "";
      if (kind === "person") {
        switchTab("people");
        setTimeout(() => { const s = $("#people-search"); if (s) { s.value = target; s.dispatchEvent(new Event("input")); } }, 220);
      } else if (kind === "task") {
        switchTab("tasks");
        toast(`Task #${target}`);
      } else if (kind === "clip") {
        state.clipKind = "secret";
        switchTab("clips");
        setTimeout(() => { const s = $("#clip-search"); if (s) { s.value = target; s.dispatchEvent(new Event("input")); } }, 220);
      } else {
        state.noteAuthor = "all";
        switchTab("notes");
        setTimeout(() => { const s = $("#note-search"); if (s) { s.value = target; s.dispatchEvent(new Event("input")); } }, 220);
      }
    });
    if (localStorage.getItem("portal_theme") === "light") document.body.classList.add("light");
    if ("serviceWorker" in navigator) navigator.serviceWorker.register("/sw.js").catch(() => {});
    window.addEventListener("beforeinstallprompt", (ev) => {
      ev.preventDefault();
      state.deferredInstallPrompt = ev;
    });
    window.addEventListener("appinstalled", () => {
      state.deferredInstallPrompt = null;
    });

    $$("[data-tab]").forEach((b) => (b.onclick = () => { $("#global-search").value = ""; switchTab(b.dataset.tab); }));

    if ($("#login-pw-toggle")) {
      $("#login-pw-toggle").onclick = () => {
        const inp = $("#login-password");
        if (!inp) return;
        const show = inp.type === "password";
        inp.type = show ? "text" : "password";
        $("#login-pw-toggle").setAttribute("aria-label", show ? "Hide password" : "Show password");
        inp.focus();
      };
    }

    $("#login-form").onsubmit = async (e) => {
      e.preventDefault();
      $("#login-error").classList.add("hidden");
      try {
        await api("/api/auth/login", { method: "POST", body: { password: $("#login-password").value } });
        $("#login-password").value = "";
        showApp();
      } catch (err) {
        $("#login-error").textContent = err.message;
        $("#login-error").classList.remove("hidden");
      }
    };

    const doLogout = async () => { await api("/api/auth/logout", { method: "POST" }).catch(() => {}); showLogin(); };
    const toggleTheme = () => {
      document.body.classList.toggle("light");
      localStorage.setItem("portal_theme", document.body.classList.contains("light") ? "light" : "dark");
    };
    const closeMoreSheet = () => $("#more-sheet-backdrop")?.classList.add("hidden");
    const openMoreSheet = () => {
      $("#more-sheet-backdrop")?.classList.remove("hidden");
      try { if (!(history.state && history.state.sudutOverlay)) history.pushState({ ...(history.state || {}), sudutOverlay: true }, ""); } catch {}
    };

    $("#logout-btn").onclick = doLogout;
    $("#mobile-logout-btn").onclick = doLogout;
    $("#mobile-settings-btn").onclick = () => switchTab("settings");
    $("#theme-btn").onclick = toggleTheme;
    if ($("#mobile-more-btn")) $("#mobile-more-btn").onclick = openMoreSheet;
    if ($("#more-sheet-close")) $("#more-sheet-close").onclick = closeMoreSheet;
    if ($("#more-sheet-backdrop")) $("#more-sheet-backdrop").onclick = (e) => { if (e.target.id === "more-sheet-backdrop") closeMoreSheet(); };
    $$("[data-sheet-tab]").forEach((b) => (b.onclick = () => { closeMoreSheet(); $("#global-search").value = ""; switchTab(b.dataset.sheetTab); }));
    if ($("#more-theme-btn")) $("#more-theme-btn").onclick = () => { toggleTheme(); closeMoreSheet(); };
    if ($("#more-logout-btn")) $("#more-logout-btn").onclick = () => { closeMoreSheet(); doLogout(); };

    $("#modal-close").onclick = closeModal;
    $("#modal-backdrop").onclick = (e) => { if (e.target.id === "modal-backdrop") closeModal(); };
    document.addEventListener("keydown", (e) => {
      if (e.key === "Escape") { closeModal(); closeMoreSheet(); state.gPrefix = false; return; }
      if (["INPUT", "TEXTAREA", "SELECT"].includes(document.activeElement?.tagName)) return;
      if (e.key === "/") { e.preventDefault(); $("#global-search").focus(); return; }
      if (e.key === "g") { state.gPrefix = true; setTimeout(() => (state.gPrefix = false), 1200); return; }
      if (state.gPrefix) {
        state.gPrefix = false;
        const map = { h: "home", r: "chat", a: "calendar", l: "limits", p: "people", n: "notes", c: "clips", b: "bookmarks", q: "qr", t: "tasks", m: "money", d: "debts", f: "files", s: "settings" };
        if (map[e.key]) switchTab(map[e.key]);
      }
    });

    $("#global-search").oninput = (e) => {
      clearTimeout(state.searchTimer);
      state.searchTimer = setTimeout(() => renderSearch(e.target.value), 180);
    };

    setInterval(tickCountdowns, 1000);

    const qpRoute = parseRouteFromURL();
    state.tab = qpRoute.tab;
    if (qpRoute.roomId) state.chatRoomId = qpRoute.roomId;
    if (qpRoute.personId) state.activePersonId = qpRoute.personId;

    window.addEventListener("popstate", () => {
      const modalBd = $("#modal-backdrop");
      const sheetBd = $("#more-sheet-backdrop");
      if (modalBd && !modalBd.classList.contains("hidden")) {
        modalBd.classList.add("hidden");
        return;
      }
      if (sheetBd && !sheetBd.classList.contains("hidden")) {
        sheetBd.classList.add("hidden");
        return;
      }
      const next = parseRouteFromURL();
      if (next.roomId) state.chatRoomId = next.roomId;
      switchTab(next.tab, { personId: next.personId, roomId: next.roomId, fromPop: true });
    });

    const me = await api("/api/auth/me").catch(() => ({ authenticated: false }));
    if (me.version) {
      const lv = $("#login-version");
      if (lv) lv.textContent = `v${me.version}`;
      const sv = $("#sidebar-ver");
      if (sv) sv.textContent = `v${me.version}`;
    }
    if (me.authenticated) showApp();
    else showLogin();
  }

  init();
})();
