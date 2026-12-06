import type { LayoutServerLoad } from './$types.js';

// Auth is enforced in hooks.server.ts; this only tells the layout whether to draw the app shell.
export const load: LayoutServerLoad = async ({ locals }) => {
	return { authed: locals.userId !== null, userId: locals.userId };
};
