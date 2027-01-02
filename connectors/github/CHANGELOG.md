# Changelog

## [0.6.10](https://github.com/jordansmall/spindrift/compare/github-v0.6.9...github-v0.6.10) (2027-01-02)


### Code Refactoring

* **connectors/github:** stop introspecting App installation tokens ([c71cc6a](https://github.com/jordansmall/spindrift/commit/c71cc6a02509e6133077facd1da32bbd94ea2f57)), closes [#7382](https://github.com/jordansmall/spindrift/issues/7382)

## [0.6.9](https://github.com/jordansmall/spindrift/compare/github-v0.6.8...github-v0.6.9) (2027-01-02)


### Bug Fixes

* **github:** class a "can't be rebased" 405 as not-mergeable ([6fb2429](https://github.com/jordansmall/spindrift/commit/6fb24291a309c99ae0c24d5f010be787cbdb7580)), closes [#8709](https://github.com/jordansmall/spindrift/issues/8709)
* **github:** report a PR that won't rebase as CONFLICTING ([a16b154](https://github.com/jordansmall/spindrift/commit/a16b1546b032f3c35c7fa4ab6b724e59bb3b435a)), closes [#8709](https://github.com/jordansmall/spindrift/issues/8709)

## [0.6.8](https://github.com/jordansmall/spindrift/compare/github-v0.6.7...github-v0.6.8) (2026-12-27)


### Features

* **connector:** let editLabels skip the issue read it can do without ([f0feacd](https://github.com/jordansmall/spindrift/commit/f0feacde672427000611edb2a3082049357122a4)), closes [#8597](https://github.com/jordansmall/spindrift/issues/8597)
* **connectors:** serve tracker.pullRequest from GitHub and Forgejo ([3f955d9](https://github.com/jordansmall/spindrift/commit/3f955d9e91f8b584f46f6c6afce217b5374b2c78)), closes [#8593](https://github.com/jordansmall/spindrift/issues/8593)
* **github:** send the CI run URL with every forge.checks answer ([6d661f6](https://github.com/jordansmall/spindrift/commit/6d661f64c2ad708f7e376c7dd34825b982634a3b)), closes [#8595](https://github.com/jordansmall/spindrift/issues/8595)
* **protocol:** give the forge.checks rollup an optional ciRun ([0b4fbd9](https://github.com/jordansmall/spindrift/commit/0b4fbd94ab048499d14e70f7b9c51b9b1394526a)), closes [#8595](https://github.com/jordansmall/spindrift/issues/8595)


### Performance Improvements

* **github:** remove only the labels an issue carries ([a4c946e](https://github.com/jordansmall/spindrift/commit/a4c946e7216dd3c72478332b130f29c85ff967cf)), closes [#8596](https://github.com/jordansmall/spindrift/issues/8596)

## [0.6.7](https://github.com/jordansmall/spindrift/compare/github-v0.6.6...github-v0.6.7) (2026-12-20)


### Features

* **connectors:** report the PR base from the github and forgejo reads ([ca81a7a](https://github.com/jordansmall/spindrift/commit/ca81a7a8f79733d31236e198761e8e559137484f)), closes [#7185](https://github.com/jordansmall/spindrift/issues/7185)


### Tests

* **connectors:** run TestMain through the SDK's RunWithFakeHost ([8d03461](https://github.com/jordansmall/spindrift/commit/8d03461218dc540b95a96c2315363549c144f57c)), closes [#7635](https://github.com/jordansmall/spindrift/issues/7635)

## [0.6.6](https://github.com/jordansmall/spindrift/compare/github-v0.6.5...github-v0.6.6) (2026-12-19)


### Features

* **github:** name the permission or scanner in an alert refusal ([96969cc](https://github.com/jordansmall/spindrift/commit/96969ccd16ffaaae080d96fd4ad7e8a4876cd2f3)), closes [#8319](https://github.com/jordansmall/spindrift/issues/8319)
* **github:** OR the terms of an issue search ([7e151d7](https://github.com/jordansmall/spindrift/commit/7e151d718c3ff92549a2c3cec0e8431d0cf49264)), closes [#8365](https://github.com/jordansmall/spindrift/issues/8365)
* **github:** serve code scanning alerts on forge.securityAlerts ([a070f16](https://github.com/jordansmall/spindrift/commit/a070f16599b1e00cff59f93a7f27ed692418fe93)), closes [#8317](https://github.com/jordansmall/spindrift/issues/8317)
* **github:** serve forge.securityAlerts from Dependabot alerts ([c6b7ccd](https://github.com/jordansmall/spindrift/commit/c6b7ccd8e00c13df7e46064b2a57a2a0f4e4dd90)), closes [#8313](https://github.com/jordansmall/spindrift/issues/8313)
* **github:** serve tracker.subIssues from the native sub-issue link ([2bc2da4](https://github.com/jordansmall/spindrift/commit/2bc2da465c40f425bbd5ae6f3f754042daa19c4b)), closes [#8363](https://github.com/jordansmall/spindrift/issues/8363)


### Bug Fixes

* **github:** class a deleted issue's 410 Gone as not found ([eadc2ff](https://github.com/jordansmall/spindrift/commit/eadc2ff0fba37ca07d303e4718e96825e72d8ca3)), closes [#8314](https://github.com/jordansmall/spindrift/issues/8314)


### Tests

* **github:** expect a deleted issue to read as not found ([f0dac25](https://github.com/jordansmall/spindrift/commit/f0dac25ce09bf94fc4f601a76a87c3ffa7d92a4f)), closes [#8314](https://github.com/jordansmall/spindrift/issues/8314)
* **github:** expect a refused alert read to name what to fix ([cf735be](https://github.com/jordansmall/spindrift/commit/cf735be70dc76a9b70a64615d7eaaa341793c0fb)), closes [#8319](https://github.com/jordansmall/spindrift/issues/8319)
* **github:** expect code scanning alerts as security alert records ([8c150eb](https://github.com/jordansmall/spindrift/commit/8c150ebe953839e88825ff35a86e880ed6c3cf82)), closes [#8317](https://github.com/jordansmall/spindrift/issues/8317)
* **github:** expect Dependabot alerts as security alert records ([c555bfc](https://github.com/jordansmall/spindrift/commit/c555bfc6ea38e3507ada69fdcab51b8c5eb8fd46)), closes [#8313](https://github.com/jordansmall/spindrift/issues/8313)

## [0.6.5](https://github.com/jordansmall/spindrift/compare/github-v0.6.4...github-v0.6.5) (2026-12-11)


### Features

* **forge:** carry a bot flag on review comments and reviews ([4232467](https://github.com/jordansmall/spindrift/commit/4232467bac8de065cba422d3466aa06f228560e0)), closes [#8196](https://github.com/jordansmall/spindrift/issues/8196)
* **forge:** let a review thread's outdated state be unknown ([f4e82fb](https://github.com/jordansmall/spindrift/commit/f4e82fb5281fda912cc66e3f5052f95cd4de5187)), closes [#8176](https://github.com/jordansmall/spindrift/issues/8176)
* **github:** flag review authors GitHub reports as bots ([31a0f7a](https://github.com/jordansmall/spindrift/commit/31a0f7a0873b9ff5c5736428aeed4080fa13a8e7)), closes [#8196](https://github.com/jordansmall/spindrift/issues/8196)


### Bug Fixes

* **github:** page review-thread comments instead of failing the read ([886d204](https://github.com/jordansmall/spindrift/commit/886d204790c7303dec9ae393a96a1157384bb45c)), closes [#8159](https://github.com/jordansmall/spindrift/issues/8159)


### Security

* **github:** make the REST write Routes exact ([521c696](https://github.com/jordansmall/spindrift/commit/521c696fd0aead8d1b2706010ba9517fff1c8e90)), closes [#8181](https://github.com/jordansmall/spindrift/issues/8181)


### Documentation

* describe github's write Routes as exact ([9cb0de0](https://github.com/jordansmall/spindrift/commit/9cb0de06eefb5c7c4720232664d0227c6e6e5c8b)), closes [#8181](https://github.com/jordansmall/spindrift/issues/8181)
* **github:** name the Connector write gate in notIntrospectableReason ([6d99d9b](https://github.com/jordansmall/spindrift/commit/6d99d9bf4d269b04f8eb412f47364d7d5be852f0)), closes [#7190](https://github.com/jordansmall/spindrift/issues/7190)


### Code Refactoring

* **github:** add a shared GraphQL cursor walk and ghost author ([1a11568](https://github.com/jordansmall/spindrift/commit/1a11568d6216cb1209442212f1f4f36186022995)), closes [#8165](https://github.com/jordansmall/spindrift/issues/8165)
* **github:** move review threads and comments onto the shared walk ([f987897](https://github.com/jordansmall/spindrift/commit/f987897f310cf23569ab9c5018ee50bf6ad9c17f)), closes [#8165](https://github.com/jordansmall/spindrift/issues/8165)


### Tests

* **github:** pin an empty 200 on the checks read as transient ([53a75fd](https://github.com/jordansmall/spindrift/commit/53a75fd2f460a1f9f450c99a269cebce36037581)), closes [#8192](https://github.com/jordansmall/spindrift/issues/8192)
* **github:** pin the author type on every review-read request ([04988b4](https://github.com/jordansmall/spindrift/commit/04988b4c620ad8b6b20444f70d2f8b8640d671c0)), closes [#8196](https://github.com/jordansmall/spindrift/issues/8196)

## [0.6.4](https://github.com/jordansmall/spindrift/compare/github-v0.6.3...github-v0.6.4) (2026-12-09)


### Features

* **github:** reply in a Review thread over GraphQL ([7854bb5](https://github.com/jordansmall/spindrift/commit/7854bb5438125913b0c1076aa330e89af5faaf85)), closes [#8155](https://github.com/jordansmall/spindrift/issues/8155)
* **github:** serve forge.reviewThreads over GraphQL ([9385868](https://github.com/jordansmall/spindrift/commit/93858684fccfca88006e8b66f00e0bae8846f6e2)), closes [#8152](https://github.com/jordansmall/spindrift/issues/8152)
* **github:** serve the PR's review summaries ([350541d](https://github.com/jordansmall/spindrift/commit/350541d5eaf793f79eb46c33e50103d2e2ddcd33)), closes [#8153](https://github.com/jordansmall/spindrift/issues/8153)


### Documentation

* **reference:** describe PR review text and forge.reviewThreads ([7cc9e8b](https://github.com/jordansmall/spindrift/commit/7cc9e8be104ade3d3de2a71688822ab35d28bb78)), closes [#8152](https://github.com/jordansmall/spindrift/issues/8152)

## [0.6.3](https://github.com/jordansmall/spindrift/compare/github-v0.6.2...github-v0.6.3) (2026-12-07)


### Bug Fixes

* **connectors/github:** class a rate-limited 403 as rate-limited ([c8bda4b](https://github.com/jordansmall/spindrift/commit/c8bda4b16066ca685eaaa3070ff4ac358ffeb360)), closes [#7997](https://github.com/jordansmall/spindrift/issues/7997)
* **github:** name the REPO_SLUG remedy when a renamed repo answers 301 ([4148091](https://github.com/jordansmall/spindrift/commit/4148091a41018a4580b92ab85cf7e4e313811a87)), closes [#8030](https://github.com/jordansmall/spindrift/issues/8030)

## [0.6.2](https://github.com/jordansmall/spindrift/compare/github-v0.6.1...github-v0.6.2) (2026-12-04)


### Bug Fixes

* **connectors/github:** keep the body in the issue listing ([905a8d6](https://github.com/jordansmall/spindrift/commit/905a8d6130aeec9b6b74b077e9cd6d5eeb7fd2d6)), closes [#8013](https://github.com/jordansmall/spindrift/issues/8013)

## [0.6.1](https://github.com/jordansmall/spindrift/compare/github-v0.6.0...github-v0.6.1) (2026-12-03)


### Features

* **connector:** flag a check that never started on the rollup ([c65f45e](https://github.com/jordansmall/spindrift/commit/c65f45e90aab21a78d6bcc1ae4e84d9113760000)), closes [#7927](https://github.com/jordansmall/spindrift/issues/7927)
* **connectortracker:** keep a foreign native dependency qualified ([53e8788](https://github.com/jordansmall/spindrift/commit/53e8788ecacf8217ef7fae6a596e2e795c51f622)), closes [#7751](https://github.com/jordansmall/spindrift/issues/7751)


### Bug Fixes

* **connectors:** report native cross-repo dependencies as owner/repo#N ([16ca145](https://github.com/jordansmall/spindrift/commit/16ca1457d7d3de1d8251f2c7f6d95bd661d6670e)), closes [#7757](https://github.com/jordansmall/spindrift/issues/7757)


### Tests

* **connectors/github:** delete TestCountIntervalIsInfrequent ([99f79f6](https://github.com/jordansmall/spindrift/commit/99f79f698bad29a63e3e55b9ed2eb1a8345487c2)), closes [#7890](https://github.com/jordansmall/spindrift/issues/7890)
* **github:** pin never-started flag against PR [#7925](https://github.com/jordansmall/spindrift/issues/7925)'s head ([09129d5](https://github.com/jordansmall/spindrift/commit/09129d5381f9ffaa27881b9b04648f79ae93b8b9)), closes [#7928](https://github.com/jordansmall/spindrift/issues/7928)

## [0.6.0](https://github.com/jordansmall/spindrift/compare/github-v0.5.0...github-v0.6.0) (2026-12-01)


### ⚠ BREAKING CHANGES

* **connectors:** Connector flakes no longer export flakeModules.default and core.lib.connectorModule is gone; register a Connector by adding its connectorData output to spindrift.connectorData.
* **protocol:** core refuses a forge or Driver Connector built against protocol 0.3; rebuild it against the 0.4 SDK.
* **forge:** sdk/forge's Probe moved from PRs to Branches and is required there. A forge Connector without forge.probe no longer composes.
* **protocol:** forge.remote is no longer part of the protocol and sdk/forge's Branches has no Remote field. An out-of-tree forge Connector must drop it.
* **github:** SPINDRIFT_GITHUB_CONNECTOR_TOKEN is no longer read; set GH_TOKEN instead.

### Features

* **connector-github:** serve forge.rerunFailedCI ([c88152a](https://github.com/jordansmall/spindrift/commit/c88152abf988f5c33555bc2f204f264779cb1cfc)), closes [#6730](https://github.com/jordansmall/spindrift/issues/6730)
* **connector/github:** send only fixed GraphQL documents and declare them ([4d4e108](https://github.com/jordansmall/spindrift/commit/4d4e108f5ab96bc35ae7988406c02301df3c99cc)), closes [#7566](https://github.com/jordansmall/spindrift/issues/7566)
* **connectorconformance:** check that declared capabilities answer ([991fc13](https://github.com/jordansmall/spindrift/commit/991fc13b44f65b5882f77b3d676d5f136c2c6a47)), closes [#7574](https://github.com/jordansmall/spindrift/issues/7574)
* **connectors:** declare the headers github and forgejo send and read ([d1ef6e6](https://github.com/jordansmall/spindrift/commit/d1ef6e637e7f2c3109a2f1c8c9a23d75006ca3b7)), closes [#7565](https://github.com/jordansmall/spindrift/issues/7565)
* **connectors:** register the fixture and github Connectors as data ([5d86d44](https://github.com/jordansmall/spindrift/commit/5d86d4433d509c6e150a24ac6add834ff6c38427)), closes [#7557](https://github.com/jordansmall/spindrift/issues/7557)
* **forge:** probe a forge's liveness through forge.probe ([1c588aa](https://github.com/jordansmall/spindrift/commit/1c588aa53cbed60d6a2cb3e9d371c95bdda115ce)), closes [#7510](https://github.com/jordansmall/spindrift/issues/7510)
* **github:** name GH_TOKEN as the github Connector's credential ([5008018](https://github.com/jordansmall/spindrift/commit/5008018db4540c7bc5fa62bf46ef089018a485e5)), closes [#7499](https://github.com/jordansmall/spindrift/issues/7499)
* **nix:** declare each forge Connector's Git remote on its row ([1ac9d03](https://github.com/jordansmall/spindrift/commit/1ac9d03953f885f10f497c545a9ebe9f11ae52b8)), closes [#7508](https://github.com/jordansmall/spindrift/issues/7508)
* **protocol:** remove forge.remote from the Connector protocol ([5f48d7a](https://github.com/jordansmall/spindrift/commit/5f48d7a9d72f646410fde99d56fc343c97868bb0)), closes [#7510](https://github.com/jordansmall/spindrift/issues/7510)
* **protocol:** speak Connector protocol 0.4.0 ([217fa22](https://github.com/jordansmall/spindrift/commit/217fa22ba34d238b87a1a79e491f42960c0478d7)), closes [#7510](https://github.com/jordansmall/spindrift/issues/7510)


### Bug Fixes

* **connector/github:** class a failed send transient, via SendJSON ([921433b](https://github.com/jordansmall/spindrift/commit/921433b1630f706f6abe085d2899f4d6717c9d7f)), closes [#7572](https://github.com/jordansmall/spindrift/issues/7572)
* **connector/github:** escape branch segments with PathSegment ([e46eb78](https://github.com/jordansmall/spindrift/commit/e46eb78422a5af4c1756b53efd3f98d23ec733f2)), closes [#7572](https://github.com/jordansmall/spindrift/issues/7572)


### Security

* **connectorhost:** address-check the redirect hop, audit its 3xx ([6575cdd](https://github.com/jordansmall/spindrift/commit/6575cdd3fe9f18b286609b0d74dff6e171009005)), closes [#7567](https://github.com/jordansmall/spindrift/issues/7567) [#6926](https://github.com/jordansmall/spindrift/issues/6926)
* **connectors:** narrow the job-log Routes to a job's log ([62821a4](https://github.com/jordansmall/spindrift/commit/62821a458aa9918493da52eaf641312a805f7995)), closes [#6926](https://github.com/jordansmall/spindrift/issues/6926)


### Documentation

* describe GH_TOKEN as the github Connector's one credential ([77626bd](https://github.com/jordansmall/spindrift/commit/77626bd8a3327670d7e47e7f0efbfdfe06e60dfe)), closes [#7499](https://github.com/jordansmall/spindrift/issues/7499)
* list the Route header sets and how to declare an extra ([e879bf1](https://github.com/jordansmall/spindrift/commit/e879bf1cc68ef725320e9ddee5d4d42198e09b91)), closes [#7565](https://github.com/jordansmall/spindrift/issues/7565)
* **reference:** describe Connector protocol 0.4.0 ([a14d137](https://github.com/jordansmall/spindrift/commit/a14d137efba995522c91dbd76c761da48a8d2498)), closes [#7510](https://github.com/jordansmall/spindrift/issues/7510)
* **reference:** describe what the SDK fake host checks ([e110e11](https://github.com/jordansmall/spindrift/commit/e110e11c28bb6b94b9c399e1f5a6125a833df382)), closes [#7573](https://github.com/jordansmall/spindrift/issues/7573)


### Code Refactoring

* **connector/github:** drop the send seam, test on the fake host ([b1ab788](https://github.com/jordansmall/spindrift/commit/b1ab7887a0742f42fbe2daaf627a3af5ce0c90ac)), closes [#7572](https://github.com/jordansmall/spindrift/issues/7572)
* **connector/github:** page REST listings through connector.Pages ([31696c1](https://github.com/jordansmall/spindrift/commit/31696c15ed5ed1010e807b25f75e6aa2bd6224c8)), closes [#7572](https://github.com/jordansmall/spindrift/issues/7572)
* **connectors:** drop the flake-module registration path ([cc88d2e](https://github.com/jordansmall/spindrift/commit/cc88d2e506394742c94394806726e4ea351843ff)), closes [#7562](https://github.com/jordansmall/spindrift/issues/7562)


### Tests

* **connector/github:** run native tests through the SDK fake host ([ed78eae](https://github.com/jordansmall/spindrift/commit/ed78eaeedee12096087870639182eecc963a0c24)), closes [#7573](https://github.com/jordansmall/spindrift/issues/7573)
* **github:** run the hostile corpus and the capability check ([3db1836](https://github.com/jordansmall/spindrift/commit/3db1836514eaaa50d351f39b2176c92adb017b20)), closes [#7574](https://github.com/jordansmall/spindrift/issues/7574)


### Miscellaneous Chores

* **connectors/github:** drop the committed build binary ([107eb25](https://github.com/jordansmall/spindrift/commit/107eb2521026634d901a19cb7ea8746e868c9cf2)), closes [#7510](https://github.com/jordansmall/spindrift/issues/7510)

## [0.5.0](https://github.com/jordansmall/spindrift/compare/github-v0.4.0...github-v0.5.0) (2026-11-24)


### ⚠ BREAKING CHANGES

* **launcher:** a run-input document that still carries a backend row's shadow, shadowEvery or primary field fails to load; regenerate it.

### Features

* **launcher:** delete the backend read shadow ([c04637b](https://github.com/jordansmall/spindrift/commit/c04637b422e5d9e7cca4e55ca75dbbf516e930c0)), closes [#7456](https://github.com/jordansmall/spindrift/issues/7456) [#7359](https://github.com/jordansmall/spindrift/issues/7359) [#7298](https://github.com/jordansmall/spindrift/issues/7298)


### Bug Fixes

* **github:** report a deleted comment author as ghost ([1455c25](https://github.com/jordansmall/spindrift/commit/1455c25279744009fd26f643fc5f6a19b1171112)), closes [#7464](https://github.com/jordansmall/spindrift/issues/7464)


### Documentation

* **reference:** rename the Backend primary mode section ([397c07e](https://github.com/jordansmall/spindrift/commit/397c07edd46b90c3c3b949b179c22c51a8222b4e)), closes [#7468](https://github.com/jordansmall/spindrift/issues/7468)

## [0.4.0](https://github.com/jordansmall/spindrift/compare/github-v0.3.0...github-v0.4.0) (2026-11-23)


### ⚠ BREAKING CHANGES

* **sdk:** Reader.LabeledPage takes a route []Selector argument after label.

### Features

* **github:** join the Issue route to the native labels filter ([50b74de](https://github.com/jordansmall/spindrift/commit/50b74de442eeab6236eed85e8c28da9ab39f2fde)), closes [#7334](https://github.com/jordansmall/spindrift/issues/7334)
* **sdk:** add the tracker.matchesRoute per-issue route read ([cc44f85](https://github.com/jordansmall/spindrift/commit/cc44f858138cf314a9358a3884328f8fb81b42cf)), closes [#7335](https://github.com/jordansmall/spindrift/issues/7335)
* **sdk:** carry the Issue route on filing and the labeled read ([68d146d](https://github.com/jordansmall/spindrift/commit/68d146d56d8b4610f489376f7d43e0ec7f366520)), closes [#7333](https://github.com/jordansmall/spindrift/issues/7333)


### Documentation

* **go:** trim and correct comments in Go sources ([b5ea3c7](https://github.com/jordansmall/spindrift/commit/b5ea3c7b4ded1ce6d19cd14b0d02c1749b1530ab))
* **nix:** trim and correct comments in Nix sources ([862042b](https://github.com/jordansmall/spindrift/commit/862042b35483dfacd356051cdcf0caacba385a9c))


### Tests

* **go:** trim and correct comments in Go tests ([61fbf0f](https://github.com/jordansmall/spindrift/commit/61fbf0fd01dc860ac09ca9b5696b3e9fb6c22a51))

## [0.3.0](https://github.com/jordansmall/spindrift/compare/github-v0.2.0...github-v0.3.0) (2026-11-21)


### ⚠ BREAKING CHANGES

* **schema:** setting BOX_GH_TOKEN, BOX_FORGEJO_TOKEN or BOX_FORGE_CREDENTIAL (forge.boxForgeCredential) now fails; delete the setting.
* **github:** a github Connector row that sets `primary` no longer evaluates; drop the option, it has been a no-op since #7139.
* **nix:** a Consumer of `spindrift.flakeModules.default` now carries the github backend row, so a run whose CODE_FORGE or ISSUE_TRACKER is github needs SPINDRIFT_GITHUB_CONNECTOR_TOKEN.

### Features

* **connector/github:** page tracker.labeled by REST page number ([a162726](https://github.com/jordansmall/spindrift/commit/a162726558c014a69bd6bf52475e559084d5ce01)), closes [#7137](https://github.com/jordansmall/spindrift/issues/7137)
* **forge:** report cross-repository PRs on the wire PR ([11e0ff5](https://github.com/jordansmall/spindrift/commit/11e0ff57da0f9e5de0f1ad2b53a69d330b98e653)), closes [#7221](https://github.com/jordansmall/spindrift/issues/7221)
* **github:** refuse primary on the github row ([d667a89](https://github.com/jordansmall/spindrift/commit/d667a897e43eed56684ae318b82b2e90a2d37502)), closes [#6888](https://github.com/jordansmall/spindrift/issues/6888)
* **nix:** give every Consumer the github Connector row ([a1f2b02](https://github.com/jordansmall/spindrift/commit/a1f2b02121fac081ac0ad6178d8c2d88e0d99033)), closes [#7139](https://github.com/jordansmall/spindrift/issues/7139)
* **schema:** reject the Box token knobs as removed ([e6969af](https://github.com/jordansmall/spindrift/commit/e6969af08874bc0f96fd9c34456940054a7f73dd)), closes [#6902](https://github.com/jordansmall/spindrift/issues/6902)
* **sdk:** carry limit and fresh on tracker.count ([994cebe](https://github.com/jordansmall/spindrift/commit/994cebe1776683a956e24dd8cff2399ba8a45969)), closes [#6982](https://github.com/jordansmall/spindrift/issues/6982)


### Bug Fixes

* **connectors/github:** cache and cap the demand count like native ([93d3ae4](https://github.com/jordansmall/spindrift/commit/93d3ae40671d02f19b583393d72b14b57ee5a94f)), closes [#6982](https://github.com/jordansmall/spindrift/issues/6982)
* **github:** class a merge-conflict 405 as not-mergeable ([f3409f8](https://github.com/jordansmall/spindrift/commit/f3409f8633469ed81d1f19d4c70c9a85a0b5743a)), closes [#7270](https://github.com/jordansmall/spindrift/issues/7270)
* **github:** report a genuine 405 merge refusal as not-mergeable ([9b3da05](https://github.com/jordansmall/spindrift/commit/9b3da05fac514ce3ecc37fcbce1287092965bcc2)), closes [#6960](https://github.com/jordansmall/spindrift/issues/6960)


### Tests

* **github:** build the host-mediation tracker by its production constructor ([82079a9](https://github.com/jordansmall/spindrift/commit/82079a98d3b1a20f6f19bd85dc67da2d1806cbff)), closes [#7139](https://github.com/jordansmall/spindrift/issues/7139)

## [0.2.0](https://github.com/jordansmall/spindrift/compare/github-v0.1.0...github-v0.2.0) (2026-11-18)


### ⚠ BREAKING CHANGES

* **connectorhost:** core refuses a Connector declaring protocol 0.1.x.
* **connectorhost:** core refuses a Connector declaring protocol 0.0.x.

### Features

* **connector:** add the tracker.closeIssue write capability ([9dd8a34](https://github.com/jordansmall/spindrift/commit/9dd8a345d52b02fa0acff5e7261a05197b878494)), closes [#6887](https://github.com/jordansmall/spindrift/issues/6887)
* **connectorhost:** speak Connector protocol 0.2 ([ee97dce](https://github.com/jordansmall/spindrift/commit/ee97dcec1993bebf375af531921eac2d44a10766)), closes [#6853](https://github.com/jordansmall/spindrift/issues/6853)
* **connectorhost:** speak Connector protocol 0.3 ([28493d2](https://github.com/jordansmall/spindrift/commit/28493d2ed2f0515019fcedf779a722c5cbae526c)), closes [#6862](https://github.com/jordansmall/spindrift/issues/6862)
* **connectors/github:** declare the tracker write Routes ([85f2f5f](https://github.com/jordansmall/spindrift/commit/85f2f5f7ee34f7e5b8beb4ceea0f9aa145cfef15)), closes [#6881](https://github.com/jordansmall/spindrift/issues/6881)
* **connectors/github:** declare the write-half Route table ([b9d68f0](https://github.com/jordansmall/spindrift/commit/b9d68f0db899ea66dffdbaf23da96e29f7894ff4)), closes [#6882](https://github.com/jordansmall/spindrift/issues/6882)
* **connectors/github:** list labeled issues for the dedup scan ([307abf7](https://github.com/jordansmall/spindrift/commit/307abf793244f71df0bd6b657c8586b3a22e3758)), closes [#6998](https://github.com/jordansmall/spindrift/issues/6998)
* **connectors/github:** read issue comments over GraphQL ([cb12050](https://github.com/jordansmall/spindrift/commit/cb120501fb3487416d61aea7614500baf7672af0)), closes [#6998](https://github.com/jordansmall/spindrift/issues/6998)
* **connectors/github:** report the CI run URL ([7db38d9](https://github.com/jordansmall/spindrift/commit/7db38d93c2c5cc6c6f121b5f5f9c11b4b6f345e4)), closes [#6998](https://github.com/jordansmall/spindrift/issues/6998)
* **connectors/github:** serve blocks and issue search ([5d95446](https://github.com/jordansmall/spindrift/commit/5d95446b466285626f1aede478ceefbe2838b3ea)), closes [#6998](https://github.com/jordansmall/spindrift/issues/6998)
* **connectors/github:** serve the forge branch primitives ([ae1ed08](https://github.com/jordansmall/spindrift/commit/ae1ed088052d95f99edbc5a1cfa2e32e8cc7914c)), closes [#6882](https://github.com/jordansmall/spindrift/issues/6882)
* **connectors/github:** serve the forge PR primitives ([3fc2613](https://github.com/jordansmall/spindrift/commit/3fc261376a0f43b8332df3125204df19e05a4d16)), closes [#6882](https://github.com/jordansmall/spindrift/issues/6882)
* **connectors/github:** serve the removed labels from the timeline ([f15f4c7](https://github.com/jordansmall/spindrift/commit/f15f4c7fc447c945940fa5fd29f4c6a6a7889162)), closes [#6884](https://github.com/jordansmall/spindrift/issues/6884)
* **connectors/github:** serve the token grant ([21de8d4](https://github.com/jordansmall/spindrift/commit/21de8d437cbdef095437668000b90aa0a28d3711)), closes [#6884](https://github.com/jordansmall/spindrift/issues/6884)
* **connectors/github:** serve the tracker probe and demand count ([383b6de](https://github.com/jordansmall/spindrift/commit/383b6de470603110f8ef034971b1f001b0ac1472)), closes [#6884](https://github.com/jordansmall/spindrift/issues/6884)
* **connectors/github:** serve the tracker write primitives ([50c34ff](https://github.com/jordansmall/spindrift/commit/50c34ff48c639f15f1a2ee51de084ebcf89766ec)), closes [#6881](https://github.com/jordansmall/spindrift/issues/6881)
* **connectors:** add the github Connector's forge read path ([f7ee55d](https://github.com/jordansmall/spindrift/commit/f7ee55d68fc4af5bb7d583eb5a4a2b2b376a4c3f)), closes [#6808](https://github.com/jordansmall/spindrift/issues/6808)
* **connectors:** add the github Connector's tracker read path ([5e49f6d](https://github.com/jordansmall/spindrift/commit/5e49f6d152d482e2bff9d16077f163ffdb692c65)), closes [#6807](https://github.com/jordansmall/spindrift/issues/6807)
* **connectors:** run the conformance suite from each subflake ([7de4ddc](https://github.com/jordansmall/spindrift/commit/7de4ddc2170f9e9d3129d2580fdf917fa1196052)), closes [#7009](https://github.com/jordansmall/spindrift/issues/7009)
* **forge:** read failing job logs through the github Connector ([b080803](https://github.com/jordansmall/spindrift/commit/b08080313d139f2d043abfc9eb3c3a6c104a0fc0)), closes [#6893](https://github.com/jordansmall/spindrift/issues/6893)
* **forge:** report a token's OAuth scopes with its grant ([76c7dfc](https://github.com/jordansmall/spindrift/commit/76c7dfc20ee28a80fe571cec3382688b7dd242ec)), closes [#6884](https://github.com/jordansmall/spindrift/issues/6884)
* **nix:** turn on the github read shadow for dogfood ([1821c55](https://github.com/jordansmall/spindrift/commit/1821c55bed2fee64b9082823b8b99f096969957c)), closes [#6810](https://github.com/jordansmall/spindrift/issues/6810)
* **tracker:** list by Dispatch state and read what an issue blocks ([9865816](https://github.com/jordansmall/spindrift/commit/9865816a4ae9197b6a2602590433608a46105c2a)), closes [#6853](https://github.com/jordansmall/spindrift/issues/6853)


### Bug Fixes

* **connector/github:** list issues without body or state ([655f489](https://github.com/jordansmall/spindrift/commit/655f489038c8a43a646b4b89bb758a02a96e4ceb)), closes [#7057](https://github.com/jordansmall/spindrift/issues/7057)
* **github:** register the backend row only when shadow or primary is on ([f77fc44](https://github.com/jordansmall/spindrift/commit/f77fc4441d1f799a81a986b0bae59e120e0c7619)), closes [#6912](https://github.com/jordansmall/spindrift/issues/6912)


### Documentation

* **reference:** describe primary mode and count its clean runs ([76a970f](https://github.com/jordansmall/spindrift/commit/76a970f1ec4d6947881c68efaa7460f5517205b3)), closes [#6998](https://github.com/jordansmall/spindrift/issues/6998)
* state the primary github Connector credential's Contents write ([99636ab](https://github.com/jordansmall/spindrift/commit/99636ab4f4ccc5e1270e7eb2f4fb86ad7a5c8a4d)), closes [#7209](https://github.com/jordansmall/spindrift/issues/7209)
