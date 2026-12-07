import type { PageServerLoad } from './$types.js';
import * as api from '$lib/server/api.js';
import * as mock from '$lib/server/mock.js';
import { applyHours } from '$lib/server/hours.js';
import { isOpen, hoursFor } from '$lib/utils/hours.js';
import type { Owner, Target, TreeOwnerGroup } from '$lib/types.js';

const isMock = process.env.MOCK === '1';

export interface FleetDevice {
	target: Target;
	printers: Target[];
}

export interface FleetGroup {
	owner: Owner;
	/** null when the owner has no opening hours configured */
	open: boolean | null;
	devices: FleetDevice[];
}

/** A device is a heartbeat target tagged as a tablet (the APK sets these up). */
const isDevice = (t: Target) =>
	t.type === 'heartbeat' && (t.tags ?? []).some((x) => x === 'tablet' || x === 'apk');

export const load: PageServerLoad = async () => {
	let tree: TreeOwnerGroup[];
	try {
		tree = isMock ? mock.mockTree().data : (await api.getTree()).data;
	} catch (err) {
		return { error: String(err), groups: [] as FleetGroup[] };
	}
	const now = new Date();
	applyHours(tree, now);

	const groups: FleetGroup[] = [];
	for (const g of tree) {
		const devices = g.targets
			.filter((e) => isDevice(e.target))
			.map((e) => ({ target: e.target, printers: e.children.map((c) => c.target) }));
		if (!devices.length) continue;
		const hours = hoursFor({}, null, g.owner);
		groups.push({ owner: g.owner, open: hours ? isOpen(hours, now) : null, devices });
	}
	return { error: null, groups };
};
