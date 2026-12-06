#!/usr/bin/env node
/**
 * hash-password.mjs — generate a scrypt password hash for DASHBOARD_PASSWORD_HASH
 *
 * Usage:
 *   node scripts/hash-password.mjs
 *
 * Prints the hash to stdout. Copy it into your .env file.
 */

import { createInterface } from 'node:readline/promises';
import { stdin as input, stdout as output } from 'node:process';
import { scrypt, randomBytes } from 'node:crypto';
import { promisify } from 'node:util';

const scryptAsync = promisify(scrypt);

const rl = createInterface({ input, output });

try {
	const password = await rl.question('Password: ');
	if (!password) {
		console.error('Error: password cannot be empty');
		process.exit(1);
	}

	const N = 32768;
	const r = 8;
	const p = 1;
	const keylen = 64;

	const salt = randomBytes(16);
	// @ts-ignore — overload types differ between Node versions
	const hash = await scryptAsync(password, salt, keylen, {
		N,
		r,
		p,
		maxmem: 128 * N * r + 16 * 1024 * 1024
	});

	console.log(
		`\nDASHBOARD_PASSWORD_HASH=scrypt:N=${N},r=${r},p=${p}:${salt.toString('hex')}:${hash.toString('hex')}`
	);
	console.log(
		'\nAdd the line above (without the DASHBOARD_PASSWORD_HASH= prefix if you already have the key) to your .env file.'
	);
} finally {
	rl.close();
}
