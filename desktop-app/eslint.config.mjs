// ESLint flat config: type-aware TypeScript rules for the renderer,
// Electron main/preload and the Playwright specs.
import js from "@eslint/js";
import { builtinModules } from "node:module";
import globals from "globals";
import tseslint from "typescript-eslint";

export default tseslint.config(
  {
    ignores: [
      "dist/**",
      "dist-electron/**",
      "release/**",
      "node_modules/**",
      "test-results/**",
      "playwright-report/**",
      // Extracted third-party WASM binding; not our source.
      "voice/**",
    ],
  },
  js.configs.recommended,
  ...tseslint.configs.recommended,
  {
    files: ["**/*.ts"],
    languageOptions: {
      parserOptions: {
        projectService: { allowDefaultProject: ["playwright.config.ts"] },
        tsconfigRootDir: import.meta.dirname,
      },
    },
    rules: {
      "@typescript-eslint/no-floating-promises": "error",
      "@typescript-eslint/no-misused-promises": [
        "error",
        { checksVoidReturn: { arguments: false, attributes: false } },
      ],
      "@typescript-eslint/await-thenable": "error",
      "@typescript-eslint/no-unnecessary-type-assertion": "error",
      "@typescript-eslint/consistent-type-imports": ["error", { fixStyle: "inline-type-imports" }],
      "@typescript-eslint/no-unused-vars": [
        "error",
        { argsIgnorePattern: "^_", varsIgnorePattern: "^_", caughtErrors: "none" },
      ],
      "no-empty": ["error", { allowEmptyCatch: false }],
      "no-duplicate-imports": "error",
      "prefer-const": "error",
      eqeqeq: ["error", "always", { null: "ignore" }],
    },
  },
  {
    files: ["src/**/*.ts"],
    languageOptions: { globals: globals.browser },
    rules: {
      "@typescript-eslint/no-restricted-imports": [
        "error",
        {
          paths: builtinModules.map((name) => ({
            name,
            message: "Renderer code uses desktop capabilities through core/api.ts, not Node APIs.",
          })),
          patterns: [
            {
              group: ["node:*", "electron", "electron/*", "**/electron/**"],
              message: "Keep privileged implementations outside the renderer; share types through contracts/.",
            },
          ],
        },
      ],
    },
  },
  {
    files: ["electron/**/*.ts"],
    languageOptions: { globals: globals.node },
  },
  {
    files: ["electron/main.ts"],
    rules: {
      "no-restricted-syntax": [
        "error",
        {
          selector:
            "MemberExpression:matches([property.name='send'], [property.value='send']):matches([object.name='webContents'], [object.property.name='webContents'], [object.property.value='webContents'])",
          message: "Send renderer events through sendDesktopEvent so main and preload share the channel contract.",
        },
      ],
    },
  },
  {
    files: ["e2e/**/*.ts", "*.config.ts"],
    languageOptions: { globals: { ...globals.node, ...globals.browser } },
    rules: {
      // Specs poke at window stubs through `any`.
      "@typescript-eslint/no-explicit-any": "off",
    },
  },
  {
    files: ["e2e/**/*.js"],
    languageOptions: { globals: globals.browser, sourceType: "script" },
    rules: {
      "@typescript-eslint/no-unused-vars": ["error", { argsIgnorePattern: "^_", varsIgnorePattern: "^_" }],
    },
  },
  {
    files: ["*.mjs", "scripts/**/*.test.mjs", "scripts/voice-assets.mjs", "voice-worker/**/*.mjs"],
    languageOptions: { globals: { ...globals.node, fetch: "readonly" } },
  },
);
