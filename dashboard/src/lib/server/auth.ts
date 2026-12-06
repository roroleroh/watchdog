/**
 * Session auth using HMAC-signed cookies and scrypt password hashing.
 * No native deps — uses Node's built-in `node:crypto`.
 */
import {
	createHmac,
	scrypt as scryptCb,
	timingSafeEqual,
	randomBytes,
	type BinaryLike
} from 'node:crypto';
import { promisify } from 'node:util';

// Promisified scrypt with options support
type ScryptFn = (
	password: BinaryLike,
	salt: BinaryLike,
	keylen: number,
	options: { N: number; r: number; p: number; maxmem?: number }
) => Promise<Buffer>;
const scryptAsync = promisify(scryptCb) as unknown as ScryptFn;

const SESSION_COOKIE = 'wd_session';
const SESSION_MAX_AGE = 30 * 24 * 60 * 60; // 30 days in seconds

// In-memory rate limit: IP -> [{timestamp}]
const loginAttempts = new Map<string, number[]>();
const RATE_LIMIT_WINDOW_MS = 15 * 60 * 1000; // 15 min
const RATE_LIMIT_MAX = 5;

export function checkRateLimit(ip: string): boolean {
	const now = Date.now();
	const attempts = (loginAttempts.get(ip) ?? []).filter((t) => now - t < RATE_LIMIT_WINDOW_MS);
	if (attempts.length >= RATE_LIMIT_MAX) return false;
	attempts.push(now);
	loginAttempts.set(ip, attempts);
	return true;
}

export function clearRateLimit(ip: string): void {
	loginAttempts.delete(ip);
}

// Node's default scrypt maxmem is 32 MiB, which N=32768,r=8 (128*N*r = 32 MiB) exceeds.
export function scryptMaxmem(N: number, r: number): number {
	return 128 * N * r + 16 * 1024 * 1024;
}

/** Return the session secret; refuse to run with a missing/weak one outside mock mode. */
export function sessionSecret(): string {
	const s = process.env.SESSION_SECRET ?? '';
	if (s.length >= 32) return s;
	if (process.env.MOCK === '1' || process.env.NODE_ENV === 'test')
		return 'dev-secret-not-for-production';
	throw new Error('SESSION_SECRET must be set (>= 32 chars)');
}

/** Only allow same-origin relative redirect targets ("/x", not "//host" or "/\host"). */
export function safeNext(next: string | null | undefined): string {
	if (!next || !next.startsWith('/') || next.startsWith('//') || next.startsWith('/\\')) return '/';
	return next;
}

/**
 * Client IP behind Traefik: Traefik appends the peer address to X-Forwarded-For, so the
 * LAST entry is the one it saw; earlier entries are client-controlled.
 */
export function clientIp(xff: string | null, fallback: string): string {
	if (!xff) return fallback;
	const parts = xff
		.split(',')
		.map((s) => s.trim())
		.filter(Boolean);
	return parts[parts.length - 1] ?? fallback;
}

/** Verify a password against a stored scrypt hash */
export async function verifyPassword(password: string, hash: string): Promise<boolean> {
	// Format: scrypt:N=65536,r=8,p=1:<salt_hex>:<hash_hex>
	try {
		const parts = hash.split(':');
		if (parts.length !== 4 || parts[0] !== 'scrypt') return false;
		const params = Object.fromEntries(parts[1].split(',').map((p) => p.split('=')));
		const N = parseInt(params.N ?? '65536');
		const r = parseInt(params.r ?? '8');
		const p = parseInt(params.p ?? '1');
		const salt = Buffer.from(parts[2], 'hex');
		const storedHash = Buffer.from(parts[3], 'hex');
		if (storedHash.length < 16 || N > 1 << 20) return false;
		const derived = await scryptAsync(password, salt, storedHash.length, {
			N,
			r,
			p,
			maxmem: scryptMaxmem(N, r)
		});
		return timingSafeEqual(derived, storedHash);
	} catch {
		return false;
	}
}

/** Hash a password for storage.
 *  Production: N=32768 (32MB). Tests override with SCRYPT_N env for speed.
 */
export async function hashPassword(password: string): Promise<string> {
	const salt = randomBytes(16);
	const N = parseInt(process.env.SCRYPT_N ?? '32768');
	const r = 8,
		p = 1;
	const derived = await scryptAsync(password, salt, 64, { N, r, p, maxmem: scryptMaxmem(N, r) });
	return `scrypt:N=${N},r=${r},p=${p}:${salt.toString('hex')}:${derived.toString('hex')}`;
}

/** Sign a session payload and return a cookie value */
export function signSession(userId: string, secret: string): string {
	const payload = Buffer.from(
		JSON.stringify({ userId, exp: Date.now() + SESSION_MAX_AGE * 1000 })
	).toString('base64url');
	const sig = createHmac('sha256', secret).update(payload).digest('base64url');
	return `${payload}.${sig}`;
}

/** Verify and parse a signed session cookie */
export function parseSession(value: string, secret: string): { userId: string } | null {
	try {
		const dotIdx = value.lastIndexOf('.');
		if (dotIdx < 0) return null;
		const payload = value.slice(0, dotIdx);
		const sig = value.slice(dotIdx + 1);
		const expectedSig = createHmac('sha256', secret).update(payload).digest('base64url');
		if (!timingSafeEqual(Buffer.from(sig), Buffer.from(expectedSig))) return null;
		const data = JSON.parse(Buffer.from(payload, 'base64url').toString());
		if (data.exp < Date.now()) return null;
		return { userId: data.userId };
	} catch {
		return null;
	}
}

export function makeSessionCookie(value: string, secure: boolean): string {
	const flags = [
		`${SESSION_COOKIE}=${value}`,
		`Max-Age=${SESSION_MAX_AGE}`,
		'Path=/',
		'HttpOnly',
		'SameSite=Lax'
	];
	if (secure) flags.push('Secure');
	return flags.join('; ');
}

export function clearSessionCookie(secure: boolean): string {
	const flags = [`${SESSION_COOKIE}=`, 'Max-Age=0', 'Path=/', 'HttpOnly', 'SameSite=Lax'];
	if (secure) flags.push('Secure');
	return flags.join('; ');
}

export { SESSION_COOKIE };
