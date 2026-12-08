package httpapi

import "otto/internal/state/testfixture"

// Only newFixture borrows this lazy pristine template. Each fixture keeps its
// own production-reopened DB, WAL, seeds and close lifetime. Package TestMain
// closes the template after all tests/cleanups; executable helper branches exit
// before m.Run without initializing any template database.
var pluginHTTPFeatureFixtures = testfixture.NewFeatureSuite()
