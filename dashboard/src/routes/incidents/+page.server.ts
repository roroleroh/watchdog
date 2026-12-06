import type { PageServerLoad } from './$types.js';
import * as api from '$lib/server/api.js';
import * as mock from '$lib/server/mock.js';

const isMock = process.env.MOCK === '1';

export const load: PageServerLoad = async ({ url }) => {
	const openOnly = url.searchParams.get('open') ?? '';
	const severity = url.searchParams.get('severity') ?? '';
	const owner = url.searchParams.get('owner') ?? '';

	let incidents;
	let targetMap: Record<string, { slug: string; name: string; owner_id: number }> = {};

	if (isMock) {
		incidents = mock.mockIncidents;
		for (const t of mock.mockTargets) {
			targetMap[String(t.id)] = { slug: t.slug, name: t.name, owner_id: t.owner_id };
		}
	} else {
		try {
			const params: Record<string, string> = {};
			if (openOnly === '1') params.open = 'true';
			const res = await api.getIncidents(params);
			incidents = res.data;

			const tRes = await api.getTargets().catch(() => ({ data: [] }));
			for (const t of tRes.data) {
				targetMap[String(t.id)] = { slug: t.slug, name: t.name, owner_id: t.owner_id };
			}
		} catch (err) {
			const emptyMap: Record<string, { slug: string; name: string; owner_id: number }> = {};
			return {
				error: String(err),
				incidents: [],
				targetMap: emptyMap,
				filters: { openOnly, severity, owner }
			};
		}
	}

	return {
		error: null,
		incidents,
		targetMap,
		filters: { openOnly, severity, owner }
	};
};
