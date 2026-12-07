<script lang="ts">
	import { goto } from '$app/navigation';
	import { navigating, page } from '$app/state';
	import TimeSeries from '$lib/components/TimeSeries.svelte';
	import type { PageData } from './$types.js';
	import {
		timeAgo,
		fmtLatency,
		fmtMetric,
		durationSince,
		durationBetween,
		uptimeWindowLabel,
		fmtDate,
		fmtUptime,
		uptimeClass,
		certDaysLeft,
		certClass,
		getLatencyMs
	} from '$lib/utils/format.js';

	let { data }: { data: PageData } = $props();

	const RANGES = ['1h', '6h', '24h', '7d', '30d', '90d'];
	const STATE_LABEL: Record<string, string> = {
		up: 'Operational',
		down: 'Down',
		degraded: 'Degraded',
		unknown: 'Unknown',
		paused: 'Paused',
		closed: 'Closed'
	};

	let target = $derived(data.target);
	let owner = $derived(data.owner);
	let parent = $derived(data.parent);

	// Range switch: client-side navigation, no scroll jump; charts update in place.
	let pendingRange = $state<string | null>(null);
	let loading = $derived(navigating.to?.url.pathname === page.url.pathname);
	$effect(() => {
		if (!loading) pendingRange = null;
	});
	function setRange(r: string) {
		if (r === data.range) return;
		pendingRange = r;
		const url = new URL(page.url);
		url.searchParams.set('range', r);
		goto(url, { noScroll: true, keepFocus: true, replaceState: true });
	}
	let activeRange = $derived(pendingRange ?? data.range);

	// Response time gets the hero chart; everything else goes in the grid.
	const LATENCY = 'latency_ms';
	let latency = $derived(data.metrics[LATENCY] ?? []);
	let otherMetrics = $derived(data.metricNames.filter((n) => n !== LATENCY));
	const PALETTE = ['--chart-2', '--chart-3', '--chart-4', '--chart-1'];

	function stats(pts: { value: number }[]) {
		if (!pts.length) return null;
		const vals = pts.map((p) => p.value).sort((a, b) => a - b);
		const avg = vals.reduce((a, b) => a + b, 0) / vals.length;
		return {
			avg,
			p95: vals[Math.min(vals.length - 1, Math.floor(vals.length * 0.95))],
			max: vals[vals.length - 1],
			last: pts[pts.length - 1].value
		};
	}
	let latStats = $derived(stats(latency));

	let uptimeMap = $derived(
		Object.fromEntries((data.uptime ?? []).map((u) => [uptimeWindowLabel(u.window), u]))
	);
	let cert = $derived(certDaysLeft(target));
	let infoEntries = $derived(Object.entries(target.last_result?.info ?? target.info ?? {}));
	let metricEntries = $derived(Object.entries(target.last_result?.metrics ?? {}));
	let openIncidents = $derived((data.incidents ?? []).filter((i) => !i.closed_at));

	function dayColor(pct: number | null): string {
		if (pct === null) return 'unknown';
		if (pct >= 99.9) return 'up';
		if (pct >= 99) return 'degraded';
		return 'down';
	}
	const fmtDayPct = (pct: number) => (pct >= 99.995 ? '100%' : `${pct.toFixed(2)}%`);
</script>

<svelte:head>
	<title>{target.name} — Watchdog</title>
</svelte:head>

