# Changelog

## [0.18.3](https://github.com/chalkos-dev/chalkos-router/compare/v0.18.2...v0.18.3) (2026-12-27)


### Dependencies

* update chalkos to v0.42.0 ([#181](https://github.com/chalkos-dev/chalkos-router/issues/181)) ([2ae13c1](https://github.com/chalkos-dev/chalkos-router/commit/2ae13c145d01ae07e1baf2230dc47ced7d94afea))

## [0.18.2](https://github.com/chalkos-dev/chalkos-router/compare/v0.18.1...v0.18.2) (2026-12-26)


### Dependencies

* update chalkos to v0.41.0 ([#179](https://github.com/chalkos-dev/chalkos-router/issues/179)) ([4233344](https://github.com/chalkos-dev/chalkos-router/commit/4233344757b7d28e15b0fe1881f171649b467a86))

## [0.18.1](https://github.com/chalkos-dev/chalkos-router/compare/v0.18.0...v0.18.1) (2026-12-24)


### Dependencies

* update chalkos to v0.40.2 ([#170](https://github.com/chalkos-dev/chalkos-router/issues/170)) ([5d091e6](https://github.com/chalkos-dev/chalkos-router/commit/5d091e685f6cc5533a5b471f5fe84f6417703994))
* update chalkos to v0.40.3 ([#178](https://github.com/chalkos-dev/chalkos-router/issues/178)) ([bb83af0](https://github.com/chalkos-dev/chalkos-router/commit/bb83af00b1bb7e71081bc0f653e457f3d565598d))

## [0.18.0](https://github.com/chalkos-dev/chalkos-router/compare/v0.17.2...v0.18.0) (2026-12-23)


### Features

* **bgp:** set the source address of the routes BGP installs ([#145](https://github.com/chalkos-dev/chalkos-router/issues/145)) ([b0b3133](https://github.com/chalkos-dev/chalkos-router/commit/b0b3133c4e38cf070f627f417707d8fa29e03d3a))
* **bgp:** show a peer another AS with localAS ([#155](https://github.com/chalkos-dev/chalkos-router/issues/155)) ([87bdba1](https://github.com/chalkos-dev/chalkos-router/commit/87bdba1c995ca28d5ae1cc5a1033dd46a7d32ec9))


### Bug Fixes

* **bgp:** leave out only lines of source-only route-maps ([#147](https://github.com/chalkos-dev/chalkos-router/issues/147)) ([5290887](https://github.com/chalkos-dev/chalkos-router/commit/5290887a398d7fe96c24896f30b71e66478441bb))
* **dhcp6:** reconcile delegated routes in batches per routing table ([#148](https://github.com/chalkos-dev/chalkos-router/issues/148)) ([80e3885](https://github.com/chalkos-dev/chalkos-router/commit/80e38859d46513d98e5a3e2736e8d7b747e14d1a))
* **dhcp6:** report failures to remove delegated prefix records ([#149](https://github.com/chalkos-dev/chalkos-router/issues/149)) ([66a53c5](https://github.com/chalkos-dev/chalkos-router/commit/66a53c5c81719138d803dd6af1ad1f38322ffe4b)), closes [#136](https://github.com/chalkos-dev/chalkos-router/issues/136)
* **resolver:** patch a crash of Unbound by a malicious server ([#167](https://github.com/chalkos-dev/chalkos-router/issues/167)) ([d7a0aba](https://github.com/chalkos-dev/chalkos-router/commit/d7a0abadfc56ff7f5ae9ad5aa12e0d13e275e55c))
* **upgrade:** ask every router that may take over a gateway ([#162](https://github.com/chalkos-dev/chalkos-router/issues/162)) ([f2eb0c0](https://github.com/chalkos-dev/chalkos-router/commit/f2eb0c08d057c23faa35bce6fdfd6e3b75656033))
* **upgrade:** tell gateways of different LANs apart ([#165](https://github.com/chalkos-dev/chalkos-router/issues/165)) ([7993166](https://github.com/chalkos-dev/chalkos-router/commit/799316641fcb8646ce32ba52ddd7fe60d541a73b)), closes [#163](https://github.com/chalkos-dev/chalkos-router/issues/163)


### Dependencies

* update chalkos to v0.38.0 ([#156](https://github.com/chalkos-dev/chalkos-router/issues/156)) ([43a7784](https://github.com/chalkos-dev/chalkos-router/commit/43a77848a2029364491588596e4330e977324f62))
* update chalkos to v0.39.0 ([#160](https://github.com/chalkos-dev/chalkos-router/issues/160)) ([9ed5697](https://github.com/chalkos-dev/chalkos-router/commit/9ed5697a05ade6d9e48a5e2ed7cd33fbc31fdb05))
* update chalkos to v0.40.0 ([#164](https://github.com/chalkos-dev/chalkos-router/issues/164)) ([ff2c47d](https://github.com/chalkos-dev/chalkos-router/commit/ff2c47d7370ce1fb7e6535ed7490c1c4f71d3f13))
* update chalkos to v0.40.1 ([#169](https://github.com/chalkos-dev/chalkos-router/issues/169)) ([0d2aa28](https://github.com/chalkos-dev/chalkos-router/commit/0d2aa28e9e3cba20f1516bac49e5baea8a4171b2))

## [0.17.2](https://github.com/chalkos-dev/chalkos-router/compare/v0.17.1...v0.17.2) (2026-12-14)


### Bug Fixes

* **dhcp6:** remove no delegated route when the input is incomplete ([#140](https://github.com/chalkos-dev/chalkos-router/issues/140)) ([36c0adf](https://github.com/chalkos-dev/chalkos-router/commit/36c0adfb2eedec0795b5ebe86e9c5157e2cfe0fa))
* **policy-routing:** keep a diverted connection's fallback on the VRF device's pass ([#141](https://github.com/chalkos-dev/chalkos-router/issues/141)) ([c49cf34](https://github.com/chalkos-dev/chalkos-router/commit/c49cf34a93fb6ff410c2745852bc4a685f1e760d)), closes [#118](https://github.com/chalkos-dev/chalkos-router/issues/118)


### Dependencies

* update chalkos to v0.37.0 ([#143](https://github.com/chalkos-dev/chalkos-router/issues/143)) ([0103c38](https://github.com/chalkos-dev/chalkos-router/commit/0103c383b93f034f07b6d01479b833a6da9aafa2))

## [0.17.1](https://github.com/chalkos-dev/chalkos-router/compare/v0.17.0...v0.17.1) (2026-12-13)


### Bug Fixes

* **bgp:** check the upstream in each virtual router's VRF before handing it over ([#129](https://github.com/chalkos-dev/chalkos-router/issues/129)) ([4fe2474](https://github.com/chalkos-dev/chalkos-router/commit/4fe2474738a93a4b98fdd99e38bfbd433474d007))
* **bgp:** leave shut-down sessions out of the routing and upgrade checks ([#126](https://github.com/chalkos-dev/chalkos-router/issues/126)) ([13996d0](https://github.com/chalkos-dev/chalkos-router/commit/13996d09454699b57ad2032cbb004eaf69aa75e9))
* **kernel:** dump the node's devices again when the kernel interrupts the dump ([#132](https://github.com/chalkos-dev/chalkos-router/issues/132)) ([26c3bc3](https://github.com/chalkos-dev/chalkos-router/commit/26c3bc3b9d443e11f02e836dfc575a7f1f2e1908))


### Dependencies

* update chalkos to v0.36.1 ([#131](https://github.com/chalkos-dev/chalkos-router/issues/131)) ([7b6f432](https://github.com/chalkos-dev/chalkos-router/commit/7b6f432115a7bbc3cbec3fdb40ed19c7d980f2d9))

## [0.17.0](https://github.com/chalkos-dev/chalkos-router/compare/v0.16.0...v0.17.0) (2026-12-13)


### Features

* **bgp:** send a peer routes while another route exists ([#112](https://github.com/chalkos-dev/chalkos-router/issues/112)) ([a8457a2](https://github.com/chalkos-dev/chalkos-router/commit/a8457a28a29dcec15427a2189440751efa8d2033))
* **policy-routing:** keep a connection on its first packet's path ([#107](https://github.com/chalkos-dev/chalkos-router/issues/107)) ([4af5462](https://github.com/chalkos-dev/chalkos-router/commit/4af5462db27840b5df52641dabaaef335ce48fdc))
* **policy-routing:** probe a next hop and send its new connections to the main table ([#114](https://github.com/chalkos-dev/chalkos-router/issues/114)) ([ad88ff5](https://github.com/chalkos-dev/chalkos-router/commit/ad88ff58ab4b16f99d466ba3089c3a451e7ec9c6))
* **policy-routing:** route the router's own traffic ([#111](https://github.com/chalkos-dev/chalkos-router/issues/111)) ([46c6fe1](https://github.com/chalkos-dev/chalkos-router/commit/46c6fe11fe0ab46c7bf23668126c1af1868063ce))
* run router images as containers for containerlab and Docker labs ([#110](https://github.com/chalkos-dev/chalkos-router/issues/110)) ([caf9759](https://github.com/chalkos-dev/chalkos-router/commit/caf975944c4204b65b317f27c1dc0d1f8bb06ac4))


### Dependencies

* update chalkos to v0.36.0 ([#116](https://github.com/chalkos-dev/chalkos-router/issues/116)) ([410d499](https://github.com/chalkos-dev/chalkos-router/commit/410d499a910213237474892acc1407c17b20d437))

## [0.16.0](https://github.com/chalkos-dev/chalkos-router/compare/v0.15.0...v0.16.0) (2026-12-12)


### Features

* **shaper:** shape an uplink with CAKE through networkd and an IFB device ([#105](https://github.com/chalkos-dev/chalkos-router/issues/105)) ([21a6596](https://github.com/chalkos-dev/chalkos-router/commit/21a659602d3d91c8e049a767c40ca1dc0c295439))


### Dependencies

* update chalkos to v0.35.0 ([#108](https://github.com/chalkos-dev/chalkos-router/issues/108)) ([ebaa4a6](https://github.com/chalkos-dev/chalkos-router/commit/ebaa4a60761450f12a0b8c93341fffe12f4c73a0))

## [0.15.0](https://github.com/chalkos-dev/chalkos-router/compare/v0.14.0...v0.15.0) (2026-12-12)


### Features

* **vrrp:** lower a virtual router's priority while a tracked link or route is down ([#100](https://github.com/chalkos-dev/chalkos-router/issues/100)) ([81e9133](https://github.com/chalkos-dev/chalkos-router/commit/81e9133cf3ac1ea8a6c64bc4c3eddcbfa7de4858))

## [0.14.0](https://github.com/chalkos-dev/chalkos-router/compare/v0.13.0...v0.14.0) (2026-12-12)


### Features

* report and release a VRRP hold that an abandoned run left ([#98](https://github.com/chalkos-dev/chalkos-router/issues/98)) ([53bf4d3](https://github.com/chalkos-dev/chalkos-router/commit/53bf4d3cbcc3af586ea44135825f3971c5ed27ab))

## [0.13.0](https://github.com/chalkos-dev/chalkos-router/compare/v0.12.1...v0.13.0) (2026-12-12)


### Features

* DHCP servers on the virtual router's master alone ([#92](https://github.com/chalkos-dev/chalkos-router/issues/92)) ([542fc03](https://github.com/chalkos-dev/chalkos-router/commit/542fc0340a460bd2953ad78e158bff84f46d5d68))
* synchronise the connection tracking with another router ([#94](https://github.com/chalkos-dev/chalkos-router/issues/94)) ([c6dcd39](https://github.com/chalkos-dev/chalkos-router/commit/c6dcd395b503ba06475fe1be940983b0fd8dbc06))
* VRRP ([#90](https://github.com/chalkos-dev/chalkos-router/issues/90)) ([d171d75](https://github.com/chalkos-dev/chalkos-router/commit/d171d755d72891011fed9706887b11c8215021c9))
* VRRP in the status, diagnostics and upgrades ([#91](https://github.com/chalkos-dev/chalkos-router/issues/91)) ([83d23f1](https://github.com/chalkos-dev/chalkos-router/commit/83d23f16b8ebe7463ae73a76065669a3d99aee81))


### Dependencies

* update chalkos to v0.34.0 ([#93](https://github.com/chalkos-dev/chalkos-router/issues/93)) ([ba9e781](https://github.com/chalkos-dev/chalkos-router/commit/ba9e781bb0c9e3afa416a8ccb5674869a2311ad6))

## [0.12.1](https://github.com/chalkos-dev/chalkos-router/compare/v0.12.0...v0.12.1) (2026-12-11)


### Dependencies

* update chalkos to v0.33.1 ([#88](https://github.com/chalkos-dev/chalkos-router/issues/88)) ([333f106](https://github.com/chalkos-dev/chalkos-router/commit/333f1068006346293e1b6d4ec09c159737c8947d))

## [0.12.0](https://github.com/chalkos-dev/chalkos-router/compare/v0.11.1...v0.12.0) (2026-12-11)


### Features

* OSPF ([#75](https://github.com/chalkos-dev/chalkos-router/issues/75)) ([e256920](https://github.com/chalkos-dev/chalkos-router/commit/e25692049f1d01f9bd65341ae56644623838d841)), closes [#45](https://github.com/chalkos-dev/chalkos-router/issues/45)
* OSPF in the status, diagnostics and upgrades ([#76](https://github.com/chalkos-dev/chalkos-router/issues/76)) ([cf92ae8](https://github.com/chalkos-dev/chalkos-router/commit/cf92ae80f7db7c4ed929b61a424f141b1a23eb37))


### Dependencies

* update chalkos to v0.32.1 ([#80](https://github.com/chalkos-dev/chalkos-router/issues/80)) ([6cdc0e5](https://github.com/chalkos-dev/chalkos-router/commit/6cdc0e59a7bed487e50c98fb689a201a6b881137))
* update chalkos to v0.33.0 ([#85](https://github.com/chalkos-dev/chalkos-router/issues/85)) ([9b23d83](https://github.com/chalkos-dev/chalkos-router/commit/9b23d838f3ef960266428d9c23fe4ed7a05d3615))

## [0.11.1](https://github.com/chalkos-dev/chalkos-router/compare/v0.11.0...v0.11.1) (2026-12-10)


### Bug Fixes

* **frr:** reload set src and a protocol's route-map ([#73](https://github.com/chalkos-dev/chalkos-router/issues/73)) ([8d75350](https://github.com/chalkos-dev/chalkos-router/commit/8d75350cd7eb8083387f1446631cfd6dc6537bb4))

## [0.11.0](https://github.com/chalkos-dev/chalkos-router/compare/v0.10.3...v0.11.0) (2026-12-10)


### Features

* **hooks:** show the LLDP neighbours in the status ([#68](https://github.com/chalkos-dev/chalkos-router/issues/68)) ([344bcf7](https://github.com/chalkos-dev/chalkos-router/commit/344bcf7c5568b5a287779ed207fafa10468985da)), closes [#48](https://github.com/chalkos-dev/chalkos-router/issues/48)


### Bug Fixes

* **frr:** reload no bgp ipv6-auto-ra ([#69](https://github.com/chalkos-dev/chalkos-router/issues/69)) ([4169d0b](https://github.com/chalkos-dev/chalkos-router/commit/4169d0bd9bef5681e8af1d954ee8bfe8705535c0))


### Dependencies

* update chalkos to v0.32.0 ([#71](https://github.com/chalkos-dev/chalkos-router/issues/71)) ([68e3459](https://github.com/chalkos-dev/chalkos-router/commit/68e34598bef18a4d9d7bfe11dc602efd505e99f3))

## [0.10.3](https://github.com/chalkos-dev/chalkos-router/compare/v0.10.2...v0.10.3) (2026-12-10)


### Dependencies

* update chalkos to v0.31.1 ([#66](https://github.com/chalkos-dev/chalkos-router/issues/66)) ([5569ff9](https://github.com/chalkos-dev/chalkos-router/commit/5569ff9601469876a0abcaf71bece408a9b0f2ca))

## [0.10.2](https://github.com/chalkos-dev/chalkos-router/compare/v0.10.1...v0.10.2) (2026-12-10)


### Dependencies

* update chalkos to v0.31.0 ([#63](https://github.com/chalkos-dev/chalkos-router/issues/63)) ([ce957f8](https://github.com/chalkos-dev/chalkos-router/commit/ce957f839cd94443a0a8c5b46b64fdf39d3c661f))

## [0.10.1](https://github.com/chalkos-dev/chalkos-router/compare/v0.10.0...v0.10.1) (2026-12-10)


### Dependencies

* update chalkos to v0.30.0 ([8a86cbf](https://github.com/chalkos-dev/chalkos-router/commit/8a86cbf83748299eba20eb3e2712d06d8a40365b))

## [0.10.0](https://github.com/chalkos-dev/chalkos-router/compare/v0.9.0...v0.10.0) (2026-12-09)


### ⚠ BREAKING CHANGES

* follow chalkos 0.27 ([#56](https://github.com/chalkos-dev/chalkos-router/issues/56))

### Features

* follow chalkos 0.27 ([#56](https://github.com/chalkos-dev/chalkos-router/issues/56)) ([74efa12](https://github.com/chalkos-dev/chalkos-router/commit/74efa12cb9adc93966f40067e50640e607a2209a))

## [0.9.0](https://github.com/chalkos-dev/chalkos-router/compare/v0.8.0...v0.9.0) (2026-12-09)


### ⚠ BREAKING CHANGES

* follow chalkos 0.26 ([#54](https://github.com/chalkos-dev/chalkos-router/issues/54))

### Features

* follow chalkos 0.26 ([#54](https://github.com/chalkos-dev/chalkos-router/issues/54)) ([bba6901](https://github.com/chalkos-dev/chalkos-router/commit/bba6901629b9f19c40cad65ba69c2e2a7c899b68))

## [0.8.0](https://github.com/chalkos-dev/chalkos-router/compare/v0.7.0...v0.8.0) (2026-12-07)


### ⚠ BREAKING CHANGES

* follow chalkos v0.21.0 MachinePool ([#52](https://github.com/chalkos-dev/chalkos-router/issues/52))

### Features

* follow chalkos v0.21.0 MachinePool ([#52](https://github.com/chalkos-dev/chalkos-router/issues/52)) ([a4c3106](https://github.com/chalkos-dev/chalkos-router/commit/a4c3106127ea4606114a1bb17fa0c7a91efacc5f))

## [0.7.0](https://github.com/chalkos-dev/chalkos-router/compare/v0.6.0...v0.7.0) (2026-12-07)


### Miscellaneous Chores

* release 0.7.0 ([#43](https://github.com/chalkos-dev/chalkos-router/issues/43)) ([c48c09b](https://github.com/chalkos-dev/chalkos-router/commit/c48c09b8ec22dfe5da44e2661852498423f20d81))

## [0.6.0](https://github.com/chalkos-dev/chalkos-router/compare/v0.5.0...v0.6.0) (2026-12-07)


### ⚠ BREAKING CHANGES

* rename chalknos to chalkos-router ([#35](https://github.com/chalkos-dev/chalkos-router/issues/35))

### Code Refactoring

* rename chalknos to chalkos-router ([#35](https://github.com/chalkos-dev/chalkos-router/issues/35)) ([b281c13](https://github.com/chalkos-dev/chalkos-router/commit/b281c136a15c6eb9b271748d9ad1875b81f74459))

## [0.5.0](https://github.com/chalkos-dev/chalknos/compare/v0.4.0...v0.5.0) (2026-12-07)


### Features

* DHCP relays ([#29](https://github.com/chalkos-dev/chalknos/issues/29)) ([16b3d83](https://github.com/chalkos-dev/chalknos/commit/16b3d833c5b0bb2650fd87dbb08bbf91fe23e23d))

## [0.4.0](https://github.com/chalkos-dev/chalknos/compare/v0.3.0...v0.4.0) (2026-12-07)


### Features

* DHCP and prefix delegation of the default VRF ([#23](https://github.com/chalkos-dev/chalknos/issues/23)) ([db07d96](https://github.com/chalkos-dev/chalknos/commit/db07d9611af00a17b1927bf11a79f08f3fac2474))
* DHCP servers per VRF ([#26](https://github.com/chalkos-dev/chalknos/issues/26)) ([2897c04](https://github.com/chalkos-dev/chalknos/commit/2897c04f9200fd60a44967b82a08d856a17d5c69))
* NAT64 ([#19](https://github.com/chalkos-dev/chalknos/issues/19)) ([ce39aa8](https://github.com/chalkos-dev/chalknos/commit/ce39aa8350f331a59de2587651276b9e89079f96))
* **router:** pause the rollout at a router whose sessions stay down ([#22](https://github.com/chalkos-dev/chalknos/issues/22)) ([e7e548e](https://github.com/chalkos-dev/chalknos/commit/e7e548eafd6101f0b26801e2bba6ccc2afd30d5a))
* the router-lab template and the home lab example ([#28](https://github.com/chalkos-dev/chalknos/issues/28)) ([be134fa](https://github.com/chalkos-dev/chalknos/commit/be134fa2fa5816512fb5ad413c9874461f887860))
* the time server ([#25](https://github.com/chalkos-dev/chalknos/issues/25)) ([2ddd743](https://github.com/chalkos-dev/chalknos/commit/2ddd74377d857658d6b30a664708770f62fbdeda))
* WireGuard ([#24](https://github.com/chalkos-dev/chalknos/issues/24)) ([75dfd66](https://github.com/chalkos-dev/chalknos/commit/75dfd6610db8b76d6a5cd44d401e2da16987f40b))

## [0.3.0](https://github.com/chalkos-dev/chalknos/compare/v0.2.0...v0.3.0) (2026-12-06)


### Features

* per-VRF services and the resolver ([#17](https://github.com/chalkos-dev/chalknos/issues/17)) ([a11bf6b](https://github.com/chalkos-dev/chalknos/commit/a11bf6b0a7ec8f0c91d6d4ca5911aa29a9ecd9af))
* VRFs and policy routing ([#16](https://github.com/chalkos-dev/chalknos/issues/16)) ([754108e](https://github.com/chalkos-dev/chalknos/commit/754108e75e780d4c30d09251e10383d29936854a))

## [0.2.0](https://github.com/chalkos-dev/chalknos/compare/v0.1.0...v0.2.0) (2026-12-06)


### Features

* hold BGP around reboots ([#15](https://github.com/chalkos-dev/chalknos/issues/15)) ([63255c6](https://github.com/chalkos-dev/chalknos/commit/63255c63f4e5c4828573ca24d3efe6dabec73ee7))
* router status, facts and routes ([#11](https://github.com/chalkos-dev/chalknos/issues/11)) ([3354af9](https://github.com/chalkos-dev/chalknos/commit/3354af9e6d1cbfb232ed6ae9181077bf858c99e7))

## 0.1.0 (2026-12-06)


### Features

* BGP ([#10](https://github.com/chalkos-dev/chalknos/issues/10)) ([a9f6250](https://github.com/chalkos-dev/chalknos/commit/a9f62505713b6dd392e2f9f62f220d40c8fafaaa))
* **frr:** FRR as a module of its own ([#6](https://github.com/chalkos-dev/chalknos/issues/6)) ([e1c1f84](https://github.com/chalkos-dev/chalknos/commit/e1c1f847846335a6682757c38c7836889a57ef11))
* the zone firewall ([#5](https://github.com/chalkos-dev/chalknos/issues/5)) ([06a432c](https://github.com/chalkos-dev/chalknos/commit/06a432c1bbd2200709d235b25bae5de3e347bd33))


### Bug Fixes

* **release:** the release bot's identity is chalkos-releaser ([#12](https://github.com/chalkos-dev/chalknos/issues/12)) ([9da94b4](https://github.com/chalkos-dev/chalknos/commit/9da94b4576e77a5f94057f55e5e977e0740f0692))
