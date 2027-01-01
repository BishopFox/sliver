#!/bin/bash

# Sliver Implant Framework
# Copyright (C) 2019  Bishop Fox

# This program is free software: you can redistribute it and/or modify
# it under the terms of the GNU General Public License as published by
# the Free Software Foundation, either version 3 of the License, or
# (at your option) any later version.

# This program is distributed in the hope that it will be useful,
# but WITHOUT ANY WARRANTY; without even the implied warranty of
# MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
# GNU General Public License for more details.

# You should have received a copy of the GNU General Public License
# along with this program.  If not, see <https://www.gnu.org/licenses/>.

set -u
set -o pipefail

HOST_GO="$(command -v go 2>/dev/null || true)"
if [ -z "$HOST_GO" ] || [ ! -x "$HOST_GO" ]; then
	echo "Host Go toolchain not found" >&2
	exit 1
fi

SKIP_GENERATE=0
UNIT_ONLY=0
GENERATE_ONLY=0
GENERATE_RUN=""
OFFLINE_BUILD_PIPELINE=0
PROFILE_YAML_ONLY=0
C2_ONLY=0
PACKAGE_PATTERNS=()

usage() {
	cat <<'EOF'
Usage: ./go-tests.sh [--skip-generate | --unit-only | --c2-only | --generate-only | --offline-build-pipeline | --profile-yaml] [--run REGEX] [--package PATTERN ...]

  --skip-generate  Skip implant compilation tests.
  --unit-only      Skip implant compilation and C2 end-to-end tests.
  --c2-only        Run C2 unit and transport end-to-end tests only.
  --generate-only  Run tagged server/generate tests and live core RPC build tests.
  --offline-build-pipeline  Run focused catalog, planner, adapter, RPC, and console unit tests without generated compiler assets.
  --profile-yaml   Run only the embedded build profile YAML tests.
  --run REGEX      Select tagged generation tests by Go test name regex; requires --generate-only.
  --package PATTERN  Select discovered test packages, using ./path or ./path/...; repeatable and requires --unit-only.
  --help          Show this help.
EOF
}

valid_package_pattern() {
	local pattern="$1"
	local package_path
	local component
	local components=()
	if [[ "$pattern" != ./* ]]; then
		return 1
	fi
	if [ "$pattern" = "./..." ]; then
		return 0
	fi
	package_path="${pattern#./}"
	if [[ "$package_path" == */... ]]; then
		package_path="${package_path%/...}"
	fi
	if [[ -z "$package_path" || "$package_path" == */ || "$package_path" == *//* || ! "$package_path" =~ ^[a-zA-Z0-9_./-]+$ ]]; then
		return 1
	fi
	IFS=/ read -r -a components <<< "$package_path"
	for component in "${components[@]}"; do
		case "$component" in
		"" | . | .. | ...)
			return 1
			;;
		esac
	done
	return 0
}

while [ "$#" -gt 0 ]; do
	case "$1" in
	--skip-generate)
		SKIP_GENERATE=1
		;;
	--unit-only)
		UNIT_ONLY=1
		SKIP_GENERATE=1
		;;
	--c2-only)
		C2_ONLY=1
		SKIP_GENERATE=1
		;;
	--generate-only)
		GENERATE_ONLY=1
		;;
	--offline-build-pipeline)
		OFFLINE_BUILD_PIPELINE=1
		UNIT_ONLY=1
		SKIP_GENERATE=1
		;;
	--profile-yaml)
		PROFILE_YAML_ONLY=1
		SKIP_GENERATE=1
		;;
	--run)
		if [ "$#" -lt 2 ] || [ -z "$2" ] || [[ "$2" == --* ]]; then
			echo "--run requires a non-empty regex" >&2
			exit 2
		fi
		GENERATE_RUN="$2"
		shift
		;;
	--run=*)
		GENERATE_RUN="${1#--run=}"
		if [ -z "$GENERATE_RUN" ]; then
			echo "--run requires a non-empty regex" >&2
			exit 2
		fi
		;;
	--package)
		if [ "$#" -lt 2 ] || [ -z "$2" ] || [[ "$2" == --* ]]; then
			echo "--package requires a non-empty package selector" >&2
			exit 2
		fi
		PACKAGE_PATTERNS+=("$2")
		shift
		;;
	--package=*)
		PACKAGE_PATTERNS+=("${1#--package=}")
		;;
	--help | -h)
		usage
		exit 0
		;;
	*)
		echo "Unknown argument: $1" >&2
		usage >&2
		exit 2
		;;
	esac
	shift
