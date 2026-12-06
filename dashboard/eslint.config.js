import js from '@eslint/js';
import svelte from 'eslint-plugin-svelte';
import globals from 'globals';
import tseslint from '@typescript-eslint/eslint-plugin';
import tsparser from '@typescript-eslint/parser';
import svelteParser from 'svelte-eslint-parser';

export default [
	js.configs.recommended,
	{
		files: ['**/*.ts'],
		plugins: { '@typescript-eslint': tseslint },
		languageOptions: {
			parser: tsparser,
			globals: { ...globals.node, ...globals.browser, globalThis: 'readonly' }
		},
		rules: {
			'@typescript-eslint/no-explicit-any': 'warn',
			'@typescript-eslint/no-unused-vars': ['warn', { argsIgnorePattern: '^_' }],
			'no-unused-vars': 'off'
		}
	},
	{
		files: ['**/*.svelte'],
		plugins: { svelte, '@typescript-eslint': tseslint },
		processor: svelte.processors['.svelte'],
		languageOptions: {
			parser: svelteParser,
			parserOptions: { parser: tsparser },
			globals: { ...globals.browser }
		},
		rules: {
			...svelte.configs.recommended.rules,
			'no-unused-vars': 'off',
			'@typescript-eslint/no-unused-vars': ['warn', { argsIgnorePattern: '^_' }]
		}
	},
	{
		ignores: ['.svelte-kit/', 'build/', 'node_modules/', '*.config.js', '*.config.ts']
	}
];
