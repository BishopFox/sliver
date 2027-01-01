## Static signature reduction roadmap (unpacked implants)

Status: proposed. This track reduces static antivirus signatures in generated Darwin, Linux, and Windows executables. It does not depend on UPX or another executable packer, and it does not attempt to address runtime behavior, memory scanning, network detection, SmartScreen reputation, Gatekeeper, or notarization except where they affect test interpretation.

### Scope, evidence, and repository ownership

- Scan the final generated PE, ELF, or Mach-O file, not only the intermediate Go core. Shellcode converters and other transforms remain separate pipeline steps and are not substitutes for reducing signatures in the generated executable.
- Keep canonical `.proto` schemas, numeric message IDs, field numbers, wire types, and server-side upstream bindings compatible unless a task explicitly changes the contract.
- Treat descriptor encoding, reflection-table encoding, symbol renaming, and function-layout randomization as in-executable transformations, not packing.
- Prefer pinned, reproducible changes over post-link byte patching. Record every random seed and toolchain identity needed to reproduce an artifact.
- Keep `go` repository modifications optional and confined to AV6. AV0–AV5 use existing Go compiler/linker behavior plus changes in `sliver`, `garble`, and `protoc-wasm`.
- A successful callback is not sufficient runtime validation. Exercise the commands and transports affected by each transformation.

| Phase | Repositories | Deliverable | Depends on | Status |
| --- | --- | --- | --- | --- |
| AV0 | `sliver` | Reproducible static-signature baseline and final-artifact test harness | — | In progress |
| AV1 | `garble`, `sliver` | Encoded garble reflection restoration table and reproducible seeds | AV0 | Complete |
| AV2 | `garble`, `sliver` | Standard-`pclntab` compatibility profile, function-layout randomization, and metadata cleanup | AV1 | Proposed |
| AV3 | `protoc-wasm`, `sliver` | Minimal and optionally renamed static protobuf API for plain builds and defense in depth | AV1 | Proposed |
| AV4 | `garble`, `sliver` | Reachability pruning and remaining garble/code-pattern signature reduction | AV1, AV2, AV3 | Proposed |
| AV5 | `sliver`, plus test changes in `garble` and `protoc-wasm` | Cross-platform static and runtime acceptance | AV4 | Proposed |
| AV6 | `go`, `garble`, `sliver` | Optional upstreamable Go compiler/runtime enhancements | AV5; only if earlier phases leave demonstrated gaps | Proposed, optional |

Make changes directly in the correct existing local repo, be sure to push to github and verify CI is green before incorperating changes in non-sliver repos. For Sliver keep everying in the existing branch and run tests locally:
~/git/sliver
~/git/garble
~/git/go
~/git/protoc-wasm

### Initial evidence (2026-12-30, local)

- The static implant dependency closure contains `staticproto`, `staticproto/wire`, `commonpb`, and `sliverpb`, without the upstream descriptor runtime. Raw descriptors, struct-tag schema names, `ProtoReflect`, `protoimpl`, and `protoreflect` are absent from the inspected garbled binaries. Do not reintroduce descriptors solely to encode them again.
- `CUTE_CHANCE` and `WONDERFUL_PUBLISHER` each contain all 192 Sliver/common message type names, all 241 generated Sliver getters, and all 525 exported Sliver message methods. `RegistryDeleteKeyReq` occurs once in Mach-O read-only data in each file.
- The names are plaintext entries in garble's linker-generated obfuscated-name/original-name reflection restoration table. Source-level `-literals` obfuscation does not cover this linker-injected data.
- Both garbled samples use nonstandard per-build `pclntab` magic. A plain Darwin comparison build used standard `0xfffffff1` magic and retained 104/186 Sliver message types, compared with 186/186 under garble.
- A source-level type rename with a compatibility alias removed `RegistryDeleteKeyReq`, and a getter rename removed `GetMAC`, in a successful garbled test build. Removing `MsgNumber` alone did not change garble's name counts.
- The current build uses `-trimpath`, random garble seeds, literal obfuscation, and tiny mode. Garble seeds are not yet retained in the workspace manifest, so retained-source garbled rebuilds are not byte-reproducible.

### AV0 — Baseline and static-analysis harness

**Repositories:** `sliver`

