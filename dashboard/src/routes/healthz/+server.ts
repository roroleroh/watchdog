import type { RequestHandler } from './$types.js';

export const GET: RequestHandler = () => {
	return new Response(JSON.stringify({ status: 'ok' }), {
		status: 200,
		headers: { 'Content-Type': 'application/json' }
	});
};
