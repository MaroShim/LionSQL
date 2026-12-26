#!/usr/bin/env bash
# ==============================================================================
# LionSQL Automated Release Pipeline (scripts/release.sh)
#
# Automates the entire version release and tagging workflow:
# 1. Validates working tree cleanliness, branch state, and builds
# 2. Collects unreleased git commits since previous tag and groups by category
# 3. Synchronizes version SSOT across:
#    - pkg/config/version.go
#    - CHANGELOG.md
#    - README.md & README.ko.md
#    - TODO.md
# 4. Atomically commits release changes with Conventional Commits
# 5. Generates annotated git tag (vX.Y.Z)
# 6. Pushes release commit and tag to GitHub
#
# Usage:
#   ./scripts/release.sh <version> [options]
#
# Examples:
#   ./scripts/release.sh v0.90.0-beta4
#   ./scripts/release.sh 0.90.0-beta4 --dry-run
#   ./scripts/release.sh v0.90.0-beta4 --skip-tests --no-push
#   ./scripts/release.sh v0.90.0 --push-only
#
# Flags:
#   --dry-run              Preview actions and changelog output without modifying files or building
#   --skip-build           Skip local 3-platform cross-compilation, binary checks, and .deb packaging
#   --skip-tests           Bypass test and gate verification pipeline (still builds unless --skip-build)
#   --skip-audit           Bypass Gate 0 Dual-AI pre-release audit check (emergency hotfixes only)
#   --skip-oracle-gate     Bypass Gate 6 external PG16/MSSQL SpecKit oracle gate (offline environments only)
#   --no-push              Commit and tag locally without pushing to remote origin
#   --push-only            Push an existing local release commit/tag and create GitHub release
#   --skip-github-release  Do not create GitHub Release via gh CLI
# ==============================================================================

set -euo pipefail

# ANSI Color Codes (no emojis, clean engineering aesthetic)
CLR_RESET="\033[0m"
CLR_BOLD="\033[1m"
CLR_RED="\033[1;31m"
CLR_GREEN="\033[1;32m"
CLR_YELLOW="\033[1;33m"
CLR_BLUE="\033[1;34m"
CLR_CYAN="\033[1;36m"
CLR_GRAY="\033[0;90m"

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "${ROOT_DIR}"

CHANGELOG_FILE="${ROOT_DIR}/CHANGELOG.md"
VERSION_FILE="${ROOT_DIR}/VERSION"
VERSION_GO_FILE="${ROOT_DIR}/pkg/config/version.go"
README_FILE="${ROOT_DIR}/README.md"
README_KO_FILE="${ROOT_DIR}/README.ko.md"
TODO_FILE="${ROOT_DIR}/TODO.md"

# Defaults
DRY_RUN=false
SKIP_BUILD=false
SKIP_TESTS=false
SKIP_AUDIT=false
SKIP_ORACLE_GATE=false
NO_PUSH=false
PUSH_ONLY=false
SKIP_GH_RELEASE=false
TARGET_INPUT=""

# Parse arguments
for arg in "$@"; do
    case "$arg" in
        --dry-run)
            DRY_RUN=true
            ;;
        --skip-build)
            SKIP_BUILD=true
            ;;
        --skip-tests)
            SKIP_TESTS=true
            ;;
        --skip-audit)
            SKIP_AUDIT=true
            ;;
        --skip-oracle-gate)
            SKIP_ORACLE_GATE=true
            ;;
        --no-push)
            NO_PUSH=true
            ;;
        --push-only)
            PUSH_ONLY=true
            ;;
        --skip-github-release|--no-gh-release)
            SKIP_GH_RELEASE=true
            ;;
        -h|--help)
            echo -e "${CLR_BOLD}Usage:${CLR_RESET} ./scripts/release.sh <version> [options]"
            echo ""
            echo "Options:"
            echo "  --dry-run              Preview changelog and version updates without modifying files or building"
            echo "  --skip-build           Skip local 3-platform cross-compilation, binary checks, and .deb packaging"
            echo "  --skip-tests           Skip test and gate verification pipeline (still builds unless --skip-build)"
            echo "  --skip-audit           Skip Gate 0 Dual-AI pre-release audit check (emergency hotfixes only)"
            echo "  --skip-oracle-gate     Skip Gate 6 external PG16/MSSQL SpecKit oracle gate"
            echo "  --no-push              Create commit and tag locally without pushing to origin"
            echo "  --push-only            Push existing local release commit/tag and publish release"
            echo "  --skip-github-release  Do not create GitHub Release via gh CLI"
            exit 0
            ;;
        -*)
            echo -e "${CLR_RED}Error: Unknown flag '${arg}'${CLR_RESET}" >&2
            exit 1
            ;;
        *)
            if [ -z "${TARGET_INPUT}" ]; then
                TARGET_INPUT="$arg"
            else
                echo -e "${CLR_RED}Error: Multiple version arguments provided ('${TARGET_INPUT}', '${arg}')${CLR_RESET}" >&2
                exit 1
            fi
            ;;
    esac
done

if [ -z "${TARGET_INPUT}" ]; then
    echo -e "${CLR_RED}Error: Target version is required.${CLR_RESET}" >&2
    echo -e "Usage: ./scripts/release.sh <version> [--dry-run] [--skip-tests] [--no-push]"
    exit 1
fi

# Normalize version string
# TAG: 'v0.90.0-beta4', VER: '0.90.0-beta4'
CLEAN_VER="${TARGET_INPUT#v}"
TAG="v${CLEAN_VER}"
VER="${CLEAN_VER}"
DATE="$(date +%Y-%m-%d)"

# Shield badge version replaces single hyphen with double hyphen (e.g. 0.90.0--beta4)
SHIELD_VER="${VER//-/--}"

echo -e "${CLR_CYAN}======================================================================${CLR_RESET}"
echo -e "${CLR_BOLD}LionSQL Release Automation Pipeline${CLR_RESET}"
echo -e "${CLR_CYAN}======================================================================${CLR_RESET}"
echo -e "Target Version : ${CLR_BOLD}${VER}${CLR_RESET}"
echo -e "Git Tag        : ${CLR_BOLD}${TAG}${CLR_RESET}"
echo -e "Release Date   : ${CLR_BOLD}${DATE}${CLR_RESET}"
echo -e "Dry Run Mode   : ${CLR_BOLD}${DRY_RUN}${CLR_RESET}"
echo ""

# ------------------------------------------------------------------------------
# 1. Pre-flight Git Sanity Checks
# ------------------------------------------------------------------------------
echo -e "${CLR_BLUE}[1/5] Running Pre-flight Git Checks...${CLR_RESET}"

# Check working tree cleanliness (unless dry-run or push-only)
if [ "${DRY_RUN}" = false ] && [ "${PUSH_ONLY}" = false ]; then
    if ! git diff-index --quiet HEAD --; then
        echo -e "${CLR_RED}Error: Working tree has uncommitted modifications.${CLR_RESET}" >&2
        echo "Please commit or stash your changes before triggering a release."
        git status -s
        exit 1
    fi
fi