- [x] Add a reusable generation matrix for final, unpacked executables on representative Darwin, Linux, and Windows architectures. Include session and beacon builds, garbled and non-garbled compatibility builds, and relevant transport/feature combinations. Keep shared-library, archive, and shellcode coverage explicit rather than inferring it from executable results.
- [x] Record artifact SHA-256, size, Go/garble/protoc-wasm revisions, complete effective build flags, seeds, target, feature set, and whether the result was compile-only or live-tested.
- [x] Add raw-byte and format-aware checks for original generated message, enum, field, getter, and method names; `sliverpb`, `commonpb`, `dnspb`, `staticproto`, `protoc-wasm`, and source/build paths; descriptor markers; Go build information; and `pclntab` magic. Do not rely only on `strings`, fixed offsets, or original Mach-O symbol tables.
- [x] Import the report's Defender combinations as regression fixtures, while avoiding assertions that short generic names such as `Register`, `Ping`, `ProtoSize`, or `DescriptorSize` are unique to Sliver.
- [x] Add representative public YARA coverage for Sliver protobuf/runtime strings, multi-format Sliver rules, garble itself, and transport code patterns. Keep exact AV verdicts separate from open-source YARA matches.
- [ ] Capture a pre-change Defender oracle result for Windows candidates and equivalent static scanner results for ELF and Mach-O. The oracle harness is implemented; record the actual engine result on a Windows builder before AV1. Document Defender signature versions and treat a changed verdict as evidence only when the callback and command checks still pass.
- [x] Add wire-compatibility fixtures for every schema message, including `RegistryDeleteKeyReq`, nested requests/responses, unknown fields, maps, packed fields, optional presence, and deterministic output. Compare static output with canonical upstream bindings.
- [x] Add a reproducibility check proving that identical retained source, toolchain, configuration, and seeds produce identical bytes, and that different seeds change the intended metadata/layout without changing behavior.

**Exit:** CI or a documented local harness can generate the same final-artifact matrix, scan it, and report exact remaining signatures and runtime coverage. Baseline failures distinguish descriptor strings, Go reflection names, garble/runtime markers, and code patterns.

Implementation and operator evidence: [`docs/av0.md`](docs/av0.md). Local validation on 2026-12-30 passed all 36 final-artifact matrix cases, the fixed-seed reproducibility checks, and `./go-tests.sh --unit-only`; external Defender verdicts remain an explicit pre-AV1 evidence gap rather than being inferred from YARA.

### AV1 — Encode garble's reflection restoration table

**Repositories:** `garble` for the transformation and tests; `sliver` for build integration, seed persistence, and final-artifact tests.

- [x] **`garble`:** Add an opt-in reflection-table encoding mode covering the alternating obfuscated-name/original-name pairs emitted by `embedGarbleReflectNames`. Derive the encoding key from the build seed and include the mode in garble's action/cache identity.
- [x] **`garble`:** Decode the table at the beginning of `_originalNamesInit`, before constructing the replacer. Preserve typelink sorting, interface method matching, `reflect.Type.String`, `MethodByName`, `FieldByName`, and existing runtime initialization constraints.
- [x] **`garble`:** Reuse existing literal-decoder machinery where practical. If a new decoder is introduced, keep its static code signature generic and avoid a fixed key such as a global one-byte XOR constant. The key may be embedded; this is obfuscation, not cryptographic protection.
- [x] **`garble`:** Add focused script tests using types with distinctive names and reflection-based field/method lookups. Assert that original names are absent from the file but restored correctly at runtime, including after `-tiny` and with literal obfuscation enabled.
- [x] **`garble`:** Test empty tables, large tables, non-ASCII names, fixed-seed reproducibility, different seeds, and all supported Darwin/Linux/Windows architectures. Confirm that encoded arbitrary bytes remain valid Go string data until decoded.
- [x] **`sliver`:** Generate each workspace's garble seed once, pass it explicitly instead of `-seed=random`, and retain it in private build material. Apply this to both the Mage and compatibility build paths.
- [x] **`sliver`:** Record garble version, reflection-table mode, generated-source hashes, and relevant schema/toolchain provenance. Do not put secrets in generic build records or command arguments.
- [x] **`sliver`:** Repin the garble asset/toolchain and build garbled implants with table encoding enabled. Verify that the original Sliver/common message and accessor names disappear from the final artifact without reintroducing `sliverpb` descriptors.
- [x] **`sliver`:** Exercise reflection-sensitive behavior and affected commands, not just mTLS callback. Include registry operations, interface enumeration, port forwarding, reconfiguration, extension calls, and DNS when enabled.