<!-- Header -->
<header class="t-head">
	<nav class="crumbs" aria-label="Breadcrumb">
		<a href="/">Overview</a>
		{#if owner}<span>/</span><a href="/owners/{owner.slug}">{owner.name}</a>{/if}
		{#if parent}<span>/</span><a href="/t/{parent.slug}">{parent.name}</a>{/if}
	</nav>
	<div class="t-title-row">
		<div class="t-title">
			<h1>{target.name}</h1>
			<span class="pill {target.state}">
				<span class="state-dot {target.state}"></span>{STATE_LABEL[target.state] ?? target.state}
			</span>
			{#each target.tags ?? [] as tag}
				<span class="tag {tag === 'critical' ? 'critical' : ''}">{tag}</span>
			{/each}
		</div>
		<div class="range-picker" role="group" aria-label="Time range">
			{#each RANGES as r}
				<button
					class:active={activeRange === r}
					aria-pressed={activeRange === r}
					onclick={() => setRange(r)}>{r}</button
				>
			{/each}
		</div>
	</div>
	<div class="t-meta">
		<span class="mono">{target.slug}</span>
		<span>{target.type}</span>
		{#if target.state_since}<span
				>{STATE_LABEL[target.state] ?? target.state} for {durationSince(target.state_since)}</span
			>{/if}
		{#if target.last_check_at}<span>Checked {timeAgo(target.last_check_at)}</span>{/if}
		{#if target.interval_s && target.type !== 'heartbeat'}<span>Every {target.interval_s}s</span
			>{/if}
	</div>
	{#if target.last_result?.error && target.state !== 'up'}
		<div class="last-error mono">{target.last_result.error}</div>
	{/if}
</header>

<div class="t-body" class:loading>
	<!-- KPI cards -->
	<div class="kpis">
		{#each ['24h', '7d', '30d', '90d'] as w}
			{@const u = uptimeMap[w]}
			<div class="kpi">
				<span class="kpi-label">Uptime {w}</span>
				<span class="kpi-value {uptimeClass(u?.uptime_pct)}">{fmtUptime(u?.uptime_pct)}</span>
			</div>
		{/each}
		{#if latStats}
			<div class="kpi">
				<span class="kpi-label">Avg response ({data.range})</span>
				<span class="kpi-value">{fmtLatency(latStats.avg)}</span>
			</div>
		{/if}
		{#if cert !== null}
			<div class="kpi">
				<span class="kpi-label">Certificate</span>
				<span class="kpi-value {certClass(cert)}">{cert} days</span>
			</div>
		{/if}
	</div>

	<!-- Response time (hero) -->
	{#if latency.length || data.metricNames.includes(LATENCY)}
		<section class="card">
			<div class="card-header">
				<div>
					<div class="card-title">Response time</div>
					<div class="card-sub">Last {data.range}</div>
				</div>
				{#if latStats}
					<div class="hero-stats">
						<div><span>Avg</span><b>{fmtLatency(latStats.avg)}</b></div>
						<div><span>P95</span><b>{fmtLatency(latStats.p95)}</b></div>
						<div><span>Max</span><b>{fmtLatency(latStats.max)}</b></div>
					</div>
				{/if}
			</div>
			<div class="card-body chart-body">
				<TimeSeries points={latency} name={LATENCY} height={240} />
			</div>
		</section>
	{/if}

	<!-- 90-day history -->
	{#if data.daily?.length}
		<section class="card">
			<div class="card-header">
				<div class="card-title">90-day history</div>
				<span class="card-sub">{fmtUptime(uptimeMap['90d']?.uptime_pct)} uptime</span>
			</div>
			<div class="card-body">
				<div class="uptime-strip" role="img" aria-label="Daily uptime, last 90 days">
					{#each data.daily as d (d.day)}
						<div
							class="uptime-strip-bar {dayColor(d.uptime_pct)}"
							title="{new Date(d.day + 'T00:00:00Z').toLocaleDateString('en-GB', {
								month: 'short',
								day: 'numeric',
								timeZone: 'UTC'
							})}: {d.uptime_pct === null
								? 'no data'
								: `${fmtDayPct(d.uptime_pct)} · ${d.total.toLocaleString('en-GB')} checks`}"
						></div>
					{/each}
				</div>
				<div class="strip-axis"><span>90 days ago</span><span>Today</span></div>
			</div>
		</section>
	{/if}

	<!-- Other metrics -->
	{#if otherMetrics.length}
		<div class="metric-grid">
			{#each otherMetrics as name, i (name)}
				{@const pts = data.metrics[name] ?? []}
				<section class="metric-card">
					<div class="metric-card-header">{name.replace(/_/g, ' ')}</div>
					<div class="metric-card-value">
						{pts.length ? fmtMetric(name, pts[pts.length - 1].value) : '—'}
					</div>
					<div class="metric-card-chart">
						<TimeSeries points={pts} {name} color={PALETTE[i % PALETTE.length]} height={130} />
					</div>
				</section>
			{/each}
		</div>
	{/if}

	<div class="two-col">
		<!-- Incidents -->
		<section class="card">
			<div class="card-header">
				<div class="card-title">Incidents</div>
				<span class="card-sub">
					{openIncidents.length ? `${openIncidents.length} open` : 'None open'}
				</span>
			</div>
			{#if data.incidents?.length}
				<table class="data-table">
					<thead>
						<tr><th>Opened</th><th>Duration</th><th>Severity</th><th>Message</th></tr>
					</thead>
					<tbody>
						{#each data.incidents.slice(0, 30) as inc (inc.id)}
							<tr>
								<td class="text-sm text-muted nowrap">{fmtDate(inc.opened_at)}</td>
								<td class="num text-sm nowrap" class:open={!inc.closed_at}>
									{inc.closed_at
										? durationBetween(inc.opened_at, inc.closed_at)
										: durationSince(inc.opened_at)}
								</td>
								<td><span class="sev sev-{inc.severity}">{inc.severity}</span></td>
								<td class="msg"><span title={inc.message}>{inc.message}</span></td>
							</tr>
						{/each}
					</tbody>
				</table>
			{:else}
				<div class="card-body empty">No incidents recorded.</div>
			{/if}
		</section>

		<!-- Details -->
		<section class="card">
			<div class="card-header"><div class="card-title">Details</div></div>
			<div class="card-body">
				<table class="info-table">
					<tbody>
						{#if owner}<tr
								><th>Owner</th><td><a href="/owners/{owner.slug}">{owner.name}</a></td></tr
							>{/if}
						{#each metricEntries as [key, val]}
							<tr><th>{key}</th><td class="num">{fmtMetric(key, val as number)}</td></tr>
						{/each}
						{#each infoEntries as [key, val]}
							<tr>
								<th>{key}</th>
								<td class="mono text-sm">{typeof val === 'object' ? JSON.stringify(val) : val}</td>
							</tr>
						{/each}
					</tbody>
				</table>
				<details class="config">
					<summary>Configuration</summary>
					<pre class="mono">{JSON.stringify(target.config, null, 2)}</pre>
				</details>
			</div>
		</section>
	</div>

	<!-- Children -->
	{#if data.children?.length}
		<section class="card">
			<div class="card-header">
				<div class="card-title">Components</div>
				<span class="card-sub">{data.children.length}</span>
			</div>
			<table class="data-table">
				<thead
					><tr
						><th style="width:28px"></th><th>Name</th><th>Type</th><th class="num">Latency</th><th
							>Checked</th
						></tr
					></thead
				>
				<tbody>
					{#each data.children as child (child.id)}
						<tr class="target-row" onclick={() => goto(`/t/${child.slug}`)}>
							<td><span class="state-dot {child.state}" title={STATE_LABEL[child.state]}></span></td
							>
							<td
								><a href="/t/{child.slug}" class="target-link" onclick={(e) => e.stopPropagation()}
									>{child.name}</a
								></td
							>
							<td class="text-muted text-sm">{child.type}</td>
							<td class="num text-sm">
								{getLatencyMs(child.last_result) > 0
									? fmtLatency(getLatencyMs(child.last_result))
									: '—'}
							</td>
							<td class="text-sm text-muted"
								>{child.last_check_at ? timeAgo(child.last_check_at) : '—'}</td
							>
						</tr>
					{/each}
				</tbody>
			</table>
		</section>
	{/if}
</div>

<style>
	.t-head {
		margin-bottom: var(--sp-5);
	}
	.crumbs {
		display: flex;
		gap: var(--sp-2);
		font-size: var(--text-sm);
		color: var(--text-muted);
		margin-bottom: var(--sp-2);
	}
	.crumbs a {
		color: var(--text-subtle);
	}
	.t-title-row {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: var(--sp-4);
		flex-wrap: wrap;
	}
	.t-title {
		display: flex;
		align-items: center;
		gap: var(--sp-3);
		flex-wrap: wrap;
		min-width: 0;
	}
	h1 {
		font-size: var(--text-xl);
		letter-spacing: -0.01em;
	}
	.pill {
		display: inline-flex;
		align-items: center;
		gap: 6px;
		height: 24px;
		padding: 0 var(--sp-2);
		border-radius: 999px;
		font-size: var(--text-sm);
		font-weight: 500;
		background: var(--bg-active);
		color: var(--text-subtle);
	}
	.pill.up {
		background: var(--state-up-bg);
		color: var(--state-up);
	}
	.pill.down {
		background: var(--state-down-bg);
		color: var(--state-down);
	}
	.pill.degraded {
		background: var(--state-degraded-bg);
		color: var(--state-degraded);
	}
	.t-meta {
		display: flex;
		flex-wrap: wrap;
		gap: var(--sp-1) var(--sp-4);
		margin-top: var(--sp-2);
		font-size: var(--text-sm);
		color: var(--text-muted);
	}
	.last-error {
		margin-top: var(--sp-3);
		padding: var(--sp-2) var(--sp-3);
		background: var(--state-down-bg);
		border: 1px solid color-mix(in srgb, var(--state-down) 25%, transparent);
		border-radius: var(--r-md);
		color: var(--state-down);
		word-break: break-all;
	}

	.t-body {
		display: flex;
		flex-direction: column;
		gap: var(--sp-4);
		transition: opacity 0.15s;
	}
	.t-body.loading {
		opacity: 0.55;
	}

	.kpis {
		display: grid;
		grid-template-columns: repeat(auto-fit, minmax(150px, 1fr));
		gap: var(--sp-3);
	}
	.kpi {
		display: flex;
		flex-direction: column;
		gap: var(--sp-2);
		padding: var(--sp-3) var(--sp-4);
		background: var(--bg-surface);
		border: 1px solid var(--border);
		border-radius: var(--r-lg);
	}
	.kpi-label {
		font-size: var(--text-sm);
		color: var(--text-subtle);
	}
	.kpi-value {
		font-size: var(--text-xl);
		font-weight: 600;
		letter-spacing: -0.01em;
		font-variant-numeric: tabular-nums;
		color: var(--text-strong);
	}

	.hero-stats {
		display: flex;
		gap: var(--sp-5);
	}
	.hero-stats div {
		display: flex;
		flex-direction: column;
		align-items: flex-end;
	}
	.hero-stats span {
		font-size: var(--text-xs);
		color: var(--text-muted);
	}
	.hero-stats b {
		font-size: var(--text-md);
		font-weight: 600;
		color: var(--text-strong);
		font-variant-numeric: tabular-nums;
	}
	.chart-body {
		padding: var(--sp-3) var(--sp-3) var(--sp-2);
	}

	.strip-axis {
		display: flex;
		justify-content: space-between;
		margin-top: var(--sp-2);
		font-size: var(--text-xs);
		color: var(--text-muted);
	}

	.two-col {
		display: grid;
		grid-template-columns: minmax(0, 3fr) minmax(0, 2fr);
		gap: var(--sp-4);
		align-items: start;
	}
	@media (max-width: 1100px) {
		.two-col {
			grid-template-columns: 1fr;
		}
	}

	.nowrap {
		white-space: nowrap;
	}
	.open {
		color: var(--state-down);
	}
	.sev {
		font-size: var(--text-xs);
		font-weight: 600;
		text-transform: capitalize;
	}
	.sev-critical {
		color: var(--state-down);
	}
	.sev-warning {
		color: var(--state-degraded);
	}
	.sev-info {
		color: var(--accent);
	}
	.msg {
		max-width: 0;
		width: 100%;
	}
	.msg span {
		display: block;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
		font-size: var(--text-sm);
		color: var(--text-subtle);
	}
	.empty {
		color: var(--text-muted);
		font-size: var(--text-sm);
	}
	.info-table th {
		width: 40%;
	}
	.config {
		margin-top: var(--sp-3);
	}
	.config summary {
		cursor: pointer;
		font-size: var(--text-sm);
		color: var(--text-subtle);
	}
	.config pre {
		margin: var(--sp-2) 0 0;
		padding: var(--sp-3);
		background: var(--bg);
		border: 1px solid var(--border);
		border-radius: var(--r-md);
		overflow-x: auto;
		color: var(--text-subtle);
	}
	.target-row {
		cursor: pointer;
	}
	.target-link {
		color: var(--text);
		font-weight: 500;
	}
	@media (max-width: 768px) {
		.hero-stats {
			gap: var(--sp-3);
		}
		.range-picker {
			width: 100%;
			justify-content: space-between;
		}
		.range-picker button {
			flex: 1;
		}
	}
</style>
