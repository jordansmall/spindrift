# Changelog

## [0.4.1](https://github.com/jordansmall/spindrift/compare/pi-v0.4.0...pi-v0.4.1) (2026-12-12)


### Features

* **pi:** narrate thinking and subagent messages in the heartbeat ([280b15d](https://github.com/jordansmall/spindrift/commit/280b15de84a3c1e403ec79445a77191f42f5ce2c)), closes [#8290](https://github.com/jordansmall/spindrift/issues/8290)
* **pi:** show subagent and tool activity in the live heartbeat ([666a359](https://github.com/jordansmall/spindrift/commit/666a3596087e699f383d7914c92f3332e13a0389)), closes [#8288](https://github.com/jordansmall/spindrift/issues/8288)


### Tests

* **pi:** add a real implement-pass corpus case with scout and worker ([9ba25de](https://github.com/jordansmall/spindrift/commit/9ba25de435997f81f3ec637951415bfe2b3af103)), closes [#8288](https://github.com/jordansmall/spindrift/issues/8288)
* **pi:** expect reasoning and subagent narration in heartbeats ([6187688](https://github.com/jordansmall/spindrift/commit/6187688f06900a01863d4982297b13951f43a8b8)), closes [#8290](https://github.com/jordansmall/spindrift/issues/8290)
* **pi:** pin pi's heartbeat tool table, family and role headers ([42b2c08](https://github.com/jordansmall/spindrift/commit/42b2c08f9428f0791136d04ffadf88038b30aca0)), closes [#8288](https://github.com/jordansmall/spindrift/issues/8288)

## [0.4.0](https://github.com/jordansmall/spindrift/compare/pi-v0.3.0...pi-v0.4.0) (2026-12-07)


### ⚠ BREAKING CHANGES

* **nix:** spindrift.connectors.<name>.shadow, shadowEvery and primary are retired; setting any of them is an evaluation error. mkHarness no longer takes shadowDrivers or primaryDrivers, so passing either is an unexpected-argument error.
* **driver:** spindrift.connectors.pi.primary and .shadow, and pi in shadowDrivers or primaryDrivers, fail evaluation, and `spindrift shadow-replay --driver pi` is refused; the pi Connector is always the pi Driver.
* **connectors:** Connector flakes no longer export flakeModules.default and core.lib.connectorModule is gone; register a Connector by adding its connectorData output to spindrift.connectorData.
* **driver:** the SDK's driver.Strategy.SessionFlags returns a driver.SessionFlag instead of a string, and the driver.sessionFlags result is {flag, value} instead of {flags}.

### Features

* **connectors:** make pi a Connector subflake ([51a65ae](https://github.com/jordansmall/spindrift/commit/51a65aeaf461a86a05c34daaf9d1681e6e707470)), closes [#6875](https://github.com/jordansmall/spindrift/issues/6875)
* **connectors:** port the pi Driver's host half to the SDK ([79e98a6](https://github.com/jordansmall/spindrift/commit/79e98a60b01ef4e20474703bf6597efe07c21f49)), closes [#6875](https://github.com/jordansmall/spindrift/issues/6875)
* **connectors:** register the claude, opencode and pi Drivers as data ([64601ef](https://github.com/jordansmall/spindrift/commit/64601efe156d381cd20b44fc7c1ab4f7a70e4a86)), closes [#7559](https://github.com/jordansmall/spindrift/issues/7559)
* **driver:** answer driver.sessionFlags as a flag and a value ([f475053](https://github.com/jordansmall/spindrift/commit/f4750538566e44c9c1eb34b0b823771b2a9e11a8)), closes [#7507](https://github.com/jordansmall/spindrift/issues/7507)
* **driver:** delete the native pi Strategy and its stream filter ([edbc22e](https://github.com/jordansmall/spindrift/commit/edbc22eb0edceb408344e7f7d9f01049a254de39)), closes [#6878](https://github.com/jordansmall/spindrift/issues/6878)
* **nix:** retire the shadow and primary row switches ([f4686e8](https://github.com/jordansmall/spindrift/commit/f4686e830d517811aa690da44200c96271e9336c)), closes [#6879](https://github.com/jordansmall/spindrift/issues/6879)


### Code Refactoring

* **connectors:** drop the flake-module registration path ([cc88d2e](https://github.com/jordansmall/spindrift/commit/cc88d2e506394742c94394806726e4ea351843ff)), closes [#7562](https://github.com/jordansmall/spindrift/issues/7562)
* **driverkit:** move the session and JSON helpers to the SDK ([0f2716e](https://github.com/jordansmall/spindrift/commit/0f2716e1e9088b3200c9d926f8a574268a69a6c9)), closes [#6879](https://github.com/jordansmall/spindrift/issues/6879)


### Tests

* **pi:** reproduce the glued outcome line in a corpus fixture ([8d8309b](https://github.com/jordansmall/spindrift/commit/8d8309b5fc420536fcc809ade9267e3e4a2ca272)), closes [#8111](https://github.com/jordansmall/spindrift/issues/8111)


### Miscellaneous Chores

* release main ([42e4ef9](https://github.com/jordansmall/spindrift/commit/42e4ef93d81612d73a3beb33acb6afa39ddd4781))
* release main ([a93522e](https://github.com/jordansmall/spindrift/commit/a93522e17fb3ec761d095633263795d77970de75))
* release main ([54ca36b](https://github.com/jordansmall/spindrift/commit/54ca36bc787ca7581eb4ec297ea7664804b0a635))

## [0.3.0](https://github.com/jordansmall/spindrift/compare/pi-v0.2.0...pi-v0.3.0) (2026-12-04)


### ⚠ BREAKING CHANGES

* **nix:** spindrift.connectors.<name>.shadow, shadowEvery and primary are retired; setting any of them is an evaluation error. mkHarness no longer takes shadowDrivers or primaryDrivers, so passing either is an unexpected-argument error.
* **driver:** spindrift.connectors.pi.primary and .shadow, and pi in shadowDrivers or primaryDrivers, fail evaluation, and `spindrift shadow-replay --driver pi` is refused; the pi Connector is always the pi Driver.

### Features

* **driver:** delete the native pi Strategy and its stream filter ([edbc22e](https://github.com/jordansmall/spindrift/commit/edbc22eb0edceb408344e7f7d9f01049a254de39)), closes [#6878](https://github.com/jordansmall/spindrift/issues/6878)
* **nix:** retire the shadow and primary row switches ([f4686e8](https://github.com/jordansmall/spindrift/commit/f4686e830d517811aa690da44200c96271e9336c)), closes [#6879](https://github.com/jordansmall/spindrift/issues/6879)


### Code Refactoring

* **driverkit:** move the session and JSON helpers to the SDK ([0f2716e](https://github.com/jordansmall/spindrift/commit/0f2716e1e9088b3200c9d926f8a574268a69a6c9)), closes [#6879](https://github.com/jordansmall/spindrift/issues/6879)

## [0.2.0](https://github.com/jordansmall/spindrift/compare/pi-v0.1.1...pi-v0.2.0) (2026-12-01)


### ⚠ BREAKING CHANGES

* **connectors:** Connector flakes no longer export flakeModules.default and core.lib.connectorModule is gone; register a Connector by adding its connectorData output to spindrift.connectorData.
* **driver:** the SDK's driver.Strategy.SessionFlags returns a driver.SessionFlag instead of a string, and the driver.sessionFlags result is {flag, value} instead of {flags}.

### Features

* **connectors:** register the claude, opencode and pi Drivers as data ([64601ef](https://github.com/jordansmall/spindrift/commit/64601efe156d381cd20b44fc7c1ab4f7a70e4a86)), closes [#7559](https://github.com/jordansmall/spindrift/issues/7559)
* **driver:** answer driver.sessionFlags as a flag and a value ([f475053](https://github.com/jordansmall/spindrift/commit/f4750538566e44c9c1eb34b0b823771b2a9e11a8)), closes [#7507](https://github.com/jordansmall/spindrift/issues/7507)


### Code Refactoring

* **connectors:** drop the flake-module registration path ([cc88d2e](https://github.com/jordansmall/spindrift/commit/cc88d2e506394742c94394806726e4ea351843ff)), closes [#7562](https://github.com/jordansmall/spindrift/issues/7562)

## [0.1.1](https://github.com/jordansmall/spindrift/compare/pi-v0.1.0...pi-v0.1.1) (2026-11-23)


### Features

* **connectors:** make pi a Connector subflake ([51a65ae](https://github.com/jordansmall/spindrift/commit/51a65aeaf461a86a05c34daaf9d1681e6e707470)), closes [#6875](https://github.com/jordansmall/spindrift/issues/6875)
* **connectors:** port the pi Driver's host half to the SDK ([79e98a6](https://github.com/jordansmall/spindrift/commit/79e98a60b01ef4e20474703bf6597efe07c21f49)), closes [#6875](https://github.com/jordansmall/spindrift/issues/6875)