done

if [ "$GENERATE_ONLY" -eq 1 ] && [ "$SKIP_GENERATE" -eq 1 ]; then
	echo "--generate-only cannot be combined with --skip-generate, --unit-only, --c2-only, --offline-build-pipeline, or --profile-yaml" >&2
	exit 2
fi
if [ "$OFFLINE_BUILD_PIPELINE" -eq 1 ] && [ -n "$GENERATE_RUN" ]; then
	echo "--run is only supported with --generate-only" >&2
	exit 2
fi
if [ -n "$GENERATE_RUN" ] && [ "$GENERATE_ONLY" -eq 0 ]; then
	echo "--run requires --generate-only" >&2
	exit 2
fi
if [ "${#PACKAGE_PATTERNS[@]}" -gt 0 ]; then
	if [ "$UNIT_ONLY" -ne 1 ] || [ "$C2_ONLY" -eq 1 ] || [ "$GENERATE_ONLY" -eq 1 ] || [ "$OFFLINE_BUILD_PIPELINE" -eq 1 ] || [ "$PROFILE_YAML_ONLY" -eq 1 ]; then
		echo "--package is only supported with --unit-only" >&2
		exit 2
	fi
	for package_pattern in "${PACKAGE_PATTERNS[@]}"; do
		if ! valid_package_pattern "$package_pattern"; then
			echo "Invalid --package selector: $package_pattern (use ./path or ./path/...)" >&2
			exit 2
		fi
	done
fi

echo "----------------------------------------------------------------"
echo "WARNING: Running unit tests on slow systems can take a LONG time"
echo "         Recommended to only run on 16+ CPU cores and 32Gb+ RAM"
echo "----------------------------------------------------------------"
TAGS=osusergo,netgo,go_sqlite

# The server package embeds this generated archive, including during offline
# unit tests. Prepare it before the isolated test home hides the Cargo cache.
env -u GOOS -u GOARCH "$HOST_GO" run -mod=vendor ./util/cmd/vendor-archive || exit 1

TEST_TMP_ROOT="$(mktemp -d)"
if [ ! -d "$TEST_TMP_ROOT" ]; then
	echo "Failed to create temporary test root directory" >&2
	exit 1
fi

cleanup() {
	local status=$?
	trap - EXIT INT TERM

	# Some long-running tests (notably in server/generate) may still have child
	# build processes touching files under the temp root when cleanup starts.
	if command -v pkill >/dev/null 2>&1; then
		pkill -TERM -P $$ 2>/dev/null || true
		pkill -TERM -f "$TEST_TMP_ROOT" 2>/dev/null || true
		sleep 1
		pkill -KILL -P $$ 2>/dev/null || true
		pkill -KILL -f "$TEST_TMP_ROOT" 2>/dev/null || true
	fi
	wait 2>/dev/null || true

	for _ in 1 2 3 4 5; do
		rm -rf "$TEST_TMP_ROOT" 2>/dev/null || true
		if [ ! -e "$TEST_TMP_ROOT" ]; then
			break
		fi
		sleep 1
	done

	if [ -e "$TEST_TMP_ROOT" ]; then
		echo "WARNING: Failed to fully clean temp dir: $TEST_TMP_ROOT" >&2
	fi

	exit "$status"
}
trap cleanup EXIT INT TERM

export SLIVER_ROOT_DIR="$TEST_TMP_ROOT/sliver"
export SLIVER_CLIENT_DIR="$TEST_TMP_ROOT/sliver-client"
export SLIVER_CLIENT_ROOT_DIR="$SLIVER_CLIENT_DIR" # legacy compatibility
# rustup normally locates the installed toolchains relative to HOME. Keep
# those visible while isolating Cargo's cache and the rest of the test home.
if [ -z "${RUSTUP_HOME:-}" ] && [ -n "${HOME:-}" ] && [ -d "$HOME/.rustup/toolchains" ]; then
	export RUSTUP_HOME="$HOME/.rustup"
