import { describe, it, expect } from 'vitest';
import { hashPassword, verifyPassword, signSession, parseSession } from './auth.js';

describe('password hashing', () => {
	it('hashes and verifies a password', async () => {
		const hash = await hashPassword('correct-horse-battery-staple');
		expect(await verifyPassword('correct-horse-battery-staple', hash)).toBe(true);
		expect(await verifyPassword('wrong-password', hash)).toBe(false);
	});

	it('rejects malformed hashes', async () => {
		expect(await verifyPassword('password', 'not-a-hash')).toBe(false);
		expect(await verifyPassword('password', '')).toBe(false);
	});
});

describe('session signing', () => {
	it('signs and verifies a session', () => {
		const secret = 'test-secret-key-32-bytes-long!!!';
		const cookie = signSession('admin', secret);
		const parsed = parseSession(cookie, secret);
		expect(parsed?.userId).toBe('admin');
	});

	it('rejects tampered cookies', () => {
		const secret = 'test-secret-key-32-bytes-long!!!';
		const cookie = signSession('admin', secret);
		const tampered = cookie.slice(0, -4) + 'XXXX';
		expect(parseSession(tampered, secret)).toBeNull();
	});

	it('rejects with wrong secret', () => {
		const cookie = signSession('admin', 'secret-a');
		expect(parseSession(cookie, 'secret-b')).toBeNull();
	});
});

describe('request helpers', async () => {
	const { safeNext, clientIp, hashPassword, verifyPassword } = await import('./auth.js');
	it('safeNext rejects off-site redirects', () => {
		expect(safeNext('/t/foo?x=1')).toBe('/t/foo?x=1');
		expect(safeNext('//evil.example')).toBe('/');
		expect(safeNext('/\\evil.example')).toBe('/');
		expect(safeNext('https://evil.example')).toBe('/');
		expect(safeNext(null)).toBe('/');
	});
	it('clientIp takes the proxy-appended (last) X-Forwarded-For entry', () => {
		expect(clientIp('1.1.1.1, 203.0.113.9', '10.0.0.1')).toBe('203.0.113.9');
		expect(clientIp(null, '10.0.0.1')).toBe('10.0.0.1');
	});
	it('verifies production-strength hashes (N=32768 exceeds default maxmem)', async () => {
		const prev = process.env.SCRYPT_N;
		process.env.SCRYPT_N = '32768';
		const h = await hashPassword('pw');
		process.env.SCRYPT_N = prev;
		expect(await verifyPassword('pw', h)).toBe(true);
		expect(await verifyPassword('nope', h)).toBe(false);
	});
});
