import type { PageServerLoad } from './$types.js';
import * as api from '$lib/server/api.js';
import * as mock from '$lib/server/mock.js';
import type { Target, Incident, TreeOwnerGroup, Summary } from '$lib/types.js';
import { applyHours } from '$lib/server/hours.js';

const isMock = process.env.MOCK === '1';

export const load: PageServerLoad = async ({ url }) => {
	const q = url.searchParams.get('q') ?? '';
	const ownerFilter = url.searchParams.get('owner') ?? '';
	const stateFilter = url.searchParams.get('state') ?? '';
	const typeFilter = url.searchParams.get('type') ?? '';
	const tagFilter = url.searchParams.get('tag') ?? '';
	const criticalOnly = url.searchParams.get('critical') === '1';

	let summary: Summary;
	let tree: { data: TreeOwnerGroup[] };
	let incidents: Incident[];

	if (isMock) {
		summary = mock.mockSummary();
		tree = mock.mockTree();
		incidents = mock.mockIncidents.filter((i) => !i.closed_at);
	} else {
		try {
			[summary, tree] = await Promise.all([api.getSummary(), api.getTree()]);
			const incRes = await api.getIncidents({ open: 'true' });
			incidents = incRes.data;
		} catch (err) {
			return {
				error: String(err),
				summary: null,
				tree: null,
				incidents: [],
				filters: { q, ownerFilter, stateFilter, typeFilter, tagFilter, criticalOnly }
			};
		}
	}

	// Devices outside opening hours: shown as "closed", not counted as down, no red banner.
	const { counts, closedIds } = applyHours(tree.data);
	summary = { ...summary, state_counts: counts };
	const hiddenIncidents = incidents.filter((i) => closedIds.has(i.target_id)).length;
	incidents = incidents.filter((i) => !closedIds.has(i.target_id));

	// Build a target id -> target map for incident display
	const targetMap: Record<string, Target> = {};
	for (const group of tree.data) {
		for (const entry of group.targets) {
			targetMap[String(entry.target.id)] = entry.target;
			for (const child of entry.children ?? []) {
				targetMap[String(child.target.id)] = child.target;
			}
		}
	}

	return {
		error: null,
		summary,
		tree: tree.data,
		incidents,
		hiddenIncidents,
		targetMap,
		filters: { q, ownerFilter, stateFilter, typeFilter, tagFilter, criticalOnly }
	};
};
