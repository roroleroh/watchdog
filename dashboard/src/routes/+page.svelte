<script lang="ts">
	import { goto } from '$app/navigation';
	import type { PageData } from './$types.js';
	import type { Target, TreeOwnerGroup } from '$lib/types.js';
	import {
		timeAgo,
		fmtLatency,
		durationSince,
		getLatencyMs,
		certDaysLeft,
		certClass,
		fmtUptime,
		uptimeClass
	} from '$lib/utils/format.js';
	import { onMount } from 'svelte';
	import Sparkline from '$lib/components/Sparkline.svelte';

	export let data: PageData;

	let searchInput: HTMLInputElement;
	let q = data.filters?.q ?? '';
	let ownerFilter = data.filters?.ownerFilter ?? '';
	let stateFilter = data.filters?.stateFilter ?? '';
	let typeFilter = data.filters?.typeFilter ?? '';
	let criticalOnly = data.filters?.criticalOnly ?? false;

	function applyFilters() {
		const params = new URLSearchParams();
		if (q) params.set('q', q);
		if (ownerFilter) params.set('owner', ownerFilter);
		if (stateFilter) params.set('state', stateFilter);
		if (typeFilter) params.set('type', typeFilter);
		if (criticalOnly) params.set('critical', '1');
		goto(`/?${params.toString()}`, { replaceState: true, keepFocus: true });
	}

	function filterTree(
		tree: TreeOwnerGroup[],
		q: string,
		owner: string,
		state: string,
		type: string,
		critOnly: boolean
	): TreeOwnerGroup[] {
		if (!tree) return [];
		const ql = q.toLowerCase();
		return tree
			.filter((g) => !owner || g.owner.slug === owner)
			.map((g) => ({
				...g,
				targets: g.targets
					.map((entry) => ({
						...entry,
						children: entry.children.filter((c) => matchTarget(c.target, ql, state, type, critOnly))
					}))
					.filter(
						(entry) =>
							matchTarget(entry.target, ql, state, type, critOnly) || entry.children.length > 0
					)
			}))
			.filter((g) => g.targets.length > 0);
	}

	function matchTarget(
		t: Target,
		ql: string,
		state: string,
		type: string,
		critOnly: boolean
	): boolean {
		if (ql && !t.name.toLowerCase().includes(ql) && !t.slug.toLowerCase().includes(ql))
			return false;
		if (state && t.state !== state) return false;
		if (type && t.type !== type) return false;
		if (critOnly && !t.tags?.includes('critical')) return false;
		return true;
	}

	$: filteredTree = filterTree(
		data.tree ?? [],
		q,
		ownerFilter,
		stateFilter,
		typeFilter,
		criticalOnly
	);

	$: allOwners = data.tree?.map((g) => ({ slug: g.owner.slug, name: g.owner.name })) ?? [];
	$: allTypes = [
		...new Set(
			(data.tree ?? []).flatMap((g) =>
				g.targets.flatMap((e) => [e.target.type, ...e.children.map((c) => c.target.type)])
			)
		)
	].sort();

	$: totalShown = filteredTree.reduce(
		(sum, g) => sum + g.targets.reduce((s2, e) => s2 + 1 + e.children.length, 0),
		0
	);

	let collapsed = new Set<string>();
	function toggleCollapse(ownerSlug: string) {
		if (collapsed.has(ownerSlug)) collapsed.delete(ownerSlug);
		else collapsed.add(ownerSlug);
		collapsed = new Set(collapsed);
	}

	async function ackIncident(id: number) {
		await fetch(`/api/incidents/${id}/ack`, { method: 'POST' });
		window.location.reload();
	}

	function stateLabel(s: string): string {
		const map: Record<string, string> = {
			up: 'Up',
			down: 'Down',
			degraded: 'Degraded',
			unknown: 'Unknown',
			paused: 'Paused',
			closed: 'Closed (outside opening hours)'
		};
		return map[s] ?? s;
	}

	function otherTags(t: Target): string[] {
		return (t.tags ?? []).filter((x) => x !== 'critical');
	}

	onMount(() => {
		function onKeydown(e: KeyboardEvent) {
			const tag = (e.target as HTMLElement).tagName;
			if (tag === 'INPUT' || tag === 'SELECT' || tag === 'TEXTAREA') return;
			if (e.key === '/') {
				e.preventDefault();
				searchInput?.focus();
			} else if ((e.key === 'j' || e.key === 'k') && !e.ctrlKey && !e.metaKey && !e.altKey) {
				// Rows are focusable and open on Enter; j/k just move focus between them.
				const rows = [...document.querySelectorAll<HTMLElement>('tr.target-row')];
				if (!rows.length) return;
				e.preventDefault();
				const i = rows.indexOf(document.activeElement as HTMLElement);
				const next = e.key === 'j' ? Math.min(i + 1, rows.length - 1) : Math.max(i - 1, 0);
				rows[i < 0 ? 0 : next].focus();
			}
		}
		window.addEventListener('keydown', onKeydown);
		return () => window.removeEventListener('keydown', onKeydown);
	});