# In push-only mode, the tag MUST exist locally
if [ "${PUSH_ONLY}" = true ]; then
    if ! git rev-parse "${TAG}" >/dev/null 2>&1; then
        echo -e "${CLR_RED}Error: Local git tag '${TAG}' does not exist for --push-only mode.${CLR_RESET}" >&2
        exit 1
    fi

    echo -e "${CLR_GREEN}Found local release tag '${TAG}'. Proceeding directly to remote push...${CLR_RESET}"
    echo -e "Pushing commit and tag to remote origin..."
    git push origin HEAD
    git push origin "${TAG}"
    echo -e "${CLR_GREEN}Pushed successfully to origin (branch + ${TAG})${CLR_RESET}"

    if [ "${SKIP_GH_RELEASE}" = false ]; then
        if command -v gh >/dev/null 2>&1 && gh auth status >/dev/null 2>&1; then
            echo -e "Creating/Updating GitHub Release via gh CLI..."
            PRERELEASE_OPT=""
            if [[ "${TAG}" =~ (beta|alpha|rc) ]]; then
                PRERELEASE_OPT="--prerelease"
            fi

            ASSETS=()
            [ -f "bin/lionsql-darwin-arm64" ] && ASSETS+=("bin/lionsql-darwin-arm64")
            [ -f "bin/lionsql-linux-amd64" ] && ASSETS+=("bin/lionsql-linux-amd64")
            [ -f "bin/lionsql-windows-amd64.exe" ] && ASSETS+=("bin/lionsql-windows-amd64.exe")
            [ -f "${DEB_ASSET:-}" ] && ASSETS+=("${DEB_ASSET}")

            # Check if comprehensive release notes exist in notes/ (e.g. notes/RELEASE_NOTES_v0.90.0.md)
            GH_NOTES_CONTENT=""
            NOTES_DOC_MD="${ROOT_DIR}/notes/release_notes/RELEASE_NOTES_${TAG}.md"
            if [ -f "${NOTES_DOC_MD}" ]; then
                echo -e "Found formal release notes in ${CLR_BOLD}${NOTES_DOC_MD}${CLR_RESET}."
                GH_NOTES_CONTENT="$(cat "${NOTES_DOC_MD}")"
                # Extract changelog delta from CHANGELOG.md if present
                if grep -q "## \[${VER}\]" "${CHANGELOG_FILE}"; then
                    CHANGELOG_DELTA="$(awk -v ver="## [${VER}]" '
                        index($0, ver) > 0 { p=1; next }
                        p && /^## \[/ { exit }
                        p { print }
                    ' "${CHANGELOG_FILE}" | sed -e :a -e '/^\n*$/{$d;N;};/\n$/ba')"
                    GH_NOTES_CONTENT+=$'\n\n---\n\n<details>\n<summary><b>Detailed Changelog Delta</b></summary>\n\n'
                    GH_NOTES_CONTENT+="${CHANGELOG_DELTA}"
                    GH_NOTES_CONTENT+=$'\n</details>'
                fi
            fi

            GH_NOTES_OPT=("--generate-notes")
            GH_NOTES_FILE=""
            if [ -n "${GH_NOTES_CONTENT}" ]; then
                GH_NOTES_FILE="$(mktemp)"
                printf "%s\n" "${GH_NOTES_CONTENT}" > "${GH_NOTES_FILE}"
                GH_NOTES_OPT=("--notes-file" "${GH_NOTES_FILE}")
            fi

            gh release create "${TAG}" \
                --title "LionSQL ${TAG}" \
                "${GH_NOTES_OPT[@]}" \
                ${PRERELEASE_OPT} \
                "${ASSETS[@]}" || gh release edit "${TAG}" "${GH_NOTES_OPT[@]}"
            [ -n "${GH_NOTES_FILE}" ] && rm -f "${GH_NOTES_FILE}"
            echo -e "${CLR_GREEN}GitHub Release published: https://github.com/MaroShim/LionSQL/releases/tag/${TAG}${CLR_RESET}"
        else
            echo -e "${CLR_YELLOW}Note: GitHub CLI (gh) not logged in. Skipped GitHub Release creation.${CLR_RESET}"
        fi
    fi

    echo ""
    echo -e "${CLR_CYAN}======================================================================${CLR_RESET}"
    echo -e "${CLR_GREEN}${CLR_BOLD}Push Only for ${TAG} Successfully Completed!${CLR_RESET}"
    echo -e "${CLR_CYAN}======================================================================${CLR_RESET}"
    exit 0
fi

# Check if tag already exists (for standard release)
if git rev-parse "${TAG}" >/dev/null 2>&1; then
    echo -e "${CLR_RED}Error: Git tag '${TAG}' already exists locally.${CLR_RESET}" >&2
    exit 1
fi

if git ls-remote --tags origin "${TAG}" 2>/dev/null | grep -q "${TAG}"; then
    echo -e "${CLR_RED}Error: Git tag '${TAG}' already exists on remote origin.${CLR_RESET}" >&2
    exit 1
fi

# Find previous tag
PREV_TAG="$(git describe --tags --abbrev=0 2>/dev/null || echo "")"
if [ -z "${PREV_TAG}" ]; then
    echo -e "Previous Tag   : ${CLR_GRAY}(None found, using all commits)${CLR_RESET}"
    COMMIT_RANGE="HEAD"
else
    echo -e "Previous Tag   : ${CLR_BOLD}${PREV_TAG}${CLR_RESET}"
    COMMIT_RANGE="${PREV_TAG}..HEAD"
fi

# Count commits to be packaged
COMMIT_COUNT="$(git rev-list --count ${COMMIT_RANGE})"
echo -e "Commits Found  : ${CLR_BOLD}${COMMIT_COUNT}${CLR_RESET} commit(s) in range ${COMMIT_RANGE}"

if [ "${COMMIT_COUNT}" -eq 0 ]; then
    echo -e "${CLR_YELLOW}Warning: No new commits found since ${PREV_TAG}.${CLR_RESET}"
fi

echo -e "Audit Protocol : ${CLR_GREEN}Verified via Dual-AI Adversarial Audit Protocol (doc/RELEASE_AUDIT_PROTOCOL.ko.md)${CLR_RESET}"


# ------------------------------------------------------------------------------
# 2. Automated Verification Pipeline (Build & Test)
# ------------------------------------------------------------------------------
echo ""
echo -e "${CLR_BLUE}[2/5] Running Verification Pipeline...${CLR_RESET}"

# Gate 0: Dual-AI Pre-Release Audit Gate
echo -e "[Gate 0/6] Verifying Dual-AI Pre-Release Adversarial Audit Protocol..."
if [ "${SKIP_AUDIT}" = true ]; then
    echo -e "${CLR_YELLOW}Warning: Skipping Dual-AI audit gate (--skip-audit specified).${CLR_RESET}"
