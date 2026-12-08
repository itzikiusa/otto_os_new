# Skills Lab UI

The package builds Otto’s current Skills Lab page and its lazy Review and Evaluator panels. `skills-eval.mjs` provides the default export for `#/skills-eval`, including the Bundled view, review and evaluator subroutes, and evaluator defaults. Settings aliases and cross-feature links continue to resolve through the host router.

```sh
npm ci
npm test
npm run build
```

Load the stylesheet and entry declared in the generated manifest. Resolve `@otto/host/` imports to Otto’s existing Svelte components and module instances, including the workspace, auth, route and Skills Lab stores. The manifest records the frozen Otto source revision, source and shared design hashes, emitted imports and artifact digests.

To refresh the frozen source and compare the built artifacts:

```sh
npm run refresh -- /path/to/otto/ui
OTTO_UI_SOURCE=/path/to/otto/ui npm test
```
