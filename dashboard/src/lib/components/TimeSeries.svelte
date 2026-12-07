<script lang="ts">
	/**
	 * Time-series line chart (uPlot) styled after Cloudflare's dashboard charts: no axis lines,
	 * faint horizontal grid only, gradient area fill, crosshair + floating tooltip, gaps where
	 * data is missing. New `points` are applied in place (setData) so live refreshes and range
	 * switches don't rebuild or flicker the chart.
	 */
	import { onMount } from 'svelte';
	import 'uplot/dist/uPlot.min.css';
	import { fmtMetric } from '$lib/utils/format.js';

	type Point = { ts: number; value: number };

	interface Props {
		points: Point[];
		/** Metric name, used for unit-aware formatting. */
		name: string;
		/** CSS custom property name (e.g. "--chart-1") or a literal colour. */
		color?: string;
		height?: number;
		sync?: string;
		/** Force the y-axis to start at 0. Defaults to true when all values are >= 0. */
		zeroBased?: boolean;
	}

	let {
		points,
		name,
		color = '--chart-1',
		height = 160,
		sync = 'wd-charts',
		zeroBased
	}: Props = $props();

	let el = $state<HTMLDivElement>() as unknown as HTMLDivElement;
	let tip = $state<{ left: number; top: number; ts: number; value: number | null } | null>(null);
	let chart: any = null;

	const fmt = (v: number) => fmtMetric(name, v);
	const label = $derived(
		name === 'latency_ms'
			? 'Response time'
			: name.replace(/_(ms|pct|bytes|s)$/, '').replace(/_/g, ' ')
	);

	/** Break the line where samples are missing (gap > 3× the median step). */
	function toData(pts: Point[]): [number[], (number | null)[]] {
		const xs: number[] = [];
		const ys: (number | null)[] = [];
		if (pts.length === 0) return [xs, ys];
		const steps = pts
			.slice(1)
			.map((p, i) => p.ts - pts[i].ts)
			.sort((a, b) => a - b);
		const median = steps[Math.floor(steps.length / 2)] ?? 0;
		for (let i = 0; i < pts.length; i++) {
			if (i > 0 && median > 0 && pts[i].ts - pts[i - 1].ts > median * 3) {
				xs.push(pts[i - 1].ts + median);
				ys.push(null);
			}
			xs.push(pts[i].ts);
			ys.push(pts[i].value);
		}
		return [xs, ys];
	}

	function cssVar(name: string, fallback: string): string {
		if (!name.startsWith('--')) return name;
		return getComputedStyle(el).getPropertyValue(name).trim() || fallback;
	}

	function withAlpha(c: string, a: number): string {
		const m = /^#([0-9a-f]{6})$/i.exec(c);
		if (!m) return c;
		const n = parseInt(m[1], 16);
		return `rgba(${(n >> 16) & 255}, ${(n >> 8) & 255}, ${n & 255}, ${a})`;
	}

	function fmtTime(ts: number, spanS: number): string {
		const d = new Date(ts * 1000);
		const opts: Intl.DateTimeFormatOptions =
			spanS > 2 * 86400
				? { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit', hour12: false }
				: { hour: '2-digit', minute: '2-digit', hour12: false };
		return d.toLocaleString('en-GB', opts);
	}

	function build(UPlot: any) {
		chart?.destroy();
		const line = cssVar(color, '#4290f0');
		const axis = cssVar('--chart-axis', '#9ca3af');
		const grid = cssVar('--chart-grid', 'rgba(156,163,175,0.12)');
		const bg = cssVar('--bg-surface', '#131313');
		const font = '11px Inter, system-ui, sans-serif';
		const data = toData(points);

		chart = new UPlot(
			{
				width: el.clientWidth || 400,
				height,
				padding: [8, 4, 0, 0],
				legend: { show: false },
				cursor: {
					sync: { key: sync },
					y: false,
					points: { size: 7, width: 2, fill: line, stroke: bg },
					drag: { x: false, y: false }
				},
				scales: {
					x: { time: true },
					y: {
						range: (_u: unknown, min: number, max: number) => {
							const zero = zeroBased ?? min >= 0;
							if (min === max) return zero ? [0, max * 1.2 || 1] : [min - 1, max + 1];
							const pad = (max - min) * 0.1;
							return [zero ? 0 : min - pad, max + pad];
						}
					}
				},
				axes: [
					{
						stroke: axis,
						font,
						size: 24,
						space: 70,
						grid: { show: false },
						ticks: { show: false },
						values: (u: { scales: { x: { min: number; max: number } } }, splits: number[]) =>
							splits.map((v) => fmtTime(v, u.scales.x.max - u.scales.x.min))
					},
					{
						stroke: axis,
						font,
						size: 56,
						space: 32,
						gap: 6,
						grid: { stroke: grid, width: 1 },
						ticks: { show: false },
						values: (_u: unknown, splits: number[]) => splits.map(fmt)
					}
				],
				series: [
					{},
					{
						stroke: line,
						width: 1.75,
						spanGaps: false,
						points: { show: false },
						fill: (u: any) => {
							const g = u.ctx.createLinearGradient(0, u.bbox.top, 0, u.bbox.top + u.bbox.height);
							g.addColorStop(0, withAlpha(line, 0.32));
							g.addColorStop(1, withAlpha(line, 0));
							return g;
						}
					}
				],
				hooks: {
					setCursor: [
						(u: any) => {
							const i = u.cursor.idx;
							if (i == null || u.cursor.left < 0) {
								tip = null;
								return;
							}
							tip = {
								left: u.cursor.left + u.bbox.left / devicePixelRatio,
								top: u.cursor.top ?? 0,
								ts: u.data[0][i],
								value: u.data[1][i]
							};
						}
					]
				}
			},
			data,
			el
		);
	}

	onMount(() => {
		let disposed = false;
		let ro: ResizeObserver | null = null;
		let mo: MutationObserver | null = null;
		import('uplot').then((mod) => {
			if (disposed) return;
			const UPlot = mod.default;
			build(UPlot);
			ro = new ResizeObserver(() => chart?.setSize({ width: el.clientWidth, height }));
			ro.observe(el);
			// Rebuild on theme toggle so colours follow the new tokens.
			mo = new MutationObserver(() => build(UPlot));
			mo.observe(document.documentElement, { attributes: true, attributeFilter: ['data-theme'] });
		});
		return () => {
			disposed = true;
			ro?.disconnect();
			mo?.disconnect();
			chart?.destroy();
			chart = null;
		};
	});

	// Live data: update in place.
	$effect(() => {
		const d = toData(points);
		chart?.setData(d);
	});

	let spanS = $derived(points.length > 1 ? points[points.length - 1].ts - points[0].ts : 0);
</script>

<div class="ts" style="height: {height}px">
	<div class="ts-plot" bind:this={el}></div>
	{#if points.length < 2}
		<div class="ts-empty">No data in this range</div>
	{/if}
	{#if tip && tip.value != null}
		<div
			class="ts-tip"
			style="left: {tip.left}px; top: {Math.max(0, tip.top - 8)}px"
			class:flip={tip.left > (el?.clientWidth ?? 0) * 0.65}
		>
			<div class="ts-tip-time">{fmtTime(tip.ts, spanS)}</div>
			<div class="ts-tip-row">
				<span
					class="ts-tip-dot"
					style="background: {color.startsWith('--') ? `var(${color})` : color}"
				></span>
				<span class="ts-tip-name">{label}</span>
				<span class="ts-tip-val">{fmt(tip.value)}</span>
			</div>
		</div>
	{/if}
</div>

<style>
	.ts {
		position: relative;
		width: 100%;
	}
	.ts-plot {
		width: 100%;
		height: 100%;
	}
	.ts-empty {
		position: absolute;
		inset: 0;
		display: grid;
		place-items: center;
		font-size: var(--text-sm);
		color: var(--text-muted);
		pointer-events: none;
	}
	.ts :global(.u-cursor-x) {
		border-right: 1px dashed var(--text-muted) !important;
	}
	.ts :global(.u-select) {
		background: var(--accent-dim);
	}
	.ts-tip {
		position: absolute;
		transform: translate(12px, -100%);
		min-width: 150px;
		padding: var(--sp-2) var(--sp-3);
		background: var(--c-3);
		border-radius: var(--r-md);
		box-shadow: var(--shadow-pop);
		font-size: var(--text-sm);
		pointer-events: none;
		z-index: var(--z-tooltip);
		white-space: nowrap;
	}
	.ts-tip.flip {
		transform: translate(calc(-100% - 12px), -100%);
	}
	.ts-tip-time {
		color: var(--text-muted);
		margin-bottom: 4px;
		font-variant-numeric: tabular-nums;
	}
	.ts-tip-row {
		display: flex;
		align-items: center;
		gap: var(--sp-2);
	}
	.ts-tip-dot {
		width: 8px;
		height: 8px;
		border-radius: 2px;
	}
	.ts-tip-name {
		color: var(--text-subtle);
		flex: 1;
		text-transform: capitalize;
	}
	.ts-tip-val {
		color: var(--text-strong);
		font-weight: 600;
		font-variant-numeric: tabular-nums;
	}
</style>
