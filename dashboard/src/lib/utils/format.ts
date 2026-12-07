/**
 * Formatting utilities — all pure functions, fully tested.
 */

/** Format a duration in ms to a human string: "123ms", "1.2s", "4m 12s" */
export function fmtLatency(ms: number): string {
	if (ms < 1000) return `${Math.round(ms)}ms`;
	if (ms < 60_000) return `${(ms / 1000).toFixed(1)}s`;
	const m = Math.floor(ms / 60_000);
	const s = Math.round((ms % 60_000) / 1000);
	return `${m}m ${s}s`;
}

/** Format a bytes count to human: "1.2 KB", "4.5 MB" */
export function fmtBytes(b: number): string {
	if (b < 1024) return `${b} B`;
	if (b < 1024 * 1024) return `${(b / 1024).toFixed(1)} KB`;
	if (b < 1024 * 1024 * 1024) return `${(b / (1024 * 1024)).toFixed(1)} MB`;
	return `${(b / (1024 * 1024 * 1024)).toFixed(2)} GB`;
}

/** Format a percentage: "99.9%" */
export function fmtPct(p: number): string {
	if (p >= 100) return '100%';
	return `${p.toFixed(2)}%`;
}

/** Format a metric value based on its suffix */
export function fmtMetric(name: string, value: number): string {
	if (name.endsWith('_ms')) return fmtLatency(value);
	if (name.endsWith('_s')) return fmtLatency(value * 1000);
	if (name.endsWith('_pct') || name.endsWith('_percent')) return fmtPct(value);
	if (name.endsWith('_bytes')) return fmtBytes(value);
	if (Number.isInteger(value)) return value.toString();
	return value.toFixed(3).replace(/\.?0+$/, '');
}

/** Metric axis label (units for the y-axis) */
export function metricUnit(name: string): string {
	if (name.endsWith('_ms')) return 'ms';
	if (name.endsWith('_s')) return 's';
	if (name.endsWith('_pct') || name.endsWith('_percent')) return '%';
	if (name.endsWith('_bytes')) return 'B';
	return '';
}

/** Parse a Go duration string like "24h0m0s" or "168h0m0s" to seconds */
export function parseGoDuration(d: string): number {
	let total = 0;
	const hourMatch = d.match(/(\d+)h/);
	const minMatch = d.match(/(\d+)m/);
	const secMatch = d.match(/(\d+)s/);
	if (hourMatch) total += parseInt(hourMatch[1]) * 3600;
	if (minMatch) total += parseInt(minMatch[1]) * 60;
	if (secMatch) total += parseInt(secMatch[1]);
	return total;
}

/** Map a Go duration string to a friendly label */
export function uptimeWindowLabel(window: string): string {
	if (/^\d+[hd]$/.test(window)) return window;
	const secs = parseGoDuration(window);
	const hours = secs / 3600;
	if (hours <= 24) return '24h';
	if (hours <= 168) return '7d';
	if (hours <= 720) return '30d';
	if (hours <= 2160) return '90d';
	return window;
}

/** Format an ISO timestamp to "12s ago", "4m ago", "2h ago", "3d ago" */
export function timeAgo(isoString: string): string {
	const now = Date.now();
	const then = new Date(isoString).getTime();
	const diff = Math.max(0, now - then);
	const secs = Math.floor(diff / 1000);
	if (secs < 60) return `${secs}s ago`;
	const mins = Math.floor(secs / 60);
	if (mins < 60) return `${mins}m ago`;
	const hours = Math.floor(mins / 60);
	if (hours < 24) return `${hours}h ago`;
	const days = Math.floor(hours / 24);
	return `${days}d ago`;
}

/** Format a duration from ISO start until now */
export function durationSince(isoString: string): string {
	const secs = Math.floor((Date.now() - new Date(isoString).getTime()) / 1000);
	if (secs < 60) return `${secs}s`;
	const mins = Math.floor(secs / 60);
	if (mins < 60) return `${mins}m`;
	const hours = Math.floor(mins / 60);
	if (hours < 24) return `${hours}h ${mins % 60}m`;
	const days = Math.floor(hours / 24);
	return `${days}d ${hours % 24}h`;
}