Implementation and operator evidence: [`docs/av1.md`](docs/av1.md). Garble implementation: `moloch--/garble@529bf2fb0a9d5e7f3024a3644c21c5fca207782b`, released as `v1.27.5d` with all six CI jobs passing.

**Exit:** Final garbled artifacts contain no unapproved original schema-derived names, reflection behavior remains compatible, all focused garble tests pass, and Sliver's static/runtime matrix shows no wire or command regressions. If original names still occur elsewhere, classify their source before expanding the transformation.

### AV2 — Compatibility profiles, layout randomization, and metadata cleanup

**Repositories:** `garble` for standard-magic support; `sliver` for profiles, linker flags, provenance, and validation. Use the existing Go linker; no `go` repository change is required in this phase.

- [ ] **`garble`:** Add a pinned `-pclntab-magic=random|standard` option or equivalent profile. Standard mode must update the generated header and runtime verification consistently while leaving entry-offset obfuscation independent.
- [ ] **`garble`:** Tie the standard value to the supported Go toolchain version and reject unsupported layouts rather than silently writing an obsolete magic value.
- [ ] **`sliver`:** Expose a Windows compatibility profile using standard-magic garble. A/B test it against ordinary garble and `--skip-symbols`; do not assume unknown magic is the only `Gracing.I` trigger.
- [ ] **`sliver`:** If detections persist, test `-tiny`, shared literal decoders, and garble runtime signatures independently. Keep profiles explicit and reproducible rather than randomly toggling flags without recording them.
- [ ] **`sliver`:** Pass a separate, nonzero per-build seed through the existing linker `-randlayout=<seed>` option. Record the seed and test function layout differences, runtime behavior, cgo, shared libraries, archives, and shellcode converters.
- [ ] **`sliver`:** Treat `-randlayout` as a code-layout mitigation, not a string fix. Check whether target YARA rules match within one function; use source-level dispatch variation in AV4 only for demonstrated residual rules.
- [ ] **`sliver`:** Continue using `-trimpath`. For non-debug, non-garbled outputs, consistently apply `-buildvcs=false` and `-ldflags="-s -w -buildid="` where compatible with the output mode.
- [ ] **`sliver`:** Preserve required platform metadata, including macOS `LC_UUID` and the GNU build-ID note used by the Linux shellcode/Malasada path. Do not remove notes blindly when external linking or a converter requires them.
- [ ] **`sliver`:** Confirm that plain-build module information and `staticproto` import paths are either acceptable or addressed by AV3. Remember that `-s -w` does not remove `pclntab`, runtime type names, or Go build information.

**Exit:** The Windows compatibility profile has measured verdicts and working callbacks; standard magic is verified by format-aware parsing; different `-randlayout` seeds produce working, layout-distinct artifacts; and non-garbled metadata is consistent across supported output paths.

### AV3 — Minimal and optionally renamed static protobuf APIs

**Repositories:** `protoc-wasm` for generator/runtime options and tests; `sliver` for workspace staging, type-aware rewrites, dependency repinning, and integration.

- [ ] **`protoc-wasm`:** Add an implant-oriented minimal API mode that emits required codec hooks and only used getters, setters, and convenience methods. Keep canonical upstream generation unchanged.
- [ ] **`protoc-wasm`:** Add an optional deterministic or seeded implementation-name mapping for message, enum, nested, and oneof types. Generate compatibility aliases such as `type RegistryDeleteKeyReq = implementationName` where aliases do not reintroduce runtime strings.
- [ ] **`protoc-wasm`:** Support field/accessor renaming through a generator-provided map. Avoid global textual replacement and avoid compatibility getter wrappers when the goal is to remove the original getter name.
- [ ] **`sliver`:** Apply the map after template rendering with a type-aware staged-source pass. Include platform-specific files, cross-package `commonpb`/`dnspb` references, helper files, and all selected transport/feature combinations. Keep required `staticproto.Message` hook names stable unless the runtime changes in lockstep.
- [ ] **`sliver`:** For plain builds, neutralize both package clauses and import paths for `sliverpb` and, where useful, `staticproto`/`wire`. Add explicit import aliases so staged callers continue to compile. Use sufficiently long, neutral names when adjacency-gap signatures are in scope.
- [ ] **`protoc-wasm`/`sliver`:** Optionally emit a platform/feature-specific message closure. Prune corresponding `MsgNumber` and helper references when declarations are omitted; do not assume removing `MsgNumber` alone changes garble's reflection table.
- [ ] **`protoc-wasm`/`sliver`:** Preserve numeric protocol constants and unknown-field behavior. Do not add `StaticName` methods or raw descriptors unless required.
- [ ] **`sliver`:** Publish generator changes upstream in `protoc-wasm`, then repin `util/protogen`, root dependencies/vendor, `implant/sliver/go-mod`, and implant vendor together. Do not maintain generator changes only in Sliver's vendored copy.
- [ ] **`sliver`:** Clarify or retire test-only legacy `rewriteProtobufStructTags` and `xorPBRawBytes` paths so maintainers do not assume they affect descriptor-free implants.