fi
export HOME="$TEST_TMP_ROOT/home"
export XDG_CONFIG_HOME="$TEST_TMP_ROOT/xdg-config"
export XDG_CACHE_HOME="$TEST_TMP_ROOT/xdg-cache"
export XDG_DATA_HOME="$TEST_TMP_ROOT/xdg-data"
export TMPDIR="$TEST_TMP_ROOT/tmp"
export TMP="$TMPDIR"
export TEMP="$TMPDIR"
export GOCACHE="$TEST_TMP_ROOT/go-cache"
export GOTMPDIR="$TEST_TMP_ROOT/go-tmp"
export GOFLAGS="${GOFLAGS:-} -mod=vendor"

mkdir -p \
	"$SLIVER_ROOT_DIR" \
	"$SLIVER_CLIENT_DIR" \
	"$HOME" \
	"$XDG_CONFIG_HOME" \
	"$XDG_CACHE_HOME" \
	"$XDG_DATA_HOME" \
	"$TMPDIR" \
	"$GOCACHE" \
	"$GOTMPDIR"
export PATH="$SLIVER_ROOT_DIR/go/bin:$PATH"

echo "Using isolated temp directories:"
echo "  SLIVER_ROOT_DIR=$SLIVER_ROOT_DIR"
echo "  SLIVER_CLIENT_DIR=$SLIVER_CLIENT_DIR"

print_failure_logs() {
	cat "$SLIVER_ROOT_DIR/logs/sliver.log" 2>/dev/null || true
}

run_test_cmd() {
	local name="$1"
	shift

	echo
	echo "==> $name"
	if "$@"; then
		return 0
	fi

	print_failure_logs
	return 1
}

should_skip_package() {
	local pkg="$1"
	local tags="${2:-}"
	local go_list_error
	local test_file_counts
	if [ -n "$tags" ]; then
		go_list_error="$("$HOST_GO" list -e -f '{{if .Error}}{{.Error}}{{end}}' "-tags=$tags" "$pkg" 2>/dev/null || true)"
		test_file_counts="$("$HOST_GO" list -e -f '{{len .TestGoFiles}} {{len .XTestGoFiles}}' "-tags=$tags" "$pkg" 2>/dev/null || true)"
	else
		go_list_error="$("$HOST_GO" list -e -f '{{if .Error}}{{.Error}}{{end}}' "$pkg" 2>/dev/null || true)"
		test_file_counts="$("$HOST_GO" list -e -f '{{len .TestGoFiles}} {{len .XTestGoFiles}}' "$pkg" 2>/dev/null || true)"
	fi
	if [[ "$go_list_error" == *"build constraints exclude all Go files"* ]]; then
		echo
		echo "==> Skipping $pkg (unsupported on current platform)"
		return 0
	fi

	# File discovery intentionally sees tests for every OS. Avoid forcing a
	# package build when all of its tests are excluded by the current target's
	# build constraints; those tests remain discoverable on their target OS.
	if [ "$test_file_counts" = "0 0" ]; then
		echo
		echo "==> Skipping $pkg (no tests for current platform)"
		return 0
	fi
	return 1
}

collect_test_dirs() {
	if command -v rg >/dev/null 2>&1; then
		rg --files -g '*_test.go'
	else
		find client docs implant protobuf server test util -type f -name '*_test.go' -print
	fi
}

package_matches_pattern() {
	local pkg="$1"
	local pattern="$2"
	local prefix
	if [[ "$pattern" == */... ]]; then
		prefix="${pattern%/...}"
		[[ "$pkg" == "$prefix" || "$pkg" == "$prefix/"* ]]
	else
		[ "$pkg" = "$pattern" ]
	fi
}

package_is_selected() {
	local pkg="$1"
	local pattern
	if [ "${#PACKAGE_PATTERNS[@]}" -eq 0 ]; then
		return 0
	fi
	for pattern in "${PACKAGE_PATTERNS[@]}"; do
		if package_matches_pattern "$pkg" "$pattern"; then
			return 0
		fi
	done
	return 1
}

unpack_server_assets() {
	if [ -x "./sliver-server" ]; then
		if ./sliver-server unpack --force; then
			return 0
		fi
		echo "sliver-server unpack failed, falling back to go run ./server unpack --force"
	fi
	"$HOST_GO" run -tags=server,go_sqlite ./server unpack --force
}

