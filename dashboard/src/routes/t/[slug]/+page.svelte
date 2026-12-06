<script lang="ts">
	import { goto } from '$app/navigation';
	import type { PageData } from './$types.js';
	import {
		timeAgo,
		fmtLatency,
		fmtPct,
		fmtMetric,
		metricUnit,
		durationSince,
		uptimeWindowLabel,
		uptimeColor,
		fmtDate,
		getLatencyMs
	} from '$lib/utils/format.js';

	export let data: PageData;

	const target = data.target;
	const owner = data.owner;
	const parent = data.parent;

	function stateLabel(s: string): string {
		const map: Record<string, string> = {
			up: 'Up',
			down: 'Down',
			degraded: 'Degraded',
			unknown: 'Unknown',
			paused: 'Paused'
		};
		return map[s] ?? s;
	}

	function setRange(r: string) {
		goto(`/t/${target.slug}?range=${r}`);
	}

	// Daily bar colour: ≥99.9% fine, ≥99% amber, below red; no checks that day = muted.
	function dayColor(pct: number | null): string {
		if (pct === null) return 'unknown';
		if (pct >= 99.9) return 'up';
		if (pct >= 99) return 'degraded';
		return 'down';
	}

	function fmtDayPct(pct: number): string {
		return pct >= 99.995 ? '100%' : `${pct.toFixed(2)}%`;
	}

	// uPlot is typed loosely to avoid bundling its full type definitions.
	// Charts are created in a Svelte action so each one mounts/destroys with its element.
	type UPlotCtor = new (
		opts: Record<string, unknown>,
		data: unknown[],
		target: HTMLElement
	) => { setSize: (sz: { width: number; height: number }) => void };

	// Shared promise so uPlot CSS is imported only once
	let uplotPromise: Promise<UPlotCtor | null> | null = null;

	function loadUPlot(): Promise<UPlotCtor | null> {
		if (!uplotPromise) {
			uplotPromise = import('uplot')
				.then((mod) => {
					import('uplot/dist/uPlot.min.css').catch(() => {});
					return ((mod as any).default ?? (mod as any)) as UPlotCtor;
				})
				.catch((e) => {
					console.error('uPlot load failed', e);
					return null;
				});
		}
		return uplotPromise;
	}

	// Svelte action: initializes a uPlot chart inside `el` for metric `name`.
	const CHART_H = 120;

	function initChart(el: HTMLElement, name: string) {
		let ro: ResizeObserver | null = null;

		loadUPlot().then((UPlot) => {
			if (!UPlot || !el.isConnected) return;
			const series = data.metrics[name] ?? [];
			if (series.length < 2) return;

			const xs = series.map((p: { ts: number; value: number }) => p.ts);
			const ys = series.map((p: { ts: number; value: number }) => p.value);

			const isDark =
				!document.documentElement.getAttribute('data-theme')?.includes('light') &&
				!window.matchMedia('(prefers-color-scheme: light)').matches;

			const textColor = isDark ? '#8892a4' : '#5a6475';
			const gridColor = isDark ? '#1c1f29' : '#e3e7ed';
			const seriesColor = '#4b8ef0';

			const opts: Record<string, any> = {
				width: el.offsetWidth || 380,
				height: CHART_H,
				cursor: { sync: { key: 'wd-charts' } },
				legend: { show: false },
				axes: [
					{
						stroke: textColor,
						grid: { stroke: gridColor, width: 1 },
						ticks: { stroke: gridColor, size: 4 },
						size: 22,
						font: '11px Inter, system-ui'
					},
					{
						stroke: textColor,
						grid: { stroke: gridColor, width: 1 },
						size: 58,
						font: '11px Inter, system-ui',
						// Unit-aware tick labels ("1.2 KB", "250ms") so wide values aren't clipped.
						values: (_u: unknown, splits: number[]) => splits.map((v) => fmtMetric(name, v))
					}
				],
				series: [
					{},
					{
						stroke: seriesColor,
						fill: seriesColor + '20',
						width: 1.5,
						spanGaps: false
					}
				],
				scales: { x: { time: true } }
			};

			// Replace placeholder with the uPlot canvas
			el.innerHTML = '';
			const chart = new UPlot(opts, [xs, ys], el);

			ro = new ResizeObserver(() => {
				chart.setSize({ width: el.offsetWidth, height: CHART_H });
			});
			ro.observe(el);
		});

		return {
			destroy() {
				ro?.disconnect();
			}
		};
	}

	// Info keys from last_result
	$: infoEntries = Object.entries(target.last_result?.info ?? target.info ?? {});
	$: metricEntries = Object.entries(target.last_result?.metrics ?? {});

	// Uptime map
	$: uptimeMap = Object.fromEntries(
		(data.uptime ?? []).map((u) => [uptimeWindowLabel(u.window), u])
	);
