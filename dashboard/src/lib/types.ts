// API types

export type TargetState = 'up' | 'down' | 'degraded' | 'unknown' | 'paused';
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

export interface TreeChild {
	target: Target;
}

export interface TreeEntry {
	target: Target;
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

export interface MetricRow {
	ts: string;
	name: string;
	value: number;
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

export interface Sample {
	ts: string;
	status: string;
	latency_ms: number;
	error?: string;
}
