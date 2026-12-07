/// <reference types="@sveltejs/kit" />
/// <reference no-default-lib="true"/>
/// <reference lib="esnext" />
/// <reference lib="webworker" />
/**
 * Makes the panel installable and fast to open. Only the immutable app shell (JS/CSS/icons)
 * is cached; pages, data and the live event stream always go to the network so the panel
 * never shows stale status. When offline, page loads get a small offline notice.
 */
import { build, files, version } from '$service-worker';

// eslint-disable-next-line no-undef -- webworker lib type
const sw = self as unknown as ServiceWorkerGlobalScope;
const CACHE = `wd-${version}`;
const ASSETS = new Set([...build, ...files]);

sw.addEventListener('install', (event) => {
	event.waitUntil(
		caches
			.open(CACHE)
			.then((c) => c.addAll([...ASSETS]))
			.then(() => sw.skipWaiting())
	);
});

sw.addEventListener('activate', (event) => {
	event.waitUntil(
		caches
			.keys()
			.then((keys) => Promise.all(keys.filter((k) => k !== CACHE).map((k) => caches.delete(k))))
			.then(() => sw.clients.claim())
	);
});

const OFFLINE = `<!doctype html><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Offline — Watchdog</title>
<body style="margin:0;display:grid;place-items:center;min-height:100vh;background:#0b0b0b;color:#a3a3a3;font:14px system-ui">
<div style="text-align:center"><div style="color:#fafafa;font-weight:600;margin-bottom:6px">You're offline</div>
<div>Watchdog needs a connection to show live status.</div>
<button onclick="location.reload()" style="margin-top:16px;padding:8px 14px;border-radius:6px;border:1px solid #2b2b2b;background:#131313;color:#fafafa">Retry</button></div>`;

sw.addEventListener('fetch', (event) => {
	const req = event.request;
	if (req.method !== 'GET') return;
	const url = new URL(req.url);
	if (url.origin !== sw.location.origin) return;

	if (ASSETS.has(url.pathname)) {
		event.respondWith(caches.match(url.pathname).then((hit) => hit ?? fetch(req)));
		return;
	}
	if (req.mode === 'navigate') {
		event.respondWith(
			fetch(req).catch(
				() => new Response(OFFLINE, { headers: { 'content-type': 'text/html; charset=utf-8' } })
			)
		);
	}
	// Everything else (data, /api/events SSE) is left to the browser untouched.
});