run_generate_tests() {
	# Reclaim the host build cache before generation so long CI runs do not
	# exhaust the runner's disk while retaining the implant compiler cache.
	run_test_cmd "clean Go build cache" "$HOST_GO" clean -cache || return 1
	export GOPROXY=off
	# Generate tests are memory intensive (garble/c-shared cross-builds). Keep
	# parallelism conservative by default to avoid OOM kills on smaller systems.
	local generate_gomaxprocs="${SLIVER_GENERATE_GOMAXPROCS:-2}"
	local generate_go_p="${SLIVER_GENERATE_GO_P:-1}"
	local generate_test_parallel="${SLIVER_GENERATE_TEST_PARALLEL:-1}"
	local generate_test_cmd=(
		"$HOST_GO" test -timeout 6h -p "$generate_go_p" -parallel "$generate_test_parallel" -tags="server,$TAGS,sliver_generate"
	)
	if [ -n "$GENERATE_RUN" ]; then
		# Keep test selection out of GOFLAGS, which implant compiler children inherit.
		generate_test_cmd+=(-run "$GENERATE_RUN" -count=1 -v)
	fi
	run_test_cmd "./server/generate" \
		env GOMAXPROCS="$generate_gomaxprocs" "${generate_test_cmd[@]}" ./server/generate || return 1
	if [ "$GENERATE_ONLY" -eq 0 ]; then
		# The ordinary package pass already ran the untagged catalog test.
		generate_test_cmd+=(-skip '^TestZergCatalogBuildMatrix$')
	fi
	run_test_cmd "./server/generate/zergbuild" \
		env GOMAXPROCS="$generate_gomaxprocs" "${generate_test_cmd[@]}" ./server/generate/zergbuild || return 1

	# Keep real RPC builds in the generation gate without running the whole
	# RPC package again. Respect --run when selecting focused cases.
	local rpc_generate_tests=(TestExecuteBuildSliverNativeExecutable TestGenerateRetainedWorkspace TestGenerateRetainedWindowsSharedLibrary TestGenerateLegacySliverObfuscatedDarwinRetainsWorkspace TestGenerateSelectedRustCoreRetainsWorkspace TestOnDemandShellcodeBuildRecord TestM4GenerateShellcodeFinalParity TestM4GenerateStageFinalParity TestGenerateSpoofMetadataAppliesPETimestampOverBufnet TestM6AuthoredProfileBuildFreezesSnapshot TestM6MigratedProfileBuildPreservesLegacyConfig TestM7MinimalCoreAdvertisedTargets TestM7MinimalCoreLiveMTLSPing TestM7MinimalCoreLiveMTLSBeaconPing TestM7RemoteMinimalCoreLiveWorker TestM7RemoteMinimalCoreSeparateProcessWorker)
	local rpc_test_cmd=(
		"$HOST_GO" test -vet=off -timeout 30m
		-p "$generate_go_p" -parallel "$generate_test_parallel"
		-tags="server,$TAGS,sliver_generate" -count=1
	)
	local rpc_generate_test
	if [ -n "$GENERATE_RUN" ]; then
		rpc_test_cmd+=(-v)
	fi
	for rpc_generate_test in "${rpc_generate_tests[@]}"; do
		if [ -z "$GENERATE_RUN" ] || [[ "$rpc_generate_test" =~ $GENERATE_RUN ]]; then
			run_test_cmd "./server/rpc ($rpc_generate_test)" \
				env GOMAXPROCS="$generate_gomaxprocs" "${rpc_test_cmd[@]}" \
				-run "^${rpc_generate_test}$" ./server/rpc || return 1
		fi
	done
}

run_c2_tests() {
	run_test_cmd "./server/c2" "$HOST_GO" test -tags="server,$TAGS" ./server/c2 || return 1
	if [ "$UNIT_ONLY" -eq 1 ]; then
		echo "Skipping ./server/c2 e2e tests (--unit-only)"
		return 0
	fi
	run_test_cmd "./server/c2 (e2e yamux)" "$HOST_GO" test -tags="server,$TAGS,sliver_e2e" ./server/c2 -run 'Test(MTLS|WG)Yamux_' -count=1 || return 1
	run_test_cmd "./server/c2 (e2e dns)" "$HOST_GO" test -tags="server,$TAGS,sliver_e2e" ./server/c2 -run 'TestDNS_' -count=1 || return 1
}

if [ "$PROFILE_YAML_ONLY" -eq 1 ]; then
	run_test_cmd "./server/build/profile (embedded YAML)" \
		"$HOST_GO" test -tags="server,$TAGS,sliver_lint" ./server/build/profile -run '^TestDefaultZergProfileFollowsCatalogAndTarget$' -count=1 || exit 1
	exit 0
