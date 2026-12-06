#!/usr/bin/env node
/**
 * screenshots.mjs — capture Playwright screenshots in dark + light mode
 *
 * Usage:
 *   npm run screenshots
 *
 * Requires:
 *   npx playwright install chromium
 *   MOCK=1 set (automatically applied here)
 *   The dashboard server must NOT already be running on port 4173.
 *
 * Output: dashboard/screenshots/{dark,light}/<page>.png
 */

import { chromium } from 'playwright';
import { spawn } from 'node:child_process';
import { mkdirSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { dirname, join } from 'node:path';

const __dirname = dirname(fileURLToPath(import.meta.url));
const ROOT = join(__dirname, '..');
const OUT = join(ROOT, 'screenshots');
const PORT = 4173;
const BASE = `http://localhost:${PORT}`;
const PASSWORD = 'mock-password-for-screenshots';

// Pre-hashed version of PASSWORD using scrypt N=1024 (fast, only for screenshots)
// Generated via: node -e "require('crypto').scrypt('mock-password-for-screenshots', Buffer.from('aabbccddeeff0011', 'hex'), 32, {N:1024,r:8,p:1}, (e,k)=>console.log('scrypt:N=1024,r=8,p=1:aabbccddeeff0011:'+k.toString('hex')))"
// We build the server and set the hash below dynamically.

const PAGES = [
	{ name: 'overview', path: '/' },
	{ name: 'incidents', path: '/incidents' },
	{ name: 'owners', path: '/owners' },
	{ name: 'owner-detail', path: '/owners/acme' },
	{ name: 'target-detail', path: '/t/acme-api' }
];

const THEMES = ['dark', 'light'];

async function waitForServer(url, timeoutMs = 30000) {
	const { default: http } = await import('node:http');
	const deadline = Date.now() + timeoutMs;
	while (Date.now() < deadline) {
		await new Promise((r) => setTimeout(r, 400));
		try {
			await new Promise((resolve, reject) => {
				const req = http.get(url + '/healthz', (res) => {
					res.resume();
					resolve();
				});
				req.on('error', reject);
				req.setTimeout(1000, () => {
					req.destroy();
					reject(new Error('timeout'));
				});
			});
			return;
		} catch {
			// keep waiting
		}
	}
	throw new Error(`Server at ${url} did not start within ${timeoutMs}ms`);
}

// Generate a password hash on the fly (N=1024 for speed)
async function genHash(password) {
	const { scrypt, randomBytes } = await import('node:crypto');
	const { promisify } = await import('node:util');
	const scryptAsync = promisify(scrypt);
	const salt = randomBytes(16);
	const hash = await scryptAsync(password, salt, 64, { N: 1024, r: 8, p: 1 });
	return `scrypt:N=1024,r=8,p=1:${salt.toString('hex')}:${hash.toString('hex')}`;
}

async function main() {
	const passwordHash = await genHash(PASSWORD);

	// Start the preview server
	console.log('Starting preview server...');
	const server = spawn('node', ['build/index.js'], {
		cwd: ROOT,
		env: {
			...process.env,
			PORT: String(PORT),
			HOST: '127.0.0.1',
			MOCK: '1',
			SCRYPT_N: '1024',
			DASHBOARD_PASSWORD_HASH: passwordHash,
			SESSION_SECRET: 'screenshots-only-not-a-real-secret-00000000000000',
			ORIGIN: BASE,
			NODE_ENV: 'production'
		},
		stdio: ['ignore', 'pipe', 'pipe']
	});

	server.stdout.on('data', (d) => process.stdout.write('[server] ' + d));
	server.stderr.on('data', (d) => process.stderr.write('[server] ' + d));

	try {
		await waitForServer(BASE);
		console.log('Server ready.');

		const browser = await chromium.launch();

		for (const theme of THEMES) {
			const dir = join(OUT, theme);
			mkdirSync(dir, { recursive: true });

			const context = await browser.newContext({
				viewport: { width: 1440, height: 900 },
				colorScheme: theme === 'dark' ? 'dark' : 'light'
			});
			const page = await context.newPage();
			page.on('pageerror', (err) => console.error('[page error]', err.message));

			// Log in first
			await page.goto(`${BASE}/login`);
			await page.waitForLoadState('networkidle');
			await page.locator('input[name="password"]').fill(PASSWORD);
			await page.locator('button[type="submit"]').click();
			await page.waitForURL(`${BASE}/`);

			// Set theme via localStorage (the layout reads this on mount)
			await page.evaluate((t) => localStorage.setItem('wd-theme', t), theme);
			await page.evaluate((t) => {
				document.documentElement.setAttribute('data-theme', t);
			}, theme);

			// Screenshot every page
			for (const { name, path } of PAGES) {
				console.log(`  [${theme}] ${path}`);
				await page.goto(`${BASE}${path}`);
				await page.waitForLoadState('networkidle');
				// Wait for JS charts to initialize (uPlot dynamic import)
				const waitMs = name === 'target-detail' ? 2000 : 600;
				await page.waitForTimeout(waitMs);
				await page.screenshot({
					path: join(dir, `${name}.png`),
					fullPage: true
				});
			}

			await context.close();

			// Login page — fresh unauthenticated context so we see the actual login form
			{
				console.log(`  [${theme}] /login (unauthenticated)`);
				const loginCtx = await browser.newContext({
					viewport: { width: 1440, height: 900 },
					colorScheme: theme === 'dark' ? 'dark' : 'light'
				});
				const loginPage = await loginCtx.newPage();
				// Apply theme via script on new page
				await loginPage.addInitScript((t) => {
					localStorage.setItem('wd-theme', t);
				}, theme);
				await loginPage.goto(`${BASE}/login`);
				await loginPage.waitForLoadState('networkidle');
				// Apply data-theme attribute (layout reads localStorage on mount)
				await loginPage.evaluate((t) => {
					document.documentElement.setAttribute('data-theme', t);
				}, theme);
				await loginPage.waitForTimeout(300);
				await loginPage.screenshot({ path: join(dir, 'login.png'), fullPage: true });
				await loginCtx.close();
			}
		}

		await browser.close();
		console.log(`\nScreenshots saved to: ${OUT}`);
	} finally {
		server.kill('SIGTERM');
	}
}

main().catch((err) => {
	console.error(err);
	process.exit(1);
});
