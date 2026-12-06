/**
 * Server-side API client. All requests go through here — the API key never reaches the browser.
 */
import type {
	Owner,
	Target,
	TreeOwnerGroup,
	Incident,
	Summary,
	MetricRow,
	UptimeWindow,
	DailyUptime
} from '../types.js';

const API_URL = process.env.WATCHDOG_API_URL ?? 'http://localhost:8080/api/v1';
const API_KEY = process.env.WATCHDOG_API_KEY ?? '';

async function apiFetch<T>(path: string, init?: globalThis.RequestInit): Promise<T> {
	const url = `${API_URL}${path}`;
	const res = await fetch(url, {
		...init,
		headers: {
			Authorization: `Bearer ${API_KEY}`,
			'Content-Type': 'application/json',
			...init?.headers
		},
		signal: AbortSignal.timeout(10_000)
	});
	if (!res.ok) {
		const body = await res.text().catch(() => '');
		throw new Error(`API ${res.status}: ${body}`);
	}
	return res.json() as Promise<T>;
}

export async function getSummary(): Promise<Summary> {
	return apiFetch<Summary>('/summary');
}

export async function getTree(): Promise<{ data: TreeOwnerGroup[] }> {
	const res = await apiFetch<{ data: TreeOwnerGroup[] | null }>('/tree?stats=1');
	// Older API versions omit empty arrays; normalise so the UI can always iterate.
	const data = (res.data ?? []).map((g) => ({
		...g,
		targets: (g.targets ?? []).map((e) => ({ ...e, children: e.children ?? [] }))
	}));
	return { data };
}

export async function getTargets(params?: Record<string, string>): Promise<{ data: Target[] }> {
	const qs = params ? '?' + new URLSearchParams(params).toString() : '';
	return apiFetch<{ data: Target[] }>(`/targets${qs}`);
}

export async function getTarget(slug: string): Promise<Target> {
	return apiFetch<Target>(`/targets/${slug}`);
}

export async function getOwners(): Promise<{ data: Owner[] }> {
	return apiFetch<{ data: Owner[] }>('/owners');
}

export async function getOwner(slug: string): Promise<Owner> {
	return apiFetch<Owner>(`/owners/${slug}`);
}

export async function getIncidents(params?: Record<string, string>): Promise<{ data: Incident[] }> {
	const qs = params ? '?' + new URLSearchParams(params).toString() : '';
	return apiFetch<{ data: Incident[] }>(`/incidents${qs}`);
}

export async function ackIncident(id: number): Promise<void> {
	await apiFetch(`/incidents/${id}/ack`, { method: 'POST' });
}

export async function getMetrics(
	targetId: number,
	params?: Record<string, string>
): Promise<{ data: MetricRow[] }> {
	const qs = params ? '?' + new URLSearchParams(params).toString() : '';
	return apiFetch<{ data: MetricRow[] }>(`/targets/${targetId}/metrics${qs}`);
}

export async function getUptime(
	targetId: number
): Promise<{ data: UptimeWindow[]; daily: DailyUptime[] }> {
	const res = await apiFetch<{ data: UptimeWindow[]; daily?: DailyUptime[] }>(
		`/targets/${targetId}/uptime?windows=24h,7d,30d,90d&daily=90`
	);
	return { data: res.data ?? [], daily: res.daily ?? [] };
}

/** Build a URL for the SSE stream (to be proxied) */
export function getSSEUrl(): string {
	return `${API_URL}/events/stream`;
}

export { API_KEY };
