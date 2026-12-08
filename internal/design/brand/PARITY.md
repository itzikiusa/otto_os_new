# Shared BrandModel dependency

The neutral leaf ports actual `crates/otto-design/src/brand/doc.rs` BrandModel/CSS helpers at read-only source pin `1f2ef5417569cd885d4768c34f10deca770c4b6d`. It is consumed by the real Site theme/export, not a CSS-only substitute. All colors/fonts/type/radius/space/logos/name/voice/imagery fields and Flat/CSSVars/FontForStyle helpers are represented. Parsing keeps source lenient filtering, insertion order, scalar numeric kinds, group/logo count order, source names/URI validation, bounded strings, normalized hex and clone ownership.

Actual validators and URI parsing are reused from `designhall`, whose validator/extraction source cases were already ported. This leaf currently imports that package; neither Design Hall nor its base HTTP adapter imports this brand leaf, so no package cycle exists. A future shared pure validator extraction may remove that dependency without duplicating semantics.

Source model/helper fixtures are first-party private tests. Initial undefined APIs produced RED, then the full brand race passed 1.255 s; final model/CSS/helper race passed 1.272 s. `testdata/source.json` links four original cases / 46 source assert-macro sites to the Go cases with current file/body hashes. This is authored case-level provenance, not independent assertion-expression certification. The Site generator refreshes both brand and Site manifests.

This is the model dependency, not a claim that the broader Brand Kit export/HTTP/import family is complete. No native tools, external services, real profiles, source mutations or host mounts were used.
