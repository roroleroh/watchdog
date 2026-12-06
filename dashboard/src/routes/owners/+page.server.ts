import type { PageServerLoad } from './$types.js';
import * as api from '$lib/server/api.js';
import * as mock from '$lib/server/mock.js';

const isMock = process.env.MOCK === '1';

export const load: PageServerLoad = async () => {
	if (isMock) {
		return { owners: mock.mockOwners };
	}

	try {
		const res = await api.getOwners();
		return { owners: res.data };
	} catch (err) {
		return { owners: [], error: String(err) };
	}
};