</script>

<svelte:head>
	<title>{target.name} — Watchdog</title>
</svelte:head>

<!-- Target header -->
<div
	class="target-header"
	style="margin: calc(-1 * var(--sp-6)); margin-bottom: 0; padding: var(--sp-5) var(--sp-6);"
>
	<div class="target-breadcrumb">
		<a href="/">Overview</a>
		{#if parent}
			/ <a href="/t/{parent.slug}">{parent.name}</a>
		{/if}
		{#if owner}
			/ <a href="/owners/{owner.slug}">{owner.name}</a>
		{/if}
	</div>

	<div class="target-name">
		<span class="state-dot {target.state} large" aria-label="State: {stateLabel(target.state)}"
		></span>
		{target.name}
		{#each target.tags ?? [] as tag}
			<span class="tag {tag === 'critical' ? 'critical' : ''}">{tag}</span>
		{/each}
	</div>

	<div class="target-meta">
		<span class="mono text-muted" style="font-size: 12px;">{target.slug}</span>
		<span class="dot-sep">·</span>
		<span>{target.type}</span>
		<span class="dot-sep">·</span>
		<span style="color: var(--state-{target.state})">{stateLabel(target.state)}</span>
		{#if target.state_since}
			<span class="text-muted"
				>since {fmtDate(target.state_since)} ({durationSince(target.state_since)})</span
			>
		{/if}
		{#if owner}
			<span class="dot-sep">·</span>
			<a href="/owners/{owner.slug}">{owner.name}</a>
		{/if}
		{#if target.last_check_at}
			<span class="dot-sep">·</span>
			<span class="text-muted">Checked {timeAgo(target.last_check_at)}</span>
		{/if}
	</div>

	{#if target.last_result?.error}
		<div class="last-error mono text-sm" title="Last error">
			{target.last_result.error}
		</div>
	{/if}
</div>

<div style="padding: var(--sp-6);">
	<!-- 90-day uptime strip -->
	{#if data.daily?.length}
		<section style="margin-bottom: var(--sp-6);">
			<div class="section-header">
				<span class="section-title">90-day history</span>
			</div>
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
		</section>
	{/if}

	<!-- Uptime numbers -->
	{#if data.uptime?.length}
		<section style="margin-bottom: var(--sp-6);">
			<div class="uptime-nums">
				{#each ['24h', '7d', '30d', '90d'] as window}
					{@const u = uptimeMap[window]}
					{#if u}
						<div class="uptime-num-item">
							<span
								class="uptime-num-pct {uptimeColor(u.uptime_pct) !== 'up'
									? uptimeColor(u.uptime_pct)
									: ''}"
							>
								{fmtPct(u.uptime_pct)}
							</span>
							<span class="uptime-num-label">{window}</span>
						</div>
					{/if}
				{/each}
			</div>
		</section>
	{/if}

	<!-- Range picker + metrics -->
	{#if data.metricNames.length > 0}
		<section style="margin-bottom: var(--sp-6);">
			<div class="section-header">
				<span class="section-title">Metrics</span>
				<div class="range-picker" role="group" aria-label="Time range">
					{#each ['1h', '6h', '24h', '7d', '30d', '90d'] as r}
						<button
							class:active={data.range === r}
							onclick={() => setRange(r)}
							aria-pressed={data.range === r}>{r}</button
						>
					{/each}
				</div>
			</div>

			<div class="metric-grid">
				{#each data.metricNames as name}
					<div class="metric-card">
						<div class="metric-card-header">
							<span>{name.replace(/_/g, ' ')}</span>
							<span class="metric-card-unit">{metricUnit(name)}</span>
						</div>
						<div class="metric-card-chart" use:initChart={name}>
							<div class="chart-placeholder" aria-hidden="true"></div>
						</div>
					</div>
				{/each}
			</div>
		</section>
	{/if}

	<!-- Current metrics -->
	{#if metricEntries.length > 0}
		<section style="margin-bottom: var(--sp-6);">
			<div class="section-header">
				<span class="section-title">Current values</span>
			</div>
			<table class="info-table">
				<tbody>
					{#each metricEntries as [key, val]}
						<tr>
							<th>{key}</th>
							<td class="num">{fmtMetric(key, val as number)}</td>
						</tr>
					{/each}
				</tbody>
			</table>
		</section>
	{/if}

	<!-- Info -->
	{#if infoEntries.length > 0}
		<section style="margin-bottom: var(--sp-6);">
			<div class="section-header">
				<span class="section-title">Info</span>
			</div>
			<table class="info-table">
				<tbody>
					{#each infoEntries as [key, val]}
						<tr>
							<th>{key}</th>
							<td class="mono text-sm">
								{#if key === 'tls_days_left' && typeof val === 'number'}
									<span class={val < 3 ? 'cert-crit' : val < 14 ? 'cert-warn' : ''}>
										{val} days
									</span>
								{:else if typeof val === 'object'}
									{JSON.stringify(val)}
								{:else}
									{val}
								{/if}
							</td>
						</tr>
					{/each}
				</tbody>
			</table>
		</section>
	{/if}

	<!-- Config -->
	<section style="margin-bottom: var(--sp-6);">
		<div class="section-header">
			<span class="section-title">Config</span>
		</div>
		<pre class="config-json mono text-sm">{JSON.stringify(target.config, null, 2)}</pre>
	</section>

	<!-- Children -->
	{#if data.children?.length}
		<section style="margin-bottom: var(--sp-6);">
			<div class="section-header">
				<span class="section-title">Children ({data.children.length})</span>
			</div>
			<table class="data-table">
				<thead>
					<tr>
						<th></th>
						<th>Name</th>
						<th>Type</th>
						<th>Latency</th>
						<th>Checked</th>
					</tr>
				</thead>
				<tbody>
					{#each data.children as child}
						<tr class="target-row" onclick={() => goto(`/t/${child.slug}`)}>
							<td><span class="state-dot {child.state}"></span></td>
							<td
								><a href="/t/{child.slug}" onclick={(e) => e.stopPropagation()} class="target-link"
									>{child.name}</a
								></td
							>
							<td class="text-muted text-sm">{child.type}</td>
							<td class="num text-sm">
								{#if getLatencyMs(child.last_result) > 0}
									{fmtLatency(getLatencyMs(child.last_result))}
								{:else}—{/if}
							</td>
							<td class="text-sm text-muted">{timeAgo(child.last_check_at)}</td>
						</tr>
					{/each}
				</tbody>
			</table>
		</section>
	{/if}

	<!-- Incidents -->
	{#if data.incidents?.length}
		<section>
			<div class="section-header">
				<span class="section-title">Incidents</span>
			</div>
			<table class="data-table">
				<thead>
					<tr>
						<th>Opened</th>
						<th>Duration</th>
						<th>Kind</th>
						<th>Severity</th>
						<th>Message</th>
						<th>Status</th>
					</tr>
				</thead>
				<tbody>
					{#each data.incidents.slice(0, 50) as inc}
						<tr>
							<td class="text-sm text-muted">{fmtDate(inc.opened_at)}</td>
							<td class="num text-sm">
								{#if inc.closed_at}
									{durationSince(inc.opened_at)}
								{:else}
									<span style="color: var(--state-down)">{durationSince(inc.opened_at)}</span>
								{/if}
							</td>
							<td class="text-sm">{inc.kind}</td>
							<td>
								<span class="sev-{inc.severity}" style="font-size: 11px; font-weight: 600;"
									>{inc.severity}</span
								>
							</td>
							<td style="max-width: 320px;">
								<span
									class="mono text-muted"
									style="font-size: 11px; display: block; white-space: nowrap; overflow: hidden; text-overflow: ellipsis;"
									title={inc.message}>{inc.message}</span
								>
							</td>
							<td class="text-sm text-muted">
								{inc.closed_at ? 'Closed' : 'Open'}
								{inc.ack_by ? ` · Acked by ${inc.ack_by}` : ''}
							</td>
						</tr>
					{/each}
				</tbody>
			</table>
		</section>
	{/if}
</div>

<style>
	.state-dot.large {
		width: 12px;
		height: 12px;
	}

	.dot-sep {
		color: var(--text-muted);
		margin: 0 2px;
	}

	.last-error {
		margin-top: var(--sp-2);
		padding: var(--sp-2) var(--sp-3);
		background: var(--state-down-bg);
		border: 1px solid rgba(239, 68, 68, 0.2);
		border-radius: var(--r-sm);
		color: var(--state-down);
		word-break: break-all;
	}

	.chart-placeholder {
		width: 100%;
		height: 120px;
		background: var(--bg-active);
		border-radius: 2px;
		opacity: 0.4;
	}

	.config-json {
		background: var(--bg-hover);
		border: 1px solid var(--border);
		border-radius: var(--r-md);
		padding: var(--sp-3) var(--sp-4);
		overflow-x: auto;
		color: var(--text-subtle);
		margin: 0;
	}

	.target-row {
		cursor: pointer;
	}

	.target-link {
		color: var(--text);
		font-weight: 500;
		text-decoration: none;
	}

	.target-link:hover {
		color: var(--accent);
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

	.cert-crit {
		color: var(--cert-crit);
		font-weight: 600;
	}
	.cert-warn {
		color: var(--cert-warn);
	}
</style>
