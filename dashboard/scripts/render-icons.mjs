// Renders static/icons/icon.svg to the PNG sizes the manifest / iOS need (uses Playwright).
// Usage: node scripts/render-icons.mjs
import { chromium } from '@playwright/test';
import { readFileSync } from 'node:fs';

const svg = readFileSync(new URL('../static/icons/icon.svg', import.meta.url), 'utf8');
const browser = await chromium.launch();
const page = await browser.newPage();
for (const size of [180, 192, 512]) {
	await page.setViewportSize({ width: size, height: size });
	await page.setContent(
		`<html><body style="margin:0">${svg.replace('<svg ', `<svg width="${size}" height="${size}" `)}</body></html>`
	);
	const name = size === 180 ? 'apple-touch-icon.png' : `icon-${size}.png`;
	await page.screenshot({
		path: new URL(`../static/icons/${name}`, import.meta.url).pathname.replace(/^\/([A-Z]:)/, '$1'),
		omitBackground: false
	});
}
await browser.close();
console.log('icons rendered');
