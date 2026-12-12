# Changelog

## [0.4.1](https://github.com/jordansmall/spindrift/compare/opencode-v0.4.0...opencode-v0.4.1) (2026-12-12)


### Features

* **opencode:** add a heartbeat tool table and model family ([1130fa3](https://github.com/jordansmall/spindrift/commit/1130fa341e2763935a4f1ab6a01a4ab44cc32e93)), closes [#8289](https://github.com/jordansmall/spindrift/issues/8289)
* **opencode:** show tool activity in the live heartbeat ([d4246c6](https://github.com/jordansmall/spindrift/commit/d4246c6d425037572fc6ab85176e1d0e98d565e0)), closes [#8289](https://github.com/jordansmall/spindrift/issues/8289)


### Tests

* **connectors:** refresh heartbeat goldens for packed narration ([9aac4a6](https://github.com/jordansmall/spindrift/commit/9aac4a664dc83d8959ef507a6b027e5e83c59b08)), closes [#8287](https://github.com/jordansmall/spindrift/issues/8287)
* **opencode:** expect count, phase and header lines in heartbeats ([8f7a8d1](https://github.com/jordansmall/spindrift/commit/8f7a8d163554a4505711c943f821ff9a98213a3d)), closes [#8289](https://github.com/jordansmall/spindrift/issues/8289)
* **opencode:** pin the heartbeat tool table and model family ([aaef63b](https://github.com/jordansmall/spindrift/commit/aaef63b68a76f94f17009cedca8fdcba68fb7810)), closes [#8289](https://github.com/jordansmall/spindrift/issues/8289)

## [0.4.0](https://github.com/jordansmall/spindrift/compare/opencode-v0.3.0...opencode-v0.4.0) (2026-12-07)


### ⚠ BREAKING CHANGES

* **nix:** spindrift.connectors.<name>.shadow, shadowEvery and primary are retired; setting any of them is an evaluation error. mkHarness no longer takes shadowDrivers or primaryDrivers, so passing either is an unexpected-argument error.
* **driver:** spindrift.connectors.opencode.primary and .shadow, and opencode in shadowDrivers or primaryDrivers, fail evaluation, and `spindrift shadow-replay --driver opencode` is refused; the opencode Connector is always the opencode Driver. A resumed opencode Pass no longer looks up its earlier session in OPENCODE_DB, so it falls back to the cold-context flow, as it already did on dogfood.
* **connectors:** Connector flakes no longer export flakeModules.default and core.lib.connectorModule is gone; register a Connector by adding its connectorData output to spindrift.connectorData.
* **driver:** the SDK's driver.Strategy.SessionFlags returns a driver.SessionFlag instead of a string, and the driver.sessionFlags result is {flag, value} instead of {flags}.

### Features

* **connector/opencode:** make opencode a Connector subflake ([29ce044](https://github.com/jordansmall/spindrift/commit/29ce0449f5d8b4d167052260043623fd6cedfa70)), closes [#6873](https://github.com/jordansmall/spindrift/issues/6873)
* **connector/opencode:** port the opencode Strategy to a Connector ([e10214d](https://github.com/jordansmall/spindrift/commit/e10214d351ff2b8f068b5673cac857dafb5b9d13)), closes [#6873](https://github.com/jordansmall/spindrift/issues/6873)
* **connectors:** register the claude, opencode and pi Drivers as data ([64601ef](https://github.com/jordansmall/spindrift/commit/64601efe156d381cd20b44fc7c1ab4f7a70e4a86)), closes [#7559](https://github.com/jordansmall/spindrift/issues/7559)
* **driver:** answer driver.sessionFlags as a flag and a value ([f475053](https://github.com/jordansmall/spindrift/commit/f4750538566e44c9c1eb34b0b823771b2a9e11a8)), closes [#7507](https://github.com/jordansmall/spindrift/issues/7507)
* **driver:** delete the native opencode Strategy ([f07af39](https://github.com/jordansmall/spindrift/commit/f07af393cbebc74deafaf98d204f12fdd0bc83c9)), closes [#6877](https://github.com/jordansmall/spindrift/issues/6877)
* **nix:** retire the shadow and primary row switches ([f4686e8](https://github.com/jordansmall/spindrift/commit/f4686e830d517811aa690da44200c96271e9336c)), closes [#6879](https://github.com/jordansmall/spindrift/issues/6879)


### Documentation

* **corpus:** fix the reference link in the Connector corpus notes ([6755d8c](https://github.com/jordansmall/spindrift/commit/6755d8c6ec8279fbd46e16fa882e3d40caace282)), closes [#8081](https://github.com/jordansmall/spindrift/issues/8081)
* **go:** trim and correct comments in Go sources ([b5ea3c7](https://github.com/jordansmall/spindrift/commit/b5ea3c7b4ded1ce6d19cd14b0d02c1749b1530ab))
* record the opencode cut-over ([4568997](https://github.com/jordansmall/spindrift/commit/45689975121fc040739ba26e44f57a40a3eadfec)), closes [#6877](https://github.com/jordansmall/spindrift/issues/6877)


### Code Refactoring

* **connectors:** drop the flake-module registration path ([cc88d2e](https://github.com/jordansmall/spindrift/commit/cc88d2e506394742c94394806726e4ea351843ff)), closes [#7562](https://github.com/jordansmall/spindrift/issues/7562)
* **driverkit:** move the session and JSON helpers to the SDK ([0f2716e](https://github.com/jordansmall/spindrift/commit/0f2716e1e9088b3200c9d926f8a574268a69a6c9)), closes [#6879](https://github.com/jordansmall/spindrift/issues/6879)


### Tests

* **connector/opencode:** make the header-merge seed deterministic ([1fc1445](https://github.com/jordansmall/spindrift/commit/1fc144548df72c108947f043a6df016631152738)), closes [#6874](https://github.com/jordansmall/spindrift/issues/6874)
* **connector/opencode:** re-sync the reference from native's fix ([a6fc0b8](https://github.com/jordansmall/spindrift/commit/a6fc0b83390750c7765fb3d183f007cdc08775cd)), closes [#7388](https://github.com/jordansmall/spindrift/issues/7388)


### Miscellaneous Chores

* release main ([42e4ef9](https://github.com/jordansmall/spindrift/commit/42e4ef93d81612d73a3beb33acb6afa39ddd4781))
* release main ([a93522e](https://github.com/jordansmall/spindrift/commit/a93522e17fb3ec761d095633263795d77970de75))
* release main ([54ca36b](https://github.com/jordansmall/spindrift/commit/54ca36bc787ca7581eb4ec297ea7664804b0a635))
* release main ([34a1ece](https://github.com/jordansmall/spindrift/commit/34a1ece4c831acfa8484b736c60306fa6720bfe6))

## [0.3.0](https://github.com/jordansmall/spindrift/compare/opencode-v0.2.0...opencode-v0.3.0) (2026-12-04)


### ⚠ BREAKING CHANGES

* **nix:** spindrift.connectors.<name>.shadow, shadowEvery and primary are retired; setting any of them is an evaluation error. mkHarness no longer takes shadowDrivers or primaryDrivers, so passing either is an unexpected-argument error.
* **driver:** spindrift.connectors.opencode.primary and .shadow, and opencode in shadowDrivers or primaryDrivers, fail evaluation, and `spindrift shadow-replay --driver opencode` is refused; the opencode Connector is always the opencode Driver. A resumed opencode Pass no longer looks up its earlier session in OPENCODE_DB, so it falls back to the cold-context flow, as it already did on dogfood.

### Features

* **driver:** delete the native opencode Strategy ([f07af39](https://github.com/jordansmall/spindrift/commit/f07af393cbebc74deafaf98d204f12fdd0bc83c9)), closes [#6877](https://github.com/jordansmall/spindrift/issues/6877)
* **nix:** retire the shadow and primary row switches ([f4686e8](https://github.com/jordansmall/spindrift/commit/f4686e830d517811aa690da44200c96271e9336c)), closes [#6879](https://github.com/jordansmall/spindrift/issues/6879)


### Documentation

* record the opencode cut-over ([4568997](https://github.com/jordansmall/spindrift/commit/45689975121fc040739ba26e44f57a40a3eadfec)), closes [#6877](https://github.com/jordansmall/spindrift/issues/6877)


### Code Refactoring

* **driverkit:** move the session and JSON helpers to the SDK ([0f2716e](https://github.com/jordansmall/spindrift/commit/0f2716e1e9088b3200c9d926f8a574268a69a6c9)), closes [#6879](https://github.com/jordansmall/spindrift/issues/6879)

## [0.2.0](https://github.com/jordansmall/spindrift/compare/opencode-v0.1.2...opencode-v0.2.0) (2026-12-01)


### ⚠ BREAKING CHANGES

* **connectors:** Connector flakes no longer export flakeModules.default and core.lib.connectorModule is gone; register a Connector by adding its connectorData output to spindrift.connectorData.
* **driver:** the SDK's driver.Strategy.SessionFlags returns a driver.SessionFlag instead of a string, and the driver.sessionFlags result is {flag, value} instead of {flags}.

### Features

* **connectors:** register the claude, opencode and pi Drivers as data ([64601ef](https://github.com/jordansmall/spindrift/commit/64601efe156d381cd20b44fc7c1ab4f7a70e4a86)), closes [#7559](https://github.com/jordansmall/spindrift/issues/7559)
* **driver:** answer driver.sessionFlags as a flag and a value ([f475053](https://github.com/jordansmall/spindrift/commit/f4750538566e44c9c1eb34b0b823771b2a9e11a8)), closes [#7507](https://github.com/jordansmall/spindrift/issues/7507)


### Code Refactoring

* **connectors:** drop the flake-module registration path ([cc88d2e](https://github.com/jordansmall/spindrift/commit/cc88d2e506394742c94394806726e4ea351843ff)), closes [#7562](https://github.com/jordansmall/spindrift/issues/7562)

## [0.1.2](https://github.com/jordansmall/spindrift/compare/opencode-v0.1.1...opencode-v0.1.2) (2026-11-23)


### Documentation

* **go:** trim and correct comments in Go sources ([b5ea3c7](https://github.com/jordansmall/spindrift/commit/b5ea3c7b4ded1ce6d19cd14b0d02c1749b1530ab))


### Tests

* **connector/opencode:** make the header-merge seed deterministic ([1fc1445](https://github.com/jordansmall/spindrift/commit/1fc144548df72c108947f043a6df016631152738)), closes [#6874](https://github.com/jordansmall/spindrift/issues/6874)

## [0.1.1](https://github.com/jordansmall/spindrift/compare/opencode-v0.1.0...opencode-v0.1.1) (2026-11-21)


### Features

* **connector/opencode:** make opencode a Connector subflake ([29ce044](https://github.com/jordansmall/spindrift/commit/29ce0449f5d8b4d167052260043623fd6cedfa70)), closes [#6873](https://github.com/jordansmall/spindrift/issues/6873)
* **connector/opencode:** port the opencode Strategy to a Connector ([e10214d](https://github.com/jordansmall/spindrift/commit/e10214d351ff2b8f068b5673cac857dafb5b9d13)), closes [#6873](https://github.com/jordansmall/spindrift/issues/6873)


### Tests

* **connector/opencode:** re-sync the reference from native's fix ([a6fc0b8](https://github.com/jordansmall/spindrift/commit/a6fc0b83390750c7765fb3d183f007cdc08775cd)), closes [#7388](https://github.com/jordansmall/spindrift/issues/7388)
