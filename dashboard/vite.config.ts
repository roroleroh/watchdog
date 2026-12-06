// @ts-nocheck
import { sveltekit } from '@sveltejs/kit/vite';
import { defineConfig } from 'vitest/config';

/**
 * Svelte 5 + Vite 6 compatibility fix.
 *
 * Problem: Vite 6 tree-shakes svelte/internal/init-operations even when
 * injected as a side-effect import. Without init_operations() being called:
 *   - first_child_getter and next_sibling_getter stay set to invalid_bundler_config
 *     → any DOM traversal during hydration throws
 *   - $document and $window stay undefined
 *     → document.title = ... from <svelte:head><title> throws "Cannot set properties
 *       of undefined (setting 'title')"
 *
 * Fix: generateBundle (runs after esbuild minification) patches the final chunk:
 *   1. The two DOM getter vars (firstChild/nextSibling) are set to real Node.prototype
 *      property descriptors, using the error sentinel's name as a discriminator.
 *   2. The $document var (declared but uninitialized before them) is set to `document`.
 *
 * Both patches guard with typeof for SSR safety.
 */
function svelteInitPlugin() {
	return {
		name: 'svelte-init-operations',
		apply: 'build',
		// generateBundle runs after all renderChunk transforms, including Vite's
		// esbuild minification step, so we see the final minified variable names.
		generateBundle(_opts, bundle) {
			for (const [fileName, chunk] of Object.entries(bundle)) {
				if (!('code' in chunk)) continue;
				let code = chunk.code as string;
				if (!code.includes('invalid_bundler_config')) continue;

				// Find the minified error sentinel function name (e.g. "ir")
				const errFnMatch = code.match(/function ([\w$]+)\(\)[^{]*\{[^"]*"invalid_bundler_config/);
				if (!errFnMatch) {
					console.warn('[svelte-init] WARNING: could not find error function in', fileName);
					continue;
				}
				const ef = errFnMatch[1];

				// The two DOM getter vars are the ONLY vars initialised to this sentinel.
				// They appear in a var declaration with an uninitialized $document var before them:
				//   var <docVar>,<firstChildVar>=ef,<nextSiblingVar>=ef;
				const fullRe = new RegExp(`var ([\\w$]+),([\\w$]+)=${ef},([\\w$]+)=${ef}([;,)])`);
				const m = code.match(fullRe);
				if (!m) {
					// Fall back: match only the two getter vars (no preceding $document var)
					const getterRe = new RegExp(`,([\\w$]+)=${ef},([\\w$]+)=${ef}([;,)])`);
					const m2 = code.match(getterRe);
					if (!m2) {
						console.warn('[svelte-init] WARNING: getter pattern not found in', fileName);
						continue;
					}
					const [, varA, varB, term] = m2;
					console.log(
						`[svelte-init] patching ${fileName}: ${varA}=firstChild, ${varB}=nextSibling`
					);
					const fg = `typeof Node!=="undefined"?Object.getOwnPropertyDescriptor(Node.prototype,"firstChild").get:${ef}`;
					const ng = `typeof Node!=="undefined"?Object.getOwnPropertyDescriptor(Node.prototype,"nextSibling").get:${ef}`;
					code = code.replace(getterRe, `,${varA}=${fg},${varB}=${ng}${term}`);
				} else {
					const [, docVar, varA, varB, term] = m;
					console.log(
						`[svelte-init] patching ${fileName}: ${docVar}=$document, ${varA}=firstChild, ${varB}=nextSibling`
					);
					// $document: needed for <svelte:head><title> → document.title = ...
					const docInit = `typeof document!=="undefined"?document:undefined`;
					// firstChild/nextSibling DOM property descriptor getters
					const fg = `typeof Node!=="undefined"?Object.getOwnPropertyDescriptor(Node.prototype,"firstChild").get:${ef}`;
					const ng = `typeof Node!=="undefined"?Object.getOwnPropertyDescriptor(Node.prototype,"nextSibling").get:${ef}`;
					code = code.replace(
						fullRe,
						`var ${docVar}=${docInit},${varA}=${fg},${varB}=${ng}${term}`
					);
				}

				(chunk as { code: string }).code = code;
			}
		}
	};
}

export default defineConfig({
	plugins: [sveltekit(), svelteInitPlugin()],
	test: {
		include: ['src/**/*.{test,spec}.{js,ts}'],
		environment: 'node',
		env: {
			SCRYPT_N: '1024'
		}
	}
});
