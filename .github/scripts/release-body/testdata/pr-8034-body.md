:robot: I have created a release *beep* *boop*
---


<details><summary>0.38.0</summary>

## [0.38.0](https://github.com/jordansmall/spindrift/compare/v0.37.0...v0.38.0) (2026-12-07)


### Features

* **backend:** add a RecoverableState tracker axis ([8d484bf](https://github.com/jordansmall/spindrift/commit/8d484bf7c75abd10e4ae0dae14b24500d9212099)), closes [#8010](https://github.com/jordansmall/spindrift/issues/8010)
* **box:** bind an Intercept Box through the port-443 Forwarder ([24b6213](https://github.com/jordansmall/spindrift/commit/24b6213259a06465dc7751e53b2122d9ae145a82)), closes [#8042](https://github.com/jordansmall/spindrift/issues/8042)
* **boxca:** add a per-Box, name-constrained CA held in memory ([3fba0a2](https://github.com/jordansmall/spindrift/commit/3fba0a2bae3d621bba48ff9bf0e9dc5ca49e0191)), closes [#8038](https://github.com/jordansmall/spindrift/issues/8038)
* **box:** relay Intercept bytes over TCP behind a secret preamble ([782d03d](https://github.com/jordansmall/spindrift/commit/782d03d87f7df2639a306d668696309740606ad6)), closes [#8044](https://github.com/jordansmall/spindrift/issues/8044)
* **box:** retry a rejected outcome marker up to the cap ([37555f6](https://github.com/jordansmall/spindrift/commit/37555f64f359f54e89b139b0f87e09ea1b5afa88)), closes [#8111](https://github.com/jordansmall/spindrift/issues/8111)
* **cargo:** export a token placeholder per repo-declared registry ([cae41f5](https://github.com/jordansmall/spindrift/commit/cae41f503d2d175d9a98d0175b12006d74f11298)), closes [#8047](https://github.com/jordansmall/spindrift/issues/8047)
* **connectortracker:** offer a one-page Dispatchable read ([6b0d66a](https://github.com/jordansmall/spindrift/commit/6b0d66a7933e2a03d0583d86f5ceda4556aac9b7)), closes [#7859](https://github.com/jordansmall/spindrift/issues/7859)
* **dispatch:** serve an Intercept Box's proxy over TLS with a Box CA ([e06617c](https://github.com/jordansmall/spindrift/commit/e06617c7802f67ad73678fad4c85311859d39eee)), closes [#8042](https://github.com/jordansmall/spindrift/issues/8042)
* **dispatch:** serve Intercept Binding over the TCP transport ([e1b8ba9](https://github.com/jordansmall/spindrift/commit/e1b8ba9fda1a76e5bc147046e6db8a6bc898eb0b)), closes [#8044](https://github.com/jordansmall/spindrift/issues/8044)
* **doctor:** report the routes file's Binding variant ([440d599](https://github.com/jordansmall/spindrift/commit/440d599d75d5be6b75f8c25ffb7b8059f5d1dee4)), closes [#8040](https://github.com/jordansmall/spindrift/issues/8040)
* **doctor:** warn that a Declared-path route is not drift-checked ([da42f47](https://github.com/jordansmall/spindrift/commit/da42f47c75ffd39a743f111d1d96aa646429767b)), closes [#8046](https://github.com/jordansmall/spindrift/issues/8046)
* **ecosystem:** have each Strategy name its trust runtime ([45150d7](https://github.com/jordansmall/spindrift/commit/45150d73419afedffd1b0c24cce6995ba2c63ee6)), closes [#8045](https://github.com/jordansmall/spindrift/issues/8045)
* **forge/github:** forward the one-page Dispatchable read ([a31427f](https://github.com/jordansmall/spindrift/commit/a31427f09ac5fd9fd5c714a24cd3e5286340c3c9)), closes [#7859](https://github.com/jordansmall/spindrift/issues/7859)
* **launcher:** add the MARKER_FORMAT_RETRIES knob ([99fd9fc](https://github.com/jordansmall/spindrift/commit/99fd9fc6e6f51dfdbf7ba9c57d89428db255168e)), closes [#8111](https://github.com/jordansmall/spindrift/issues/8111)
* **launcher:** name the off-443 route when refusing Intercept ([20a0c85](https://github.com/jordansmall/spindrift/commit/20a0c850b709d99ef80da6a14021483d73ee0137)), closes [#8040](https://github.com/jordansmall/spindrift/issues/8040)
* **launcher:** refuse Intercept Binding at launch for now ([e2fbf00](https://github.com/jordansmall/spindrift/commit/e2fbf00bceb6d515709e92f771adc479a384fc24)), closes [#8040](https://github.com/jordansmall/spindrift/issues/8040)
* **markergate:** quote a rejected outcome line in the nudge ([fd0c876](https://github.com/jordansmall/spindrift/commit/fd0c876e48cea4dfd0f52e9b28c3e8f4293d92ea)), closes [#8111](https://github.com/jordansmall/spindrift/issues/8111)
* **orchestrator:** restate a review pass's unparseable verdict ([7c97c39](https://github.com/jordansmall/spindrift/commit/7c97c392bb31047f38dadfec3b1f6f2935c65c08)), closes [#8111](https://github.com/jordansmall/spindrift/issues/8111)
* **registry:** accept Intercept Binding over the unix socket ([fb801b2](https://github.com/jordansmall/spindrift/commit/fb801b262fc7f2b024a55e519a106d40d0e041c7)), closes [#8042](https://github.com/jordansmall/spindrift/issues/8042)
* **registrymanifest:** carry the Binding variant to the Box ([b83df34](https://github.com/jordansmall/spindrift/commit/b83df346eb627b08ed59d6ff5bd539a01740e83f)), closes [#8040](https://github.com/jordansmall/spindrift/issues/8040)
* **registrypathset:** enforce a Declared-path route's own prefixes ([a533747](https://github.com/jordansmall/spindrift/commit/a5337478611d1373ad21188879df84cf21276eb5)), closes [#8046](https://github.com/jordansmall/spindrift/issues/8046)
* **registryproxy:** serve TLS over TCP behind a secret preamble ([4dcc523](https://github.com/jordansmall/spindrift/commit/4dcc523b37d29e99e7a64dc63b744e6d0e680934)), closes [#8044](https://github.com/jordansmall/spindrift/issues/8044)
* **registryproxy:** terminate TLS for route hosts behind the Box CA ([e2595bb](https://github.com/jordansmall/spindrift/commit/e2595bb0cd4b60f1d46e9d8b6ab368b23666913c)), closes [#8039](https://github.com/jordansmall/spindrift/issues/8039)
* **registry:** refuse Intercept for a runtime with no trust row ([a73f21c](https://github.com/jordansmall/spindrift/commit/a73f21c2e4c2e0814728796da1cca42952bae4e7)), closes [#8045](https://github.com/jordansmall/spindrift/issues/8045)
* **registryroutes:** parse a Declared-path route under Intercept ([64341d7](https://github.com/jordansmall/spindrift/commit/64341d7d3f8ac82a7284b20c07abfaf64bbdf932)), closes [#8046](https://github.com/jordansmall/spindrift/issues/8046)
* **registryroutes:** parse a file-wide binding setting ([4337e6e](https://github.com/jordansmall/spindrift/commit/4337e6efa269ab90875c7d3107a02fa65298a471)), closes [#8040](https://github.com/jordansmall/spindrift/issues/8040)
* **runner:** bind the per-Box trust bundle under Intercept ([e97ad56](https://github.com/jordansmall/spindrift/commit/e97ad56016661ca0bef3ae52b6119e170e6160ae)), closes [#8041](https://github.com/jordansmall/spindrift/issues/8041)
* **runner:** let an Intercept Box bind port 443 ([a7f2e60](https://github.com/jordansmall/spindrift/commit/a7f2e60d7e8611de87e96a1af08cd9321e8a740e)), closes [#8041](https://github.com/jordansmall/spindrift/issues/8041)
* **runner:** steer Intercept route hosts to loopback ([2875219](https://github.com/jordansmall/spindrift/commit/2875219a3a4c7cb6560868bfac6d9dd107d704b5)), closes [#8041](https://github.com/jordansmall/spindrift/issues/8041)
* **runtimetrust:** add JVM, .NET, Go and cargo trust rows ([ae16386](https://github.com/jordansmall/spindrift/commit/ae1638682738b0f62d2a0bd9bd88599c387cb9ec)), closes [#8045](https://github.com/jordansmall/spindrift/issues/8045)
* **settle:** name a rejected outcome marker when retries run out ([5dbdc22](https://github.com/jordansmall/spindrift/commit/5dbdc2262784fd40a4b2a8f3525c5dbcad910e7f)), closes [#8111](https://github.com/jordansmall/spindrift/issues/8111)


### Bug Fixes

* **backendkit:** match a Connector forge's checkout remote ([a6686b1](https://github.com/jordansmall/spindrift/commit/a6686b1be095d925be2b357389a973bac2425ce2)), closes [#8091](https://github.com/jordansmall/spindrift/issues/8091)
* **backendkit:** require comment and fileIssue on the tracker axis ([6c3fa8d](https://github.com/jordansmall/spindrift/commit/6c3fa8d7933dd3e9132df7b8f034aa5311ccd245)), closes [#8001](https://github.com/jordansmall/spindrift/issues/8001)
* **butler:** skip promotion for findings touching .github/workflows/ ([c967a37](https://github.com/jordansmall/spindrift/commit/c967a37a198f2af80b3b49aed8285ff53e064352)), closes [#8082](https://github.com/jordansmall/spindrift/issues/8082)
* **bwrap:** kill a Box whose Kill landed just before handOff ([2fdbbd3](https://github.com/jordansmall/spindrift/commit/2fdbbd3f5222259ae0a589f24eb6e637b82b2d50)), closes [#8021](https://github.com/jordansmall/spindrift/issues/8021)
* **bwrap:** let Kill end a Box's wait on the host pre-build lock ([e1bd533](https://github.com/jordansmall/spindrift/commit/e1bd533362d48a409afd197f6883423589c377b3)), closes [#8021](https://github.com/jordansmall/spindrift/issues/8021)
* **complete-issues:** read one page of the Dispatchable queue ([01ead4b](https://github.com/jordansmall/spindrift/commit/01ead4bc8f9c80eb421b2b28627ea0399e8ba7f2)), closes [#7859](https://github.com/jordansmall/spindrift/issues/7859)
* **connectorcall:** carry a Connector's rate-limit reset to the forge ([24569f1](https://github.com/jordansmall/spindrift/commit/24569f143f844fa01a522190b6a196918dd24f8a)), closes [#8032](https://github.com/jordansmall/spindrift/issues/8032)
* **connectorconformance:** fail a Connector both push-only and PR-capable ([656329c](https://github.com/jordansmall/spindrift/commit/656329c6fd5d135470a8670fc233cd3564e218bf)), closes [#8084](https://github.com/jordansmall/spindrift/issues/8084)
* **connectorforge:** refuse forge.pushOnly together with forge.prs ([c47362d](https://github.com/jordansmall/spindrift/commit/c47362d9a4f519ef69d69ee06a894164136bea89)), closes [#8084](https://github.com/jordansmall/spindrift/issues/8084)
* **connectorhost:** attach the tracker's reset to a rate-limited error ([2c7bfc1](https://github.com/jordansmall/spindrift/commit/2c7bfc10232b0b0b6531868ef81a4fabe540be49)), closes [#8032](https://github.com/jordansmall/spindrift/issues/8032)
* **connectors/github:** class a rate-limited 403 as rate-limited ([c8bda4b](https://github.com/jordansmall/spindrift/commit/c8bda4b16066ca685eaaa3070ff4ac358ffeb360)), closes [#7997](https://github.com/jordansmall/spindrift/issues/7997)
* **connectorsandbox:** bound Close's stop of the current generation ([00201e0](https://github.com/jordansmall/spindrift/commit/00201e00aa3e6dcb5b044c3015c4b2cce366aa84)), closes [#7668](https://github.com/jordansmall/spindrift/issues/7668)
* **connectortracker:** keep a marker-only listed body empty ([6915c57](https://github.com/jordansmall/spindrift/commit/6915c57cd440edac7fb2d3ca8cbbe0ab87ead426)), closes [#8015](https://github.com/jordansmall/spindrift/issues/8015)
* **dispatch:** treat a runner-cancelled launch as killed ([27a6110](https://github.com/jordansmall/spindrift/commit/27a611049883b001c1039ccae66b28b07c9a2cb5)), closes [#8021](https://github.com/jordansmall/spindrift/issues/8021)
* **doctor:** report registry-route-runtime degraded on derive failure ([cb9b162](https://github.com/jordansmall/spindrift/commit/cb9b16263d6b3387b0d0747533d59bb1037e5da6)), closes [#8098](https://github.com/jordansmall/spindrift/issues/8098)
* **forgejo:** match default https port in RemoteMatch ([93b6be4](https://github.com/jordansmall/spindrift/commit/93b6be4bfbaf43fa11390702c0bfb2f2f2a03188)), closes [#7663](https://github.com/jordansmall/spindrift/issues/7663)
* **forgejo:** match remotes by hostname, ignoring the base URL port ([61f7973](https://github.com/jordansmall/spindrift/commit/61f7973bb30f39254d35986ab55ce047174a2b34)), closes [#8019](https://github.com/jordansmall/spindrift/issues/8019)
* **freshness:** drop extraClosures from the store-closure hint ([161d1a3](https://github.com/jordansmall/spindrift/commit/161d1a3527c0899f01a6d4c843e5b0bc1fd51d5d)), closes [#7840](https://github.com/jordansmall/spindrift/issues/7840)
* **launcher:** resolve checkoutIsTargetRepo through forgeStrategy ([4fab61a](https://github.com/jordansmall/spindrift/commit/4fab61a815634f38263f46e7abef2727a08ab977)), closes [#8091](https://github.com/jordansmall/spindrift/issues/8091)
* **launcher:** sweep scratch mirrors a killed launcher left behind ([bcf4ef6](https://github.com/jordansmall/spindrift/commit/bcf4ef62ae95be6dc1df1d2da0bcde96a445d587)), closes [#7998](https://github.com/jordansmall/spindrift/issues/7998)
* **prompts:** drop the skill preamble from the scout prompt ([fc06c1e](https://github.com/jordansmall/spindrift/commit/fc06c1e517d86f7fb09ef98763de52dc1acd93d5)), closes [#8006](https://github.com/jordansmall/spindrift/issues/8006)
* **quickstart:** resolve base and gitRemote against the core schema ([13c9e15](https://github.com/jordansmall/spindrift/commit/13c9e15130cfd5ccad52455ece45379ebb18d23c)), closes [#7685](https://github.com/jordansmall/spindrift/issues/7685)
* **regen-goldens:** give the scratch tree what the tests expect ([1e00aa0](https://github.com/jordansmall/spindrift/commit/1e00aa02bb5e956ec294abbf5df9db9344d77204)), closes [#7845](https://github.com/jordansmall/spindrift/issues/7845)
* **runner/bwrap:** bound ValidatePasta's pasta probe with a deadline ([12b92a8](https://github.com/jordansmall/spindrift/commit/12b92a8a62281951a90ecfa9cca12a9ee7fe0357)), closes [#7884](https://github.com/jordansmall/spindrift/issues/7884)
* **runner/bwrap:** release Run once pasta's Box command has exited ([4517a45](https://github.com/jordansmall/spindrift/commit/4517a45d4672239becd76777ac4817300f978264)), closes [#7884](https://github.com/jordansmall/spindrift/issues/7884)
* **settle:** park Failed instead of Recoverable off a local tracker ([6a2dc52](https://github.com/jordansmall/spindrift/commit/6a2dc5270c4de576186a238375e935512670560d)), closes [#8010](https://github.com/jordansmall/spindrift/issues/8010)
* **templates/connector-forge:** escape paths with connector.PathSegment ([1c713eb](https://github.com/jordansmall/spindrift/commit/1c713eb78996758ef10108a16cbf0c1205ef3708)), closes [#7634](https://github.com/jordansmall/spindrift/issues/7634)


### Security

* **hooks:** run the credential deny hook for Edit and Write calls ([3ccca00](https://github.com/jordansmall/spindrift/commit/3ccca00e914403a9f616b7aa59589c44cc232e89)), closes [#7744](https://github.com/jordansmall/spindrift/issues/7744)
* **launcher:** sweep stale run credentials dirs on start ([0ff478e](https://github.com/jordansmall/spindrift/commit/0ff478edb171e0c03b226a9d0fb43fa69ff4b55e)), closes [#7813](https://github.com/jordansmall/spindrift/issues/7813)
* **opencode:** move the read and edit deny floors into config content ([221b0c9](https://github.com/jordansmall/spindrift/commit/221b0c9455e2f93e2d672885fc66544be4ad949c)), closes [#7744](https://github.com/jordansmall/spindrift/issues/7744)
* **opencode:** omit granted keys from a roster agent's permission map ([627c004](https://github.com/jordansmall/spindrift/commit/627c004eaf8e1303146db5551886ad47322f970a)), closes [#7744](https://github.com/jordansmall/spindrift/issues/7744)


### Documentation

* add 0.38.0 release notes ([15639ba](https://github.com/jordansmall/spindrift/commit/15639ba46dcb19b79629752c62d86d82a805426d))
* **adr:** accept ADR 0079 with the spike's findings ([508a6d1](https://github.com/jordansmall/spindrift/commit/508a6d164872949852b16766f1605a68f58091ec)), closes [#8048](https://github.com/jordansmall/spindrift/issues/8048)
* **adr:** make the Box CA a root plus a constrained intermediate ([0766256](https://github.com/jordansmall/spindrift/commit/0766256392153b706f2776e0bf03b801c238510d)), closes [#8037](https://github.com/jordansmall/spindrift/issues/8037)
* **adr:** note the Box CA constraint admits route host subdomains ([de34558](https://github.com/jordansmall/spindrift/commit/de34558dbf210c4dc2085a8a764a9eca48219e00)), closes [#8038](https://github.com/jordansmall/spindrift/issues/8038)
* **adr:** propose Intercept Binding with a per-Box CA ([0a60f52](https://github.com/jordansmall/spindrift/commit/0a60f52e01ccac68a618e0fc88a360535126c930))
* **connectorhost:** say the github Connector classes rate limits too ([fca499b](https://github.com/jordansmall/spindrift/commit/fca499bbdbb7dc2b861cd60ac6d8d002b30baee1)), closes [#7997](https://github.com/jordansmall/spindrift/issues/7997)
* date the 0.38.0 release notes for the release day ([7d37465](https://github.com/jordansmall/spindrift/commit/7d37465e1825ae3185788dcc51e22640925c3690))
* describe where opencode's credential floors live now ([bbc4211](https://github.com/jordansmall/spindrift/commit/bbc421188232986ca95aadc2f40dd155bcff6a00)), closes [#7744](https://github.com/jordansmall/spindrift/issues/7744)
* **migrating:** note the scout prompt's dropped skill preamble ([494bade](https://github.com/jordansmall/spindrift/commit/494badef109172005502e015cb2db31e44c97852)), closes [#8006](https://github.com/jordansmall/spindrift/issues/8006)
* name the tracker writes a third-party Connector must register ([b110641](https://github.com/jordansmall/spindrift/commit/b110641f0da6390b679dbbe82cb928044c87c3eb)), closes [#8001](https://github.com/jordansmall/spindrift/issues/8001)
* **reference:** describe a renamed GitHub repo in the repo-name row ([197463d](https://github.com/jordansmall/spindrift/commit/197463d4843c7b8f7a1d396c2cedf973add01303)), closes [#8030](https://github.com/jordansmall/spindrift/issues/8030)
* **reference:** describe Declared-path routes and path-set ([c116b57](https://github.com/jordansmall/spindrift/commit/c116b57caeebced4d373f8f757fb33c9ea0161d1)), closes [#8046](https://github.com/jordansmall/spindrift/issues/8046)
* **reference:** describe Intercept Binding over the TCP transport ([6a11da8](https://github.com/jordansmall/spindrift/commit/6a11da8659377dcd7c817fac580a495466307364)), closes [#8044](https://github.com/jordansmall/spindrift/issues/8044)
* **reference:** describe Intercept Binding over the unix socket ([63e1854](https://github.com/jordansmall/spindrift/commit/63e1854b544e7fa5de7172b7fdb8f724188b5286)), closes [#8042](https://github.com/jordansmall/spindrift/issues/8042)
* **reference:** describe the bounded waits on pasta ([269678a](https://github.com/jordansmall/spindrift/commit/269678a80de6abcd0942f2fe0d04bdcfe94fea4c)), closes [#7884](https://github.com/jordansmall/spindrift/issues/7884)
* **reference:** describe the full Runtime trust table ([29093ee](https://github.com/jordansmall/spindrift/commit/29093ee59b602fe69b851f41f30a063976a57ac0)), closes [#8045](https://github.com/jordansmall/spindrift/issues/8045)
* **reference:** describe the start-up credentials dir sweep ([4387499](https://github.com/jordansmall/spindrift/commit/43874992edc889362fc3380f8b777913f9021428)), closes [#7813](https://github.com/jordansmall/spindrift/issues/7813)
* **reference:** describe what Runners render for Intercept ([50365d2](https://github.com/jordansmall/spindrift/commit/50365d2d0eb36f4183890695c541e917bd1ee594)), closes [#8041](https://github.com/jordansmall/spindrift/issues/8041)
* **reference:** document the routes file binding setting ([7aa68ef](https://github.com/jordansmall/spindrift/commit/7aa68ef86de14e28ef43f1bb36f274b9ca04738e)), closes [#8040](https://github.com/jordansmall/spindrift/issues/8040)
* **reference:** give Intercept Binding its own section ([3d4358f](https://github.com/jordansmall/spindrift/commit/3d4358fc250e6837ff5754384216c2ece57f8a34)), closes [#8048](https://github.com/jordansmall/spindrift/issues/8048)
* **reference:** list the workflow-path promote-skip reason ([c38829f](https://github.com/jordansmall/spindrift/commit/c38829fb33b22f408776a1fe6270da8ecef5a7b7)), closes [#8082](https://github.com/jordansmall/spindrift/issues/8082)
* **reference:** note quickstart accepts core knobs for base ([e04b928](https://github.com/jordansmall/spindrift/commit/e04b9288475be706ceb4a2a59be229dafe9766a7)), closes [#7685](https://github.com/jordansmall/spindrift/issues/7685)
* **reference:** note the degraded registry-route-runtime row ([d4a7edc](https://github.com/jordansmall/spindrift/commit/d4a7edccbb9c19a0c602c6a229c32ab1f5040512)), closes [#8098](https://github.com/jordansmall/spindrift/issues/8098)
* **reference:** say Compose refuses forge.pushOnly with forge.prs ([ff8c81c](https://github.com/jordansmall/spindrift/commit/ff8c81cb635ebf12e01429871d2bb25661c0665c)), closes [#8084](https://github.com/jordansmall/spindrift/issues/8084)
* **reference:** say forgejo's Target remote match ignores the port ([57f96cc](https://github.com/jordansmall/spindrift/commit/57f96ccf53f60c07fe8c9d3056cdec689d1de181)), closes [#8019](https://github.com/jordansmall/spindrift/issues/8019)
* **reference:** say Jira list rows carry no description ([988c63b](https://github.com/jordansmall/spindrift/commit/988c63b6be9efcc1483f81322136c222d695b757)), closes [#7860](https://github.com/jordansmall/spindrift/issues/7860)
* **reference:** say the close's context bounds the current stop too ([4c4ee81](https://github.com/jordansmall/spindrift/commit/4c4ee81cfdfb2c5ae8cd1ac6637706b2b9d038bb))
* **reference:** say the start sweep reclaims mirrors and credentials ([9e6ea62](https://github.com/jordansmall/spindrift/commit/9e6ea629e6c83fbfd6a82a9234bbe05757fab764)), closes [#7998](https://github.com/jordansmall/spindrift/issues/7998)
* scope agent-recoverable to the local Issue Tracker ([6766341](https://github.com/jordansmall/spindrift/commit/676634176f2c493ea699140a6f5bee0ad6d3c6e6)), closes [#8010](https://github.com/jordansmall/spindrift/issues/8010)
* **security:** state the Box CA guarantees ([d5cb66d](https://github.com/jordansmall/spindrift/commit/d5cb66d646c1a7d3864a5829fc37d4edc7ac4605)), closes [#8048](https://github.com/jordansmall/spindrift/issues/8048)


### Code Refactoring

* **checks:** share the hosted Connector wasm env snippet ([02b471d](https://github.com/jordansmall/spindrift/commit/02b471d469405a1dc7ade59c829154840e111e60)), closes [#7845](https://github.com/jordansmall/spindrift/issues/7845)
* **flock:** move the locked-fd identity check into flock ([484d9c9](https://github.com/jordansmall/spindrift/commit/484d9c916891b9c90e336a12a597f7b0abdb343a))
* **launcher:** share the locked per-process dir logic ([e04074d](https://github.com/jordansmall/spindrift/commit/e04074d3412021b631a8ee7bc03dec526a19b504)), closes [#7998](https://github.com/jordansmall/spindrift/issues/7998)
* **launcher:** surface pre-seed derive failures per route ([c806ad7](https://github.com/jordansmall/spindrift/commit/c806ad7a42eaed125816a498f3574cac7cbaca8f)), closes [#8098](https://github.com/jordansmall/spindrift/issues/8098)


### Tests

* **box:** cover an Intercept Box over the TCP transport ([86dea75](https://github.com/jordansmall/spindrift/commit/86dea75656563d4a4519ebd253a9a83988837282)), closes [#8044](https://github.com/jordansmall/spindrift/issues/8044)
* **box:** cover an Intercept Box through the real Forwarder ([97d7e7e](https://github.com/jordansmall/spindrift/commit/97d7e7ea6562815f5a0706f2b4d5d8aa5920fa4b)), closes [#8042](https://github.com/jordansmall/spindrift/issues/8042)
* **box:** install with a real yarn 1.x under Intercept Binding ([8bdb150](https://github.com/jordansmall/spindrift/commit/8bdb150635adcbecbbcd99bb1398883428575b22)), closes [#8043](https://github.com/jordansmall/spindrift/issues/8043)
* **box:** install with a real yarn berry under Intercept Binding ([f30d8b8](https://github.com/jordansmall/spindrift/commit/f30d8b8786a452571d5879682c314afd4833ef7b)), closes [#8047](https://github.com/jordansmall/spindrift/issues/8047)
* **box:** run a real npm ci under Intercept Binding ([94c1725](https://github.com/jordansmall/spindrift/commit/94c17257efc85840b2fec7cfd15a10dc4c6b8ca6)), closes [#8043](https://github.com/jordansmall/spindrift/issues/8043)
* **box:** trust the Box CA through the trust table in the seam ([44eea69](https://github.com/jordansmall/spindrift/commit/44eea691dc8b6e565198317a4d5c68fdbb173e62)), closes [#8045](https://github.com/jordansmall/spindrift/issues/8045)
* **bwrap:** wait on the launch itself in the pre-build lock tests ([b3a655f](https://github.com/jordansmall/spindrift/commit/b3a655fe96c835720a466a53a70a18d78bc2f734))
* **complete-issues:** give outcome tests a hang-guard timeout ([cc74120](https://github.com/jordansmall/spindrift/commit/cc741205ca256ac16a86d4307449231e6dc4384b)), closes [#7859](https://github.com/jordansmall/spindrift/issues/7859)
* **daemon:** close the handoff doc file in rollback tests ([1a1784b](https://github.com/jordansmall/spindrift/commit/1a1784bb49105a5c720f7cee2dcf0e127250e8ce)), closes [#8075](https://github.com/jordansmall/spindrift/issues/8075)
* **ecosystem:** pin Intercept Binding for the remaining ecosystems ([5ef04ed](https://github.com/jordansmall/spindrift/commit/5ef04edbfc2f3ff5bec64c5f7ed1191291696017)), closes [#8047](https://github.com/jordansmall/spindrift/issues/8047)
* **ecosystemtest:** replay a corpus case under Intercept Binding ([5a6d0fe](https://github.com/jordansmall/spindrift/commit/5a6d0fe067756c8a1cbaafcfce70f2f2ab7fdb42)), closes [#8047](https://github.com/jordansmall/spindrift/issues/8047)
* **fixtures:** add a tracker Connector mode with the posting writes ([32a1a01](https://github.com/jordansmall/spindrift/commit/32a1a018c40f63fbeffe6e8b632d3b695e7b15d3)), closes [#8001](https://github.com/jordansmall/spindrift/issues/8001)
* **forge/github:** pin a rate limit's reset through the Connector ([a4f08ed](https://github.com/jordansmall/spindrift/commit/a4f08eddfdaa2ac58f9bf181bb7e5a81a40dca34)), closes [#8032](https://github.com/jordansmall/spindrift/issues/8032)
* **forge:** run ListUnmappedState on the github and forgejo lanes ([9de4ce6](https://github.com/jordansmall/spindrift/commit/9de4ce6854a13e2886525232571c7881ba3ddc30)), closes [#7959](https://github.com/jordansmall/spindrift/issues/7959)
* **pi:** reproduce the glued outcome line in a corpus fixture ([8d8309b](https://github.com/jordansmall/spindrift/commit/8d8309b5fc420536fcc809ade9267e3e4a2ca272)), closes [#8111](https://github.com/jordansmall/spindrift/issues/8111)
* **roster:** pin the skill preamble to agents granted Skill ([cfb8b0a](https://github.com/jordansmall/spindrift/commit/cfb8b0a3ddaecc1c0ae0c7d24ae581366a90c61e)), closes [#8006](https://github.com/jordansmall/spindrift/issues/8006)
* **runner:** cover an Intercept Box on real bwrap and OCI ([69e921e](https://github.com/jordansmall/spindrift/commit/69e921e3e53d650367afca4067d98390a2156fc7)), closes [#8041](https://github.com/jordansmall/spindrift/issues/8041)
* **templates/connector-forge:** cover branchPath and run it in-tree ([b8ab5af](https://github.com/jordansmall/spindrift/commit/b8ab5af57011d2c300eccf6b68725aea3bcbe11b)), closes [#8090](https://github.com/jordansmall/spindrift/issues/8090)


### Build System

* **regen:** render the core env-schema knobs for quickstart ([e720c8f](https://github.com/jordansmall/spindrift/commit/e720c8ffbc8f0929fd106efb526381d973775e85)), closes [#7685](https://github.com/jordansmall/spindrift/issues/7685)
</details>

<details><summary>claude: 0.4.2</summary>

## [0.4.2](https://github.com/jordansmall/spindrift/compare/claude-v0.4.1...claude-v0.4.2) (2026-12-07)


### Documentation

* **corpus:** fix the reference link in the Connector corpus notes ([6755d8c](https://github.com/jordansmall/spindrift/commit/6755d8c6ec8279fbd46e16fa882e3d40caace282)), closes [#8081](https://github.com/jordansmall/spindrift/issues/8081)
</details>

<details><summary>github: 0.6.3</summary>

## [0.6.3](https://github.com/jordansmall/spindrift/compare/github-v0.6.2...github-v0.6.3) (2026-12-07)


### Bug Fixes

* **connectors/github:** class a rate-limited 403 as rate-limited ([c8bda4b](https://github.com/jordansmall/spindrift/commit/c8bda4b16066ca685eaaa3070ff4ac358ffeb360)), closes [#7997](https://github.com/jordansmall/spindrift/issues/7997)
* **github:** name the REPO_SLUG remedy when a renamed repo answers 301 ([4148091](https://github.com/jordansmall/spindrift/commit/4148091a41018a4580b92ab85cf7e4e313811a87)), closes [#8030](https://github.com/jordansmall/spindrift/issues/8030)
</details>

<details><summary>jira: 0.5.1</summary>

## [0.5.1](https://github.com/jordansmall/spindrift/compare/jira-v0.5.0...jira-v0.5.1) (2026-12-07)


### Bug Fixes

* **jira:** keep descriptions off the Dispatchable list read ([bd44542](https://github.com/jordansmall/spindrift/commit/bd44542e5dc2c82833c94949ba77732bc390f693)), closes [#7860](https://github.com/jordansmall/spindrift/issues/7860)
</details>

<details><summary>opencode: 0.4.0</summary>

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
</details>

<details><summary>pi: 0.4.0</summary>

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
</details>

---
This PR was generated with [Release Please](https://github.com/googleapis/release-please). See [documentation](https://github.com/googleapis/release-please#release-please).