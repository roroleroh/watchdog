import type { PageServerLoad } from './$types.js';
import { error } from '@sveltejs/kit';
import * as api from '$lib/server/api.js';
import * as mock from '$lib/server/mock.js';
import type { TreeEntry } from '$lib/types.js';

const isMock = process.env.MOCK === '1';

/** Mean uptime across the owner's targets (those with data), for the summary line. */
function ownerUptime(tree: TreeEntry[]): { h24: number | null; d30: number | null } {
	const all = tree.flatMap((e) => [e.stats, ...e.children.map((c) => c.stats)]);
	const mean = (xs: (number | null | undefined)[]) => {
		const v = xs.filter((x): x is number => typeof x === 'number');
		return v.length ? v.reduce((a, b) => a + b, 0) / v.length : null;
	};
	return { h24: mean(all.map((s) => s?.uptime_24h)), d30: mean(all.map((s) => s?.uptime_30d)) };
}

export const load: PageServerLoad = async ({ params }) => {
	const slug = params.slug;

	if (isMock) {
		const owner = mock.mockOwners.find((o) => o.slug === slug);
		if (!owner) throw error(404, 'Owner not found');

		const targets = mock.mockTargets.filter((t) => t.owner_id === owner.id);
		const tree = mock.mockTree().data.find((g) => g.owner.id === owner.id)?.targets ?? [];

		const counts = { up: 0, down: 0, degraded: 0, unknown: 0, paused: 0 };
		for (const t of targets) {
			if (t.state in counts) (counts as Record<string, number>)[t.state]++;
		}

		return { owner, tree, counts, uptime: ownerUptime(tree) };
	}

	let owner;
	try {
		owner = await api.getOwner(slug);
	} catch {
		throw error(404, 'Owner not found');
	}

	const treeRes = await api.getTree().catch(() => ({ data: [] }));
	const tree = treeRes.data.find((g) => g.owner.id === owner.id)?.targets ?? [];
	const targets = tree.flatMap((e) => [e.target, ...e.children.map((c) => c.target)]);

	const counts = { up: 0, down: 0, degraded: 0, unknown: 0, paused: 0 };
	for (const t of targets) {
		if (t.state in counts) (counts as Record<string, number>)[t.state]++;
	}

	return { owner, tree, counts, uptime: ownerUptime(tree) };
};
