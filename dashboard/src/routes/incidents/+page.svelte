<script lang="ts">
	import { goto } from '$app/navigation';
	import type { PageData } from './$types.js';
	import type { Incident } from '$lib/types.js';
	import { fmtDate, durationSince, durationBetween } from '$lib/utils/format.js';

	export let data: PageData;

	let openOnly = data.filters?.openOnly === '1';
	let severityFilter = data.filters?.severity ?? '';

	function applyFilters() {
		const params = new URLSearchParams();
		if (openOnly) params.set('open', '1');
		if (severityFilter) params.set('severity', severityFilter);
		goto(`/incidents?${params.toString()}`, { replaceState: true, keepFocus: true });
	}

	$: filtered = (data.incidents ?? []).filter((i: Incident) => {
		if (openOnly && i.closed_at) return false;
		if (severityFilter && i.severity !== severityFilter) return false;
		return true;
	});

	$: open = filtered.filter((i: Incident) => !i.closed_at);
	$: closed = filtered.filter((i: Incident) => !!i.closed_at);

	async function ackIncident(id: number) {
		await fetch(`/api/incidents/${id}/ack`, { method: 'POST' });
		window.location.reload();
	}
</script>

<svelte:head>
	<title>Incidents — Watchdog</title>
</svelte:head>

<div class="page-header">
	<h1>Incidents</h1>
</div>

{#if data.error}
	<div class="error-banner">{data.error}</div>
{/if}

<!-- Filters -->
<div class="filter-bar" style="margin-bottom: var(--sp-4);">
	<label class="filter-toggle text-sm text-subtle">
		<input type="checkbox" bind:checked={openOnly} onchange={applyFilters} />
		Open only
	</label>

	<select
		class="select"
		bind:value={severityFilter}
		onchange={applyFilters}
		aria-label="Filter by severity"
	>
		<option value="">All severities</option>
		<option value="critical">Critical</option>
		<option value="warning">Warning</option>
		<option value="info">Info</option>
	</select>

	<span class="text-xs text-muted">
		{filtered.length} incident{filtered.length !== 1 ? 's' : ''}
		{open.length > 0 ? ` · ${open.length} open` : ''}
	</span>
</div>

{#if open.length > 0}
	<div style="margin-bottom: var(--sp-4);">
		<div class="incidents-block">
			<div class="incidents-block-header">
				{open.length} open incident{open.length !== 1 ? 's' : ''}
			</div>
			<table class="data-table">
				<thead>
					<tr>
						<th>Opened</th>
						<th>Open for</th>
						<th>Target</th>
						<th>Kind</th>
						<th>Sev</th>
						<th>Message</th>
						<th>Notified</th>
						<th></th>
					</tr>
				</thead>
				<tbody>
					{#each open as inc}
						{@const target = data.targetMap?.[String(inc.target_id)]}
						<tr>
							<td class="text-sm text-muted">{fmtDate(inc.opened_at)}</td>
							<td class="num text-sm" style="color: var(--state-down)"
								>{durationSince(inc.opened_at)}</td
							>
							<td>
								{#if target}
									<a href="/t/{target.slug}" class="mono text-sm">{target.slug}</a>
								{:else}
									<span class="text-muted mono text-sm">#{inc.target_id}</span>
								{/if}
							</td>
							<td class="text-sm text-muted">{inc.kind}</td>
							<td><span class="sev-{inc.severity} text-xs font-semibold">{inc.severity}</span></td>
							<td style="max-width: 300px;">
								<span
									class="mono text-muted"
									style="font-size: 11px; display: block; white-space: nowrap; overflow: hidden; text-overflow: ellipsis;"
									title={inc.message}>{inc.message}</span
								>
							</td>
							<td class="text-sm text-muted"
								>{inc.notified ? 'Yes' : 'No'}{inc.suppressed_by ? ` · Suppressed` : ''}</td
							>
							<td>
								{#if !inc.ack_at}
									<button class="btn btn-sm btn-secondary" onclick={() => ackIncident(inc.id)}
										>Ack</button
									>
								{:else}
									<span class="text-xs text-muted">Acked by {inc.ack_by}</span>
								{/if}
							</td>
						</tr>
					{/each}
				</tbody>
			</table>
		</div>
	</div>
{:else if !openOnly}
	<p class="text-muted text-sm" style="margin-bottom: var(--sp-4);">No open incidents.</p>
{/if}

{#if closed.length > 0 && !openOnly}
	<div class="section-header" style="margin-bottom: var(--sp-3);">
		<span class="section-title text-muted">Closed ({closed.length})</span>
	</div>
	<table class="data-table">
		<thead>
			<tr>
				<th>Opened</th>
				<th>Duration</th>
				<th>Target</th>
				<th>Kind</th>
				<th>Sev</th>
				<th>Message</th>
				<th>Notified</th>
				<th>Acked by</th>
			</tr>
		</thead>
		<tbody>
			{#each closed as inc}
				{@const target = data.targetMap?.[String(inc.target_id)]}
				<tr>
					<td class="text-sm text-muted">{fmtDate(inc.opened_at)}</td>
					<td class="num text-sm">{durationBetween(inc.opened_at, inc.closed_at!)}</td>
					<td>
						{#if target}
							<a href="/t/{target.slug}" class="mono text-sm">{target.slug}</a>
						{:else}
							<span class="text-muted mono text-sm">#{inc.target_id}</span>
						{/if}
					</td>
					<td class="text-sm text-muted">{inc.kind}</td>
					<td><span class="sev-{inc.severity} text-xs">{inc.severity}</span></td>
					<td style="max-width: 300px;">
						<span
							class="mono text-muted"
							style="font-size: 11px; display: block; white-space: nowrap; overflow: hidden; text-overflow: ellipsis;"
							title={inc.message}>{inc.message}</span
						>
					</td>
					<td class="text-sm text-muted">{inc.notified ? 'Yes' : 'No'}</td>
					<td class="text-sm text-muted">{inc.ack_by ?? '—'}</td>
				</tr>
			{/each}
		</tbody>
	</table>
{/if}

{#if filtered.length === 0}
	<p class="text-muted text-sm" style="text-align: center; padding: 48px;">No incidents found.</p>
{/if}

<style>
	.page-header {
		margin-bottom: var(--sp-4);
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

	.sev-critical {
		color: var(--state-down);
	}
	.sev-warning {
		color: var(--state-degraded);
	}
	.sev-info {
		color: var(--accent);
	}

	.mono {
		font-family: var(--font-mono);
	}

	.font-semibold {
		font-weight: 600;
	}
</style>
