import type { PageServerLoad } from './$types.js';
import * as api from '$lib/server/api.js';
import * as mock from '$lib/server/mock.js';
import { error } from '@sveltejs/kit';
import { pivotMetrics, sortMetricNames } from '$lib/utils/format.js';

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
		const samplesData = mock.mockSamples(target.id);

		const incidents = mock.mockIncidents.filter((i) => i.target_id === target.id);

		return {
			target,
			owner,
			parent,
			children,
			metrics: Object.fromEntries(metricMap),
			metricNames,
			uptime: uptimeData.data,
			samples: samplesData.data,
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

	const [owner, uptimeRes, incRes] = await Promise.all([
		api.getOwner(String(target.owner_id)).catch(() => null),
		api.getUptime(target.id).catch(() => ({ data: [] })),
		api.getIncidents({ target: String(target.id) }).catch(() => ({ data: [] }))
	]);

	const parent = target.parent_id
		? await api.getTarget(String(target.parent_id)).catch(() => null)
		: null;

	const childrenRes = await api
		.getTargets({ parent: String(target.id) })
		.catch(() => ({ data: [] }));

	// Fetch metrics
	const now = new Date();
	const ranges: Record<string, number> = {
		'1h': 3600,
		'6h': 21600,
		'24h': 86400,
		'7d': 7 * 86400,
		'30d': 30 * 86400,
		'90d': 90 * 86400
	};
	const fromSecs = ranges[range] ?? 86400;
	const from = new Date(now.getTime() - fromSecs * 1000).toISOString();

	const metricsRes = await api
		.getMetrics(target.id, { from, step: 'auto' })
		.catch(() => ({ data: [] }));
	const metricMap = pivotMetrics(metricsRes.data);
	const metricNames = sortMetricNames([...metricMap.keys()]);

	const samplesRes = await api
		.getSamples(target.id, {
			from: new Date(now.getTime() - 90 * 86400 * 1000).toISOString()
		})
		.catch(() => ({ data: [] }));

	return {
		target,
		owner,
		parent,
		children: childrenRes.data,
		metrics: Object.fromEntries(metricMap),
		metricNames,
		uptime: uptimeRes.data,
		samples: samplesRes.data,
		incidents: incRes.data,
		range
	};
};
