<script lang="ts">
	import '../app.css';
	import { page } from '$app/state';
	import { invalidateAll } from '$app/navigation';
	import { onMount, type Snippet } from 'svelte';

	let { data, children }: { data: { authed: boolean; userId?: string }; children: Snippet } =
		$props();

	// Theme: dark by default, light only when toggled.
	let theme = $state<'dark' | 'light'>('dark');
	function toggleTheme() {
		theme = theme === 'dark' ? 'light' : 'dark';
		document.documentElement.setAttribute('data-theme', theme);
		localStorage.setItem('wd-theme', theme);
	}

	const isActive = (href: string) =>
		href === '/' ? page.url.pathname === '/' : page.url.pathname.startsWith(href);

	// Live updates: SSE events trigger a debounced reload; a short poll keeps latencies and
	// "checked x ago" fresh between events. Both pause while the tab/app is in the background.
	const POLL_MS = 15_000;
	let connState = $state<'connecting' | 'connected' | 'disconnected'>('connecting');
	let lastRefresh = $state(Date.now());
	let now = $state(Date.now());
	let refreshing = $state(false);

	let refreshTimer: ReturnType<typeof setTimeout> | null = null;
	async function refresh() {
		if (refreshing) return;
		refreshing = true;
		try {
			await invalidateAll();
			lastRefresh = Date.now();
		} finally {
			refreshing = false;
		}
	}
	function scheduleRefresh() {
		if (refreshTimer) return;
		refreshTimer = setTimeout(() => {
			refreshTimer = null;
			if (document.visibilityState === 'visible') refresh();
		}, 500);
	}

	onMount(() => {
		if (localStorage.getItem('wd-theme') === 'light') {
			theme = 'light';
			document.documentElement.setAttribute('data-theme', 'light');
		}
		if (!data.authed) return;

		let es: EventSource | null = null;
		let retry: ReturnType<typeof setTimeout> | null = null;
		const connect = () => {
			es?.close();
			connState = 'connecting';
			es = new EventSource('/api/events');
			es.onopen = () => (connState = 'connected');
			es.onerror = () => {
				connState = 'disconnected';
				es?.close();
				retry = setTimeout(connect, 5_000);
			};
			// The watchdog sends named events, which onmessage never sees.
			for (const kind of ['state_change', 'incident_open', 'incident_close']) {
				es.addEventListener(kind, scheduleRefresh);
			}
		};
		connect();

		const poll = setInterval(() => {
			if (document.visibilityState === 'visible') refresh();
		}, POLL_MS);
		const tick = setInterval(() => (now = Date.now()), 1_000);
		// Coming back to the tab / app: refresh immediately, reconnect if needed.
		const onVisible = () => {
			if (document.visibilityState !== 'visible') return;
			if (Date.now() - lastRefresh > 5_000) refresh();
			if (connState === 'disconnected') connect();
		};
		document.addEventListener('visibilitychange', onVisible);

		return () => {
			clearInterval(poll);
			clearInterval(tick);
			if (retry) clearTimeout(retry);
			document.removeEventListener('visibilitychange', onVisible);
			es?.close();
		};
	});

	let ago = $derived(Math.max(0, Math.round((now - lastRefresh) / 1000)));

	const navItems = [
		{ href: '/', label: 'Overview', icon: 'grid' },
		{ href: '/fleet', label: 'Fleet', icon: 'tablet' },
		{ href: '/incidents', label: 'Incidents', icon: 'alert' },
		{ href: '/owners', label: 'Owners', icon: 'users' }
	];
</script>

