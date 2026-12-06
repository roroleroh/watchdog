import { describe, it, expect } from 'vitest';
import {
	fmtLatency,
	fmtBytes,
	fmtPct,
	fmtMetric,
	parseGoDuration,
	uptimeWindowLabel,
	durationBetween,
	pivotMetrics,
	getLatencyMs,
	getStatus
} from './format.js';

describe('fmtLatency', () => {
	it('formats ms under 1s', () => {
		expect(fmtLatency(123)).toBe('123ms');
		expect(fmtLatency(0)).toBe('0ms');
	});
	it('formats seconds', () => {
		expect(fmtLatency(1500)).toBe('1.5s');
		expect(fmtLatency(1000)).toBe('1.0s');
	});
	it('formats minutes', () => {
		expect(fmtLatency(90000)).toBe('1m 30s');
	});
});

describe('fmtBytes', () => {
	it('formats bytes', () => {
		expect(fmtBytes(512)).toBe('512 B');
		expect(fmtBytes(1024)).toBe('1.0 KB');
		expect(fmtBytes(1536)).toBe('1.5 KB');
		expect(fmtBytes(1024 * 1024)).toBe('1.0 MB');
	});
});

describe('fmtPct', () => {
	it('formats percentages', () => {
		expect(fmtPct(99.99)).toBe('99.99%');
		expect(fmtPct(100)).toBe('100%');
		expect(fmtPct(0)).toBe('0.00%');
		expect(fmtPct(99.9)).toBe('99.90%');
	});
});

describe('fmtMetric', () => {
	it('formats _ms as latency', () => {
		expect(fmtMetric('latency_ms', 123)).toBe('123ms');
	});
	it('formats _bytes', () => {
		expect(fmtMetric('resp_bytes', 2048)).toBe('2.0 KB');
	});
	it('formats _pct', () => {
		expect(fmtMetric('loss_pct', 0.5)).toBe('0.50%');
	});
	it('formats integers plainly', () => {
		expect(fmtMetric('count', 42)).toBe('42');
	});
});

describe('parseGoDuration', () => {
	it('parses 24h0m0s', () => {
		expect(parseGoDuration('24h0m0s')).toBe(86400);
	});
	it('parses 168h0m0s', () => {
		expect(parseGoDuration('168h0m0s')).toBe(604800);
	});
	it('parses 720h0m0s', () => {
		expect(parseGoDuration('720h0m0s')).toBe(2592000);
	});
	it('parses 2160h0m0s', () => {
		expect(parseGoDuration('2160h0m0s')).toBe(7776000);
	});
});

describe('uptimeWindowLabel', () => {
	it('maps to friendly labels', () => {
		expect(uptimeWindowLabel('24h0m0s')).toBe('24h');
		expect(uptimeWindowLabel('168h0m0s')).toBe('7d');
		expect(uptimeWindowLabel('720h0m0s')).toBe('30d');
		expect(uptimeWindowLabel('2160h0m0s')).toBe('90d');
	});
});

describe('durationBetween', () => {
	it('formats short durations', () => {
		const start = new Date(Date.now() - 65_000).toISOString();
		const end = new Date().toISOString();
		expect(durationBetween(start, end)).toBe('1m');
	});
});

describe('pivotMetrics', () => {
	it('groups rows by name', () => {
		const rows = [
			{ ts: '2024-01-01T00:00:00Z', name: 'latency_ms', value: 10 },
			{ ts: '2024-01-01T00:01:00Z', name: 'latency_ms', value: 20 },
			{ ts: '2024-01-01T00:00:00Z', name: 'ttfb_ms', value: 5 }
		];
		const result = pivotMetrics(rows);
		expect(result.size).toBe(2);
		expect(result.get('latency_ms')?.length).toBe(2);
		expect(result.get('ttfb_ms')?.length).toBe(1);
	});
});

describe('getLatencyMs', () => {
	it('returns latency_ms directly', () => {
		expect(getLatencyMs({ latency_ms: 42 })).toBe(42);
	});
	it('converts legacy Latency from ns', () => {
		expect(getLatencyMs({ Latency: 42_000_000 })).toBeCloseTo(42);
	});
	it('returns 0 when missing', () => {
		expect(getLatencyMs({})).toBe(0);
	});
});

describe('getStatus', () => {
	it('returns status', () => {
		expect(getStatus({ status: 'up' })).toBe('up');
	});
	it('falls back to Status', () => {
		expect(getStatus({ Status: 'down' })).toBe('down');
	});
	it('returns unknown when missing', () => {
		expect(getStatus({})).toBe('unknown');
	});
});

describe('overview cell helpers', async () => {
	const f = await import('./format.js');
	it('reads cert days from metrics first', () => {
		expect(f.certDaysLeft({ last_result: { metrics: { cert_days_left: 56.4 } } })).toBe(56);
		expect(f.certDaysLeft({ info: { tls_days_left: 9 } })).toBe(9);
		expect(f.certDaysLeft({})).toBeNull();
	});
	it('formats and colours uptime', () => {
		expect(f.fmtUptime(null)).toBe('—');
		expect(f.fmtUptime(100)).toBe('100%');
		expect(f.fmtUptime(99.4567)).toBe('99.46%');
		expect(f.uptimeClass(99.95)).toBe('');
		expect(f.uptimeClass(99.5)).toBe('uptime-warn');
		expect(f.uptimeClass(98)).toBe('uptime-bad');
	});
	it('pivots raw and rollup metric rows', () => {
		const m = f.pivotMetrics([
			{ name: 'latency_ms', bucket_ts: '2026-01-01T00:05:00Z', avg: 20 },
			{ name: 'latency_ms', ts: '2026-01-01T00:00:00Z', value: 10 }
		]);
		expect(m.get('latency_ms')!.map((p) => p.value)).toEqual([10, 20]);
	});
	it('keeps API window labels', () => {
		expect(f.uptimeWindowLabel('30d')).toBe('30d');
		expect(f.uptimeWindowLabel('168h0m0s')).toBe('7d');
	});
});
