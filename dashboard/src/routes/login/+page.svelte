<script lang="ts">
	import { enhance } from '$app/forms';
	import type { ActionData, PageData } from './$types.js';

	export let data: PageData;
	export let form: ActionData;

	let loading = false;
</script>

<svelte:head>
	<title>Sign in — Watchdog</title>
</svelte:head>

<div class="login-wrap">
	<div class="login-card">
		<div class="login-logo">
			<svg width="24" height="24" viewBox="0 0 20 20" fill="none" aria-hidden="true">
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
			Watchdog
		</div>

		<h1 style="font-size: var(--text-lg); margin-bottom: var(--sp-6);">Sign in</h1>

		{#if form?.error}
			<div class="error-banner" role="alert" style="margin-bottom: var(--sp-4);">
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
				{form.error}
			</div>
		{/if}

		<form
			method="POST"
			use:enhance={() => {
				loading = true;
				return ({ update }) => {
					loading = false;
					update();
				};
			}}
		>
			<input type="hidden" name="next" value={data.next} />

			<div style="margin-bottom: var(--sp-4);">
				<label
					for="password"
					style="display:block; font-size: var(--text-sm); font-weight: 500; margin-bottom: var(--sp-1); color: var(--text-subtle);"
				>
					Password
				</label>
				<input
					id="password"
					type="password"
					name="password"
					class="input"
					autocomplete="current-password"
					required
					style="width: 100%;"
					aria-describedby={form?.error ? 'login-error' : undefined}
				/>
			</div>

			<button
				type="submit"
				class="btn btn-primary"
				disabled={loading}
				style="width: 100%; justify-content: center;"
			>
				{loading ? 'Signing in…' : 'Sign in'}
			</button>
		</form>
	</div>
</div>