{#snippet icon(name: string)}
	<svg
		class="icon"
		viewBox="0 0 24 24"
		fill="none"
		stroke="currentColor"
		stroke-width="1.8"
		stroke-linecap="round"
		stroke-linejoin="round"
		aria-hidden="true"
	>
		{#if name === 'grid'}
			<rect x="3" y="3" width="7" height="7" rx="1.5" /><rect
				x="14"
				y="3"
				width="7"
				height="7"
				rx="1.5"
			/>
			<rect x="14" y="14" width="7" height="7" rx="1.5" /><rect
				x="3"
				y="14"
				width="7"
				height="7"
				rx="1.5"
			/>
		{:else if name === 'tablet'}
			<rect x="4" y="2" width="16" height="20" rx="2.5" /><line x1="11" y1="18" x2="13" y2="18" />
		{:else if name === 'alert'}
			<circle cx="12" cy="12" r="9" /><line x1="12" y1="8" x2="12" y2="12.5" /><line
				x1="12"
				y1="16"
				x2="12.01"
				y2="16"
			/>
		{:else if name === 'users'}
			<path d="M17 21v-2a4 4 0 0 0-4-4H5a4 4 0 0 0-4 4v2" /><circle cx="9" cy="7" r="4" />
			<path d="M23 21v-2a4 4 0 0 0-3-3.87" /><path d="M16 3.13a4 4 0 0 1 0 7.75" />
		{/if}
	</svg>
{/snippet}

{#if !data.authed}
	{@render children()}
{:else}
	<div class="app-shell">
		<header class="top-bar">
			<a href="/" class="brand" aria-label="Watchdog home">
				<svg width="22" height="22" viewBox="0 0 32 32" aria-hidden="true">
					<rect width="32" height="32" rx="8" fill="var(--accent)" />
					<path
						d="M6 17h5l2.5-6 4 11 3-8 1.5 3H26"
						fill="none"
						stroke="#fff"
						stroke-width="2.4"
						stroke-linecap="round"
						stroke-linejoin="round"
					/>
				</svg>
				<span>Watchdog</span>
			</a>

			<div class="spacer"></div>

			<button
				class="live"
				onclick={refresh}
				title={connState === 'connected'
					? 'Live — click to refresh now'
					: 'Reconnecting — click to refresh'}
			>
				<span class="conn-dot {connState}" class:spin={refreshing}></span>
				<span class="live-text">
					{connState === 'connected'
						? 'Live'
						: connState === 'connecting'
							? 'Connecting'
							: 'Offline'}
					<span class="text-muted">· {ago < 2 ? 'just now' : `${ago}s ago`}</span>
				</span>
			</button>

			<button
				class="btn btn-ghost btn-sm icon-btn"
				onclick={toggleTheme}
				aria-label="Toggle theme"
				title="Toggle theme"
			>
				{#if theme === 'dark'}
					<svg
						width="15"
						height="15"
						viewBox="0 0 24 24"
						fill="none"
						stroke="currentColor"
						stroke-width="2"
						aria-hidden="true"
						><circle cx="12" cy="12" r="4.5" /><path
							d="M12 2v2M12 20v2M4.9 4.9l1.4 1.4M17.7 17.7l1.4 1.4M2 12h2M20 12h2M4.9 19.1l1.4-1.4M17.7 6.3l1.4-1.4"
						/></svg
					>
				{:else}
					<svg
						width="15"
						height="15"
						viewBox="0 0 24 24"
						fill="none"
						stroke="currentColor"
						stroke-width="2"
						aria-hidden="true"><path d="M21 12.79A9 9 0 1 1 11.21 3 7 7 0 0 0 21 12.79z" /></svg
					>
				{/if}
			</button>
			<a
				href="/login?logout=1"
				class="btn btn-ghost btn-sm icon-btn"
				title="Sign out"
				aria-label="Sign out"
			>
				<svg
					width="15"
					height="15"
					viewBox="0 0 24 24"
					fill="none"
					stroke="currentColor"
					stroke-width="2"
					aria-hidden="true"
					><path d="M9 21H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h4" /><polyline
						points="16 17 21 12 16 7"
					/><line x1="21" y1="12" x2="9" y2="12" /></svg
				>
			</a>
		</header>

		<nav class="side-nav" aria-label="Main navigation">
			<div class="nav-section">Monitor</div>
			{#each navItems as item}
				<a
					href={item.href}
					class="nav-link"
					class:active={isActive(item.href)}
					aria-current={isActive(item.href) ? 'page' : undefined}
				>
					{@render icon(item.icon)}
					<span>{item.label}</span>
				</a>
			{/each}
		</nav>

		<main class="main-content" id="main-content">
			{@render children()}
		</main>

		<!-- Phone: bottom tab bar -->
		<nav class="tab-bar" aria-label="Main navigation">
			{#each navItems as item}
				<a
					href={item.href}
					class:active={isActive(item.href)}
					aria-current={isActive(item.href) ? 'page' : undefined}
				>
					{@render icon(item.icon)}
					<span>{item.label}</span>
				</a>
			{/each}
		</nav>
	</div>
{/if}

<style>
	.brand {
		display: flex;
		align-items: center;
		gap: 10px;
		color: var(--text-strong);
		font-size: var(--text-md);
		font-weight: 600;
		letter-spacing: -0.01em;
		text-decoration: none;
	}
	.brand:hover {
		color: var(--text-strong);
		text-decoration: none;
	}
	.spacer {
		flex: 1;
	}
	.live {
		display: flex;
		align-items: center;
		gap: 6px;
		height: 28px;
		padding: 0 var(--sp-2);
		background: transparent;
		border: 1px solid var(--border);
		border-radius: 999px;
		color: var(--text-subtle);
		font: 500 var(--text-sm) var(--font-sans);
		cursor: pointer;
	}
	.live:hover {
		background: var(--bg-hover);
	}
	.live-text {
		font-variant-numeric: tabular-nums;
	}
	.icon-btn {
		width: 32px;
		height: 32px;
		padding: 0;
		justify-content: center;
	}
	.conn-dot.spin {
		animation: blink 0.8s ease-in-out infinite;
	}
	@keyframes blink {
		50% {
			opacity: 0.3;
		}
	}
	@media (max-width: 768px) {
		.live-text .text-muted {
			display: none;
		}
	}
</style>
