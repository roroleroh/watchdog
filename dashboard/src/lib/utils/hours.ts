/**
 * Opening hours — a display-only concept. Heartbeat devices (tablets, their printers) are
 * expected to be offline outside a business's opening hours; the panel shows them as "closed"
 * instead of "down" then. The watchdog itself is unaware of this.
 *
 * Stored as JSON in the owner's `meta.hours` (applies to all its heartbeat targets) and/or a
 * target's `config.hours` (overrides the owner):
 *
 *   { "tz": "Europe/Brussels",
 *     "mon": null, "tue": "11:30-14:30,18:00-23:00", ..., "sun": "18:00-01:00" }
 *
 * A missing day key or null/"" means closed all day; "00:00-24:00" means open all day.
 * A range ending at or before its start runs past midnight into the next day.
 */

export const DAYS = ['sun', 'mon', 'tue', 'wed', 'thu', 'fri', 'sat'] as const;
export type Day = (typeof DAYS)[number];

export interface OpeningHours {
	tz: string;
	days: Partial<Record<Day, [number, number][]>>; // minutes since local midnight
}

const RANGE = /^(\d{1,2}):(\d{2})\s*-\s*(\d{1,2}):(\d{2})$/;

function parseRanges(v: unknown): [number, number][] {
	if (typeof v !== 'string' || !v.trim()) return [];
	const out: [number, number][] = [];
	for (const part of v.split(',')) {
		const m = RANGE.exec(part.trim());
		if (!m) continue;
		const start = +m[1] * 60 + +m[2];
		const end = +m[3] * 60 + +m[4];
		if (start > 24 * 60 || end > 24 * 60) continue;
		out.push([start, end]);
	}
	return out;
}

/** Parse the stored JSON form; returns null when absent or unusable. */
export function parseHours(raw: unknown): OpeningHours | null {
	if (!raw || typeof raw !== 'object') return null;
	const r = raw as Record<string, unknown>;
	const tz = typeof r.tz === 'string' && r.tz ? r.tz : 'Europe/Brussels';
	try {
		new Intl.DateTimeFormat('en-US', { timeZone: tz });
	} catch {
		return null;
	}
	const days: OpeningHours['days'] = {};
	let any = false;
	for (const d of DAYS) {
		if (d in r) {
			days[d] = parseRanges(r[d]);
			any = true;
		}
	}
	return any ? { tz, days } : null;
}

function localParts(now: Date, tz: string): { day: number; minutes: number } {
	const parts = new Intl.DateTimeFormat('en-US', {
		timeZone: tz,
		weekday: 'short',
		hour: '2-digit',
		minute: '2-digit',
		hourCycle: 'h23'
	}).formatToParts(now);
	const get = (t: string) => parts.find((p) => p.type === t)?.value ?? '';
	const day = DAYS.indexOf(get('weekday').toLowerCase().slice(0, 3) as Day);
	return { day, minutes: +get('hour') * 60 + +get('minute') };
}

/** True when `now` falls inside the opening hours. */
export function isOpen(h: OpeningHours, now: Date = new Date()): boolean {
	const { day, minutes } = localParts(now, h.tz);
	for (const [s, e] of h.days[DAYS[day]] ?? []) {
		if (e > s ? minutes >= s && minutes < e : minutes >= s) return true;
	}
	// Overnight ranges from the previous day spill into today.
	for (const [s, e] of h.days[DAYS[(day + 6) % 7]] ?? []) {
		if (e <= s && minutes < e) return true;
	}
	return false;
}

/** Hours that apply to a target: its own config, else its parent's, else its owner's. */
export function hoursFor(
	target: { config?: Record<string, unknown> | null },
	parent?: { config?: Record<string, unknown> | null } | null,
	owner?: { meta?: Record<string, unknown> | null } | null
): OpeningHours | null {
	return (
		parseHours(target.config?.hours) ??
		parseHours(parent?.config?.hours) ??
		parseHours(owner?.meta?.hours)
	);
}

const DEVICE_TYPES = new Set(['heartbeat', 'heartbeat_component']);

/**
 * Display state for a target: devices that are down/unknown while their business is closed
 * become "closed". Websites and other checks are never affected.
 */
export function displayState<S extends string>(
	target: { type: string; state: S; config?: Record<string, unknown> | null },
	hours: OpeningHours | null,
	now: Date = new Date()
): S | 'closed' {
	if (!hours || !DEVICE_TYPES.has(target.type)) return target.state;
	if (target.state !== 'down' && target.state !== 'unknown') return target.state;
	return isOpen(hours, now) ? target.state : 'closed';
}
