import { describe, expect, it } from 'vitest';
import { displayState, hoursFor, isOpen, parseHours } from './hours';

// 2026-12-08 is a Tuesday. Brussels is UTC+1 in December.
const at = (iso: string) => new Date(iso);

const smorfia = parseHours({
	tz: 'Europe/Brussels',
	mon: null,
	tue: '11:30-14:30,18:00-23:00',
	sat: '18:00-01:00'
})!;

describe('parseHours', () => {
	it('returns null for missing or empty config', () => {
		expect(parseHours(undefined)).toBeNull();
		expect(parseHours({})).toBeNull();
		expect(parseHours({ tz: 'Not/AZone', mon: '09:00-17:00' })).toBeNull();
	});
	it('ignores malformed ranges', () => {
		expect(parseHours({ mon: 'nine to five, 09:00-17:00' })!.days.mon).toEqual([[540, 1020]]);
	});
});

describe('isOpen', () => {
	it('handles split shifts in local time', () => {
		expect(isOpen(smorfia, at('2026-12-08T11:00:00Z'))).toBe(true); // 12:00 local
		expect(isOpen(smorfia, at('2026-12-08T14:00:00Z'))).toBe(false); // 15:00 local
		expect(isOpen(smorfia, at('2026-12-08T21:59:00Z'))).toBe(true); // 22:59 local
		expect(isOpen(smorfia, at('2026-12-08T22:00:00Z'))).toBe(false); // 23:00 local
	});
	it('treats missing and null days as closed', () => {
		expect(isOpen(smorfia, at('2026-12-07T12:00:00Z'))).toBe(false); // Monday
		expect(isOpen(smorfia, at('2026-12-09T12:00:00Z'))).toBe(false); // Wednesday
	});
	it('carries overnight ranges into the next day', () => {
		expect(isOpen(smorfia, at('2026-12-12T23:30:00Z'))).toBe(true); // Sun 00:30 local
		expect(isOpen(smorfia, at('2026-12-13T00:30:00Z'))).toBe(false); // Sun 01:30 local
	});
	it('supports all-day', () => {
		const h = parseHours({ mon: '00:00-24:00' })!;
		expect(isOpen(h, at('2026-12-07T22:59:00Z'))).toBe(true);
	});
});

describe('hoursFor / displayState', () => {
	const owner = { meta: { hours: { tue: '11:30-14:30' } } };
	const tablet = { type: 'heartbeat', state: 'down' as const, config: {} };

	it('prefers target over parent over owner', () => {
		const own = { config: { hours: { tue: '00:00-24:00' } } };
		expect(hoursFor(own, null, owner)!.days.tue).toEqual([[0, 1440]]);
		expect(hoursFor({ config: {} }, own, owner)!.days.tue).toEqual([[0, 1440]]);
		expect(hoursFor({ config: {} }, null, owner)!.days.tue).toEqual([[690, 870]]);
		expect(hoursFor({ config: {} }, null, { meta: {} })).toBeNull();
	});
	it('shows down devices as closed only outside hours', () => {
		const h = hoursFor(tablet, null, owner);
		expect(displayState(tablet, h, at('2026-12-08T20:00:00Z'))).toBe('closed');
		expect(displayState(tablet, h, at('2026-12-08T12:00:00Z'))).toBe('down');
		expect(displayState({ ...tablet, state: 'up' }, h, at('2026-12-08T20:00:00Z'))).toBe('up');
	});
	it('never changes websites', () => {
		const h = hoursFor(tablet, null, owner);
		expect(displayState({ ...tablet, type: 'http' }, h, at('2026-12-08T20:00:00Z'))).toBe('down');
	});
});
