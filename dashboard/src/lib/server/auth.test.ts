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