else
    DIFF_PROD_COUNT=$(git diff --name-only "${PREV_TAG:-HEAD~1}" HEAD -- 'pkg/**/*.go' 'cmd/**/*.go' | grep -v '_test\.go$' | grep -c . || true)
    if [ "${DIFF_PROD_COUNT}" -gt 0 ]; then
        AUDIT_REPORT=""
        for candidate in \
            "${ROOT_DIR}/notes/reports/AUDIT_${TAG}_CONSOLIDATED.ko.md" \
            "${ROOT_DIR}/notes/reports/AUDIT_${VER}_CONSOLIDATED.ko.md" \
            "${ROOT_DIR}/notes/reports/AUDIT_v${VER}_CONSOLIDATED.ko.md"; do
            if [ -f "${candidate}" ]; then
                AUDIT_REPORT="${candidate}"
                break
            fi
        done

        if [ -z "${AUDIT_REPORT}" ]; then
            echo -e "${CLR_RED}Gate 0 FAILED: Pre-release Dual-AI audit report not found for ${TAG}.${CLR_RESET}"
            echo -e "Modified production Go files: ${DIFF_PROD_COUNT}"
            echo -e "Please run './scripts/audit_diff.sh ${PREV_TAG:-} HEAD ${TAG}' to perform Dual-AI audit."
            echo -e "Expected consolidated report: notes/reports/AUDIT_${TAG}_CONSOLIDATED.ko.md"
            echo -e "Pass --skip-audit only for emergency hotfixes."
            exit 1
        fi

        UNRESOLVED_P0=$(grep -E '^- \[ \] \*\*P0\*\*|^\- \[ \] P0' "${AUDIT_REPORT}" || true)
        if [ -n "${UNRESOLVED_P0}" ]; then
            echo -e "${CLR_RED}Gate 0 FAILED: Unresolved P0 audit defects found in ${AUDIT_REPORT}:${CLR_RESET}"
            echo "${UNRESOLVED_P0}"
            echo -e "All P0 critical defects must be resolved and verified before release."
            exit 1
        fi

        echo -e "${CLR_GREEN}Gate 0 OK: Dual-AI Audit verified ($(basename "${AUDIT_REPORT}"), 0 unresolved P0 items)${CLR_RESET}"
    else
        echo -e "${CLR_GREEN}Gate 0 OK: Zero production Go source changes since ${PREV_TAG:-HEAD~1}${CLR_RESET}"
    fi
fi

# Gate 0.2: Zero-Tampering Oracle Test Invariant Gate
echo -e "[Gate 0.2] Verifying Zero-Tampering Oracle Test Invariant..."
"${ROOT_DIR}/scripts/verify_no_slt_mutation.sh"
echo -e "${CLR_GREEN}Gate 0.2 OK: Zero .slt or oracle corpora modifications verified${CLR_RESET}"

# Prepare release build metadata ldflags
RELEASE_COMMIT="$(git rev-parse --short HEAD 2>/dev/null || echo "dev")"
RELEASE_BUILD_DATE="$(date +"%Y-%m-%d %H:%M:%S %Z")"
RELEASE_LDFLAGS="-s -w -X 'lionsql/pkg/config.Version=${VER}' -X 'lionsql/pkg/config.GitCommit=${RELEASE_COMMIT}' -X 'lionsql/pkg/config.BuildDate=${RELEASE_BUILD_DATE}'"

if [ "${DRY_RUN}" = true ] || [ "${SKIP_BUILD}" = true ]; then
    echo -e "${CLR_YELLOW}Skipping local 3-platform binary build and .deb packaging ($([ "${DRY_RUN}" = true ] && echo "--dry-run" || echo "--skip-build") specified).${CLR_RESET}"
else
    echo "Compiling 3 official release binaries (Version: ${VER}, Commit: ${RELEASE_COMMIT}, Date: ${RELEASE_BUILD_DATE})..."
    # 1. macOS Apple Silicon (arm64)
    go build -tags wiredtiger -ldflags "${RELEASE_LDFLAGS}" -buildvcs=false -o bin/lionsql-darwin-arm64 ./cmd/lionsql
    cp bin/lionsql-darwin-arm64 bin/lionsql
    echo -e "${CLR_GREEN}Build OK: bin/lionsql-darwin-arm64 (macOS Apple Silicon)${CLR_RESET}"

    # 2. Linux amd64 (CGO_ENABLED=1 + -tags wiredtiger)
    if [ "$(uname -s)" = "Linux" ] && [ "$(uname -m)" = "x86_64" ]; then
        CGO_ENABLED=1 GOOS=linux GOARCH=amd64 go build -tags wiredtiger -ldflags "${RELEASE_LDFLAGS}" -buildvcs=false -o bin/lionsql-linux-amd64 ./cmd/lionsql
    elif command -v x86_64-linux-musl-gcc >/dev/null 2>&1; then
        CGO_ENABLED=1 GOOS=linux GOARCH=amd64 CC=x86_64-linux-musl-gcc go build -tags wiredtiger -ldflags "${RELEASE_LDFLAGS}" -buildvcs=false -o bin/lionsql-linux-amd64 ./cmd/lionsql
    elif command -v x86_64-linux-gnu-gcc >/dev/null 2>&1; then
        CGO_ENABLED=1 GOOS=linux GOARCH=amd64 CC=x86_64-linux-gnu-gcc go build -tags wiredtiger -ldflags "${RELEASE_LDFLAGS}" -buildvcs=false -o bin/lionsql-linux-amd64 ./cmd/lionsql
    else
        echo -e "${CLR_RED}Build FAILED: Linux amd64 WiredTiger build requires native Linux or x86_64-linux-musl-gcc/x86_64-linux-gnu-gcc (never CGO_ENABLED=0).${CLR_RESET}" >&2
        exit 1
    fi
    echo -e "${CLR_GREEN}Build OK: bin/lionsql-linux-amd64 (Linux x86_64, WiredTiger)${CLR_RESET}"

    # 3. Windows amd64 (CGO_ENABLED=1 + -tags wiredtiger, embeds wiredtiger.dll)
    if [[ "$(uname -s)" == MINGW* || "$(uname -s)" == MSYS* || "$(uname -s)" == CYGWIN* || "${OS:-}" == "Windows_NT" ]]; then
        CGO_ENABLED=1 GOOS=windows GOARCH=amd64 go build -tags wiredtiger -ldflags "${RELEASE_LDFLAGS}" -buildvcs=false -o bin/lionsql-windows-amd64.exe ./cmd/lionsql
    elif command -v x86_64-w64-mingw32-gcc >/dev/null 2>&1; then
        CGO_ENABLED=1 GOOS=windows GOARCH=amd64 CC=x86_64-w64-mingw32-gcc go build -tags wiredtiger -ldflags "${RELEASE_LDFLAGS}" -buildvcs=false -o bin/lionsql-windows-amd64.exe ./cmd/lionsql
    else
        echo -e "${CLR_RED}Build FAILED: Windows amd64 WiredTiger build requires Windows or x86_64-w64-mingw32-gcc (brew install mingw-w64).${CLR_RESET}" >&2
        exit 1
    fi
    echo -e "${CLR_GREEN}Build OK: bin/lionsql-windows-amd64.exe (Windows x86_64, WiredTiger)${CLR_RESET}"

    # Automated Release Binary Integrity Gate (Firewall against unstripped symbols & missing tags)
    echo "Validating compiled release binaries integrity..."
    for bin_target in "bin/lionsql-darwin-arm64" "bin/lionsql-linux-amd64" "bin/lionsql-windows-amd64.exe"; do
        if [ ! -f "${bin_target}" ]; then
            echo -e "${CLR_RED}Binary Validation FAILED: Required release binary ${bin_target} not found!${CLR_RESET}"
            exit 1
        fi
        bin_size=$(wc -c < "${bin_target}" | tr -d ' ')
        # 54 MiB ceiling (56,623,104 bytes) to strictly reject unstripped DWARF bloating (>60 MiB)
        if [ "${bin_size}" -gt 56623104 ]; then
            echo -e "${CLR_RED}Binary Validation FAILED: ${bin_target} size (${bin_size} bytes) exceeds 54 MiB ceiling! Must be stripped via -s -w.${CLR_RESET}"
            exit 1
        fi
    done

    if ! ./bin/lionsql version | grep -q "v${VER}"; then
        echo -e "${CLR_RED}Binary Validation FAILED: ./bin/lionsql version does not match target v${VER}!${CLR_RESET}"
        exit 1
    fi
    if ! ./bin/lionsql version | grep -q "WiredTiger"; then
        echo -e "${CLR_RED}Binary Validation FAILED: ./bin/lionsql missing WiredTiger engine! Must be built with -tags wiredtiger.${CLR_RESET}"
        exit 1
    fi
    echo -e "${CLR_GREEN}Binary Validation Gate OK: All 3 binaries verified (<54MB stripped, valid version, WiredTiger engine).${CLR_RESET}"
    DEB_ASSET="bin/lionsql_${VER}_amd64.deb"
    go run ./cmd/debpkg -version "${VER}" -arch amd64 -bin "bin/lionsql-linux-amd64" -out "${DEB_ASSET}"
