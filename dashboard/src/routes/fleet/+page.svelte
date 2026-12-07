<script lang="ts">
	import type { PageData } from './$types.js';
	import type { Target } from '$lib/types.js';
	import { timeAgo } from '$lib/utils/format.js';

	let { data }: { data: PageData } = $props();

	const LABEL: Record<string, string> = {
		up: 'Online',
		degraded: 'Needs attention',
		down: 'Offline',
		unknown: 'No data yet',
		paused: 'Paused',
		closed: 'Closed'
	};

	const m = (t: Target, k: string): number | undefined => {
		const v = t.last_result?.metrics?.[k];
		return typeof v === 'number' ? v : undefined;
	};
	const info = (t: Target, k: string): string | undefined => {
		const v = t.last_result?.info?.[k] ?? t.info?.[k] ?? (t.config as Record<string, unknown>)?.[k];
		return v == null || v === '' ? undefined : String(v);
	};

	const ERRORS: Record<string, string> = {
		bt_connect_failed: 'Bluetooth connection failed',
		paper_out: 'Out of paper',
		cover_open: 'Cover open',
		offline: 'Offline'
	};
	const errText = (e: string) => ERRORS[e] ?? e.replace(/_/g, ' ');

	/** RustDesk ID: reported by the app (info.rustdesk_id) or set on the target's config. */
	const rustdeskId = (t: Target) => info(t, 'rustdesk_id')?.replace(/\s+/g, '');

	function wifiBars(rssi: number | undefined): number {
		if (rssi === undefined) return 0;
		if (rssi >= -55) return 4;
		if (rssi >= -67) return 3;
		if (rssi >= -75) return 2;
		return 1;
	}

	function printerName(p: Target, parent: Target): string {
		const n = info(p, 'name');
		if (n) return n;
		const short = p.slug.startsWith(parent.slug + '-')
			? p.slug.slice(parent.slug.length + 1)
			: p.slug;
		return short.replace(/^printer-([0-9a-f]{4})[0-9a-f]+$/i, 'Printer $1');
	}

	let copied = $state<string | null>(null);
	async function copy(id: string) {
		try {
			await navigator.clipboard.writeText(id);
			copied = id;
			setTimeout(() => (copied = null), 1500);
		} catch {
			/* clipboard unavailable (http) — ignore */
		}
	}

	let total = $derived(data.groups.reduce((n, g) => n + g.devices.length, 0));
	let online = $derived(
		data.groups.reduce(
			(n, g) => n + g.devices.filter((d) => ['up', 'degraded'].includes(d.target.state)).length,
			0
		)
	);
	let attention = $derived(
		data.groups.reduce(
			(n, g) =>
				n +
				g.devices.filter(
					(d) => d.target.state === 'degraded' || (m(d.target, 'unprinted_orders') ?? 0) > 0
				).length,
			0
		)
	);
</script>

<svelte:head><title>Fleet — Watchdog</title></svelte:head>

<div class="page-head">
	<div>
		<h1>Fleet</h1>
		<p class="sub">Tablets and their printers, grouped by location.</p>
	</div>
</div>

