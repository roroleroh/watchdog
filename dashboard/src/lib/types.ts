// API types

export type TargetState = 'up' | 'down' | 'degraded' | 'unknown' | 'paused' | 'closed';
export type IncidentSeverity = 'critical' | 'warning' | 'info';
export type IncidentKind = 'down' | 'metric' | 'custom';

export interface Owner {
	id: number;
	slug: string;
	name: string;
	kind: string;
	meta: Record<string, unknown>;
	created_at: string;
	updated_at: string;
}

export interface LastResult {
	status: string;
	latency_ms: number;
	error?: string;
	metrics?: Record<string, number>;
	info?: Record<string, unknown>;
	checked_at: string;
	// legacy capitalised keys
	Status?: string;
	Latency?: number;
	Error?: string;
	Metrics?: Record<string, number>;
	Info?: Record<string, unknown>;
}

export interface Target {
	id: number;
	slug: string;
	name: string;
	owner_id: number;
	parent_id?: number;
	type: string;
	tags: string[];
	interval_s: number;
	timeout_s: number;
	fail_threshold: number;
	recover_threshold: number;
	enabled: boolean;
	config: Record<string, unknown>;
	state: TargetState;
	state_since: string;
	last_check_at: string;
	last_result: LastResult;
	info?: Record<string, unknown>;
	created_at: string;
	updated_at: string;
}

/** Per-target overview stats (GET /tree?stats=1). */
export interface TargetStats {
	uptime_24h: number | null;
	uptime_30d: number | null;
	/** 24 hourly average latencies in ms, oldest first; null = no successful checks. */
	latency_24h: (number | null)[];
}

export interface TreeChild {
	target: Target;
	stats?: TargetStats;
}

export interface TreeEntry {
	target: Target;
	stats?: TargetStats;
	children: TreeChild[];
}

export interface TreeOwnerGroup {
	owner: Owner;
	targets: TreeEntry[];
}

export interface Incident {
	id: number;
	target_id: number;
	kind: IncidentKind;
	severity: IncidentSeverity;
	opened_at: string;
	closed_at?: string;
	ack_at?: string;
	ack_by?: string;
	message: string;
	notified: boolean;
	last_notified_at?: string;
	suppressed_by?: string;
}

/** Raw rows carry ts/value; 5m/1h rollup rows carry bucket_ts/min/max/avg/count. */
export interface MetricRow {
	name: string;
	ts?: string;
	value?: number;
	bucket_ts?: string;
	min?: number;
	max?: number;
	avg?: number;
	count?: number;
}

export interface MetricSeries {
	name: string;
	data: { ts: number; value: number }[];
}

export interface UptimeWindow {
	window: string;
	uptime_pct: number;
	total: number;
	up: number;
}

export interface StateCounts {
	up: number;
	down: number;
	degraded: number;
	unknown: number;
	paused?: number;
	[key: string]: number | undefined;
}

export interface Summary {
	state_counts: StateCounts;
	open_incidents: number;
	by_owner: Record<
		string,
		{ total: number; up: number; down: number; degraded: number; unknown: number }
	>;
}

/** One UTC day of uptime (GET /targets/{id}/uptime?daily=N). uptime_pct is null with no checks. */
export interface DailyUptime {
	day: string;
	uptime_pct: number | null;
	total: number;
	up: number;
}

export interface Sample {
	ts: string;
	status: string;
	latency_ms: number;
	error?: string;
}