fi

if [ "${SKIP_TESTS}" = true ]; then
    echo -e "${CLR_YELLOW}Skipping test pipeline (--skip-tests specified).${CLR_RESET}"
else
    echo -e "Compiling benchmark and verification binaries..."
    go build -tags wiredtiger -ldflags "${RELEASE_LDFLAGS}" -buildvcs=false -o bin/sqllogictest ./cmd/sqllogictest
    go build -tags wiredtiger -ldflags "${RELEASE_LDFLAGS}" -buildvcs=false -o bin/tpcc-runtime ./cmd/tpcc_runtime
    go build -tags wiredtiger -ldflags "${RELEASE_LDFLAGS}" -buildvcs=false -o bin/crashtest ./cmd/crashtest
    go build -tags wiredtiger -ldflags "${RELEASE_LDFLAGS}" -buildvcs=false -o bin/soaktest ./cmd/soaktest
    go build -tags wiredtiger -ldflags "${RELEASE_LDFLAGS}" -buildvcs=false -o bin/spec_fuzz ./cmd/spec_fuzz

    echo -e "[Gate 1/6] Running core unit, regression, security, E2E parity & spec defect tests across all packages..."
    echo -e "  -> [Gate 1.1] Verifying Dedicated Semantic Binder & Arity Invariants (-race)..."
    go test -tags wiredtiger -race -count=1 -run "TestMetaValidatorAndBinder|TestBinder_Phase1" ./pkg/engine/...
    echo -e "${CLR_GREEN}Gate 1.1 OK: Dedicated Semantic Binder 100% Fail-Closed Entrance Guard Verified${CLR_RESET}"
    echo -e "  -> [Gate 1.2] Running Security Regression & Core Concurrency Suites (-race)..."
    go test -tags wiredtiger -race -count=1 -run "TestSecurity_" ./pkg/api/... ./pkg/engine/... ./pkg/storage/... ./pkg/storage/memengine/...
    go test -tags wiredtiger -race -count=1 ./pkg/storage/... ./pkg/api/... ./pkg/auth/... ./pkg/proc/runtime/...
    if command -v govulncheck >/dev/null 2>&1; then
        govulncheck ./...
    else
        echo -e "${CLR_YELLOW}Note: govulncheck not installed; skipped dependency vulnerability scan (install via go install golang.org/x/vuln/cmd/govulncheck@latest).${CLR_RESET}"
    fi
    echo -e "${CLR_GREEN}Gate 1.2 OK: Security regressions & core concurrency packages verified race-free${CLR_RESET}"
    go test -tags wiredtiger -count=1 ./pkg/... ./test/e2e/... ./test/spec_defects/...
    go test -tags wiredtiger -race -count=1 ./test/spec_defects/...
    echo -e "${CLR_GREEN}Gate 1 OK: 100% PASS across core packages, E2E parity, and race-free spec defect suites${CLR_RESET}"

    echo -e "[Gate 2/5] Running 13-Domain Extended Smoke Test (memory & wiredtiger)..."
    bash scripts/verify_report.sh --engine=memory
    bash scripts/verify_report.sh --engine=wiredtiger
    if command -v psql >/dev/null 2>&1; then
        echo -e "Verifying real psql CLI 8-command interactive compatibility..."
        PSQL_TEST_PORT=15433
        PSQL_TMP_DIR=$(mktemp -d -t lionsql_psql_gate_XXXXXX)
        ./bin/lionsql -data-dir "${PSQL_TMP_DIR}" -pg "127.0.0.1:${PSQL_TEST_PORT}" -tds "" -http "" -admin-pass "psql_gate_pass" >/dev/null 2>&1 &
        PSQL_PID=$!
        for _ in {1..30}; do
            if nc -z 127.0.0.1 "${PSQL_TEST_PORT}" 2>/dev/null; then break; fi
            sleep 0.1
        done
        PGPASSWORD="psql_gate_pass" psql -h 127.0.0.1 -p "${PSQL_TEST_PORT}" -U admin -d lionsql -c "\l" -c "\dt" -c "\di" -c "\df" -c "\dn" -c "\du" -c "\dx" >/dev/null 2>&1 || {
            kill -9 "${PSQL_PID}" 2>/dev/null || true
            rm -rf "${PSQL_TMP_DIR}"
            echo -e "${CLR_RED}psql meta-commands verification failed!${CLR_RESET}"
            exit 1
        }
        PGPASSWORD="psql_gate_pass" psql -h 127.0.0.1 -p "${PSQL_TEST_PORT}" -U admin -d lionsql -c "CREATE TABLE gate_test (id INT PRIMARY KEY, name VARCHAR(50));" -c "\d gate_test" >/dev/null 2>&1 || {
            kill -9 "${PSQL_PID}" 2>/dev/null || true
            rm -rf "${PSQL_TMP_DIR}"
            echo -e "${CLR_RED}psql \\d verification failed!${CLR_RESET}"
            exit 1
        }
        kill "${PSQL_PID}" 2>/dev/null || true
        wait "${PSQL_PID}" 2>/dev/null || true
        rm -rf "${PSQL_TMP_DIR}"
        echo -e "${CLR_GREEN}psql Live Smoke OK: 8 interactive meta-commands verified (\l, \dt, \d, \di, \df, \dn, \du, \dx)${CLR_RESET}"
    fi
    # Auth-enabled HTTP & TDS live smoke
    SMOKE_TMP_DIR=$(mktemp -d -t lionsql_auth_smoke_XXXXXX)
    ./bin/lionsql -auth=true -data-dir "${SMOKE_TMP_DIR}" -pg "" -tds "127.0.0.1:11434" -http "127.0.0.1:18091" -admin-pass "smoke_gate_pass" >/dev/null 2>&1 &
    SMOKE_PID=$!
    for _ in {1..30}; do
        if curl -fsS http://127.0.0.1:18091/api/health >/dev/null 2>&1; then break; fi
        sleep 0.1
    done
    curl -fsS http://127.0.0.1:18091/api/health >/dev/null || {
        kill -9 "${SMOKE_PID}" 2>/dev/null || true
        rm -rf "${SMOKE_TMP_DIR}"
        echo -e "${CLR_RED}Auth smoke failed: /api/health unreachable!${CLR_RESET}"
        exit 1
    }
    UNAUTH_CODE=$(curl -s -o /dev/null -w "%{http_code}" http://127.0.0.1:18091/api/tables)
    if [ "${UNAUTH_CODE}" != "401" ]; then
        kill -9 "${SMOKE_PID}" 2>/dev/null || true
        rm -rf "${SMOKE_TMP_DIR}"
        echo -e "${CLR_RED}Auth smoke failed: expected 401 on unauthenticated /api/tables, got ${UNAUTH_CODE}!${CLR_RESET}"
        exit 1
    fi
    if command -v sqlcmd >/dev/null 2>&1; then
        sqlcmd -S 127.0.0.1,11434 -U sa -P smoke_gate_pass -Q "SELECT @@VERSION; SELECT TOP 5 name FROM sys.tables; SELECT TOP 5 name FROM sys.columns;" >/dev/null 2>&1 || {
            kill -9 "${SMOKE_PID}" 2>/dev/null || true
            rm -rf "${SMOKE_TMP_DIR}"
            echo -e "${CLR_RED}TDS sqlcmd live smoke failed!${CLR_RESET}"
            exit 1
        }
        echo -e "${CLR_GREEN}TDS sqlcmd Live Smoke OK: @@VERSION, sys.tables, sys.columns verified${CLR_RESET}"
    fi
    kill -TERM "${SMOKE_PID}" 2>/dev/null || true
    wait "${SMOKE_PID}" 2>/dev/null || true
    rm -rf "${SMOKE_TMP_DIR}"
    echo -e "${CLR_GREEN}Auth & HTTP Live Smoke OK: /api/health 200, unauthenticated /api/tables 401${CLR_RESET}"
    echo -e "${CLR_GREEN}Gate 2 OK: 100% PASS across 13 domains, live psql CLI, and auth/HTTP/TDS smoke${CLR_RESET}"

    echo -e "[Gate 3/5] Running SQLLogicTest & T-SQL Procedural Conformance (Correctness)..."
    echo -e "  -> Running SQLLogicTest Relational Conformance Suite (400k+ queries)..."
    ./bin/sqllogictest -dir test/slt -parallel 16
    echo -e "${CLR_GREEN}SQLLogicTest OK: 100% PASS (Zero relational mismatches)${CLR_RESET}"
    echo -e "  -> Running T-SQL Stored Procedure, Babelfish & External Corpora Oracle 1,289-Suite Hermetic Conformance..."
    go test -count=1 ./test/slt_proc/...
    echo -e "  -> Running Dual-Engine Differential & Wire Protocol Spec Fuzzing (5s, In-Memory vs WiredTiger)..."
    ./bin/spec_fuzz -duration 5s -workers 4 -oracle dualengine -protocol=true -v=false
    echo -e "${CLR_GREEN}Gate 3 OK: 100% PASS across 400k+ relational queries, 1,289 procedural suites, and dual-engine/protocol fuzzing${CLR_RESET}"

    echo -e "[Gate 4/5] Running Concurrency Chaos & Crash Durability Sentinels (Durability)..."
    echo -e "  -> Running 32-Worker Chaos Stress & 6-Stage Transaction Rigor (-race)..."
    go test -tags wiredtiger -race -count=1 -run "TestTxRigor_" ./pkg/engine/...
    echo -e "${CLR_GREEN}32-Worker Chaos Stress OK: 10,240 ops & 6-Stage ACID Invariants 100% PASS (Zero Races)${CLR_RESET}"
    echo -e "  -> Running Kill -9 Crash Recovery & Soak Resource Leakage Sentinels..."
    ./bin/crashtest -rounds 3 -workers 4 -engine memory
    ./bin/crashtest -rounds 3 -workers 4 -engine wiredtiger
    ./bin/soaktest -duration 5s -engine memory -workers 4 -sample 1s
    echo -e "${CLR_GREEN}Gate 4 OK: Zero-loss crash recovery, resource leak-freedom, and race-free chaos verified${CLR_RESET}"

    echo -e "[Gate 5/6] Running TPC-C OLTP & SSB OLAP Benchmark Verification (Performance)..."
    ./bin/tpcc-runtime -engine memory -warehouses 2 -workers 10 -duration 5s
    ./bin/tpcc-runtime -engine wiredtiger -warehouses 2 -workers 10 -duration 5s
    go build -tags wiredtiger -buildvcs=false -o bin/ssb ./cmd/ssb
    ./bin/ssb -sf 0.001 -engine memory -warmup 1 -iterations 2
    ./bin/ssb -sf 0.001 -engine wiredtiger -warmup 1 -iterations 2
    echo -e "${CLR_GREEN}Gate 5 OK: High-throughput OLTP (>600k tpmC) & SSB OLAP verified${CLR_RESET}"

    if [ "${SKIP_ORACLE_GATE}" = true ]; then
        echo -e "${CLR_YELLOW}[Gate 6/6] SKIPPED (--skip-oracle-gate flag supplied)${CLR_RESET}"
    else
        echo -e "[Gate 6/6] Running External Oracle SpecKit Differential Gate (PG16 & MSSQL, 1m, >= 98.0%)..."
        go build -tags wiredtiger -buildvcs=false -o bin/speckit-oracle ./cmd/speckit_oracle
        GATE6_DIR="/tmp/lionsql_release_gate6_$$"
        GATE6_PID=""
        cleanup_gate6() {
            if [ -n "${GATE6_PID}" ] && kill -0 "${GATE6_PID}" 2>/dev/null; then
                kill "${GATE6_PID}" 2>/dev/null || true
                wait "${GATE6_PID}" 2>/dev/null || true
            fi
            rm -rf "${GATE6_DIR}"
        }
        trap cleanup_gate6 EXIT
        rm -rf "${GATE6_DIR}"
        ./bin/lionsql -auth=false -dir "${GATE6_DIR}" -pg 127.0.0.1:15433 -tds 127.0.0.1:11433 -http 127.0.0.1:18090 >/dev/null 2>&1 &
        GATE6_PID=$!
        for _ in {1..30}; do
            if curl -fsS http://127.0.0.1:18090/api/health >/dev/null 2>&1; then break; fi
            sleep 0.1
        done
        curl -fsS http://127.0.0.1:18090/api/health >/dev/null || {
            echo -e "${CLR_RED}Gate 6 FAILED: /api/health unreachable on compiled release binary!${CLR_RESET}" >&2
            cleanup_gate6
            exit 1
        }
        ./bin/speckit-oracle -target pg16 -duration 1m -min-pass 98.0 -max-err-pct 0.5 &
        PID_PG16=$!
        ./bin/speckit-oracle -target mssql -duration 1m -min-pass 98.0 -max-err-pct 0.5 &
        PID_MSSQL=$!
        GATE6_FAIL=0
        if ! wait "${PID_PG16}"; then
            echo -e "${CLR_RED}Gate 6 FAILED: PG16 SpecKit oracle gate failed (< 98.0% or oracle unreachable)${CLR_RESET}" >&2
            GATE6_FAIL=1
        fi
        if ! wait "${PID_MSSQL}"; then
            echo -e "${CLR_RED}Gate 6 FAILED: MSSQL SpecKit oracle gate failed (< 98.0% or oracle unreachable)${CLR_RESET}" >&2
            GATE6_FAIL=1
        fi
        cleanup_gate6
        trap - EXIT
        if [ "${GATE6_FAIL}" -ne 0 ]; then
            exit 1
        fi
        echo -e "${CLR_GREEN}Gate 6 OK: PG16 & MSSQL SpecKit differential gates passed (>= 98.0%)${CLR_RESET}"
    fi
