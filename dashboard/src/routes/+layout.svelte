<script lang="ts">
	import '../app.css';
	import { page } from '$app/stores';
	import { invalidateAll } from '$app/navigation';

	export let data: { authed: boolean; userId?: string };

	// Theme management
	let theme: 'dark' | 'light' = 'dark';

	function toggleTheme() {
		theme = theme === 'dark' ? 'light' : 'dark';
		document.documentElement.setAttribute('data-theme', theme);
		localStorage.setItem('wd-theme', theme);
	}

	$: isActive = (href: string) =>
		href === '/' ? $page.url.pathname === '/' : $page.url.pathname.startsWith(href);

	// Connection state (SSE)
	let connState: 'connecting' | 'connected' | 'disconnected' = 'connecting';
	let eventSource: EventSource | null = null;

	function connectSSE() {
		eventSource?.close();
		connState = 'connecting';
		eventSource = new EventSource('/api/events');
		eventSource.onopen = () => {
			connState = 'connected';
		};
		eventSource.onerror = () => {
			connState = 'disconnected';
			eventSource?.close();
			setTimeout(connectSSE, 10_000);
		};
		// The watchdog sends named events, which onmessage never sees.
		for (const kind of ['state_change', 'incident_open', 'incident_close']) {
			eventSource.addEventListener(kind, scheduleRefresh);
		}
	}

	// Coalesce bursts of events (e.g. a host going down takes its children with it).
	let refreshTimer: ReturnType<typeof setTimeout> | null = null;
	function scheduleRefresh() {
		if (refreshTimer) return;
		refreshTimer = setTimeout(() => {
			refreshTimer = null;
			if (document.visibilityState === 'visible') invalidateAll();
		}, 1000);
	}

	// Svelte action: initializes theme from localStorage and starts the SSE connection.
	function initApp(el: HTMLElement) {
		// Theme: read localStorage preference; fall back to prefers-color-scheme
		const stored = localStorage.getItem('wd-theme') as 'dark' | 'light' | null;
		if (stored) {
			theme = stored;
			el.ownerDocument.documentElement.setAttribute('data-theme', stored);
		} else if (window.matchMedia('(prefers-color-scheme: light)').matches) {
			theme = 'light';
		}

		// SSE
		if (!data.authed) return;
		connectSSE();
		// Fallback refresh: latencies/last-checked change without SSE events.
		const fallback = setInterval(() => {
			if (document.visibilityState === 'visible') invalidateAll();
		}, 60_000);

		return {
			destroy() {
				clearInterval(fallback);
				eventSource?.close();
			}
		};
	}

	const navItems = [
		{ href: '/', label: 'Overview', icon: 'grid' },
		{ href: '/incidents', label: 'Incidents', icon: 'alert' },
		{ href: '/owners', label: 'Owners', icon: 'users' }
	];
</script>

