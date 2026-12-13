# LionSQL v0.97.0 Pre-Release Dual-AI Adversarial Audit Report
(`notes/reports/AUDIT_v0.97.0_CONSOLIDATED.ko.md`)

> - **최초 작성일**: 2026-12-13
> - **최종 갱신일**: 2026-12-13
> - **감사 대상 릴리스**: `v0.97.0`
> - **감사 커밋 범위**: `v0.96.0..HEAD` (144 commits, 140 production Go files)
> - **감사 근거**: `./scripts/audit_diff.sh v0.96.0 HEAD v0.97.0` + `go/ast` `[ARCH-GUARD]` + `-race` 전수 검증 + GitHub Actions Dual-Engine CI
> - **상태**: 감사 완료 / P0 결함 0건 (Gate 0 PASS)

---

## 1. 감사 결과 요약

| 구분 | 건수 | 비고 |
| :--- | :---: | :--- |
| **P0 (Must Fix)** | 0건 | 릴리스 차단 결함 없음 |
| **P1 (Fix)** | 0건 | 릴리스 전 발견된 레이스/크래시/링크 결함 모두 수정 및 CI 통과 확인 (`76645d52`, `ae0df415`, `c0f325b4`) |
| **P2 (Defer)** | 6건 | 성능/휴리스틱 정리 후속 태스크로 `v0.98.0`에 이관 (`VDBE-EVALROWEXPR-ELIM-1`, `VDBE-VAR-SLOTS-1`, `HEUR-ERR-SENTINEL-2`, `HEUR-HASPREFIX-SLICE-2`, `HEUR-DOT-COMMA-SPLIT-1`, `HEUR-CATALOG-LEXER-1`) |

---

## 2. 주요 변경 영역 점검 (`v0.96.0..HEAD`)

1. **Logical 3-Tier Namespace (`Model B`) & Cross-DB 격리**
   - `USE <dbname>`, 3계층 식별자(`db.schema.table`), VDBE VM/Extended Query/EXISTS/DML 검증기 격리 및 Cross-DB FK `Msg 1763` 가드 확인.
2. **WiredTiger / 복제 / 내구성**
   - 활성 트랜잭션 내 `UPDATE` 후 `ALTER TABLE ... DROP COLUMN` 재인코딩 시 `-31800` 충돌 수정 (`AlterTableInTx`).
   - `-auto-failover` 쿼럼 자기 자신 제외(`filterRemotePeers`) 및 LSN 영속화(`SetAppliedLSN`).
3. **PGWire / TDS / 앱 호환성 (Redmine / Metabase / KST TZ)**
   - `TableScope.schemas[DisplayName]` 보존, `TIMESTAMPTZ` RawType 및 OID `1184` 매핑, 비UTC 로컬 타임존(KST) 날짜 리터럴 UTC 파싱 정규화.
4. **병렬 전역 부분 집계 (Step 1-A) & 데이터 레이스 수정**
   - `AggregateIterator.Open`에서 `GatherIterator` 워커 기동 전 `initAccumulatorNeeds()` 선행 초기화 및 워커 기동 후 `argColIdx` 재기록 차단(`76645d52`).
5. **Invariant 12 / 휴리스틱 정리 및 `[ARCH-GUARD]`**
   - `sqlutil.CompileCachedRegex` / `MatchPOSIXRegex` 공용화(`HEUR-REGEX-CACHE-1`), `storage.ClassErrorf` / `NewClassSentinel` + `errors.Is` 전환(`HEUR-ERR-SENTINEL-1`), `sqlutil.HasPrefixKeyword` 치환(`HEUR-HASPREFIX-KEYWORD-1`).
   - `audit_diff.sh` Invariant 12 경고 4건 중 3건은 `invariant12_arch_guard_test.go` 가드 테스트 자체 문자열이며, 1건(`pkg/planner/bounds.go:555`)은 기존 `allowlistMax` 범위 내 항목으로 확인됨.

---

## 3. 통합 결함 트리아지 매트릭스 (P0 / P1 / P2)

### P0 결함 (Must Fix Before Release)
*현재 P0 결함 없음.*

### P1 결함 (Fixed Before Release)
- [x] `AggregateIterator.Open` 병렬 부분 집계 `need*` / `argColIdx` 데이터 레이스 수정 (`pkg/execution/aggregate.go`, `TestWire_PG_CopyStream_LargeBatch_E2E -race` PASS)
- [x] 문서 링크 깨짐 43건 복구 (`TestMarkdownDocLinks` PASS)
- [x] `TestCBOJoinOrderOptimization_GreedyTenTables_SmallTableFirst` `-race` CI 타이밍 상한 조정 (`50ms` -> `100ms`, `Dual-Engine` CI PASS)

### P2 이관 항목 (`v0.98.0` 백로그)
- `VDBE-EVALROWEXPR-ELIM-1`, `VDBE-VAR-SLOTS-1`
- `HEUR-ERR-SENTINEL-2`, `HEUR-HASPREFIX-SLICE-2`, `HEUR-DOT-COMMA-SPLIT-1`, `HEUR-CATALOG-LEXER-1`
- `PERF-GATHER-LOCAL-PARTIAL-AGG-1` (Phase 3), `PERF-SCAN-AGG-ZEROALLOC-DECODE-1` (Phase 2)

---

## 4. 검증 내역
- [x] 바이너리 빌드 (`go build -tags wiredtiger -buildvcs=false -o bin/lionsql ./cmd/lionsql`)
- [x] 아키텍처 가드 4종 (`go test -tags wiredtiger -count=1 -v -run 'TestArchGuard' ./pkg/engine`)
- [x] 주요 수정 패키지 `-race` 테스트 (`sqlutil`, `storage/...`, `proc/...`, `execution`, `planner`, `engine`, `catalog/...`, `auth`, `backup`, `api`, `wire/...`)
- [x] `test/slt` 전체 `-race -timeout 40m` 단독 통과 (`2286.424s`)
- [x] `TestMarkdownDocLinks` 통과
- [x] GitHub Actions `Dual-Engine & NoREC Differential Fuzzing` 통과 (`c0f325b4`, `4m27s`)