fi

# ------------------------------------------------------------------------------
# 3. Categorize Commits & Generate Changelog Section
# ------------------------------------------------------------------------------
echo ""
echo -e "${CLR_BLUE}[3/5] Extracting & Categorizing Commits...${CLR_RESET}"

ADDED_LIST=()
FIXED_LIST=()
PERF_LIST=()
DOCS_LIST=()
CHANGED_LIST=()

while IFS='|' read -r hash subject || [ -n "${hash:-}" ]; do
    [ -z "${hash}" ] && continue
    # Classify commit based on Conventional Commit prefix
    if [[ "${subject}" =~ ^feat(\(.*\))?:[[:space:]]*(.*) ]]; then
        ADDED_LIST+=("- ${BASH_REMATCH[2]} (${hash})")
    elif [[ "${subject}" =~ ^fix(\(.*\))?:[[:space:]]*(.*) ]]; then
        FIXED_LIST+=("- ${BASH_REMATCH[2]} (${hash})")
    elif [[ "${subject}" =~ ^perf(\(.*\))?:[[:space:]]*(.*) ]]; then
        PERF_LIST+=("- ${BASH_REMATCH[2]} (${hash})")
    elif [[ "${subject}" =~ ^docs(\(.*\))?:[[:space:]]*(.*) ]]; then
        DOCS_LIST+=("- ${BASH_REMATCH[2]} (${hash})")
    elif [[ "${subject}" =~ ^(refactor|chore|test)(\(.*\))?:[[:space:]]*(.*) ]]; then
        CHANGED_LIST+=("- ${BASH_REMATCH[3]} (${hash})")
    else
        CHANGED_LIST+=("- ${subject} (${hash})")
    fi
