# Changelog

## [2.2.0](https://github.com/goatherdai/bleat/compare/v2.1.1...v2.2.0) (2026-12-28)


### Features

* address CLI usage report findings ([d211ea8](https://github.com/goatherdai/bleat/commit/d211ea874a46728ff3da304ee6ab721c8e59d8b0))

## [2.1.1](https://github.com/goatherdai/bleat/compare/v2.1.0...v2.1.1) (2026-12-28)


### Bug Fixes

* nested mode on windows — separator-insensitive git path handling ([8186250](https://github.com/goatherdai/bleat/commit/8186250390bf9fd1bd98554971a4eaec821cf33e))


### Tests

* compare abort-lossless pulls by content, not worktree bytes ([87d6526](https://github.com/goatherdai/bleat/commit/87d652646d6ec37c2705dd589a7395233532ed2a))
* hermetic git identity for the git-aware suites ([a446352](https://github.com/goatherdai/bleat/commit/a446352ced83e2c69dca80b0e54616965377c52b))
* normalize EOL in the aborted-push byte comparison too ([8332c0e](https://github.com/goatherdai/bleat/commit/8332c0e0d7504fcb8d62de66e038982b37167e01))

## [2.1.0](https://github.com/goatherdai/bleat/compare/v2.0.0...v2.1.0) (2026-12-28)


### Features

* two-way GitHub sync — pull, merge, adopt (M7, epic bleat-lo6d) ([555d5ee](https://github.com/goatherdai/bleat/commit/555d5ee5671a331d15132abd4a13930018b6df6b))


### Bug Fixes

* **ci:** nm symbol check needs an unstripped build ([26829f6](https://github.com/goatherdai/bleat/commit/26829f67017118acd4cde0487df5d45973669151))
* **ci:** nm|grep -q pipefail SIGPIPE false failure ([39e0746](https://github.com/goatherdai/bleat/commit/39e074652eee5ac7393bf19a8a4cd2d5938ef802))

## [2.0.0](https://github.com/goatherdai/bleat/compare/v1.4.0...v2.0.0) (2026-12-28)


### ⚠ BREAKING CHANGES

* the canonical-store mode is removed (--canonical flag, repo_id, the ~/.bleat/config.json registry, location/needs_sync envelope fields); the issues remote URL is the identity. the legacy in-repo .issues/ mode is removed - doctor fails tracked stores and sync refuses them with the migration pointer; migrate per docs/ISSUES-REPO.md. yaah must migrate before upgrading.

### Features

* nested issues repository layout (epic bleat-me5n) ([53a490b](https://github.com/goatherdai/bleat/commit/53a490b97af95db6a3cee4eb98c3e7583d9673e2))
* structured GitHub linkage schema (M7-ready) before yaah re-push ([#25](https://github.com/goatherdai/bleat/issues/25)) ([14cf5e6](https://github.com/goatherdai/bleat/commit/14cf5e6ae481d4194d1f5309e4da278b1d280e00))


### Bug Fixes

* bleat sync targets the canonical write store (bleat-wa4q) ([#27](https://github.com/goatherdai/bleat/issues/27)) ([528ca73](https://github.com/goatherdai/bleat/commit/528ca7321ea3276045f5c7f131670bc91d8445b3))
* **github:** make the mirror canonical-aware (bleat-2djh) ([#28](https://github.com/goatherdai/bleat/issues/28)) ([8ff0838](https://github.com/goatherdai/bleat/commit/8ff0838e80386149bef3c066aadae2fb768c0eea))


### Documentation

* nested issues repo design (ISSUES-REPO.md, epic bleat-me5n) ([fceb767](https://github.com/goatherdai/bleat/commit/fceb7673ffb3405af085b93328254a1eeb864fa5))
* README describes the nested issues-repo layout ([c881a0e](https://github.com/goatherdai/bleat/commit/c881a0ee96c5a6858c90dd2c20d9b97f13e9d06f))

## [1.4.0](https://github.com/goatherdai/bleat/compare/v1.3.1...v1.4.0) (2026-12-07)


### Features

* canonical store — design record + P0 (repo_id + registry) ([#23](https://github.com/goatherdai/bleat/issues/23)) ([6d4e335](https://github.com/goatherdai/bleat/commit/6d4e3352d418d24d824c3237ff096a7643ffebc2))

## [1.3.1](https://github.com/goatherdai/bleat/compare/v1.3.0...v1.3.1) (2026-12-07)


### Bug Fixes

* **test:** add .exe suffix for the e2e binary on Windows ([b6acd5b](https://github.com/goatherdai/bleat/commit/b6acd5b188f3178eca2c01444d8e03f90ce829ec))


### Tests

* e2e coverage for the built bleat binary ([8c32abe](https://github.com/goatherdai/bleat/commit/8c32abe50edce0708ceedab6e590367966c1c573))
* e2e coverage for the built bleat binary (bleat-z7wl) ([e176c24](https://github.com/goatherdai/bleat/commit/e176c24e7a4c2783a492abb3bbe4f2861fa762e8))

## [1.3.0](https://github.com/goatherdai/bleat/compare/v1.2.0...v1.3.0) (2026-12-07)


### Features

* commit-on-write and explicit bleat sync (bleat-npuk) ([d8a64f5](https://github.com/goatherdai/bleat/commit/d8a64f595b39aa08741698d53aaeeafa74ad0086))
* concurrent facade, commit-on-write and explicit bleat sync ([ddc3862](https://github.com/goatherdai/bleat/commit/ddc3862a3f7bb3877bd2fecff53007378e7455a9))
* make the facade Store safe for concurrent use (bleat-cq5k) ([1071254](https://github.com/goatherdai/bleat/commit/1071254872b7be6e0c0611afe57cc4858033f34f))

## [1.2.0](https://github.com/goatherdai/bleat/compare/v1.1.1...v1.2.0) (2026-12-07)


### Features

* git seam — backend-neutral git port + ExecGit adapter ([2449431](https://github.com/goatherdai/bleat/commit/2449431dd8b0acca45ec46c22acf9d04907e1d12))


### Bug Fixes

* **ci:** force LF in git-seam integration test repos on Windows ([fd16e5e](https://github.com/goatherdai/bleat/commit/fd16e5e25cd98d4acabeabf6abc64a8848e52a0e))

## [1.1.1](https://github.com/goatherdai/bleat/compare/v1.1.0...v1.1.1) (2026-12-06)


### Bug Fixes

* version build-metadata fallback + CLI↔facade verb-policy dedup (bleat-9gcw, bleat-772t) ([6f815e2](https://github.com/goatherdai/bleat/commit/6f815e278beb36ce278811f9a5209477e7a8a174))

## [1.1.0](https://github.com/goatherdai/bleat/compare/v1.0.0...v1.1.0) (2026-12-06)


### Features

* public facade + native MCP server (bleat mcp, SDK v1.3.0) ([#13](https://github.com/goatherdai/bleat/issues/13)) ([91f7eb8](https://github.com/goatherdai/bleat/commit/91f7eb81e13f16f8c457457693b0faa725083753))

## [1.0.0](https://github.com/goatherdai/bleat/compare/v0.1.0...v1.0.0) (2026-12-06)


### ⚠ BREAKING CHANGES

* rename billy → bleat; bleat tracks itself (dogfood cutover)
* billy-native API — remove bd-shaped surface (distinct product)

### Features

* billy spike — file-per-issue store, bd-compatible verbs, golden compat tests ([addb705](https://github.com/goatherdai/bleat/commit/addb7059dc9127b85b3dce43015505216e85640d))
* billy-native API — remove bd-shaped surface (distinct product) ([1a17a37](https://github.com/goatherdai/bleat/commit/1a17a3789d255359d23880428464748e3509bcc2))
* M1 verb surface — search/memories/prime/doctor, lossless import, reviewer fixes ([ff6d0a3](https://github.com/goatherdai/bleat/commit/ff6d0a3f7894869e1bfc8c861bdb6e423bd8a783))
* M3 migration dry-run + lossless round-trip proof; tighten schema parity ([0fa32f2](https://github.com/goatherdai/bleat/commit/0fa32f25785a293224c94c95abb9f6f094ebe969))
* M4 github push — one-way GitHub mirror with dry-run parity ([a01029c](https://github.com/goatherdai/bleat/commit/a01029cdb7d97bb5b0413bccbd86395d7f46c1ab))
* rename billy → bleat; bleat tracks itself (dogfood cutover) ([0c2bb30](https://github.com/goatherdai/bleat/commit/0c2bb30cd54f52cabcdf1a38e9e85e2557ebb9a3))
* usage docs, installers, release-please auto-tag, CI (bleat-v4ng) ([fbb680d](https://github.com/goatherdai/bleat/commit/fbb680daa3c4621a7b40c8a7cb50b31a8047daa1))


### Bug Fixes

* **ci:** force LF checkout so Windows gofmt passes ([d2219ee](https://github.com/goatherdai/bleat/commit/d2219ee0a2b0d5510b45946c40fdb328f2fad1b0))
* github push polish — panel findings round (bleat-cqnb) ([7a09883](https://github.com/goatherdai/bleat/commit/7a098833306d93ff2b86a1bd4ea29e0a547ac0d0))
