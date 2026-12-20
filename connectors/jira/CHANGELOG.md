# Changelog

## [0.5.3](https://github.com/jordansmall/spindrift/compare/jira-v0.5.2...jira-v0.5.3) (2026-12-20)


### Tests

* **connectors:** run TestMain through the SDK's RunWithFakeHost ([8d03461](https://github.com/jordansmall/spindrift/commit/8d03461218dc540b95a96c2315363549c144f57c)), closes [#7635](https://github.com/jordansmall/spindrift/issues/7635)

## [0.5.2](https://github.com/jordansmall/spindrift/compare/jira-v0.5.1...jira-v0.5.2) (2026-12-11)


### Bug Fixes

* **sdk:** class an empty or cut-off 2xx answer as transient ([aa5c341](https://github.com/jordansmall/spindrift/commit/aa5c341f875297e1d2189713289002a503fa6c22)), closes [#8192](https://github.com/jordansmall/spindrift/issues/8192)

## [0.5.1](https://github.com/jordansmall/spindrift/compare/jira-v0.5.0...jira-v0.5.1) (2026-12-07)


### Bug Fixes

* **jira:** keep descriptions off the Dispatchable list read ([bd44542](https://github.com/jordansmall/spindrift/commit/bd44542e5dc2c82833c94949ba77732bc390f693)), closes [#7860](https://github.com/jordansmall/spindrift/issues/7860)

## [0.5.0](https://github.com/jordansmall/spindrift/compare/jira-v0.4.0...jira-v0.5.0) (2026-12-01)


### ⚠ BREAKING CHANGES

* **connectors:** Connector flakes no longer export flakeModules.default and core.lib.connectorModule is gone; register a Connector by adding its connectorData output to spindrift.connectorData.
* **jira:** SPINDRIFT_JIRA_CONNECTOR_TOKEN and SPINDRIFT_JIRA_CONNECTOR_EMAIL are removed. Move their values to JIRA_TOKEN and JIRA_EMAIL, and SPINDRIFT_JIRA_CONNECTOR_TOKEN_CMD to JIRA_TOKEN_CMD.

### Features

* **connectorconformance:** check that declared capabilities answer ([991fc13](https://github.com/jordansmall/spindrift/commit/991fc13b44f65b5882f77b3d676d5f136c2c6a47)), closes [#7574](https://github.com/jordansmall/spindrift/issues/7574)
* **connectors:** register the jira Connector as data ([e0ae5a5](https://github.com/jordansmall/spindrift/commit/e0ae5a55bfcba955aa38e1ab366acb272f21656e)), closes [#7558](https://github.com/jordansmall/spindrift/issues/7558)
* **jira:** authorize the jira Connector with JIRA_TOKEN and JIRA_EMAIL ([2cf3e6e](https://github.com/jordansmall/spindrift/commit/2cf3e6e862df2ef4626beb193e164f6eb6e9b1f3)), closes [#7501](https://github.com/jordansmall/spindrift/issues/7501)


### Bug Fixes

* **connector/jira:** page listings through the SDK's Pages loop ([9880b02](https://github.com/jordansmall/spindrift/commit/9880b026eb2558d816b3f5fd6b1a5071d45ccfa1)), closes [#7571](https://github.com/jordansmall/spindrift/issues/7571)
* **connector/jira:** send and decode through the SDK's SendJSON ([cba9c0b](https://github.com/jordansmall/spindrift/commit/cba9c0b99fe937b0dbf643cb03576b7c5003a89c)), closes [#7571](https://github.com/jordansmall/spindrift/issues/7571)


### Security

* **connector/jira:** refuse an unusable path segment before sending ([1fe6318](https://github.com/jordansmall/spindrift/commit/1fe63185bb7d1db70578773aa4bef7efc3877ef8)), closes [#7571](https://github.com/jordansmall/spindrift/issues/7571)


### Code Refactoring

* **connectors:** drop the flake-module registration path ([cc88d2e](https://github.com/jordansmall/spindrift/commit/cc88d2e506394742c94394806726e4ea351843ff)), closes [#7562](https://github.com/jordansmall/spindrift/issues/7562)
* **jira:** drop the send seam and test on the SDK fake host ([e5400f3](https://github.com/jordansmall/spindrift/commit/e5400f3b52297c3f2d003d83473313a25960b854)), closes [#7568](https://github.com/jordansmall/spindrift/issues/7568)


### Tests

* **jira:** run the hostile corpus and the capability check ([c44b6b9](https://github.com/jordansmall/spindrift/commit/c44b6b9f50920c2ad4d93413b112bdf6640b6ab2)), closes [#7574](https://github.com/jordansmall/spindrift/issues/7574)
* **sdk:** declare X-Token on the SendJSON test's POST route ([b8ebfab](https://github.com/jordansmall/spindrift/commit/b8ebfab838ad3b6b8e59ce481c55454a9fccb562))

## [0.4.0](https://github.com/jordansmall/spindrift/compare/jira-v0.3.0...jira-v0.4.0) (2026-11-24)


### ⚠ BREAKING CHANGES

* **launcher:** a run-input document that still carries a backend row's shadow, shadowEvery or primary field fails to load; regenerate it.

### Features

* **connectors/jira:** report error classes on non-2xx and transport ([5bc8a72](https://github.com/jordansmall/spindrift/commit/5bc8a72cc2f3f8630131696e6fc486bcce9b59cf)), closes [#7459](https://github.com/jordansmall/spindrift/issues/7459) [#7367](https://github.com/jordansmall/spindrift/issues/7367)
* **launcher:** delete the backend read shadow ([c04637b](https://github.com/jordansmall/spindrift/commit/c04637b422e5d9e7cca4e55ca75dbbf516e930c0)), closes [#7456](https://github.com/jordansmall/spindrift/issues/7456) [#7359](https://github.com/jordansmall/spindrift/issues/7359) [#7298](https://github.com/jordansmall/spindrift/issues/7298)


### Bug Fixes

* **jira:** report an anonymous comment author as Anonymous ([2ea5aca](https://github.com/jordansmall/spindrift/commit/2ea5aca7fe5ec5daa51bd2274ce9828252390a2d)), closes [#7464](https://github.com/jordansmall/spindrift/issues/7464)

## [0.3.0](https://github.com/jordansmall/spindrift/compare/jira-v0.2.0...jira-v0.3.0) (2026-11-23)


### ⚠ BREAKING CHANGES

* **sdk:** Reader.LabeledPage takes a route []Selector argument after label.

### Features

* **connectors/jira:** report each status's category ([40655ef](https://github.com/jordansmall/spindrift/commit/40655efe08c04a0ad35c17d1ef0171e7ae786bf9)), closes [#7337](https://github.com/jordansmall/spindrift/issues/7337)
* **connectors/jira:** route queries and filing by label and Component ([f6bb7ec](https://github.com/jordansmall/spindrift/commit/f6bb7ec1ef67c05cd48e44aa4133ce5b702d904d)), closes [#7333](https://github.com/jordansmall/spindrift/issues/7333)
* **sdk:** add the tracker.matchesRoute per-issue route read ([cc44f85](https://github.com/jordansmall/spindrift/commit/cc44f858138cf314a9358a3884328f8fb81b42cf)), closes [#7335](https://github.com/jordansmall/spindrift/issues/7335)
* **sdk:** carry the Issue route on filing and the labeled read ([68d146d](https://github.com/jordansmall/spindrift/commit/68d146d56d8b4610f489376f7d43e0ec7f366520)), closes [#7333](https://github.com/jordansmall/spindrift/issues/7333)


### Bug Fixes

* **jira:** carry Jira's reason on a refused request ([0b5f7c2](https://github.com/jordansmall/spindrift/commit/0b5f7c21275473ccedddbffb362785251d170832)), closes [#7336](https://github.com/jordansmall/spindrift/issues/7336)
* **jira:** give the Connector module a dedup key ([df9646e](https://github.com/jordansmall/spindrift/commit/df9646ed9659a9b85b37aec3f540bd34d5ee782a)), closes [#7417](https://github.com/jordansmall/spindrift/issues/7417)

## [0.2.0](https://github.com/jordansmall/spindrift/compare/jira-v0.1.1...jira-v0.2.0) (2026-11-21)


### ⚠ BREAKING CHANGES

* **nix:** spindrift.connectors.jira.primary = true now fails evaluation; drop the option, since the Connector is jira's only backend.

### Features

* **connector/jira:** page tracker.labeled by Jira's own cursor ([e30abf7](https://github.com/jordansmall/spindrift/commit/e30abf7522c4c206a9835640ae0c960d596e4e80)), closes [#7137](https://github.com/jordansmall/spindrift/issues/7137)
* **nix:** refuse `primary` on the jira Connector row ([180f6b7](https://github.com/jordansmall/spindrift/commit/180f6b735a90243568897d563ff69099cb0024a3)), closes [#6858](https://github.com/jordansmall/spindrift/issues/6858)
* **sdk:** carry limit and fresh on tracker.count ([994cebe](https://github.com/jordansmall/spindrift/commit/994cebe1776683a956e24dd8cff2399ba8a45969)), closes [#6982](https://github.com/jordansmall/spindrift/issues/6982)


### Documentation

* describe jira as running through its Connector only ([04cc8ce](https://github.com/jordansmall/spindrift/commit/04cc8cefa81c65a2cac38afd5983cbc12fcd8a7e)), closes [#6858](https://github.com/jordansmall/spindrift/issues/6858)


### Code Refactoring

* **jira:** delete the native jira adapter ([fadfbba](https://github.com/jordansmall/spindrift/commit/fadfbba6308f86cc8f10ccf51021d93839c80e92)), closes [#6858](https://github.com/jordansmall/spindrift/issues/6858)

## [0.1.1](https://github.com/jordansmall/spindrift/compare/jira-v0.1.0...jira-v0.1.1) (2026-11-18)


### Features

* **connectors:** add the jira Connector subflake ([8b502a9](https://github.com/jordansmall/spindrift/commit/8b502a91e7d698e0a0b9d11064eefa6b630fbb67)), closes [#6853](https://github.com/jordansmall/spindrift/issues/6853)
* **connectors:** run the conformance suite from each subflake ([7de4ddc](https://github.com/jordansmall/spindrift/commit/7de4ddc2170f9e9d3129d2580fdf917fa1196052)), closes [#7009](https://github.com/jordansmall/spindrift/issues/7009)
* **jira-connector:** serve the doctor and demand-count reads ([8e9e97c](https://github.com/jordansmall/spindrift/commit/8e9e97c91fef349fe0dbc7e5730e5743bc31e12c)), closes [#6856](https://github.com/jordansmall/spindrift/issues/6856)
* **jira:** perform transitions and label edits in the jira Connector ([07bd9d1](https://github.com/jordansmall/spindrift/commit/07bd9d176bbc0bceb4eb491e0b61434da16f835d)), closes [#6854](https://github.com/jordansmall/spindrift/issues/6854)
* **jira:** post comments and file issues from the Connector ([6e7d6c7](https://github.com/jordansmall/spindrift/commit/6e7d6c79ba616ee33f50dfcb5cc96f8863980de3)), closes [#6855](https://github.com/jordansmall/spindrift/issues/6855)
* **jira:** serve the labeled dedup scan from the Connector ([3c47416](https://github.com/jordansmall/spindrift/commit/3c4741685dfc38e8dc8b307073e8ebc1e97181fe)), closes [#7127](https://github.com/jordansmall/spindrift/issues/7127)
* **jira:** ship jira's tracker fragments from its Connector ([0145369](https://github.com/jordansmall/spindrift/commit/01453699aaf65a047253d8adb5554ecdeb6e50ce)), closes [#6857](https://github.com/jordansmall/spindrift/issues/6857)


### Documentation

* describe primary per backend and how to switch jira ([4960b4c](https://github.com/jordansmall/spindrift/commit/4960b4c21d6bfcdc351a9691b253e3c08883ae93)), closes [#7127](https://github.com/jordansmall/spindrift/issues/7127)