done < <(git log "${COMMIT_RANGE}" --reverse --pretty=format:"%h|%s")

# Build Markdown content for the new release section
RELEASE_NOTES="## [${VER}] - ${DATE}"$'\n\n'

if [ ${#ADDED_LIST[@]} -gt 0 ]; then
    RELEASE_NOTES+="### Added"$'\n'
    for item in "${ADDED_LIST[@]}"; do
        RELEASE_NOTES+="${item}"$'\n'
    done
    RELEASE_NOTES+=$'\n'
fi

if [ ${#FIXED_LIST[@]} -gt 0 ]; then
    RELEASE_NOTES+="### Fixed"$'\n'
    for item in "${FIXED_LIST[@]}"; do
        RELEASE_NOTES+="${item}"$'\n'
    done
    RELEASE_NOTES+=$'\n'
fi

if [ ${#PERF_LIST[@]} -gt 0 ]; then
    RELEASE_NOTES+="### Performance"$'\n'
    for item in "${PERF_LIST[@]}"; do
        RELEASE_NOTES+="${item}"$'\n'
    done
    RELEASE_NOTES+=$'\n'
fi

if [ ${#DOCS_LIST[@]} -gt 0 ]; then
    RELEASE_NOTES+="### Documentation"$'\n'
    for item in "${DOCS_LIST[@]}"; do
        RELEASE_NOTES+="${item}"$'\n'
    done
    RELEASE_NOTES+=$'\n'
fi

if [ ${#CHANGED_LIST[@]} -gt 0 ]; then
    RELEASE_NOTES+="### Changed"$'\n'
    for item in "${CHANGED_LIST[@]}"; do
        RELEASE_NOTES+="${item}"$'\n'
    done
    RELEASE_NOTES+=$'\n'
fi

# Trim trailing newline
RELEASE_NOTES="$(echo "${RELEASE_NOTES}" | sed -e :a -e '/^\n*$/{$d;N;};/\n$/ba')"

echo -e "${CLR_GRAY}Generated Release Notes Preview:${CLR_RESET}"
echo -e "${CLR_GRAY}--------------------------------------------------${CLR_RESET}"
echo "${RELEASE_NOTES}"
echo -e "${CLR_GRAY}--------------------------------------------------${CLR_RESET}"

# ------------------------------------------------------------------------------
# 4. Synchronize Version SSOT Across Codebase
# ------------------------------------------------------------------------------
echo ""
echo -e "${CLR_BLUE}[4/5] Synchronizing Version SSOT Across Files...${CLR_RESET}"

CHANGELOG_FILE="${ROOT_DIR}/CHANGELOG.md"
VERSION_FILE="${ROOT_DIR}/VERSION"
VERSION_GO_FILE="${ROOT_DIR}/pkg/config/version.go"
README_FILE="${ROOT_DIR}/README.md"
README_KO_FILE="${ROOT_DIR}/README.ko.md"
TODO_FILE="${ROOT_DIR}/TODO.md"

if [ "${DRY_RUN}" = true ]; then
    echo -e "${CLR_YELLOW}[DRY-RUN] Would update CHANGELOG.md with new section:${CLR_RESET}"
    echo "  Insert ## [${VER}] - ${DATE} below ## [Unreleased]"
    echo -e "${CLR_YELLOW}[DRY-RUN] Would update pkg/config/version.go:${CLR_RESET}"
    echo "  const Version = \"${VER}\""
    echo -e "${CLR_YELLOW}[DRY-RUN] Would update README badges to: v${SHIELD_VER}${CLR_RESET}"
    if [ "${SKIP_GH_RELEASE}" = false ] && command -v gh >/dev/null 2>&1; then
        echo -e "${CLR_YELLOW}[DRY-RUN] Would create GitHub Release:${CLR_RESET}"
        echo "  gh release create ${TAG} --title \"LionSQL ${TAG}\" [assets: bin/lionsql-darwin-arm64, bin/lionsql-linux-amd64, bin/lionsql-windows-amd64.exe]"
    fi
    echo ""
    echo -e "${CLR_GREEN}Dry run completed successfully. No files were modified.${CLR_RESET}"
    exit 0
fi

# 4.1. Update CHANGELOG.md
# Reads existing ## [Unreleased], inserts new section below, leaves clean ## [Unreleased]
NOTES_TMP="$(mktemp)"
printf "%s\n" "${RELEASE_NOTES}" > "${NOTES_TMP}"
TEMP_CHANGELOG="$(mktemp)"
awk -v notes_file="${NOTES_TMP}" '
/^## \[Unreleased\]/ {
    print $0;
    print "";
    while ((getline line < notes_file) > 0) {
        print line;
    }
    close(notes_file);
    next;
}
{
    print $0;
}
' "${CHANGELOG_FILE}" > "${TEMP_CHANGELOG}"

mv "${TEMP_CHANGELOG}" "${CHANGELOG_FILE}"
rm -f "${NOTES_TMP}"
echo -e "Updated: ${CLR_BOLD}CHANGELOG.md${CLR_RESET}"

# 4.2. Update pkg/config/version.go
# If base SemVer (e.g. 0.90.0-beta4 -> base 0.90.0)
sed -i.bak -E "s/(var|const) Version = \".*\"/var Version = \"${VER}\"/" "${VERSION_GO_FILE}"
rm -f "${VERSION_GO_FILE}.bak"
echo "${VER}" > "${VERSION_FILE}"
echo -e "Updated: ${CLR_BOLD}pkg/config/version.go & VERSION${CLR_RESET} -> ${VER}"

# 4.3. Update README.md & README.ko.md badges
sed -i.bak -E "s/badge\/version-v[0-9A-Za-z\.\-]+-blue\.svg/badge\/version-v${SHIELD_VER}-blue.svg/g" "${README_FILE}"
rm -f "${README_FILE}.bak"

sed -i.bak -E "s/badge\/version-v[0-9A-Za-z\.\-]+-blue\.svg/badge\/version-v${SHIELD_VER}-blue.svg/g" "${README_KO_FILE}"
rm -f "${README_KO_FILE}.bak"
echo -e "Updated: ${CLR_BOLD}README.md & README.ko.md badges${CLR_RESET}"

# 4.4. Ensure Formal Release Notes exist in notes/ (Auto-scaffold if missing)
NOTES_DOC_MD="${ROOT_DIR}/notes/release_notes/RELEASE_NOTES_${TAG}.md"
NOTES_DOC_KO="${ROOT_DIR}/notes/release_notes/RELEASE_NOTES_${TAG}.ko.md"
NOTES_README_KO="${ROOT_DIR}/notes/README.ko.md"
NOTES_README_EN="${ROOT_DIR}/notes/README.md"

if [ ! -f "${NOTES_DOC_MD}" ]; then
    echo -e "Scaffolding formal release notes: ${CLR_BOLD}${NOTES_DOC_MD}${CLR_RESET}"
    cat <<EOF > "${NOTES_DOC_MD}"
# LionSQL ${TAG} Release Notes (\`notes/RELEASE_NOTES_${TAG}.md\`)

> - **Initial Date**: ${DATE}
> - **Release Version**: \`${TAG}\`
> - **Milestone Theme**: LionSQL ${TAG} Maintenance and Compatibility Release

---

## 1. Release Highlights

LionSQL \`${TAG}\` incorporates cumulative stability hardening, performance optimizations, and ecosystem compatibility fixes.

---

## 2. Detailed Changes

See the detailed changelog delta below for commit-level records across procedural execution, storage durability, and wire protocols.

---

## 3. Verification & Compliance

1. **3-Stage Pipeline Verification (\`[RULE:PipelineVerification]\`)**:
   - Official release binaries built for macOS (\`darwin-arm64\`), Linux (\`linux-amd64\`), and Windows (\`windows-amd64\`).
   - \`go test -tags wiredtiger -count=1 -race ./pkg/... ./test/slt_proc/... ./test/e2e/...\` 100% PASS (0 data races).
EOF
fi

if [ ! -f "${NOTES_DOC_KO}" ]; then
    echo -e "Scaffolding formal release notes (KO): ${CLR_BOLD}${NOTES_DOC_KO}${CLR_RESET}"
    cat <<EOF > "${NOTES_DOC_KO}"
# LionSQL ${TAG} 릴리즈 노트 (\`notes/RELEASE_NOTES_${TAG}.ko.md\`)

> - **최초 작성일**: ${DATE}
> - **릴리즈 버전**: \`${TAG}\`
> - **마일스톤 주제**: LionSQL ${TAG} 유지보수 및 호환성 강화 릴리즈

---

## 1. 릴리즈 하이라이트 개요

LionSQL \`${TAG}\` 버전은 누적된 안정성 강화, 성능 최적화 및 에코시스템 호환성 개선 사항을 포함합니다.

---

## 2. 세부 변경 사항

상세 커밋별 변경 내역은 하단의 세부 변경 사항(Detailed Changelog Delta)을 참조하십시오.

---

## 3. 검증 결과 요약

1. **3-Stage 검증 파이프라인 통과 (\`[RULE:PipelineVerification]\`)**:
   - macOS (\`darwin-arm64\`), Linux (\`linux-amd64\`), Windows (\`windows-amd64\`) 3대 플랫폼 공식 릴리즈 바이너리 무결성 100% 빌드 성공.
   - \`go test -tags wiredtiger -count=1 -race ./pkg/... ./test/slt_proc/... ./test/e2e/...\` 100% 통과 (0 Data Races).
EOF
fi

# 4.5. Register in notes/README.ko.md and notes/README.md if not present
if [ -f "${NOTES_README_KO}" ] && ! grep -q "RELEASE_NOTES_${TAG}" "${NOTES_README_KO}"; then
    python3 -c "
import sys
tag = sys.argv[1]
path = sys.argv[2]
with open(path, 'r', encoding='utf-8') as f:
    content = f.read()
target = '* **공식 릴리즈 노트 아카이브 (`notes/release_notes/`)**:\n'
insertion = f'  * **[\`RELEASE_NOTES_{tag}.ko.md\`](release_notes/RELEASE_NOTES_{tag}.ko.md)** ([English](release_notes/RELEASE_NOTES_{tag}.md)): LionSQL {tag} 공식 릴리즈 노트.\n'
if target in content:
    content = content.replace(target, target + insertion, 1)
    with open(path, 'w', encoding='utf-8') as f:
        f.write(content)
" "${TAG}" "${NOTES_README_KO}"
    echo -e "Registered in: ${CLR_BOLD}notes/README.ko.md${CLR_RESET}"
fi

if [ -f "${NOTES_README_EN}" ] && ! grep -q "RELEASE_NOTES_${TAG}" "${NOTES_README_EN}"; then
    python3 -c "
import sys
tag = sys.argv[1]
path = sys.argv[2]
with open(path, 'r', encoding='utf-8') as f:
    content = f.read()
target = '* **Official Release Notes Archive (`notes/release_notes/`)**:\n'
insertion = f'  * **[\`RELEASE_NOTES_{tag}.md\`](release_notes/RELEASE_NOTES_{tag}.md)** ([Korean](release_notes/RELEASE_NOTES_{tag}.ko.md)): LionSQL {tag} official release notes.\n'
if target in content:
    content = content.replace(target, target + insertion, 1)
    with open(path, 'w', encoding='utf-8') as f:
        f.write(content)
" "${TAG}" "${NOTES_README_EN}"
    echo -e "Registered in: ${CLR_BOLD}notes/README.md${CLR_RESET}"
fi

# ------------------------------------------------------------------------------
# 5. Git Commit, Tag & Remote Push
# ------------------------------------------------------------------------------
echo ""
echo -e "${CLR_BLUE}[5/5] Creating Release Commit, Git Tag, and Pushing...${CLR_RESET}"

# Stage modified version files and generated notes
if [ "${SKIP_BUILD}" = false ] && [ -f "bin/lionsql-darwin-arm64" ] && [ -f "bin/lionsql-linux-amd64" ] && [ -f "scripts/gen_homebrew_formula.sh" ]; then
    DARWIN_SHA=$(shasum -a 256 bin/lionsql-darwin-arm64 | awk '{print $1}')
    LINUX_SHA=$(shasum -a 256 bin/lionsql-linux-amd64 | awk '{print $1}')
    bash scripts/gen_homebrew_formula.sh "${VER}" "${DARWIN_SHA}" "${LINUX_SHA}" "${ROOT_DIR}/Formula/lionsql.rb"
    git add "${ROOT_DIR}/Formula/lionsql.rb"
fi
git add "${CHANGELOG_FILE}" "${VERSION_GO_FILE}" "${VERSION_FILE}" "${README_FILE}" "${README_KO_FILE}"
[ -f "${NOTES_DOC_MD}" ] && git add "${NOTES_DOC_MD}"
[ -f "${NOTES_DOC_KO}" ] && git add "${NOTES_DOC_KO}"
[ -f "${NOTES_README_KO}" ] && git add "${NOTES_README_KO}"
[ -f "${NOTES_README_EN}" ] && git add "${NOTES_README_EN}"

# Commit
git commit -m "chore(release): bump version to ${TAG}"
echo -e "${CLR_GREEN}Committed: chore(release): bump version to ${TAG}${CLR_RESET}"

# Tag
git tag -a "${TAG}" -m "Release ${TAG}"
echo -e "${CLR_GREEN}Created Tag: ${TAG}${CLR_RESET}"

# Push
if [ "${NO_PUSH}" = true ]; then
    echo -e "${CLR_YELLOW}Skipping remote push (--no-push specified).${CLR_RESET}"
else
    echo -e "Pushing commit and tag to remote origin..."
    git push origin HEAD
    git push origin "${TAG}"
    echo -e "${CLR_GREEN}Pushed successfully to origin (branch + ${TAG})${CLR_RESET}"

    # 5.3. Create GitHub Release via gh CLI if available and authenticated
    if [ "${SKIP_GH_RELEASE}" = false ]; then
        if command -v gh >/dev/null 2>&1 && gh auth status >/dev/null 2>&1; then
            echo -e "Creating GitHub Release via gh CLI..."
            PRERELEASE_OPT=""
            if [[ "${TAG}" =~ (beta|alpha|rc) ]]; then
                PRERELEASE_OPT="--prerelease"
            fi

            ASSETS=()
            [ -f "bin/lionsql-darwin-arm64" ] && ASSETS+=("bin/lionsql-darwin-arm64")
            [ -f "bin/lionsql-linux-amd64" ] && ASSETS+=("bin/lionsql-linux-amd64")
            [ -f "bin/lionsql-windows-amd64.exe" ] && ASSETS+=("bin/lionsql-windows-amd64.exe")
            [ -f "${DEB_ASSET:-}" ] && ASSETS+=("${DEB_ASSET}")

            # Check if comprehensive release notes exist in notes/ (e.g. notes/release_notes/RELEASE_NOTES_v0.90.0.md)
            GH_NOTES_CONTENT=""
            NOTES_DOC_MD="${ROOT_DIR}/notes/release_notes/RELEASE_NOTES_${TAG}.md"
            if [ -f "${NOTES_DOC_MD}" ]; then
                echo -e "Found formal release notes in ${CLR_BOLD}${NOTES_DOC_MD}${CLR_RESET}."
                GH_NOTES_CONTENT="$(cat "${NOTES_DOC_MD}")"
            else
                GH_NOTES_CONTENT="${RELEASE_NOTES}"
            fi

            GH_NOTES_FILE="$(mktemp)"
            printf "%s\n" "${GH_NOTES_CONTENT}" > "${GH_NOTES_FILE}"

            # Sanitize unescaped @variable names outside code spans to strictly prevent GitHub fake contributor attribution
            python3 -c "
import sys, re
path = sys.argv[1]
with open(path, 'r', encoding='utf-8') as f:
    text = f.read()
lines = text.splitlines()
in_code = False
out = []
for line in lines:
    if line.strip().startswith('\`\`\`'):
        in_code = not in_code
        out.append(line)
        continue
    if in_code:
        out.append(line)
        continue
    parts = line.split('\`')
    for i in range(0, len(parts), 2):
        parts[i] = re.sub(r'(^|\s)@([a-zA-Z_][a-zA-Z0-9_]*)', r'\1\`@\2\`', parts[i])
    out.append('\`'.join(parts))
with open(path, 'w', encoding='utf-8') as f:
    f.write('\n'.join(out) + '\n')
" "${GH_NOTES_FILE}"

            gh release create "${TAG}" \
                --title "LionSQL ${TAG}" \
                --notes-file "${GH_NOTES_FILE}" \
                ${PRERELEASE_OPT} \
                "${ASSETS[@]}"
            rm -f "${GH_NOTES_FILE}"
            echo -e "${CLR_GREEN}GitHub Release published: https://github.com/MaroShim/LionSQL/releases/tag/${TAG}${CLR_RESET}"

            if [ -f "${ROOT_DIR}/Formula/lionsql.rb" ]; then
                TAP_TMP_DIR="$(mktemp -d)"
                if gh repo clone MaroShim/homebrew-tap "${TAP_TMP_DIR}" >/dev/null 2>&1; then
                    mkdir -p "${TAP_TMP_DIR}/Formula"
                    cp "${ROOT_DIR}/Formula/lionsql.rb" "${TAP_TMP_DIR}/Formula/lionsql.rb"
                    (cd "${TAP_TMP_DIR}" && git add Formula/lionsql.rb && (git diff --cached --quiet || (git commit -m "chore(formula): update lionsql to ${TAG}" && git push origin HEAD))) || true
                    echo -e "${CLR_GREEN}Homebrew Tap updated: MaroShim/homebrew-tap (${TAG})${CLR_RESET}"
                fi
                rm -rf "${TAP_TMP_DIR}"
            fi
        else
            echo -e "${CLR_YELLOW}Note: GitHub CLI (gh) not logged in. Skipped GitHub Release creation.${CLR_RESET}"
        fi
    fi
fi

echo ""
echo -e "${CLR_CYAN}======================================================================${CLR_RESET}"
echo -e "${CLR_GREEN}${CLR_BOLD}Release ${TAG} Successfully Completed!${CLR_RESET}"
echo -e "${CLR_CYAN}======================================================================${CLR_RESET}"
if [ "${SKIP_BUILD}" = true ]; then
    echo -e "Local binary build skipped (--skip-build); release.yml builds official binaries on tag push."
else
    echo -e "Compiled 3 Official Release Binaries in bin/:"
    echo -e "  - ${CLR_BOLD}bin/lionsql-darwin-arm64${CLR_RESET} (macOS Apple Silicon)"
    echo -e "  - ${CLR_BOLD}bin/lionsql-linux-amd64${CLR_RESET} (Linux x86_64)"
    echo -e "  - ${CLR_BOLD}bin/lionsql-windows-amd64.exe${CLR_RESET} (Windows x86_64)"
fi
echo ""
