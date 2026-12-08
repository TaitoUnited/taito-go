// @ts-check
import { defineConfig } from 'eslint/config';
import js from '@eslint/js';
import tseslint from 'typescript-eslint';
import eslintPluginAstro from 'eslint-plugin-astro';
import eslintPluginImportX from 'eslint-plugin-import-x';
import eslintConfigPrettier from 'eslint-config-prettier';

export default defineConfig(
  {
    // The keycap kit files are copied as they are; see src/keycap/sounds.ts.
    ignores: ['dist/', '.astro/', 'src/keycap/*.js'],
  },
  js.configs.recommended,
  tseslint.configs.recommended,
  eslintPluginAstro.configs.recommended,
  eslintPluginImportX.configs['flat/recommended'],
  {
    settings: {
      'import-x/resolver': {
        typescript: true,
      },
      'import-x/ignore': ['src/keycap/.*\\.js$'],
    },
    rules: {
      'no-var': 'error',
      'import-x/no-unresolved': ['error', { ignore: ['^astro:'] }],
      'import-x/order': [
        'error',
        {
          groups: [
            ['builtin', 'external', 'internal'],
            ['parent', 'sibling', 'index'],
          ],
        },
      ],
      'import-x/no-named-as-default-member': 'off',
    },
  },
  eslintConfigPrettier
);