**Exit:** Plain and garbled compatibility builds compile for every target/feature combination; original names selected for removal are absent; unused accessor metadata is reduced; upstream/static wire fixtures pass; and canonical server bindings remain unchanged.

### AV4 — Reachability pruning and residual garble/code-pattern reduction

**Repositories:** `garble` for reflection reachability and optional name modes; `sliver` for remaining first-party code-shape and integration work.

- [ ] **`garble`:** Extend reflection archive records with owning package/type information and filter restoration pairs using final linker reachability after dead-code analysis. Preserve types reachable through typelinks and reflection rather than only direct code references.
- [ ] **`garble`:** Verify that unreachable platform-specific messages no longer contribute restoration-table entries or method names, and measure table/binary size changes against the plain-build baseline.
- [ ] **`garble`:** If runtime restoration is insufficient, add an opt-in `reflect-names=original|obfuscated` mode or package-scoped equivalent. Rewrite constant method/field lookup names where required, and document changed reflection-visible names.
- [ ] **`garble`:** Test selective modes with JSON/gob, `MethodByName`, `FieldByName`, package-qualified type strings, generic interfaces, and cross-package reflection. Prefer AV1 table encoding when exact original-name semantics must remain.
- [ ] **`sliver`:** Monitor residual `garble:literal:v1`, `Proto*`, static-runtime error, and garble runtime markers. Combine them with Sliver-specific names in test rules to avoid low-specificity false positives.
- [ ] **`sliver`:** For demonstrated transport/handler code-pattern signatures, add seeded source-level variation in independent registration order, map literals versus incremental registration, and switch versus table dispatch. Preserve initialization dependencies and command behavior; do not randomize for its own sake.
- [ ] **`sliver`:** Re-run the complete static matrix after each profile change. A change that removes one rule but introduces a stable garble/runtime signature is not an unconditional improvement.

**Exit:** Unreachable message names are pruned without reflection regressions, remaining garble markers are documented, and targeted code-pattern rules either no longer match or have an explicit accepted residual.

### AV5 — Cross-platform acceptance and release evidence

**Repositories:** `sliver` for acceptance and release gates; `garble` and `protoc-wasm` for their focused regression suites.

- [ ] Run garble's focused deterministic tests with `go test -short` and its relevant testscript cases. Run all Sliver Go tests through `./go-tests.sh`; use the preferred Docker test target where available and the full generation path for build changes.
- [ ] Run `protoc-wasm` generator/runtime suites, upstream/static wire comparisons, API compatibility checks, and race/initialization tests appropriate to the changed reflection runtime.
- [ ] Scan final unpacked PE, ELF, and Mach-O artifacts using AV0 raw-byte, format-aware, Defender-fixture, and YARA checks. Record accepted residuals and avoid claiming that one clean engine or signature version proves universal evasion.
- [ ] Exercise live session and beacon callbacks plus affected commands on all three desktop OS families. Record transport and architecture coverage separately, and do not count successful compilation as live E2E.
- [ ] Rebuild retained workspaces with fixed seeds and prove byte reproducibility. Rebuild with different seeds and verify that encoded names/layout change while wire messages and runtime behavior remain compatible.
- [ ] Validate direct executables first, then relevant service, shared-library, archive, and shellcode outputs. Scan the actual saved/downloaded final bytes and verify their recorded SHA-256.
- [ ] Document operator-facing profile selection, debugging limitations, garble reverse/seed requirements, reflection-visible name changes, and fallback to non-garbled or AV3 minimal-source builds.
- [ ] Link implementing PRs and evidence in this roadmap. Mark a phase complete only when all required tasks are checked and no required target remains untested without an explicit gap.

