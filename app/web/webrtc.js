// Shared WebRTC 1:1 P2P Voice & Video Call Helper (served at /r/webrtc.js)
window.PortalCall = (() => {
  function injectStyles() {
    if (document.getElementById("pcall-style")) return;
    const s = document.createElement("style");
    s.id = "pcall-style";
    s.textContent = `
      .pcall-ring { position:fixed; top:calc(14px + env(safe-area-inset-top,0px)); left:50%; transform:translateX(-50%); z-index:120; background:#101726; border:1px solid #34d399; color:#edf2f7; padding:12px 16px; border-radius:14px; box-shadow:0 16px 40px rgba(0,0,0,.6); display:flex; align-items:center; gap:12px; width:min(92vw,390px); backdrop-filter:blur(12px); -webkit-backdrop-filter:blur(12px); }
      .pcall-ring .pc-meta { flex:1; min-width:0; }
      .pcall-ring .pc-name { font-weight:650; font-size:14px; }
      .pcall-ring .pc-sub { font-size:12px; color:#94a3b8; }
      .pcall-btn { border:1px solid rgba(148,163,184,.24); background:#162033; color:#edf2f7; border-radius:999px; padding:7px 12px; cursor:pointer; font-size:13px; font-weight:600; }
      .pcall-btn.ok { background:#34d399; border-color:#34d399; color:#032217; }
      .pcall-btn.bad { background:#f87171; border-color:#f87171; color:#fff; }
      .pcall-overlay { position:fixed; right:14px; bottom:calc(68px + env(safe-area-inset-bottom,0px)); z-index:115; width:min(92vw,320px); background:#080b12; border:1px solid rgba(148,163,184,.22); border-radius:16px; overflow:hidden; box-shadow:0 18px 46px rgba(0,0,0,.65); display:flex; flex-direction:column; color:#edf2f7; font-family:inherit; }
      .pcall-overlay.video { width:min(94vw,420px); }
      .pcall-stage { position:relative; background:#000; min-height:110px; display:flex; align-items:center; justify-content:center; }
      .pcall-overlay.video .pcall-stage { min-height:240px; }
      .pcall-remote { width:100%; max-height:60vh; object-fit:cover; display:block; }
      .pcall-local { position:absolute; right:8px; bottom:8px; width:88px; height:118px; object-fit:cover; border-radius:10px; border:1px solid rgba(255,255,255,.35); background:#111; }
      .pcall-audio-face { padding:22px 14px; text-align:center; display:flex; flex-direction:column; gap:4px; }
      .pcall-bar { display:flex; align-items:center; justify-content:space-between; gap:8px; padding:10px 12px; background:#101726; border-top:1px solid rgba(148,163,184,.18); }
      .pcall-controls { display:flex; gap:6px; }
      .pcall-time { font-size:12px; color:#94a3b8; font-variant-numeric:tabular-nums; }
      .hidden { display:none !important; }
    `;
    document.head.appendChild(s);
  }

  function create(opts) {
    // opts: { getActor, sendSignal, getICE, onToast }
    injectStyles();
    const toast = (m) => (opts.onToast ? opts.onToast(m) : console.log("[call]", m));
    let pc = null;
    let localStream = null;
    let callId = null;
    let isVideo = false;
    let peerName = "";
    let muted = false;
    let camOff = false;
    let facing = "user";
    let timer = null;
    let ringTimeout = null;
    let disconnectTimer = null;
    let startAt = 0;
    let ringEl = null;
    let alertEl = null;
    let uiEl = null;
    let pendingOffer = null;
    let pendingICE = [];
    let ringBeep = null;
    let ringAudio = null;
    let beepMode = "";
    let alertTitleTimer = null;
    let alertAgeTimer = null;
    let alertOrigTitle = "";
    let alertWakeLock = null;

    const myName = () => String(opts.getActor() || "Me").trim();
    const fmtDur = (sec) => `${String(Math.floor(sec / 60)).padStart(2, "0")}:${String(sec % 60).padStart(2, "0")}`;

    function startAlertExtras(subEl, alertTitle) {
      stopAlertExtras();
      alertOrigTitle = document.title;
      let flash = false;
      alertTitleTimer = setInterval(() => {
        flash = !flash;
        document.title = flash ? "🚨 URGENT ALERT — Sudut" : alertOrigTitle;
      }, 850);
      const startedAt = Date.now();
      const paintAge = () => {
        if (!subEl) return;
        const sec = Math.floor((Date.now() - startedAt) / 1000);
        subEl.textContent = sec >= 2 ? `${alertTitle} · ringing ${fmtDur(sec)}` : alertTitle;
      };
      paintAge();
      alertAgeTimer = setInterval(paintAge, 1000);
      if (navigator.wakeLock?.request) {
        navigator.wakeLock.request("screen").then((wl) => { alertWakeLock = wl; }).catch(() => {});
      }
    }
    function stopAlertExtras() {
      if (alertTitleTimer) { clearInterval(alertTitleTimer); alertTitleTimer = null; }
      if (alertAgeTimer) { clearInterval(alertAgeTimer); alertAgeTimer = null; }
      if (alertOrigTitle) { document.title = alertOrigTitle; alertOrigTitle = ""; }
      if (alertWakeLock) { try { alertWakeLock.release(); } catch {} alertWakeLock = null; }
    }

    function startBeep(mode = "call") {
      if (beepMode === "alert" && mode === "call") return; // never downgrade active urgent alert
      stopBeep();
      beepMode = mode;
      const isAndroid = /Android/i.test(navigator.userAgent || "");
      const mutedRing = (() => {
        try { return localStorage.getItem("sudut_ring_mute") === "1"; } catch { return false; }
      })();
      if (!isAndroid && !mutedRing) {
        try {
          const src = mode === "alert" ? "/ring-alert.mp3" : "/ring-call.mp3";
          ringAudio = new Audio(src);
          ringAudio.loop = true;
          ringAudio.volume = mode === "alert" ? 1.0 : 0.65;
          ringAudio.play().catch(() => {});
        } catch {}
      }
      // Keep Android vibration-only to avoid Android 12 AAudio/AudioTrack crashes during WebRTC calls
      const pulse = () => {
        try {
          if (navigator.vibrate) navigator.vibrate(mode === "alert" ? [320, 120, 320, 120, 480] : [220, 120, 220]);
        } catch {}
      };
      pulse();
      ringBeep = setInterval(pulse, mode === "alert" ? 1600 : 2600);
    }
    function stopBeep() {
      beepMode = "";
      stopAlertExtras();
      if (ringAudio) {
        try { ringAudio.pause(); ringAudio.currentTime = 0; } catch {}
        ringAudio = null;
      }
      clearInterval(ringBeep); ringBeep = null;
      try {
        if (navigator.vibrate) navigator.vibrate(0);
      } catch {}
    }

    function send(payload) {
      return opts.sendSignal(Object.assign({ call_id: callId }, payload)).catch(() => {});
    }

    function cleanup(sendHangup = false) {
      if (!alertEl) stopBeep();
      if (sendHangup && callId) send({ kind: "hangup" });
      clearInterval(timer); timer = null;
      clearTimeout(ringTimeout); ringTimeout = null;
      clearTimeout(disconnectTimer); disconnectTimer = null;
      startAt = 0;
      if (ringEl) { ringEl.remove(); ringEl = null; }
      if (uiEl) { uiEl.remove(); uiEl = null; }
      if (pc) { try { pc.close(); } catch {} pc = null; }
      if (localStream) { localStream.getTracks().forEach((t) => t.stop()); localStream = null; }
      callId = null; pendingOffer = null; pendingICE = []; muted = false; camOff = false;
    }

    function renderActive(statusText) {
      if (uiEl) uiEl.remove();
      uiEl = document.createElement("div");
      uiEl.className = "pcall-overlay" + (isVideo ? " video" : "");
      uiEl.innerHTML = `
        <div class="pcall-stage">
          <video class="pcall-remote${isVideo ? "" : " hidden"}" autoplay playsinline></video>
          <audio class="pcall-audio" autoplay></audio>
          ${isVideo ? `<video class="pcall-local" autoplay playsinline muted></video>` : `<div class="pcall-audio-face"><div style="font-size:28px">📞</div><div style="font-weight:600">${peerName || "Call"}</div><div class="pcall-time" id="pcall-status">${statusText}</div></div>`}
        </div>
        <div class="pcall-bar">
          <span class="pcall-time" id="pcall-dur">${statusText}</span>
          <div class="pcall-controls">
            <button type="button" class="pcall-btn" id="pcall-mute">Mic</button>
            ${isVideo ? `<button type="button" class="pcall-btn" id="pcall-cam">Cam</button><button type="button" class="pcall-btn" id="pcall-flip">Flip</button>` : ""}
            <button type="button" class="pcall-btn bad" id="pcall-end">End</button>
          </div>
        </div>
      `;
      document.body.appendChild(uiEl);
      uiEl.querySelector("#pcall-end").onclick = () => cleanup(true);
      uiEl.querySelector("#pcall-mute").onclick = (e) => {
        muted = !muted;
        localStream?.getAudioTracks().forEach((t) => (t.enabled = !muted));
        e.target.textContent = muted ? "Muted" : "Mic";
      };
      const camBtn = uiEl.querySelector("#pcall-cam");
      if (camBtn) camBtn.onclick = (e) => {
        camOff = !camOff;
        localStream?.getVideoTracks().forEach((t) => (t.enabled = !camOff));
        e.target.textContent = camOff ? "Cam Off" : "Cam";
      };
      const flipBtn = uiEl.querySelector("#pcall-flip");
      if (flipBtn) flipBtn.onclick = async () => {
        const nextFacing = facing === "user" ? "environment" : "user";
        try {
          const vs = await navigator.mediaDevices.getUserMedia({ video: { facingMode: { exact: nextFacing } } });
          const newTrack = vs.getVideoTracks()[0];
          if (!newTrack) return;
          const sender = pc?.getSenders().find((s) => s.track && s.track.kind === "video");
          if (sender) await sender.replaceTrack(newTrack);
          localStream?.getVideoTracks().forEach((t) => { t.stop(); localStream.removeTrack(t); });
          localStream?.addTrack(newTrack);
          facing = nextFacing;
          const lv = uiEl?.querySelector(".pcall-local");
          if (lv) lv.srcObject = localStream;
          toast(nextFacing === "environment" ? "Rear camera" : "Front camera");
        } catch {
          toast("Other camera unavailable");
        }
      };
      if (isVideo && localStream) uiEl.querySelector(".pcall-local").srcObject = localStream;
    }

    function markConnected() {
      stopBeep();
      clearTimeout(ringTimeout); ringTimeout = null;
      clearTimeout(disconnectTimer); disconnectTimer = null;
      if (timer) return;
      startAt = Date.now();
      const tick = () => {
        const txt = fmtDur(Math.floor((Date.now() - startAt) / 1000));
        const d = uiEl?.querySelector("#pcall-dur");
        const st = uiEl?.querySelector("#pcall-status");
        if (d) d.textContent = txt;
        if (st) st.textContent = "Connected";
      };
      tick();
      timer = setInterval(tick, 1000);
    }

    async function acquireMedia() {
      if (!isVideo) {
        return navigator.mediaDevices.getUserMedia({ audio: true, video: false });
      }
      // Try preferred camera first, then fall back to rear camera, then audio-only
      const attempts = [
        { mode: facing, opts: { audio: true, video: { facingMode: { ideal: facing } } }, note: "" },
        { mode: "environment", opts: { audio: true, video: { facingMode: { exact: "environment" } } }, note: "Front camera unavailable — switched to rear camera." },
        { mode: "any", opts: { audio: true, video: true }, note: "" },
        { mode: "audio", opts: { audio: true, video: false }, note: "No camera available — continuing with voice only." },
      ];
      let lastErr;
      for (const a of attempts) {
        try {
          const st = await navigator.mediaDevices.getUserMedia(a.opts);
          if (a.mode === "environment" || a.mode === "user") facing = a.mode;
          if (a.note) toast(a.note);
          return st;
        } catch (err) {
          lastErr = err;
        }
      }
      throw lastErr || new Error("Microphone/camera unavailable");
    }

    async function ensurePC() {
      const iceCfg = await opts.getICE().catch(() => ({ iceServers: [{ urls: "stun:stun.cloudflare.com:3478" }], turn: false }));
      const hasTurn = iceCfg?.turn === true;
      pc = new RTCPeerConnection({ iceServers: iceCfg.iceServers || [{ urls: "stun:stun.cloudflare.com:3478" }] });
      localStream = await acquireMedia();
      localStream.getTracks().forEach((t) => pc.addTrack(t, localStream));
      const lv = uiEl?.querySelector(".pcall-local");
      if (lv) lv.srcObject = localStream;
      pc.onicecandidate = (e) => { if (e.candidate) send({ kind: "ice", candidate: e.candidate }); };
      pc.ontrack = (e) => {
        const stream = e.streams[0];
        if (isVideo) {
          const rv = uiEl?.querySelector(".pcall-remote");
          if (rv) rv.srcObject = stream;
        } else {
          const ra = uiEl?.querySelector(".pcall-audio");
          if (ra) ra.srcObject = stream;
        }
        markConnected();
      };
      pc.onconnectionstatechange = () => {
        if (!pc) return;
        if (pc.connectionState === "connected") {
          clearTimeout(disconnectTimer); disconnectTimer = null;
          markConnected();
        } else if (pc.connectionState === "failed") {
          clearTimeout(disconnectTimer); disconnectTimer = null;
          toast(hasTurn
            ? "Call connection failed — check network/TURN reachability."
            : "Call failed — no TURN relay configured (required behind CGNAT/mobile NAT).");
          cleanup(true);
        } else if (pc.connectionState === "disconnected") {
          if (!disconnectTimer) {
            toast("Connection unstable — reconnecting…");
            disconnectTimer = setTimeout(() => {
              disconnectTimer = null;
              if (pc && pc.connectionState === "disconnected") {
                toast("Call disconnected");
                cleanup(false);
              }
            }, 6000);
          }
        } else if (pc.connectionState === "closed") {
          clearTimeout(disconnectTimer); disconnectTimer = null;
          cleanup(false);
        }
      };
    }

    async function startCall(video) {
      if (callId) { toast("Already in a call"); return; }
      if (!navigator.mediaDevices?.getUserMedia || !window.RTCPeerConnection) {
        toast("Calls require HTTPS and a modern browser.");
        return;
      }
      const iceCheck = await opts.getICE().catch(() => ({ turn: false }));
      if (!iceCheck || iceCheck.turn !== true) {
        toast("No TURN relay configured — calls only work on direct/open networks and may fail behind CGNAT.");
      }
      callId = "c_" + Date.now().toString(36) + Math.random().toString(36).slice(2, 6);
      isVideo = !!video;
      peerName = "Calling…";
      renderActive("Ringing…");
      await send({ kind: "ring", video: isVideo });
      clearTimeout(ringTimeout);
      ringTimeout = setTimeout(() => {
        if (callId && !startAt) {
          toast("No answer");
          cleanup(true);
        }
      }, 35000);
    }

    async function handleSignal(ev) {
      const sig = ev.signal;
      if (!sig || !sig.call_id) return;
      if ((ev.actor || "").toLowerCase() === myName().toLowerCase()) return;

      if (sig.kind === "ring" && sig.alert) {
        const alertTitle = sig.title || "Urgent alert";
        const alertSender = ev.actor || "Agent";
        startBeep("alert");
        if (alertEl) alertEl.remove();
        alertEl = document.createElement("div");
        alertEl.className = "pcall-ring";
        alertEl.style.borderColor = "#f87171";
        if (ringEl) alertEl.style.top = "calc(96px + env(safe-area-inset-top,0px))";
        alertEl.innerHTML = `
          <div class="pc-meta">
            <div class="pc-name" id="palert-name"></div>
            <div class="pc-sub" id="palert-sub"></div>
          </div>
          <button type="button" class="pcall-btn ok" id="palert-ack">Ack</button>
          <button type="button" class="pcall-btn bad" id="palert-dis">Dismiss</button>
        `;
        alertEl.querySelector("#palert-name").textContent = "🚨 " + alertSender;
        const alertSubEl = alertEl.querySelector("#palert-sub");
        alertSubEl.textContent = alertTitle;
        document.body.appendChild(alertEl);
        startAlertExtras(alertSubEl, alertTitle);
        const closeAlert = () => {
          alertEl?.remove();
          alertEl = null;
          if (!ringEl) stopBeep();
          else startBeep("call");
        };
        alertEl.querySelector("#palert-dis").onclick = closeAlert;
        alertEl.querySelector("#palert-ack").onclick = async () => {
          closeAlert();
          try {
            if (typeof opts.sendAck === "function") {
              await opts.sendAck(ev.room_id, sig.msg_id, alertSender);
            } else if (ev.room_id) {
              const r = await fetch("/api/chat/messages", {
                method: "POST",
                headers: { "Content-Type": "application/json" },
                credentials: "same-origin",
                body: JSON.stringify({
                  room_id: ev.room_id,
                  sender: myName(),
                  body: `✓ Acknowledged (${alertSender})`,
                  reply_to_id: sig.msg_id || null,
                }),
              });
              if (!r.ok) throw new Error(`HTTP ${r.status}`);
            }
            toast("Alert acknowledged");
          } catch {
            toast("Could not send acknowledgement");
          }
        };
        return;
      }

      if (sig.kind === "ring") {
        if (callId) { send({ kind: "decline", call_id: sig.call_id }); return; }
        callId = sig.call_id;
        isVideo = !!sig.video;
        peerName = ev.actor || "Friend";
        startBeep("call");
        if (ringEl) ringEl.remove();
        ringEl = document.createElement("div");
        ringEl.className = "pcall-ring";
        ringEl.innerHTML = `
          <div class="pc-meta">
            <div class="pc-name">${isVideo ? "📹" : "📞"} ${peerName}</div>
            <div class="pc-sub">Incoming ${isVideo ? "video" : "voice"} call…</div>
          </div>
          <button type="button" class="pcall-btn ok" id="pcall-acc">Accept</button>
          <button type="button" class="pcall-btn bad" id="pcall-dec">Decline</button>
        `;
        document.body.appendChild(ringEl);
        ringEl.querySelector("#pcall-dec").onclick = () => cleanup(true);
        ringEl.querySelector("#pcall-acc").onclick = async () => {
          stopBeep();
          ringEl?.remove(); ringEl = null;
          renderActive("Connecting…");
          try {
            await ensurePC();
            await send({ kind: "accept", video: isVideo });
            if (pendingOffer) {
              await pc.setRemoteDescription(new RTCSessionDescription(pendingOffer));
              const ans = await pc.createAnswer();
              await pc.setLocalDescription(ans);
              await send({ kind: "answer", sdp: pc.localDescription });
              for (const c of pendingICE) await pc.addIceCandidate(new RTCIceCandidate(c)).catch(() => {});
              pendingICE = [];
              pendingOffer = null;
            }
          } catch (err) {
            toast(`Mic/camera error: ${err?.name || err?.message || "unavailable"}`);
            cleanup(true);
          }
        };
        return;
      }

      if (sig.call_id !== callId) return;

      if (sig.kind === "decline") {
        toast(`${ev.actor || "Peer"} declined the call`);
        cleanup(false);
      } else if (sig.kind === "hangup") {
        toast("Call ended");
        cleanup(false);
      } else if (sig.kind === "accept") {
        peerName = ev.actor || peerName;
        const st = uiEl?.querySelector("#pcall-dur");
        if (st) st.textContent = "Connecting…";
        try {
          await ensurePC();
          const offer = await pc.createOffer();
          await pc.setLocalDescription(offer);
          await send({ kind: "offer", sdp: pc.localDescription });
        } catch (err) {
          toast(`Mic/camera error: ${err?.name || err?.message || "unavailable"}`);
          cleanup(true);
        }
      } else if (sig.kind === "offer") {
        if (!pc) { pendingOffer = sig.sdp; return; }
        await pc.setRemoteDescription(new RTCSessionDescription(sig.sdp));
        const ans = await pc.createAnswer();
        await pc.setLocalDescription(ans);
        await send({ kind: "answer", sdp: pc.localDescription });
        for (const c of pendingICE) await pc.addIceCandidate(new RTCIceCandidate(c)).catch(() => {});
        pendingICE = [];
      } else if (sig.kind === "answer") {
        if (pc) {
          await pc.setRemoteDescription(new RTCSessionDescription(sig.sdp));
          for (const c of pendingICE) await pc.addIceCandidate(new RTCIceCandidate(c)).catch(() => {});
          pendingICE = [];
        }
      } else if (sig.kind === "ice" && sig.candidate) {
        if (pc && pc.remoteDescription) {
          await pc.addIceCandidate(new RTCIceCandidate(sig.candidate)).catch(() => {});
        } else {
          pendingICE.push(sig.candidate);
        }
      }
    }

    return { startCall, handleSignal, hangup: () => cleanup(true) };
  }

  return { create };
})();
