import type { RequestHandler } from './$types.js';
import { ackIncident } from '$lib/server/api.js';
import { json } from '@sveltejs/kit';

export const POST: RequestHandler = async ({ params }) => {
	const id = parseInt(params.id);
	if (isNaN(id)) return json({ error: 'invalid id' }, { status: 400 });

	const isMock = process.env.MOCK === '1';
	if (isMock) {
		return json({ ok: true });
	}

	try {
		await ackIncident(id);
		return json({ ok: true });
	} catch (err) {
		return json({ error: String(err) }, { status: 500 });
	}
};
