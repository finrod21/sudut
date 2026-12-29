const CACHE = "sudut-shell-v55";
const SHELL = ["/", "/style.css", "/app.js", "/manifest.json", "/icon.svg", "/icon-192.png", "/icon-512.png", "/apple-touch-icon.png", "/ring-call.mp3", "/ring-alert.mp3"];

self.addEventListener("install", (e) => {
  e.waitUntil(caches.open(CACHE).then((c) => c.addAll(SHELL)));
  self.skipWaiting();
});

self.addEventListener("activate", (e) => {
  e.waitUntil(
    caches.keys().then((keys) =>
      Promise.all(keys.filter((k) => k !== CACHE).map((k) => caches.delete(k)))
    )
  );
  self.clients.claim();
});

self.addEventListener("fetch", (e) => {
  const url = new URL(e.request.url);
  if (url.pathname.startsWith("/api/") || e.request.method !== "GET") return;
  e.respondWith(
    fetch(e.request, { cache: "no-cache" })
      .then((res) => {
        const clone = res.clone();
        caches.open(CACHE).then((c) => c.put(e.request, clone));
        return res;
      })
      .catch(() => e.request.mode === "navigate" ? caches.match("/") : caches.match(e.request))
  );
});

self.addEventListener("push", (e) => {
  let data = { title: "Sudut", body: "New message", url: "/?tab=chat" };
  try {
    if (e.data) data = Object.assign(data, e.data.json());
  } catch {
    if (e.data) data.body = e.data.text();
  }
  const title = data.title || "Sudut";
  const isUrgent = /\[URGENT\]|🚨/i.test(title) || /\[URGENT\]|🚨/i.test(data.body || "");
  e.waitUntil(
    self.registration.showNotification(title, {
      body: data.body || "",
      icon: "/icon-192.png",
      badge: "/icon-192.png",
      tag: isUrgent ? "sudut-urgent-alert" : "sudut-chat",
      renotify: true,
      requireInteraction: isUrgent,
      vibrate: isUrgent ? [400, 150, 400, 150, 600] : [180, 80, 180],
      data: { url: data.url || "/?tab=chat" },
    })
  );
});

self.addEventListener("notificationclick", (e) => {
  e.notification.close();
  const targetUrl = (e.notification.data && e.notification.data.url) || "/?tab=chat";
  e.waitUntil(
    self.clients.matchAll({ type: "window", includeUncontrolled: true }).then((list) => {
      for (const c of list) {
        if ("focus" in c) {
          c.navigate(targetUrl).catch(() => {});
          return c.focus();
        }
      }
      if (self.clients.openWindow) return self.clients.openWindow(targetUrl);
    })
  );
});