{#if !data.authed}
	<slot />
{:else}
	<div class="app-shell" use:initApp>
		<!-- Top bar -->
		<header class="top-bar">
			<span class="top-bar-logo">
				<svg width="20" height="20" viewBox="0 0 20 20" fill="none" aria-hidden="true">
					<circle cx="10" cy="10" r="8" stroke="var(--accent)" stroke-width="2" />
					<circle cx="10" cy="10" r="3" fill="var(--accent)" />
					<line
						x1="10"
						y1="2"
						x2="10"
						y2="6"
						stroke="var(--accent)"
						stroke-width="2"
						stroke-linecap="round"
					/>
					<line
						x1="10"
						y1="14"
						x2="10"
						y2="18"
						stroke="var(--accent)"
						stroke-width="2"
						stroke-linecap="round"
					/>
					<line
						x1="2"
						y1="10"
						x2="6"
						y2="10"
						stroke="var(--accent)"
						stroke-width="2"
						stroke-linecap="round"
					/>
					<line
						x1="14"
						y1="10"
						x2="18"
						y2="10"
						stroke="var(--accent)"
						stroke-width="2"
						stroke-linecap="round"
					/>
				</svg>
				<span class="top-bar-name">Watchdog</span>
			</span>

			<div style="flex:1"></div>

			<!-- SSE connection indicator -->
			<div class="conn-indicator" title="Live updates via SSE">
				<span class="conn-dot {connState}" aria-label="Connection: {connState}"></span>
				<span class="text-xs text-muted">
					{connState === 'connected'
						? 'Live'
						: connState === 'connecting'
							? 'Connecting…'
							: 'Offline'}
				</span>
			</div>

			<!-- Theme toggle -->
			<button
				class="btn btn-ghost btn-sm"
				onclick={toggleTheme}
				aria-label="Toggle {theme === 'dark' ? 'light' : 'dark'} mode"
				title="Toggle {theme === 'dark' ? 'light' : 'dark'} mode"
			>
				{#if theme === 'dark'}
					<svg
						width="14"
						height="14"
						viewBox="0 0 24 24"
						fill="none"
						stroke="currentColor"
						stroke-width="2"
						aria-hidden="true"
					>
						<circle cx="12" cy="12" r="5" />
						<line x1="12" y1="1" x2="12" y2="3" />
						<line x1="12" y1="21" x2="12" y2="23" />
						<line x1="4.22" y1="4.22" x2="5.64" y2="5.64" />
						<line x1="18.36" y1="18.36" x2="19.78" y2="19.78" />
						<line x1="1" y1="12" x2="3" y2="12" />
						<line x1="21" y1="12" x2="23" y2="12" />
						<line x1="4.22" y1="19.78" x2="5.64" y2="18.36" />
						<line x1="18.36" y1="5.64" x2="19.78" y2="4.22" />
					</svg>
				{:else}
					<svg
						width="14"
						height="14"
						viewBox="0 0 24 24"
						fill="none"
						stroke="currentColor"
						stroke-width="2"
						aria-hidden="true"
					>
						<path d="M21 12.79A9 9 0 1 1 11.21 3 7 7 0 0 0 21 12.79z" />
					</svg>
				{/if}
			</button>

			<a href="/login?logout=1" class="btn btn-ghost btn-sm text-muted" title="Sign out">
				<svg
					width="14"
					height="14"
					viewBox="0 0 24 24"
					fill="none"
					stroke="currentColor"
					stroke-width="2"
					aria-hidden="true"
				>
					<path d="M9 21H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h4" />
					<polyline points="16 17 21 12 16 7" />
					<line x1="21" y1="12" x2="9" y2="12" />
				</svg>
			</a>
		</header>

		<!-- Side nav -->
		<nav class="side-nav" aria-label="Main navigation">
			<div class="nav-section">Monitor</div>
			{#each navItems as item}
				<a
					href={item.href}
					class="nav-link"
					class:active={isActive(item.href)}
					aria-current={isActive(item.href) ? 'page' : undefined}
				>
					{#if item.icon === 'grid'}
						<svg
							class="icon"
							viewBox="0 0 24 24"
							fill="none"
							stroke="currentColor"
							stroke-width="2"
							aria-hidden="true"
						>
							<rect x="3" y="3" width="7" height="7" /><rect x="14" y="3" width="7" height="7" />
							<rect x="14" y="14" width="7" height="7" /><rect x="3" y="14" width="7" height="7" />
						</svg>
					{:else if item.icon === 'alert'}
						<svg
							class="icon"
							viewBox="0 0 24 24"
							fill="none"
							stroke="currentColor"
							stroke-width="2"
							aria-hidden="true"
						>
							<circle cx="12" cy="12" r="10" />
							<line x1="12" y1="8" x2="12" y2="12" />
							<line x1="12" y1="16" x2="12.01" y2="16" />
						</svg>
					{:else if item.icon === 'users'}
						<svg
							class="icon"
							viewBox="0 0 24 24"
							fill="none"
							stroke="currentColor"
							stroke-width="2"
							aria-hidden="true"
						>
							<path d="M17 21v-2a4 4 0 0 0-4-4H5a4 4 0 0 0-4 4v2" />
							<circle cx="9" cy="7" r="4" />
							<path d="M23 21v-2a4 4 0 0 0-3-3.87" />
							<path d="M16 3.13a4 4 0 0 1 0 7.75" />
						</svg>
					{/if}
					<span>{item.label}</span>
				</a>
			{/each}
		</nav>

		<!-- Main content -->
		<main class="main-content page-enter" id="main-content">
			<slot />
		</main>
	</div>
{/if}

<style>
	.top-bar-logo {
		display: flex;
		align-items: center;
		gap: 8px;
		text-decoration: none;
		color: var(--text-strong);
	}

	.top-bar-name {
		font-size: 14px;
		font-weight: 700;
		letter-spacing: -0.01em;
		color: var(--text-strong);
	}
</style>
