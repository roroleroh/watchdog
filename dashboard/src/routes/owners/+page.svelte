<script lang="ts">
	import type { PageData } from './$types.js';
	export let data: PageData;
</script>

<svelte:head>
	<title>Owners — Watchdog</title>
</svelte:head>

<div style="margin-bottom: var(--sp-4);">
	<h1>Owners</h1>
</div>

<table class="data-table">
	<thead>
		<tr>
			<th>Name</th>
			<th>Slug</th>
			<th>Kind</th>
		</tr>
	</thead>
	<tbody>
		{#each data.owners ?? [] as owner}
			<tr>
				<td>
					<a
						href="/owners/{owner.slug}"
						style="font-weight: 500; color: var(--text); text-decoration: none;"
					>
						{owner.name}
					</a>
				</td>
				<td class="text-muted" style="font-family: var(--font-mono); font-size: 12px;"
					>{owner.slug}</td
				>
				<td class="text-muted text-sm">{owner.kind}</td>
			</tr>
		{/each}
	</tbody>
</table>