fi

if [ "$OFFLINE_BUILD_PIPELINE" -eq 1 ]; then
	echo "Running focused build-pipeline unit tests with sliver_lint assets; compiler assets are not unpacked"
	run_test_cmd "./server/build/catalog" "$HOST_GO" test -tags="server,$TAGS,sliver_lint" ./server/build/catalog || exit 1
	run_test_cmd "./server/build/plan" "$HOST_GO" test -tags="server,$TAGS,sliver_lint" ./server/build/plan || exit 1
	run_test_cmd "./server/build/profile" "$HOST_GO" test -tags="server,$TAGS,sliver_lint" ./server/build/profile || exit 1
	run_test_cmd "./server/build/scheduler" "$HOST_GO" test -tags="server,$TAGS,sliver_lint" ./server/build/scheduler || exit 1
	run_test_cmd "./server/core (builder registration)" "$HOST_GO" test -tags="server,$TAGS,sliver_lint" ./server/core -run 'TestRemoveBuilderIfCurrentPreservesReplacement' -count=1 || exit 1
	run_test_cmd "./server/db (profile retention)" "$HOST_GO" test -tags="server,$TAGS,sliver_lint" ./server/db -run 'TestDeleteProfilePreservesCompletedBuildReferences' -count=1 || exit 1
	run_test_cmd "./server/build/builder" "$HOST_GO" test -tags="server,$TAGS,sliver_lint" ./server/build/builder || exit 1
	run_test_cmd "./server/build/core" "$HOST_GO" test -tags="server,$TAGS,sliver_lint" ./server/build/core || exit 1
	run_test_cmd "./server/build/core/minimal" "$HOST_GO" test -tags="server,$TAGS,sliver_lint" ./server/build/core/minimal || exit 1
	run_test_cmd "./server/build/core/workspace" "$HOST_GO" test -tags="server,$TAGS,sliver_lint" ./server/build/core/workspace || exit 1
	run_test_cmd "./server/build/core/magebuild" "$HOST_GO" test -tags="server,$TAGS,sliver_lint" ./server/build/core/magebuild || exit 1
	run_test_cmd "./server/build/core/artifactaccept" "$HOST_GO" test -tags="server,$TAGS,sliver_lint" ./server/build/core/artifactaccept || exit 1
	run_test_cmd "./server/build/transform" "$HOST_GO" test -tags="server,$TAGS,sliver_lint" ./server/build/transform || exit 1
	run_test_cmd "./server/build/compiler" "$HOST_GO" test -tags="server,$TAGS,sliver_lint" ./server/build/compiler || exit 1
	run_test_cmd "./server/gogo" "$HOST_GO" test -tags="server,$TAGS,sliver_lint" ./server/gogo || exit 1
	run_test_cmd "./server/gogo/goname (import relocation)" "$HOST_GO" test -tags="server,$TAGS,sliver_lint" ./server/gogo/goname || exit 1
	run_test_cmd "./server/assets (source and archive safety)" "$HOST_GO" test -tags="server,$TAGS,sliver_lint" ./server/assets -run 'Test(SetupGoPathCopiesTransportTiming|ServerArchive|Archive)' -count=1 || exit 1
	run_test_cmd "./server/generate (core adapter, save, and retained script)" "$HOST_GO" test -tags="server,$TAGS,sliver_lint" ./server/generate -run 'Test(SliverCoreAdapter|ImplantBuildSave|WriteRetainedBuildScript)' -count=1 || exit 1
	run_test_cmd "./server/generate/zergbuild (catalog matrix)" "$HOST_GO" test -tags="server,$TAGS,sliver_lint" ./server/generate/zergbuild -run '^TestZergCatalogBuildMatrix$' -count=1 || exit 1
	run_test_cmd "./server/transport (build permissions and audit)" "$HOST_GO" test -tags="server,$TAGS,sliver_lint" ./server/transport -run 'TestBuild' -count=1 || exit 1
	run_test_cmd "./server/rpc (build pipeline)" "$HOST_GO" test -vet=off -tags="server,$TAGS,sliver_lint" ./server/rpc -run 'Test(BuildCatalogRPC|BuildProfile|M6|M7|ServerProfileConsumer|SliverAdapterConfigFromPlan|BuildRecordRPC|LegacyBuildRequest|LegacyStage|LegacyMetadata|BuildInputs|ResolvedPipeline|RecordCoreBuild|CoreAdapterForPlan|RegisteredCoreAdapter|BuilderRegister|PlanBuild|StepBuilder|AssignedStep|TwoBuilder|RemoteInputsRequireDigestBoundMetadataConfig|RemotePreparedSliver|ImplantBuildsReportsRecordedCore|ImplantBuildsWithoutRecordStore|OnDemandShellcodeConfigAndName|GetSystemRejectsInvalidNamedBuild)' -count=1 || exit 1
	run_test_cmd "./test/e2e/coverage (RPC disposition)" "$HOST_GO" test -tags="server,$TAGS,sliver_lint" ./test/e2e/coverage -run 'TestRPCDispositionRegistryMatchesGeneratedSliverRPC' -count=1 || exit 1
	run_test_cmd "./client/command/buildcatalog" "$HOST_GO" test -tags="client,$TAGS,sliver_lint" ./client/command/buildcatalog || exit 1
	run_test_cmd "./client/command/builders" "$HOST_GO" test -tags="client,$TAGS,sliver_lint" ./client/command/builders || exit 1
	run_test_cmd "./client/command/generate (build plan and profiles)" "$HOST_GO" test -tags="client,$TAGS,sliver_lint" ./client/command/generate -run 'Test(SelectOutputFormat|PlanRequestFromFlags|ProfileInputs|ProfileInputBounds|ProfileOverrides|ProfileExportFileNamePortableAtNameLimit|AuthoredProfileStageFlags|ProfileYAMLReadBound|ProfileCommandsRegistered|ProfileInfoMigrationDiagnostic|NewProfileAuthoredYAMLGuard|SaveLocationPaths|SaveLocationRejectsUnsafeArtifactName|GenerateOldServerCompatibility|GenerateRejectsUnsafeServerArtifactName|GenerateCleanupFlagSpaceFormAndRouting|GenerateWorkspaceRetention|Generate(CoreFlagRegistered|SelectsRustCoreAndRetainsWorkspace|SelectedCore|DefaultCoreKeepsLegacyRequest|PlanUsesSelectedCore)|ImplantsTableShowsRecordedCore|ExternalBuilderFlagUsesAssignedStepPlan|AssignedStepCompatibilityRejectsUnrepresentedSettings|RemoteBuildSkipsLocalCompilerCheck|RemoteBuildCarriesSelectedShellcodeEncoder|VerifiedBuildArtifactRejectsMismatchedHandoff|GetProfileDefinitionOrLegacy)' -count=1 || exit 1
	run_test_cmd "./client/command/jobs (profile stage)" "$HOST_GO" test -tags="client,$TAGS,sliver_lint" ./client/command/jobs -run 'Test(StageListenerProfileFinalArtifactPolicy|StageListenerLegacyProfileFallback|TCPStageListenerFramesFinalPayloadBytes)' -count=1 || exit 1
	run_test_cmd "./client/command/exec (profile psexec)" "$HOST_GO" test -tags="client,$TAGS,sliver_lint" ./client/command/exec -run 'TestPsExec(ProfileFinalArtifactPolicy|LegacyProfileFallback)' -count=1 || exit 1
	run_test_cmd "./util (portable artifact names)" "$HOST_GO" test -tags="$TAGS,sliver_lint" ./util -run 'TestValidPortableFileName' -count=1 || exit 1
	run_test_cmd "./util/matcher" "$HOST_GO" test -tags="$TAGS,sliver_lint" ./util/matcher || exit 1
	exit 0