{#if data.error}
	<div class="error-banner">API unreachable: {data.error}</div>
{/if}

<div class="state-counts">
	<div class="state-count-item">
		<span class="state-count-num">{total}</span><span class="state-count-label">Devices</span>
	</div>
	<div class="state-count-item">
		<span class="state-count-num up {online ? 'nonzero' : ''}">{online}</span>
		<span class="state-count-label">Online</span>
	</div>
	<div class="state-count-item">
		<span class="state-count-num degraded {attention ? 'nonzero' : ''}">{attention}</span>
		<span class="state-count-label">Need attention</span>
	</div>
</div>

{#if !data.groups.length && !data.error}
	<div class="card card-body empty">
		No tablets yet. Devices appear here once a heartbeat target tagged <code>tablet</code> reports in.
	</div>
{/if}

{#each data.groups as g (g.owner.id)}
	<section class="group">
		<div class="group-head">
			<a href="/owners/{g.owner.slug}" class="group-name">{g.owner.name}</a>
			{#if g.open !== null}
				<span class="open-pill" class:closed={!g.open}>{g.open ? 'Open now' : 'Closed now'}</span>
			{/if}
		</div>

		<div class="devices">
			{#each g.devices as d (d.target.id)}
				{@const t = d.target}
				{@const battery = m(t, 'battery')}
				{@const charging = m(t, 'charging') === 1}
				{@const rssi = m(t, 'wifi_rssi')}
				{@const unprinted = m(t, 'unprinted_orders') ?? 0}
				{@const printErrors = m(t, 'orders_with_print_errors') ?? 0}
				{@const active = m(t, 'active_orders')}
				{@const rd = rustdeskId(t)}
				<article class="device {t.state}">
					<header class="dev-head">
						<span class="state-dot {t.state}"></span>
						<a href="/t/{t.slug}" class="dev-name">{t.name}</a>
						<span class="dev-state {t.state}">{LABEL[t.state] ?? t.state}</span>
					</header>
					<div class="dev-seen">
						{t.last_check_at ? `Last report ${timeAgo(t.last_check_at)}` : 'Never reported'}
						{#if info(t, 'app_version')}· v{info(t, 'app_version')}{/if}
					</div>

					{#if t.state !== 'closed' && (unprinted > 0 || printErrors > 0)}
						<div class="alert">
							<svg
								width="14"
								height="14"
								viewBox="0 0 24 24"
								fill="none"
								stroke="currentColor"
								stroke-width="2"
								aria-hidden="true"
								><path
									d="M10.3 3.9 1.8 18a2 2 0 0 0 1.7 3h17a2 2 0 0 0 1.7-3L13.7 3.9a2 2 0 0 0-3.4 0z"
								/><line x1="12" y1="9" x2="12" y2="13" /><line
									x1="12"
									y1="17"
									x2="12.01"
									y2="17"
								/></svg
							>
							{[
								unprinted > 0 ? `${unprinted} order${unprinted === 1 ? '' : 's'} not printed` : '',
								printErrors > 0 ? `${printErrors} print error${printErrors === 1 ? '' : 's'}` : ''
							]
								.filter(Boolean)
								.join(' · ')}
						</div>
					{/if}

					<dl class="stats">
						<div>
							<dt>Battery</dt>
							<dd>
								{#if battery !== undefined}
									<span class="batt" class:low={battery <= 20 && !charging}>
										<span class="batt-fill" style="width: {Math.max(4, Math.min(100, battery))}%"
										></span>
									</span>
									{Math.round(battery)}%{#if charging}<span class="bolt" title="Charging">⚡</span
										>{/if}
								{:else}—{/if}
							</dd>
						</div>
						<div>
							<dt>Wi‑Fi</dt>
							<dd>
								{#if rssi !== undefined}
									<span class="wifi" aria-label="{wifiBars(rssi)} of 4 bars">
										{#each [1, 2, 3, 4] as b}<i
												class:on={b <= wifiBars(rssi)}
												style="height: {b * 3 + 2}px"
											></i>{/each}
									</span>
									<span class="muted">{rssi} dBm</span>
								{:else}—{/if}
							</dd>
						</div>
						<div>
							<dt>Orders</dt>
							<dd>
								{active ?? '—'}
								{#if active !== undefined}<span class="muted">active</span>{/if}
							</dd>
						</div>
					</dl>

					{#if d.printers.length}
						<ul class="printers">
							{#each d.printers as p (p.id)}
								<li>
									<span class="state-dot {p.state}"></span>
									<a href="/t/{p.slug}">{printerName(p, t)}</a>
									<span class="p-info">
										{#if info(p, 'error')}<span class="p-err"
												>{errText(info(p, 'error') ?? '')}</span
											>
										{:else}{LABEL[p.state] ?? p.state}{/if}
										{#if info(p, 'transport')}<span class="muted"
												>· {info(p, 'transport')?.toUpperCase()}</span
											>{/if}
									</span>
								</li>
							{/each}
						</ul>
					{/if}

					<footer class="dev-foot">
						{#if rd}
							<a
								class="btn btn-primary btn-sm"
								href="rustdesk://{rd}"
								title="Open RustDesk and connect to {rd}"
							>
								<svg
									width="13"
									height="13"
									viewBox="0 0 24 24"
									fill="none"
									stroke="currentColor"
									stroke-width="2"
									aria-hidden="true"
									><rect x="2" y="3" width="20" height="14" rx="2" /><line
										x1="8"
										y1="21"
										x2="16"
										y2="21"
									/><line x1="12" y1="17" x2="12" y2="21" /></svg
								>
								Remote control
							</a>
							<button
								class="btn btn-ghost btn-sm mono"
								onclick={() => copy(rd)}
								title="Copy RustDesk ID"
							>
								{copied === rd ? 'Copied' : rd}
							</button>
						{:else}
							<span
								class="muted no-rd"
								title="Set config.rustdesk_id on the target, or have the app report info.rustdesk_id"
								>No RustDesk ID</span
							>
						{/if}
					</footer>
				</article>
			{/each}
		</div>
	</section>
{/each}

<style>
	.page-head {
		margin-bottom: var(--sp-4);
	}
	h1 {
		font-size: var(--text-xl);
	}
	.sub {
		color: var(--text-muted);
		font-size: var(--text-sm);
		margin: 2px 0 0;
	}
	.empty {
		color: var(--text-muted);
	}
	.group {
		margin-top: var(--sp-5);
	}
	.group-head {
		display: flex;
		align-items: center;
		gap: var(--sp-3);
		margin-bottom: var(--sp-3);
	}
	.group-name {
		font-size: var(--text-md);
		font-weight: 600;
		color: var(--text-strong);
	}
	.open-pill {
		font-size: var(--text-xs);
		font-weight: 500;
		padding: 2px 8px;
		border-radius: 999px;
		background: var(--state-up-bg);
		color: var(--state-up);
	}
	.open-pill.closed {
		background: var(--bg-active);
		color: var(--text-muted);
	}
	.devices {
		display: grid;
		grid-template-columns: repeat(auto-fill, minmax(300px, 1fr));
		gap: var(--sp-3);
	}
	.device {
		display: flex;
		flex-direction: column;
		gap: var(--sp-3);
		padding: var(--sp-4);
		background: var(--bg-surface);
		border: 1px solid var(--border);
		border-radius: var(--r-lg);
	}
	.device.down {
		border-color: color-mix(in srgb, var(--state-down) 40%, var(--border));
	}
	.device.degraded {
		border-color: color-mix(in srgb, var(--state-degraded) 40%, var(--border));
	}
	.device.closed {
		opacity: 0.7;
	}
	.dev-head {
		display: flex;
		align-items: center;
		gap: var(--sp-2);
	}
	.dev-name {
		font-weight: 600;
		color: var(--text-strong);
		flex: 1;
		min-width: 0;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}
	.dev-state {
		font-size: var(--text-xs);
		font-weight: 500;
		color: var(--text-muted);
	}
	.dev-state.up {
		color: var(--state-up);
	}
	.dev-state.down {
		color: var(--state-down);
	}
	.dev-state.degraded {
		color: var(--state-degraded);
	}
	.dev-seen {
		margin-top: calc(-1 * var(--sp-2));
		font-size: var(--text-sm);
		color: var(--text-muted);
	}
	.alert {
		display: flex;
		align-items: center;
		gap: var(--sp-2);
		padding: var(--sp-2) var(--sp-3);
		border-radius: var(--r-md);
		background: var(--state-down-bg);
		color: var(--state-down);
		font-size: var(--text-sm);
		font-weight: 500;
	}
	.stats {
		display: grid;
		grid-template-columns: repeat(3, 1fr);
		gap: var(--sp-2);
		margin: 0;
	}
	.stats div {
		min-width: 0;
	}
	dt {
		font-size: var(--text-xs);
		color: var(--text-muted);
		margin-bottom: 2px;
	}
	dd {
		margin: 0;
		display: flex;
		align-items: center;
		gap: 6px;
		font-size: var(--text-base);
		font-weight: 500;
		color: var(--text-strong);
		font-variant-numeric: tabular-nums;
		white-space: nowrap;
	}
	.muted {
		color: var(--text-muted);
		font-weight: 400;
		font-size: var(--text-sm);
	}
	.batt {
		position: relative;
		width: 22px;
		height: 11px;
		border: 1.5px solid var(--text-subtle);
		border-radius: 3px;
		padding: 1px;
		display: inline-flex;
	}
	.batt::after {
		content: '';
		position: absolute;
		right: -4px;
		top: 2.5px;
		width: 2px;
		height: 4px;
		background: var(--text-subtle);
		border-radius: 0 1px 1px 0;
	}
	.batt-fill {
		display: block;
		height: 100%;
		background: var(--state-up);
		border-radius: 1px;
	}
	.batt.low .batt-fill {
		background: var(--state-down);
	}
	.bolt {
		font-size: 11px;
	}
	.wifi {
		display: inline-flex;
		align-items: flex-end;
		gap: 2px;
		height: 14px;
	}
	.wifi i {
		width: 3px;
		background: var(--c-6);
		border-radius: 1px;
	}
	.wifi i.on {
		background: var(--text-strong);
	}
	.printers {
		list-style: none;
		margin: 0;
		padding: var(--sp-2) 0 0;
		border-top: 1px solid var(--border-soft);
		display: flex;
		flex-direction: column;
		gap: var(--sp-2);
	}
	.printers li {
		display: flex;
		align-items: center;
		gap: var(--sp-2);
		font-size: var(--text-sm);
	}
	.printers a {
		color: var(--text);
		font-weight: 500;
	}
	.p-info {
		margin-left: auto;
		color: var(--text-subtle);
		text-align: right;
	}
	.p-err {
		color: var(--state-down);
	}
	.dev-foot {
		display: flex;
		align-items: center;
		gap: var(--sp-2);
		margin-top: auto;
		padding-top: var(--sp-3);
		border-top: 1px solid var(--border-soft);
	}
	.dev-foot .btn-primary {
		gap: 6px;
	}
	.no-rd {
		font-size: var(--text-sm);
	}
	@media (max-width: 768px) {
		.devices {
			grid-template-columns: 1fr;
		}
	}
</style>