**Exit:** The selected no-packer profiles reduce the targeted static signatures on Darwin, Linux, and Windows with reproducible artifacts, passing wire/runtime tests, and documented residuals. AV6 starts only for remaining demonstrated limitations.

### AV6 — Optional Go compiler/runtime enhancements

**Repositories:** `go` for optional compiler/linker/runtime changes; `garble` for integration; `sliver` for final profiles and acceptance. This is the only phase that requires a modified Go toolchain.

- [ ] **`go`:** If earlier garble table encoding is insufficient, prototype opt-in reflection-name payload encoding around `cmd/compile/internal/reflectdata.dnameData` and consistent decoding in `internal/abi.Name.Name`. Preserve flags, lengths, typelink ordering, interface matching, and initialization behavior.
- [ ] **`go`:** Measure decoding allocations and runtime overhead, especially during early package initialization and interface-heavy workloads. Cache only where semantics and memory use justify it.
- [ ] **`go`:** If code-pattern signatures remain after `-randlayout`, prototype seeded basic-block/SSA ordering or variable per-function alignment. Prove deterministic fixed-seed output and correct code generation on every required architecture.
- [ ] **`go`/`garble`:** Keep ordinary Go output unchanged unless the new options are enabled. Ensure garble's patched compiler/linker tools compose with the new reflection, layout, magic, and tiny-mode behavior.
- [ ] **`sliver`:** Make the modified Go toolchain an explicit opt-in asset/profile, with version identity and fallback to the standard pinned toolchain. Do not impose a Go fork on all operators unless the measured benefit justifies maintenance cost.
- [ ] **`go`/`sliver`:** Run Go toolchain tests relevant to reflection, linker, SSA, and executable formats, then repeat the complete AV5 matrix. Upstream generally useful options where practical to reduce fork maintenance.

**Exit:** Optional compiler/runtime changes provide measurable additional static-signature reduction over AV1–AV5, without reflection, initialization, code-generation, reproducibility, or cross-platform regressions. If the improvement is marginal, retain the standard Go toolchain and do not ship the fork.

## Release gates and evidence

| Area | Required evidence |
| --- | --- |
| Schema and planning | Invalid mode/protocol/target/output combinations, unknown executors, conflicting versions, cycles, and transform type mismatches are rejected before build. |
| Legacy commands | `generate`, `generate beacon`, and `profiles generate` preserve defaults and supported direct formats; deprecated flags retain their documented translation. |
| Artifact parity | Executable, service, shared-library, C archive, and supported shellcode paths compile; final downloaded bytes equal stored bytes and SHA-256 after every transform. |
| Runtime | Representative session and beacon outputs connect over supported transports; a non-Sliver core proves the shared wire contract. Record build-only versus live E2E coverage separately for each target. |
| Remote builders | Exact capability matching, memory/CPU/name ranking, decimal-MB rounding, fresh-status rules, pinning, assignment authorization, upload validation, and concurrent scheduling are exercised. |
| Profiles | Legacy database migration is idempotent; YAML round-trips; all profile consumers use final artifact compatibility; completed build snapshots remain stable. |
| Go tests and CI | Regenerate changed protobuf stubs with `make pb` and format Go with `gofmt`. Run Go unit tests only through `./go-tests.sh`, including its full generation path for build changes. Use the preferred Docker test target where available. Extend `go-tests.sh --generate-only` if heavy tests move outside `server/generate`, and extend `.github/workflows/unit-tests.yml` changed-path filters so new build packages trigger generation tests on Linux, macOS, and Windows. |

Do not count a successful compile as a live implant E2E result. The existing shellcode E2E workflow covers a smaller target set than the generator's advertised support; track additional target coverage explicitly rather than inferring it from the workflow name.

## Updating this roadmap

When work is scheduled, assign an owner and change `Proposed` to `In progress`. Mark a milestone `Complete` only after checking its finished tasks and linking the implementing PR and passing test or E2E evidence here. Keep unresolved behavior changes visible until decided. Add new compiler drivers, source-bundle upload, and alternative runtime protocols only as separately scoped follow-on milestones.
