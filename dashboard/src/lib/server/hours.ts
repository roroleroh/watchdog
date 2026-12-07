import type { StateCounts, TreeOwnerGroup } from '$lib/types.js';
import { displayState, hoursFor } from '$lib/utils/hours.js';

/**
 * Rewrites tree states in place for opening hours (devices outside hours → "closed") and
 * returns state counts recomputed from the tree plus the ids of the closed targets.
 */
export function applyHours(groups: TreeOwnerGroup[], now: Date = new Date()) {
	const counts: StateCounts = { up: 0, down: 0, degraded: 0, unknown: 0, paused: 0, closed: 0 };
	const closedIds = new Set<number>();
	for (const g of groups) {
		for (const entry of g.targets) {
			const t = entry.target;
			t.state = displayState(t, hoursFor(t, null, g.owner), now) as typeof t.state;
			for (const c of entry.children) {
				c.target.state = displayState(
					c.target,
					hoursFor(c.target, t, g.owner),
					now
				) as typeof c.target.state;
			}
			for (const x of [t, ...entry.children.map((c) => c.target)]) {
				counts[x.state] = (counts[x.state] ?? 0) + 1;
				if (x.state === 'closed') closedIds.add(x.id);
			}
		}
	}
	return { counts, closedIds };
}
