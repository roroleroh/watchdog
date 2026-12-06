/**
 * SSE proxy: forwards the watchdog event stream to the browser.
 * The API key never reaches the client.
 */
import type { RequestHandler } from './$types.js';
import { SESSION_COOKIE, parseSession } from '$lib/server/auth.js';
import { getSSEUrl, API_KEY } from '$lib/server/api.js';

export const GET: RequestHandler = async ({ cookies }) => {
	// Auth check
	const sessionValue = cookies.get(SESSION_COOKIE);
	const secret = process.env.SESSION_SECRET ?? 'dev-secret-not-for-production';
	const session = sessionValue ? parseSession(sessionValue, secret) : null;
	if (!session) {
		return new Response('Unauthorized', { status: 401 });
	}

	const isMock = process.env.MOCK === '1';

	if (isMock) {
		// In mock mode: send a keep-alive and nothing else
		const stream = new ReadableStream({
			start(controller) {
				const enc = new TextEncoder();
				controller.enqueue(enc.encode(': keep-alive\n\n'));
				const interval = setInterval(() => {
					try {
						controller.enqueue(enc.encode(': keep-alive\n\n'));
					} catch {
						clearInterval(interval);
					}
				}, 30_000);
			}
		});
		return new Response(stream, {
			headers: {
				'Content-Type': 'text/event-stream',
				'Cache-Control': 'no-cache',
				Connection: 'keep-alive'
			}
		});
	}

	// Forward the real SSE stream
	const upstreamUrl = getSSEUrl();
	let upstreamResponse: Response;
	try {
		upstreamResponse = await fetch(upstreamUrl, {
			headers: {
				Authorization: `Bearer ${API_KEY}`,
				Accept: 'text/event-stream'
			}
			// No timeout — SSE is long-lived
		});
	} catch (err) {
		return new Response(`Upstream SSE error: ${err}`, { status: 502 });
	}

	if (!upstreamResponse.ok || !upstreamResponse.body) {
		return new Response('Upstream SSE unavailable', { status: 502 });
	}

	// Pipe directly
	return new Response(upstreamResponse.body, {
		headers: {
			'Content-Type': 'text/event-stream',
			'Cache-Control': 'no-cache',
			Connection: 'keep-alive'
		}
	});
};
