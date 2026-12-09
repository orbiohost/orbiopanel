// Shared flat ESLint configs. Rules are errors, not warnings: CI must fail.
import js from "@eslint/js"
import nextVitals from "eslint-config-next/core-web-vitals"
import prettier from "eslint-config-prettier"
import globals from "globals"
import tseslint from "typescript-eslint"

const security = {
  rules: {
    // Never render raw HTML or build code from strings.
    "react/no-danger": "error",
    "no-eval": "error",
    "no-implied-eval": "error",
    "no-new-func": "error",
    "no-restricted-imports": [
      "error",
      {
        paths: [{ name: "cn", message: "Use cn from @orbiopanel/ui/lib/utils (clsx + tailwind-merge)." }],
      },
    ],
    "no-restricted-syntax": [
      "error",
      {
        selector: "MemberExpression[property.name='innerHTML']",
        message: "Do not use innerHTML; render with React.",
      },
      {
        selector: "CallExpression[callee.property.name='insertAdjacentHTML']",
        message: "Do not inject HTML.",
      },
    ],
  },
}

function typed(tsconfigRootDir) {
  return [
    ...tseslint.configs.strictTypeChecked,
    ...tseslint.configs.stylisticTypeChecked,
    {
      languageOptions: { parserOptions: { projectService: true, tsconfigRootDir } },
      rules: {
        // Types, not interfaces: unions and mapped types are common here, one style throughout.
        "@typescript-eslint/consistent-type-definitions": ["error", "type"],
        "@typescript-eslint/restrict-template-expressions": ["error", { allowNumber: true }],
        "@typescript-eslint/no-confusing-void-expression": ["error", { ignoreArrowShorthand: true }],
        "@typescript-eslint/no-misused-promises": ["error", { checksVoidReturn: { attributes: false } }],
      },
    },
    { files: ["**/*.js", "**/*.mjs"], ...tseslint.configs.disableTypeChecked },
  ]
}

/** For packages/ui: React + TypeScript strict. */
export function reactConfig(tsconfigRootDir) {
  return tseslint.config(
    { ignores: ["dist/**", "node_modules/**"] },
    js.configs.recommended,
    ...nextVitals,
    ...typed(tsconfigRootDir),
    security,
    { languageOptions: { globals: { ...globals.browser } } },
    {
      // Vendored shadcn components: keep upstream code reviewable against the registry.
      files: ["src/components/**/*.tsx"],
      rules: {
        "@typescript-eslint/no-unnecessary-condition": "off",
        "@typescript-eslint/prefer-nullish-coalescing": "off",
        "@typescript-eslint/no-unnecessary-type-conversion": "off",
        "@typescript-eslint/array-type": "off",
        "@typescript-eslint/no-confusing-void-expression": "off",
        "@next/next/no-img-element": "off",
      },
    },
    prettier,
  )
}

/** For apps/web. */
export function nextConfig(tsconfigRootDir) {
  return tseslint.config(
    { ignores: [".next/**", "out/**", "next-env.d.ts", "playwright-report/**", "test-results/**"] },
    js.configs.recommended,
    ...nextVitals,
    ...typed(tsconfigRootDir),
    security,
    prettier,
  )
}