</script>

<svelte:head>
	<title>Overview — Watchdog</title>
</svelte:head>

{#if data.error}
	<div class="error-banner">
		<svg
			width="14"
			height="14"
			viewBox="0 0 24 24"
			fill="none"
			stroke="currentColor"
			stroke-width="2"
			aria-hidden="true"
		>
			<circle cx="12" cy="12" r="10" /><line x1="12" y1="8" x2="12" y2="12" />
			<line x1="12" y1="16" x2="12.01" y2="16" />
		</svg>
		API unreachable: {data.error}
	</div>
{/if}

<!-- State counts strip -->
{#if data.summary}
	<div class="state-counts">
		<div class="state-count-item">
			<span class="state-count-num">{totalShown}</span>
			<span class="state-count-label">Targets</span>
		</div>
		{#each [{ key: 'up', label: 'Up' }, { key: 'down', label: 'Down' }, { key: 'degraded', label: 'Degraded' }, { key: 'unknown', label: 'Unknown' }, { key: 'paused', label: 'Paused' }, { key: 'closed', label: 'Closed' }] as item}
			{@const count = (data.summary.state_counts as Record<string, number>)[item.key] ?? 0}
			{#if count > 0 || ['up', 'down', 'degraded'].includes(item.key)}
				<div class="state-count-item">
					<span
						class="state-count-num {item.key} {count > 0 ? 'nonzero' : ''}"
						aria-label="{count} {item.label}">{count}</span
					>
					<span class="state-count-label">{item.label}</span>
				</div>
			{/if}
		{/each}
	</div>
{/if}

<!-- Open incidents block -->
{#if data.incidents?.length}
	<div>
		<div class="incidents-block">
			<div class="incidents-block-header">
				<svg
					width="14"
					height="14"
					viewBox="0 0 24 24"
					fill="none"
					stroke="currentColor"
					stroke-width="2"
					aria-hidden="true"
				>
					<circle cx="12" cy="12" r="10" /><line x1="12" y1="8" x2="12" y2="12" />
					<line x1="12" y1="16" x2="12.01" y2="16" />
				</svg>
				{data.incidents.length} open incident{data.incidents.length !== 1 ? 's' : ''}
				{#if data.hiddenIncidents}
					<span class="hidden-note"
						>+ {data.hiddenIncidents} from devices outside opening hours (hidden)</span
					>
				{/if}
			</div>
			<table class="data-table inc-table">
				<thead>
					<tr>
						<th>Sev</th>
						<th>Target</th>
						<th>Message</th>
						<th>Open for</th>
						<th>Status</th>
						<th></th>
					</tr>
				</thead>
				<tbody>
					{#each data.incidents as inc}
						{@const target = data.targetMap?.[String(inc.target_id)]}
						<tr>
							<td>
								<span class="sev-badge sev-{inc.severity}">{inc.severity}</span>
							</td>
							<td>
								{#if target}
									<a href="/t/{target.slug}" class="text-mono text-sm">{target.slug}</a>
								{:else}
									<span class="text-muted text-mono text-sm">#{inc.target_id}</span>
								{/if}
							</td>
							<td style="max-width: 300px; overflow: hidden;">
								<span
									class="mono text-muted"
									style="font-size: 11px; display: block; white-space: nowrap; overflow: hidden; text-overflow: ellipsis;"
									title={inc.message}>{inc.message}</span
								>
							</td>
							<td class="num text-sm">{durationSince(inc.opened_at)}</td>
							<td class="text-sm text-muted">
								{inc.notified ? 'Notified' : '—'}{inc.ack_by ? ' · Acked' : ''}
							</td>
							<td>
								{#if !inc.ack_at}
									<button class="btn btn-sm btn-secondary" onclick={() => ackIncident(inc.id)}>
										Ack
									</button>
								{:else}
									<span class="text-xs text-muted">Acked</span>
								{/if}
							</td>
						</tr>
					{/each}
				</tbody>
			</table>
		</div>
	</div>
{/if}

<!-- Filter bar -->
<div class="filter-bar">
	<div class="search-wrap">
		<svg
			width="14"
			height="14"
			viewBox="0 0 24 24"
			fill="none"
			stroke="currentColor"
			stroke-width="2"
			aria-hidden="true"
		>
			<circle cx="11" cy="11" r="8" /><line x1="21" y1="21" x2="16.65" y2="16.65" />
		</svg>
		<input
			bind:this={searchInput}
			type="search"
			class="input"
			placeholder="Search targets… (/)"
			bind:value={q}
			oninput={applyFilters}
			aria-label="Search targets"
		/>
	</div>

	<select
		class="select"
		bind:value={ownerFilter}
		onchange={applyFilters}
		aria-label="Filter by owner"
	>
		<option value="">All owners</option>
		{#each allOwners as o}
			<option value={o.slug}>{o.name}</option>
		{/each}
	</select>

	<select
		class="select"
		bind:value={stateFilter}
		onchange={applyFilters}
		aria-label="Filter by state"
	>
		<option value="">All states</option>
		<option value="up">Up</option>
		<option value="down">Down</option>
		<option value="degraded">Degraded</option>
		<option value="unknown">Unknown</option>
		<option value="paused">Paused</option>
	</select>

	<select
		class="select"
		bind:value={typeFilter}
		onchange={applyFilters}
		aria-label="Filter by type"
	>
		<option value="">All types</option>
		{#each allTypes as t}
			<option value={t}>{t}</option>
		{/each}
	</select>

	<label class="filter-toggle text-sm text-subtle">
		<input type="checkbox" bind:checked={criticalOnly} onchange={applyFilters} />
		Critical only
	</label>
</div>

<!-- Main table -->
<div class="table-wrap">
	<table class="data-table main-table" aria-label="Monitoring targets">
		<thead>
			<tr>
				<th style="width:28px"></th>
				<th>Name</th>
				<th>Type</th>
				<th>Tags</th>
				<th style="width:140px; display: table-cell;" class="col-sparkline">Latency 24h</th>
				<th class="num" style="width:80px">Latency</th>
				<th class="num" style="width:70px">24h</th>
				<th class="num" style="width:70px">30d</th>
				<th class="num" style="width:65px">Cert</th>
				<th style="width:90px">Checked</th>
			</tr>
		</thead>
		<tbody>
			{#each filteredTree as group (group.owner.slug)}
				<tr class="group-header">
					<td colspan="10">
						<button
							class="group-toggle"
							onclick={() => toggleCollapse(group.owner.slug)}
							aria-expanded={!collapsed.has(group.owner.slug)}
							aria-label="Toggle {group.owner.name}"
						>
							<svg
								width="10"
								height="10"
								viewBox="0 0 10 10"
								fill="none"
								stroke="currentColor"
								stroke-width="2"
								style="transform: rotate({collapsed.has(group.owner.slug)
									? '-90deg'
									: '0deg'}); transition: transform 0.15s"
								aria-hidden="true"
							>
								<polyline points="1,3 5,7 9,3" />
							</svg>
							{group.owner.name}
						</button>
					</td>
				</tr>

				{#if !collapsed.has(group.owner.slug)}
					{#each group.targets as entry (entry.target.id)}
						<tr
							class="target-row"
							tabindex="0"
							onclick={() => goto(`/t/${entry.target.slug}`)}
							onkeydown={(e) => e.key === 'Enter' && goto(`/t/${entry.target.slug}`)}
						>
							<td>
								<span
									class="state-dot {entry.target.state}"
									aria-label="State: {stateLabel(entry.target.state)}"
									title={stateLabel(entry.target.state)}
								></span>
							</td>
							<td>
								<div class="name-cell">
									<a
										href="/t/{entry.target.slug}"
										class="target-link"
										onclick={(e) => e.stopPropagation()}>{entry.target.name}</a
									>
									<span class="mono text-muted" style="font-size: 11px;">{entry.target.slug}</span>
								</div>
							</td>
							<td class="text-muted text-sm">{entry.target.type}</td>
							<td>
								<div class="tags-cell">
									{#if entry.target.tags?.includes('critical')}
										<span class="tag critical">critical</span>
									{/if}
									{#each otherTags(entry.target).slice(0, 1) as tag}
										<span class="tag" title={otherTags(entry.target).join(', ')}>{tag}</span>
									{/each}
									{#if otherTags(entry.target).length > 1}
										<span class="tag-more" title={otherTags(entry.target).join(', ')}
											>+{otherTags(entry.target).length - 1}</span
										>
									{/if}
								</div>
							</td>
							<td class="col-sparkline">
								<Sparkline values={entry.stats?.latency_24h ?? []} />
							</td>
							<td class="num text-sm">
								{#if entry.target.state !== 'paused' && getLatencyMs(entry.target.last_result) > 0}
									{fmtLatency(getLatencyMs(entry.target.last_result))}
								{:else}
									<span class="text-muted">—</span>
								{/if}
							</td>
							<td class="num text-sm {uptimeClass(entry.stats?.uptime_24h)}">
								{fmtUptime(entry.stats?.uptime_24h)}
							</td>
							<td class="num text-sm {uptimeClass(entry.stats?.uptime_30d)}">
								{fmtUptime(entry.stats?.uptime_30d)}
							</td>
							<td class="num text-sm">
								{#if certDaysLeft(entry.target) != null}
									<span class={certClass(certDaysLeft(entry.target)!)}
										>{certDaysLeft(entry.target)}d</span
									>
								{:else}
									<span class="text-muted">—</span>
								{/if}
							</td>
							<td class="text-sm text-muted">{timeAgo(entry.target.last_check_at)}</td>
						</tr>

						{#each entry.children as child (child.target.id)}
							<tr
								class="child-row target-row"
								tabindex="0"
								onclick={() => goto(`/t/${child.target.slug}`)}
								onkeydown={(e) => e.key === 'Enter' && goto(`/t/${child.target.slug}`)}
							>
								<td>
									<span
										class="state-dot {child.target.state}"
										aria-label="State: {stateLabel(child.target.state)}"
										title={stateLabel(child.target.state)}
									></span>
								</td>
								<td>
									<div class="name-cell">
										<a
											href="/t/{child.target.slug}"
											class="target-link"
											onclick={(e) => e.stopPropagation()}>{child.target.name}</a
										>
										<span class="mono text-muted" style="font-size: 11px;">{child.target.slug}</span
										>
									</div>
								</td>
								<td class="text-muted text-sm">{child.target.type}</td>
								<td>
									<div class="tags-cell">
										{#if child.target.tags?.includes('critical')}
											<span class="tag critical">critical</span>
										{/if}
									</div>
								</td>
								<td class="col-sparkline">
									<Sparkline values={child.stats?.latency_24h ?? []} />
								</td>
								<td class="num text-sm">
									{#if child.target.state !== 'paused' && getLatencyMs(child.target.last_result) > 0}
										{fmtLatency(getLatencyMs(child.target.last_result))}
									{:else}
										<span class="text-muted">—</span>
									{/if}
								</td>
								<td class="num text-sm {uptimeClass(child.stats?.uptime_24h)}">
									{fmtUptime(child.stats?.uptime_24h)}
								</td>
								<td class="num text-sm {uptimeClass(child.stats?.uptime_30d)}">
									{fmtUptime(child.stats?.uptime_30d)}
								</td>
								<td class="num text-sm">
									{#if certDaysLeft(child.target) != null}
										<span class={certClass(certDaysLeft(child.target)!)}
											>{certDaysLeft(child.target)}d</span
										>
									{:else}
										<span class="text-muted">—</span>
									{/if}
								</td>
								<td class="text-sm text-muted">{timeAgo(child.target.last_check_at)}</td>
							</tr>
						{/each}
					{/each}
				{/if}
			{:else}
				<tr>
					<td colspan="10" class="empty-state">
						{#if data.error}
							API unreachable
						{:else}
							No targets match the current filters
						{/if}
					</td>
				</tr>
			{/each}
		</tbody>
	</table>
</div>

<style>
	.table-wrap {
		overflow-x: auto;
		background: var(--bg-surface);
		border: 1px solid var(--border);
		border-top: none;
		border-radius: 0 0 var(--r-lg) var(--r-lg);
	}

	.hidden-note {
		margin-left: auto;
		font-weight: 400;
		color: var(--text-muted);
	}

	@media (max-width: 768px) {
		/* Phone: keep state, name, latency and 24h uptime. */
		.main-table :global(th:nth-child(n + 3):not(:nth-child(6)):not(:nth-child(7))),
		.main-table :global(td:nth-child(n + 3):not(:nth-child(6)):not(:nth-child(7))) {
			display: none;
		}
		.name-cell {
			min-width: 0;
		}
		.name-cell .mono {
			display: none;
		}
		/* Incidents: severity, target, open-for, ack. */
		.inc-table :global(th:nth-child(3)),
		.inc-table :global(td:nth-child(3)),
		.inc-table :global(th:nth-child(5)),
		.inc-table :global(td:nth-child(5)) {
			display: none;
		}
		.inc-table :global(a) {
			word-break: break-all;
		}
	}

	.target-row {
		cursor: pointer;
	}

	.target-link {
		color: var(--text);
		font-weight: 500;
		font-size: var(--text-base);
		text-decoration: none;
	}

	.target-link:hover {
		color: var(--accent);
		text-decoration: none;
	}

	.name-cell {
		display: flex;
		flex-direction: column;
		gap: 1px;
		min-width: 160px;
	}

	.tags-cell {
		display: flex;
		gap: 4px;
		flex-wrap: nowrap;
		align-items: center;
		white-space: nowrap;
	}

	.tags-cell .tag:not(.critical) {
		max-width: 110px;
		overflow: hidden;
		text-overflow: ellipsis;
	}

	.tag-more {
		font-size: 11px;
		color: var(--text-muted);
		font-variant-numeric: tabular-nums;
	}

	.group-toggle {
		background: none;
		border: none;
		cursor: pointer;
		display: flex;
		align-items: center;
		gap: 6px;
		font-size: var(--text-sm);
		font-weight: 600;
		color: var(--text-subtle);
		padding: 0;
		font-family: var(--font-sans);
	}

	.group-toggle:hover {
		color: var(--text-subtle);
	}

	.sev-badge {
		display: inline-flex;
		padding: 1px 5px;
		border-radius: 3px;
		font-size: 11px;
		font-weight: 600;
		text-transform: capitalize;
		border-radius: 999px;
		padding: 1px 8px;
	}

	.sev-critical {
		background: var(--state-down-bg);
		color: var(--state-down);
	}

	.sev-warning {
		background: var(--state-degraded-bg);
		color: var(--state-degraded);
	}

	.sev-info {
		background: var(--accent-dim);
		color: var(--accent);
	}

	.cert-crit {
		color: var(--cert-crit);
		font-weight: 600;
	}
	.cert-warn {
		color: var(--cert-warn);
	}

	.filter-toggle {
		display: flex;
		align-items: center;
		gap: 6px;
		cursor: pointer;
		user-select: none;
	}

	.filter-toggle input {
		accent-color: var(--accent);
	}

	.empty-state {
		text-align: center;
		padding: 48px;
		color: var(--text-muted);
		font-size: var(--text-sm);
	}

	.mono {
		font-family: var(--font-mono);
	}

	@media (max-width: 900px) {
		.col-sparkline {
			display: none;
		}
	}
</style>
