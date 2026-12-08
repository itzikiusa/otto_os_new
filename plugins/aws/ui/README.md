# AWS UI

`aws.mjs` provides the existing `#/aws` page and account, service, and Logs deep links. Load the stylesheet listed in its manifest before mounting the default export. The running host supplies the router, AWS account store, resource grants, and API transport. Athena and CloudWatch Logs both use the host's `@otto/host/modules/database/ResultsGrid.svelte` dependency.

```sh
npm ci
npm test
npm run build
```

Refresh with `npm run refresh -- /path/to/otto/ui`. Verify against the source with `OTTO_UI_SOURCE=/path/to/otto/ui npm test`.
