import { redirect, fail } from '@sveltejs/kit';
import type { Actions, PageServerLoad } from './$types.js';
import {
	verifyPassword,
	signSession,
	checkRateLimit,
	clearRateLimit,
	SESSION_COOKIE,
	parseSession
} from '$lib/server/auth.js';

const SESSION_MAX_AGE = 30 * 24 * 60 * 60;

export const load: PageServerLoad = async ({ cookies, url }) => {
	// Handle logout
	if (url.searchParams.get('logout') === '1') {
		cookies.delete(SESSION_COOKIE, { path: '/' });
		throw redirect(302, '/login');
	}

	// Already logged in?
	const sessionValue = cookies.get(SESSION_COOKIE);
	if (sessionValue) {
		const secret = process.env.SESSION_SECRET ?? 'dev-secret-not-for-production';
		if (parseSession(sessionValue, secret)) {
			const next = url.searchParams.get('next') ?? '/';
			throw redirect(302, next.startsWith('/') ? next : '/');
		}
	}

	return { next: url.searchParams.get('next') ?? '/' };
};

export const actions: Actions = {
	default: async ({ request, cookies, url, getClientAddress }) => {
		const formData = await request.formData();
		const password = formData.get('password')?.toString() ?? '';
		const next = formData.get('next')?.toString() ?? '/';

		// Get real IP (trust X-Forwarded-For from Traefik only)
		const forwarded = request.headers.get('x-forwarded-for');
		const ip = forwarded ? forwarded.split(',')[0].trim() : getClientAddress();

		if (!checkRateLimit(ip)) {
			return fail(429, { error: 'Too many login attempts. Try again in 15 minutes.' });
		}

		const hash = process.env.DASHBOARD_PASSWORD_HASH ?? '';
		if (!hash) {
			return fail(500, { error: 'Server misconfigured: DASHBOARD_PASSWORD_HASH not set.' });
		}

		const ok = await verifyPassword(password, hash);
		if (!ok) {
			return fail(401, { error: 'Incorrect password.' });
		}

		clearRateLimit(ip);

		const secret = process.env.SESSION_SECRET ?? 'dev-secret-not-for-production';
		const signed = signSession('admin', secret);

		cookies.set(SESSION_COOKIE, signed, {
			path: '/',
			maxAge: SESSION_MAX_AGE,
			httpOnly: true,
			secure: url.origin.startsWith('https://'),
			sameSite: 'lax'
		});

		throw redirect(302, next.startsWith('/') ? next : '/');
	}
};
