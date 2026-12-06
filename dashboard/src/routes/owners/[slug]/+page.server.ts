import type { PageServerLoad } from './$types.js';
import { error } from '@sveltejs/kit';
import * as api from '$lib/server/api.js';
import * as mock from '$lib/server/mock.js';

const isMock = process.env.MOCK === '1';

export const load: PageServerLoad = async ({ params }) => {
	const slug = params.slug;

	if (isMock) {
		const owner = mock.mockOwners.find((o) => o.slug === slug);
		if (!owner) throw error(404, 'Owner not found');

		const targets = mock.mockTargets.filter((t) => t.owner_id === owner.id);
		const topLevel = targets.filter((t) => !t.parent_id);
		const tree = topLevel.map((t) => ({
			target: t,
			children: targets.filter((c) => c.parent_id === t.id).map((c) => ({ target: c }))
		}));

		const counts = { up: 0, down: 0, degraded: 0, unknown: 0, paused: 0 };
		for (const t of targets) {
			if (t.state in counts) (counts as Record<string, number>)[t.state]++;
		}

		return { owner, tree, counts };
	}

	let owner;
	try {
		owner = await api.getOwner(slug);
	} catch {
		throw error(404, 'Owner not found');
	}

	const tRes = await api.getTargets({ owner: String(owner.id) }).catch(() => ({ data: [] }));
	const targets = tRes.data;

	const topLevel = targets.filter((t) => !t.parent_id);
	const tree = topLevel.map((t) => ({
		target: t,
		children: targets.filter((c) => c.parent_id === t.id).map((c) => ({ target: c }))
	}));

	const counts = { up: 0, down: 0, degraded: 0, unknown: 0, paused: 0 };
	for (const t of targets) {
		if (t.state in counts) (counts as Record<string, number>)[t.state]++;
	}

	return { owner, tree, counts };
};
