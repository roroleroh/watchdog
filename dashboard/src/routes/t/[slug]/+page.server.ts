import type { PageServerLoad } from './$types.js';
import * as api from '$lib/server/api.js';
import * as mock from '$lib/server/mock.js';
import { error } from '@sveltejs/kit';
import { pivotMetrics, sortMetricNames } from '$lib/utils/format.js';
import { displayState, hoursFor } from '$lib/utils/hours.js';

const isMock = process.env.MOCK === '1';

export const load: PageServerLoad = async ({ params, url }) => {
	const slug = params.slug;
	const range = url.searchParams.get('range') ?? '24h';

	if (isMock) {
		const target = mock.mockTargets.find((t) => t.slug === slug);
		if (!target) throw error(404, 'Target not found');

		const owner = mock.mockOwners.find((o) => o.id === target.owner_id)!;
		const parent = target.parent_id
			? mock.mockTargets.find((t) => t.id === target.parent_id)
			: null;
		const children = mock.mockTargets.filter((t) => t.parent_id === target.id);

		const metricsRaw = mock.mockMetrics(target.id);
		const metricMap = pivotMetrics(metricsRaw.data);
		const metricNames = sortMetricNames([...metricMap.keys()]);

		const uptimeData = mock.mockUptime(target.id);
		const daily = mock.mockDaily(target.id);

		const incidents = mock.mockIncidents.filter((i) => i.target_id === target.id);

		return {
			target,
			owner,
			parent,
			children,
			metrics: Object.fromEntries(metricMap),
			metricNames,
			uptime: uptimeData.data,
			daily,
			incidents,
			range
		};
	}

	let target;
	try {
		target = await api.getTarget(slug);
	} catch {
		throw error(404, 'Target not found');
	}

	const ranges: Record<string, number> = {
		'1h': 3600,
		'6h': 21600,
		'24h': 86400,
		'7d': 7 * 86400,
		'30d': 30 * 86400,
		'90d': 90 * 86400
	};
	const fromSecs = ranges[range] ?? 86400;
	const from = new Date(Date.now() - fromSecs * 1000).toISOString();

	// Everything below depends only on the target, so fetch it all at once.
	const [owner, uptimeRes, incRes, parent, childrenRes, metricsRes] = await Promise.all([
		api.getOwner(String(target.owner_id)).catch(() => null),
		api.getUptime(target.id).catch(() => ({ data: [], daily: [] })),
		api.getIncidents({ target: String(target.id) }).catch(() => ({ data: [] })),
		target.parent_id ? api.getTarget(String(target.parent_id)).catch(() => null) : null,
		api.getTargets({ parent: String(target.id) }).catch(() => ({ data: [] })),
		api.getMetrics(target.id, { from, step: 'auto' }).catch(() => ({ data: [] }))
	]);
	const metricMap = pivotMetrics(metricsRes.data);
	const metricNames = sortMetricNames([...metricMap.keys()]);

	// Devices outside opening hours show as "closed" rather than down.
	const now = new Date();
	target.state = displayState(target, hoursFor(target, parent, owner), now) as typeof target.state;
	const children = (childrenRes.data ?? []).map((c) => ({
		...c,
		state: displayState(c, hoursFor(c, target, owner), now) as typeof c.state
	}));

	return {
		target,
		owner,
		parent,
		children,
		metrics: Object.fromEntries(metricMap),
		metricNames,
		uptime: uptimeRes.data,
		daily: uptimeRes.daily,
		incidents: incRes.data ?? [],
		range
	};
};
