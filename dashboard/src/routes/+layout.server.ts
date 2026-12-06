import { redirect } from '@sveltejs/kit';
import type { LayoutServerLoad } from './$types.js';
import { SESSION_COOKIE, parseSession } from '$lib/server/auth.js';

const PUBLIC_PATHS = ['/login', '/healthz'];

export const load: LayoutServerLoad = async ({ cookies, url }) => {
	const path = url.pathname;

	// Allow public paths
	if (PUBLIC_PATHS.some((p) => path.startsWith(p))) {
		return { authed: false };
	}

	const sessionValue = cookies.get(SESSION_COOKIE);
	const secret = process.env.SESSION_SECRET ?? 'dev-secret-not-for-production';
	const session = sessionValue ? parseSession(sessionValue, secret) : null;

	if (!session) {
		throw redirect(302, `/login?next=${encodeURIComponent(url.pathname + url.search)}`);
	}

	return { authed: true, userId: session.userId };
};
