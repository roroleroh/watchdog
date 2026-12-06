<script lang="ts">
	/**
	 * Tiny inline-SVG latency sparkline. One <svg> per row is far cheaper than a uPlot
	 * canvas per row, and gaps (hours with no successful checks) stay visible as breaks.
	 */
	export let values: (number | null)[] = [];
	export let width = 120;
	export let height = 24;

	const pad = 2;

	$: nums = values.filter((v): v is number => v !== null);
	$: max = nums.length ? Math.max(...nums) : 0;
	$: min = nums.length ? Math.min(...nums) : 0;
	$: span = max - min || 1;
	$: step = values.length > 1 ? (width - pad * 2) / (values.length - 1) : 0;

	// Split into runs of consecutive non-null points so gaps render as gaps.
	$: runs = values.reduce<string[][]>((acc, v, i) => {
		if (v === null) {
			if (acc.length && acc[acc.length - 1].length) acc.push([]);
			return acc;
		}
		if (!acc.length) acc.push([]);
		const x = pad + i * step;
		const y = height - pad - ((v - min) / span) * (height - pad * 2);
		acc[acc.length - 1].push(`${x.toFixed(1)},${y.toFixed(1)}`);
		return acc;
	}, []);

	$: label = nums.length
		? `Latency last 24h: ${Math.round(min)}–${Math.round(max)} ms`
		: 'No latency data in the last 24h';
</script>

<svg {width} {height} viewBox="0 0 {width} {height}" role="img" aria-label={label}>
	<title>{label}</title>
	{#each runs as run, i (i)}
		{#if run.length === 1}
			<circle cx={run[0].split(',')[0]} cy={run[0].split(',')[1]} r="1.2" />
		{:else if run.length > 1}
			<polyline points={run.join(' ')} />
		{/if}
	{/each}
</svg>

<style>
	svg {
		display: block;
		overflow: visible;
	}
	polyline {
		fill: none;
		stroke: var(--text-subtle);
		stroke-width: 1.25;
		stroke-linejoin: round;
		stroke-linecap: round;
	}
	circle {
		fill: var(--text-subtle);
	}
</style>
