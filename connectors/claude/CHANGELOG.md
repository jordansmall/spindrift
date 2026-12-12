# Changelog

## [0.4.3](https://github.com/jordansmall/spindrift/compare/claude-v0.4.2...claude-v0.4.3) (2026-12-12)


### Code Refactoring

* **claude:** build the heartbeat from the shared tool table ([9ab0d92](https://github.com/jordansmall/spindrift/commit/9ab0d9254a8fa9bfe30faf46abb8cbbba0323131)), closes [#8286](https://github.com/jordansmall/spindrift/issues/8286)


### Tests

* **connectors:** refresh heartbeat goldens for packed narration ([9aac4a6](https://github.com/jordansmall/spindrift/commit/9aac4a664dc83d8959ef507a6b027e5e83c59b08)), closes [#8287](https://github.com/jordansmall/spindrift/issues/8287)

## [0.4.2](https://github.com/jordansmall/spindrift/compare/claude-v0.4.1...claude-v0.4.2) (2026-12-07)


### Documentation

* **corpus:** fix the reference link in the Connector corpus notes ([6755d8c](https://github.com/jordansmall/spindrift/commit/6755d8c6ec8279fbd46e16fa882e3d40caace282)), closes [#8081](https://github.com/jordansmall/spindrift/issues/8081)

## [0.4.1](https://github.com/jordansmall/spindrift/compare/claude-v0.4.0...claude-v0.4.1) (2026-12-04)


### Documentation

* author a new Driver by copying a Driver Connector ([658128c](https://github.com/jordansmall/spindrift/commit/658128cef55891883069b9efc50d0716c0b051e7)), closes [#6879](https://github.com/jordansmall/spindrift/issues/6879)


### Code Refactoring

* **driverkit:** move the session and JSON helpers to the SDK ([0f2716e](https://github.com/jordansmall/spindrift/commit/0f2716e1e9088b3200c9d926f8a574268a69a6c9)), closes [#6879](https://github.com/jordansmall/spindrift/issues/6879)

## [0.4.0](https://github.com/jordansmall/spindrift/compare/claude-v0.3.1...claude-v0.4.0) (2026-12-01)


### ⚠ BREAKING CHANGES

* **connectors:** Connector flakes no longer export flakeModules.default and core.lib.connectorModule is gone; register a Connector by adding its connectorData output to spindrift.connectorData.
* **driver:** the SDK's driver.Strategy.SessionFlags returns a driver.SessionFlag instead of a string, and the driver.sessionFlags result is {flag, value} instead of {flags}.

### Features

* **connectors:** register the claude, opencode and pi Drivers as data ([64601ef](https://github.com/jordansmall/spindrift/commit/64601efe156d381cd20b44fc7c1ab4f7a70e4a86)), closes [#7559](https://github.com/jordansmall/spindrift/issues/7559)
* **driver:** answer driver.sessionFlags as a flag and a value ([f475053](https://github.com/jordansmall/spindrift/commit/f4750538566e44c9c1eb34b0b823771b2a9e11a8)), closes [#7507](https://github.com/jordansmall/spindrift/issues/7507)


### Code Refactoring

* **connectors:** drop the flake-module registration path ([cc88d2e](https://github.com/jordansmall/spindrift/commit/cc88d2e506394742c94394806726e4ea351843ff)), closes [#7562](https://github.com/jordansmall/spindrift/issues/7562)

## [0.3.1](https://github.com/jordansmall/spindrift/compare/claude-v0.3.0...claude-v0.3.1) (2026-11-23)


### Documentation

* **go:** trim and correct comments in Go sources ([b5ea3c7](https://github.com/jordansmall/spindrift/commit/b5ea3c7b4ded1ce6d19cd14b0d02c1749b1530ab))

## [0.3.0](https://github.com/jordansmall/spindrift/compare/claude-v0.2.0...claude-v0.3.0) (2026-11-21)


### ⚠ BREAKING CHANGES

* **nix:** spindrift.connectors.claude.primary and .shadow are refused; the claude Connector is always the claude Driver.
* **driver:** claude can no longer be shadowed or set primary, and a claude Connector that fails to load fails the run.

### Features

* **driver:** delete the native claude Strategy ([db8a3e7](https://github.com/jordansmall/spindrift/commit/db8a3e7d09f0830cd559332a90b75360843cd53d)), closes [#6799](https://github.com/jordansmall/spindrift/issues/6799)
* **nix:** render claude's Connector row for every Consumer ([fd73c22](https://github.com/jordansmall/spindrift/commit/fd73c227ed93d80b1c279e65d0178995fb343b08)), closes [#6799](https://github.com/jordansmall/spindrift/issues/6799)

## [0.2.0](https://github.com/jordansmall/spindrift/compare/claude-v0.1.0...claude-v0.2.0) (2026-11-18)


### ⚠ BREAKING CHANGES

* **sdk:** Strategy.NewDecoder in spindrift.dev/sdk/driver is now func(now time.Time) Decoder instead of func() Decoder. A Connector built on the SDK takes the extra argument (or ignores it). The wire protocol stays at 0.3.0, which has not shipped in a release.

### Features

* **connectors:** carry claude.wasm on the claude Connector's row ([67186ef](https://github.com/jordansmall/spindrift/commit/67186efbe4dd7f8543bc1b90e2f2a56dedf78f04)), closes [#6797](https://github.com/jordansmall/spindrift/issues/6797)
* **connectors:** contribute claude's Driver row from its Connector ([48d67b0](https://github.com/jordansmall/spindrift/commit/48d67b02ed807cde98a1da71580e7bdebf19e090)), closes [#6796](https://github.com/jordansmall/spindrift/issues/6796)
* **connectors:** make claude a Connector subflake ([e670ee7](https://github.com/jordansmall/spindrift/commit/e670ee7344d5afc10fa555f4c13dff36f68b74d0)), closes [#6795](https://github.com/jordansmall/spindrift/issues/6795)
* **connectors:** port the claude Driver's host half to the SDK ([1b33e06](https://github.com/jordansmall/spindrift/commit/1b33e063871517c20a62c15bedb16495b31ee4ce)), closes [#6795](https://github.com/jordansmall/spindrift/issues/6795)
* **connectors:** run the conformance suite from each subflake ([7de4ddc](https://github.com/jordansmall/spindrift/commit/7de4ddc2170f9e9d3129d2580fdf917fa1196052)), closes [#7009](https://github.com/jordansmall/spindrift/issues/7009)


### Bug Fixes

* **sdk:** hand a decoder the host's wall clock ([cc61ffd](https://github.com/jordansmall/spindrift/commit/cc61ffd59a680943c608bd267f686fb7be090a29)), closes [#6825](https://github.com/jordansmall/spindrift/issues/6825)


### Performance Improvements

* **connector/claude:** decode each Pass-log line in one scan ([0122a30](https://github.com/jordansmall/spindrift/commit/0122a304b8974ec2bf1bfd054853a895b5d73cec)), closes [#7107](https://github.com/jordansmall/spindrift/issues/7107)


### Documentation

* describe Driver primary mode and dogfood's claude cut-over ([9812e1f](https://github.com/jordansmall/spindrift/commit/9812e1fa7506911e22912e1ac542c88a29d4c01e)), closes [#6999](https://github.com/jordansmall/spindrift/issues/6999)


### Tests

* **connector/claude:** pin the decoder against a frozen reference ([ad0cf57](https://github.com/jordansmall/spindrift/commit/ad0cf57bd3e422b529e9b06fac58927fba4c0bb6)), closes [#7107](https://github.com/jordansmall/spindrift/issues/7107)
* **connectors:** require a Connector's component to be its name ([a86891b](https://github.com/jordansmall/spindrift/commit/a86891b5c31e4b7934fe33dec0c24a14bf4072b2)), closes [#6795](https://github.com/jordansmall/spindrift/issues/6795)
