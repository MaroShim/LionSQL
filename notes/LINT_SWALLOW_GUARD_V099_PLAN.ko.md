# 무음 에러 삼킴(`nilerr` / `errcheck` / `ArchGuard`) 전역 차단 계획 (`v0.99.0`)

- **Task ID**: `HARDEN-LINT-SWALLOW-V099-1`
- **Target Milestone**: `v0.99.0`
- **Priority**: `P1` (최우선 트랙)
- **Goal**: `.github/workflows/ci-lint.yml`, `.golangci.yml`, `pkg/engine/arch_guard_test.go`의 3가지 검사 틈을 메워 레포 전역에서 무음 에러 삼킴(`nilerr`, `_ = fn()`, 미검사 `error`) 재유입을 영구 차단한다.

---

## 1. 현황 및 3가지 검사 틈

1. **`ci-lint.yml`의 `only-new-issues: true` (`#1`)**
   - `.golangci.yml`에 `nilerr`가 이미 활성화되어 있으나 CI가 `only-new-issues: true`로 동작해 기존 `nilerr` 19건(`dml_validator.go`, `prepared_select.go`, `prepared_dml.go`, `sqlexec_prepare.go`, `sqlexec_jdbc_metadata.go`, `sqlexec_select.go`, `cte_lowering.go`)이 그대로 통과하고 있음.
2. **`errcheck` 린터 미활성화 (`#2`)**
   - `_ = scope.Register(...)`, `rows, _ := s.catalog.ListTables()`, `getTable(...)` 등 `error` 반환값을 버리는 호출을 린터가 검출하지 못함.
3. **`TestArch_NoSwallowedErrors` 검사 범위 제한 (`#3`)**
   - `pkg/engine/arch_guard_test.go:161-214`가 RHS가 `err` 식별자인 경우(`_ = err`)만 검사해 `_ = fn(...)` / `val, _ := fn(...)`를 놓치고 있으며, 대상 패키지도 `./`, `../ast`, `../planner`, `../execution`, `../storage/memengine`, `../storage/wiredtiger`로 한정됨(`pkg/proc`, `pkg/proc/runtime`, `pkg/auth`, `pkg/wire`, `pkg/catalog` 누락).

---

## 2. 단계별 실행 계획

### Step 1 (`#1`): 기존 `nilerr` 19건 정리 및 CI 전역 강제
1. `cte_lowering.go:475`, `dml_validator.go:42`, `prepared_dml.go:83,89`, `prepared_select.go:155..251`, `sqlexec_jdbc_metadata.go:125,194,249`, `sqlexec_prepare.go:646`, `sqlexec_select.go:2544,2557` 등 기존 `nilerr` 19건을 Red-Green TDD로 정리(폴백이 정당한 곳은 에러 래핑/명시적 분기로 대체).
2. `golangci-lint run --enable-only=nilerr ./...`가 `0 issues`가 되면 `.github/workflows/ci-lint.yml`에 전체 레포 대상 `nilerr` 전용 게이트 추가(및 `ineffassign` 16건 정리 후 `only-new-issues: false` 전환 검토).

### Step 2 (`#2`): `errcheck` 단계적 활성화 (`.golangci.yml`)
1. `.golangci.yml`에 `errcheck`를 활성화하고, 관례적 정리 호출(`(*database/sql.Rows).Close`, `tx.Rollback`, `io.Closer.Close`, `fmt.Fprint*`, `os.Remove*`)에 대한 합리적 `exclude-functions` 구성.
2. 핵심 패키지(`pkg/engine`, `pkg/planner`, `pkg/storage`, `pkg/auth`, `pkg/wire`)부터 잔여 `errcheck` 위반을 정리해 `0 issues` 달성.

### Step 3 (`#3`): `TestArch_NoSwallowedErrors` 확장 (`pkg/engine/arch_guard_test.go`)
1. 검사 패키지 목록에 `../proc`, `../proc/runtime`, `../auth`, `../wire`, `../catalog` 추가.
2. `_ = err`뿐 아니라 `_ = call()` / `_, _ = call()` 중 `error`를 반환하는 호출(명시적 allowlist 제외, `go/types` 또는 `packages.Load` 기반)까지 AST/타입 검사로 차단.

---

## 3. 검증 계획 (`[RULE:PipelineVerification]`)

1. `golangci-lint run ./...` (`nilerr` + `errcheck` 포함 `0 issues`)
2. `go test -tags wiredtiger -race ./pkg/engine -run TestArch_`
3. `go test -tags wiredtiger -p 2 ./...` 100% PASS
