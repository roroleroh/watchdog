<script lang="ts">
	import { goto } from '$app/navigation';
	import type { PageData } from './$types.js';
	import { timeAgo, fmtLatency, getLatencyMs } from '$lib/utils/format.js';

	export let data: PageData;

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

	function certDaysLeft(t: {
		last_result?: { info?: Record<string, unknown> };
		info?: Record<string, unknown>;
	}): number | null {
		const v = t.last_result?.info?.tls_days_left ?? t.info?.tls_days_left;
		return typeof v === 'number' ? v : null;
	}

	function certClass(days: number): string {
		if (days < 3) return 'cert-crit';
		if (days < 14) return 'cert-warn';
		return '';
	}
</script>

<svelte:head>
	<title>{data.owner.name} — Watchdog</title>
</svelte:head>

<div style="margin-bottom: var(--sp-6);">
	<div class="text-muted text-sm" style="margin-bottom: var(--sp-2);">
		<a href="/owners">Owners</a> /
	</div>
	<h1>{data.owner.name}</h1>
	<span class="text-muted text-sm">{data.owner.kind}</span>
</div>

<!-- State counts -->
<div class="state-counts" style="padding: var(--sp-3) 0; margin-bottom: var(--sp-4);">
	{#each [{ key: 'up', label: 'Up' }, { key: 'down', label: 'Down' }, { key: 'degraded', label: 'Degraded' }, { key: 'unknown', label: 'Unknown' }] as item}
		{@const count = (data.counts as Record<string, number>)[item.key] ?? 0}
		<div class="state-count-item">
			<span class="state-count-num {item.key} {count > 0 ? 'nonzero' : ''}">{count}</span>
			<span class="state-count-label">{item.label}</span>
		</div>
	{/each}
</div>

<!-- Target table -->
<table class="data-table">
	<thead>
		<tr>
			<th></th>
			<th>Name</th>
			<th>Type</th>
			<th>Tags</th>
			<th class="num">Latency</th>
			<th class="num">Cert</th>
			<th>Checked</th>
		</tr>
	</thead>
	<tbody>
		{#each data.tree as entry}
			<tr class="target-row" onclick={() => goto(`/t/${entry.target.slug}`)}>
				<td>
					<span class="state-dot {entry.target.state}" title={stateLabel(entry.target.state)}
					></span>
				</td>
				<td>
					<div style="display: flex; flex-direction: column; gap: 1px;">
						<a
							href="/t/{entry.target.slug}"
							onclick={(e) => e.stopPropagation()}
							style="font-weight: 500; color: var(--text); text-decoration: none;"
							>{entry.target.name}</a
						>
						<span style="font-family: var(--font-mono); font-size: 11px; color: var(--text-muted);"
							>{entry.target.slug}</span
						>
					</div>
				</td>
				<td class="text-muted text-sm">{entry.target.type}</td>
				<td>
					<div style="display: flex; gap: 4px;">
						{#if entry.target.tags?.includes('critical')}
							<span class="tag critical">critical</span>
						{/if}
					</div>
				</td>
				<td class="num text-sm">
					{#if getLatencyMs(entry.target.last_result) > 0}
						{fmtLatency(getLatencyMs(entry.target.last_result))}
					{:else}—{/if}
				</td>
				<td class="num text-sm">
					{#if certDaysLeft(entry.target) != null}
						<span class={certClass(certDaysLeft(entry.target)!)}>{certDaysLeft(entry.target)}d</span
						>
					{:else}—{/if}
				</td>
				<td class="text-sm text-muted">{timeAgo(entry.target.last_check_at)}</td>
			</tr>

			{#each entry.children as child}
				<tr class="child-row target-row" onclick={() => goto(`/t/${child.target.slug}`)}>
					<td><span class="state-dot {child.target.state}"></span></td>
					<td>
						<div style="display: flex; flex-direction: column; gap: 1px;">
							<a
								href="/t/{child.target.slug}"
								onclick={(e) => e.stopPropagation()}
								style="color: var(--text); text-decoration: none;">{child.target.name}</a
							>
							<span
								style="font-family: var(--font-mono); font-size: 11px; color: var(--text-muted);"
								>{child.target.slug}</span
							>
						</div>
					</td>
					<td class="text-muted text-sm">{child.target.type}</td>
					<td></td>
					<td class="num text-sm">
						{#if getLatencyMs(child.target.last_result) > 0}
							{fmtLatency(getLatencyMs(child.target.last_result))}
						{:else}—{/if}
					</td>
					<td class="num text-sm">—</td>
					<td class="text-sm text-muted">{timeAgo(child.target.last_check_at)}</td>
				</tr>
			{/each}
		{/each}
	</tbody>
</table>

<style>
	.target-row {
		cursor: pointer;
	}
	.cert-crit {
		color: var(--cert-crit);
		font-weight: 600;
	}
	.cert-warn {
		color: var(--cert-warn);
	}
</style>