/** Format a duration between two ISO timestamps */
export function durationBetween(start: string, end: string): string {
	const secs = Math.floor((new Date(end).getTime() - new Date(start).getTime()) / 1000);
	if (secs < 60) return `${secs}s`;
	const mins = Math.floor(secs / 60);
	if (mins < 60) return `${mins}m`;
	const hours = Math.floor(mins / 60);
	if (hours < 24) return `${hours}h ${mins % 60}m`;
	const days = Math.floor(hours / 24);
	return `${days}d ${hours % 24}h`;
}

/** Pivot flat metric rows into per-metric series */
/** A metric point as returned by the API: raw ({ts, value}) or rolled up ({bucket_ts, avg, ...}). */
export type MetricPoint = {
	name: string;
	ts?: string;
	value?: number;
	bucket_ts?: string;
	avg?: number;
};

export function pivotMetrics(
	rows: MetricPoint[] | null | undefined
): Map<string, { ts: number; value: number }[]> {
	const map = new Map<string, { ts: number; value: number }[]>();
	for (const row of rows ?? []) {
		const when = row.ts ?? row.bucket_ts;
		const value = row.value ?? row.avg;
		if (!when || value === undefined || value === null) continue;
		if (!map.has(row.name)) map.set(row.name, []);
		map.get(row.name)!.push({ ts: new Date(when).getTime() / 1000, value });
	}
	// sort each series by ts
	for (const series of map.values()) {
		series.sort((a, b) => a.ts - b.ts);
	}
	return map;
}

/** Sort metric names: latency_ms first, then alphabetical */
export function sortMetricNames(names: string[]): string[] {
	return [...names].sort((a, b) => {
		const aIsLatency = a.includes('latency');
		const bIsLatency = b.includes('latency');
		if (aIsLatency && !bIsLatency) return -1;
		if (!aIsLatency && bIsLatency) return 1;
		return a.localeCompare(b);
	});
}

/** Get a normalised latency_ms from a last_result (tolerates capitalised legacy keys) */
export function getLatencyMs(
	lr: { latency_ms?: number; Latency?: number } | null | undefined
): number {
	if (!lr) return 0;
	if (lr.latency_ms != null) return lr.latency_ms;
	if (lr.Latency != null) return lr.Latency / 1_000_000; // legacy was ns
	return 0;
}

/** Get status from last_result (tolerates capitalised legacy keys) */
export function getStatus(lr: { status?: string; Status?: string } | null | undefined): string {
	return lr?.status ?? lr?.Status ?? 'unknown';
}

/** Format a date for display: "Dec 6, 20:32" */
export function fmtDate(isoString: string): string {
	const d = new Date(isoString);
	return d.toLocaleString('en-GB', {
		month: 'short',
		day: 'numeric',
		hour: '2-digit',
		minute: '2-digit',
		hour12: false
	});
}

/** Uptime percentage -> colour class */
export function uptimeColor(pct: number): 'up' | 'degraded' | 'down' | 'unknown' {
	if (pct >= 99) return 'up';
	if (pct >= 90) return 'degraded';
	if (pct > 0) return 'down';
	return 'unknown';
}

/** Days until the TLS cert expires, from whichever field the check reported. */
export function certDaysLeft(t: {
	last_result?: { metrics?: Record<string, unknown>; info?: Record<string, unknown> } | null;
	info?: Record<string, unknown>;
}): number | null {
	const v =
		t.last_result?.metrics?.cert_days_left ??
		t.last_result?.info?.tls_days_left ??
		t.info?.tls_days_left;
	return typeof v === 'number' ? Math.floor(v) : null;
}

export function certClass(days: number): string {
	if (days < 3) return 'cert-crit';
	if (days < 14) return 'cert-warn';
	return '';
}

export function fmtUptime(pct: number | null | undefined): string {
	if (pct === null || pct === undefined) return '—';
	if (pct >= 99.995) return '100%';
	return `${pct.toFixed(2)}%`;
}

/** Colour only when uptime is actually bad: amber below 99.9%, red below 99%. */
export function uptimeClass(pct: number | null | undefined): string {
	if (pct === null || pct === undefined) return 'text-muted';
	if (pct < 99) return 'uptime-bad';
	if (pct < 99.9) return 'uptime-warn';
	return '';
}
