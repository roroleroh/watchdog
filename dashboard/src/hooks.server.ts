import { redirect, type Handle } from '@sveltejs/kit';
import { SESSION_COOKIE, parseSession, sessionSecret } from '$lib/server/auth.js';

const PUBLIC_PATHS = new Set(['/login', '/healthz']);

// Fail at startup, not on first login, if the secret is missing.
sessionSecret();

/** Every route except /login and /healthz requires a valid session (pages AND endpoints). */
export const handle: Handle = async ({ event, resolve }) => {
	const path = event.url.pathname;
	const value = event.cookies.get(SESSION_COOKIE);
	const session = value ? parseSession(value, sessionSecret()) : null;
	event.locals.userId = session?.userId ?? null;

	if (!session && !PUBLIC_PATHS.has(path) && !path.startsWith('/_app/')) {
		if (path.startsWith('/api/')) return new Response('Unauthorized', { status: 401 });
		throw redirect(302, `/login?next=${encodeURIComponent(path + event.url.search)}`);
	}
	return resolve(event);
};