fi

if [ "$C2_ONLY" -eq 1 ]; then
	run_c2_tests || exit 1
	exit 0
fi

run_test_cmd "unpack server assets" unpack_server_assets || exit 1

if [ "$GENERATE_ONLY" -eq 1 ]; then
	run_generate_tests || exit 1
	exit 0
fi

TEST_DIRS=()
while IFS= read -r test_dir; do
	TEST_DIRS+=("$test_dir")
done < <(collect_test_dirs | xargs -n1 dirname | sort -u)

for package_pattern in ${PACKAGE_PATTERNS[@]+"${PACKAGE_PATTERNS[@]}"}; do
	package_matched=0
	for test_dir in "${TEST_DIRS[@]}"; do
		if package_matches_pattern "./$test_dir" "$package_pattern"; then
			package_matched=1
			break
		fi
	done
	if [ "$package_matched" -eq 0 ]; then
		echo "No discovered test packages match --package $package_pattern" >&2
		exit 2
	fi
done

CLIENT_TEST_PKGS=()
UNTAGGED_TEST_PKGS=()
IMPLANT_TEST_PKGS=()
SERVER_UTIL_TEST_PKGS=()
E2E_SUPPORT_TEST_PKGS=()

for test_dir in "${TEST_DIRS[@]}"; do
	pkg="./$test_dir"
	if ! package_is_selected "$pkg"; then
		continue
	fi
	case "$pkg" in
	./server/c2)
		# handled separately below
		;;
	./client/*)
		CLIENT_TEST_PKGS+=("$pkg")
		;;
	./docs | ./protobuf/*)
		UNTAGGED_TEST_PKGS+=("$pkg")
		;;
	./implant/*)
		IMPLANT_TEST_PKGS+=("$pkg")
		;;
	./server/* | ./util*)
		SERVER_UTIL_TEST_PKGS+=("$pkg")
		;;
	./test/e2e | ./test/e2e/*)
		E2E_SUPPORT_TEST_PKGS+=("$pkg")
		;;
	*)
		echo "No test runner configured for $pkg" >&2
		exit 1
		;;
	esac
done

## Packages without client, implant, or server build tags.
# Bash 3.2 with nounset treats an empty array as unset. Filtered runs can leave
# any of these package buckets empty, so expand them only when they have values.
for pkg in ${UNTAGGED_TEST_PKGS[@]+"${UNTAGGED_TEST_PKGS[@]}"}; do
	if should_skip_package "$pkg"; then
		continue
	fi
	run_test_cmd "$pkg" "$HOST_GO" test "$pkg" || exit 1
done

## Client
for pkg in ${CLIENT_TEST_PKGS[@]+"${CLIENT_TEST_PKGS[@]}"}; do
	if should_skip_package "$pkg" "client,$TAGS"; then
		continue
	fi
	run_test_cmd "$pkg" "$HOST_GO" test -tags="client,$TAGS" "$pkg" || exit 1
done

## Comprehensive E2E support packages. The top-level lifecycle test skips
## unless a server binary is supplied; coverage/report unit tests run here.
for pkg in ${E2E_SUPPORT_TEST_PKGS[@]+"${E2E_SUPPORT_TEST_PKGS[@]}"}; do
	if should_skip_package "$pkg" "client,$TAGS"; then
		continue
	fi
	run_test_cmd "$pkg" "$HOST_GO" test -tags="client,$TAGS" "$pkg" || exit 1
done

## Implant
for pkg in ${IMPLANT_TEST_PKGS[@]+"${IMPLANT_TEST_PKGS[@]}"}; do
	if should_skip_package "$pkg"; then
		continue
	fi
	run_test_cmd "$pkg" "$HOST_GO" test "$pkg" || exit 1
done

## Server + Util, including generation helpers without compilation tests.
for pkg in ${SERVER_UTIL_TEST_PKGS[@]+"${SERVER_UTIL_TEST_PKGS[@]}"}; do
	if should_skip_package "$pkg" "server,$TAGS"; then
		continue
	fi
	case "$pkg" in
	./server/assets/traffic-encoders | ./server/encoders)
		run_test_cmd "$pkg" "$HOST_GO" test -timeout 10m -tags="server,$TAGS" "$pkg" || exit 1
		;;
	./server/rpc)
		run_test_cmd "$pkg" "$HOST_GO" test -vet=off -timeout 30m -tags="server,$TAGS" "$pkg" || exit 1
		;;
	*)
		run_test_cmd "$pkg" "$HOST_GO" test -tags="server,$TAGS" "$pkg" || exit 1
		;;
	esac
done

## Server c2 (unit + e2e)
if package_is_selected ./server/c2; then
	run_c2_tests || exit 1
fi

## Implant compilation tests opt in with sliver_generate; helper tests run above.
if [ "$SKIP_GENERATE" -eq 0 ]; then
	run_generate_tests || exit 1
else
	echo
	if [ "$UNIT_ONLY" -eq 1 ]; then
		echo "Skipping ./server/generate compilation tests (--unit-only)"
	else
		echo "Skipping ./server/generate compilation tests (--skip-generate)"
	fi
fi
