# LionSQL v0.98.0 듀얼 AI 적대적 감사 통합 리포트 (`AUDIT_v0.98.0_CONSOLIDATED.ko.md`)

> - **감사 일시**: 2026-12-17
> - **대상 범위**: `v0.97.0 -> HEAD` (`scripts/audit_diff.sh v0.97.0 HEAD v0.98.0`, 프로덕션 Go 파일 162건, diff 22,252줄)
> - **감사 프로토콜**: [`doc/RELEASE_AUDIT_PROTOCOL.ko.md`](../../doc/RELEASE_AUDIT_PROTOCOL.ko.md) (4대 점검 축: 자원/동시성, 경계값/산술, 예외/Fail-Closed, 인터페이스/불변식)
> - **최종 판정**: **PASS** (미해결 P0 0건, P1 1건 및 P2 5건 전량 패치·회귀 테스트 검증 완료)

---

## 1. 감사 결과 요약

| 심각도 | 발견 건수 | 해결 건수 | 미해결 | 비고 |
| :--- | :---: | :---: | :---: | :--- |
| **P0 (Critical)** | 0 | 0 | **0** | 치명적 보안/데이터 손실/패닉 결함 없음 |
| **P1 (High)** | 1 | 1 | **0** | 공유 `PlanNode` 변이 데이터 레이스 수정 완료 |
| **P2 (Medium)** | 5 | 5 | **0** | 경계값, Invariant 12, 루프 조기 탈출, 버퍼 포화 정리 완료 |

---

## 2. 발견 및 조치 내역 (전량 해결)

### P1 (High)
- [x] **P1-01: `ExecutePreparedSelectPlan` / `buildExecutorRecursive` 공유 `PlanNode` 변이 데이터 레이스**
  - **위치**: `pkg/execution/builder.go` (`case planner.NodeLimit`)
  - **원인**: `ExecutePreparedSelectPlan`이 캐시된 `prep.Plan`을 클론 없이 공유 전달하는 상태에서 `buildExecutorRecursive`가 `plan.Children[0].SortLimit = k`를 제자리(in-place) 수정해 동시 실행 시 데이터 레이스 위험이 있었음.
  - **조치**: `plan` 노드 변이를 제거하고, 생성된 지역 `SortIterator` / `ProjectionIterator.child.(*SortIterator)` 인스턴스에 `SetLimit(k)`를 적용.
  - **회귀 테스트**: `pkg/execution/audit_v098_regression_test.go` (`TestAuditV098_NodeLimit_DoesNotMutateSharedPlan`, `-race` PASS).

### P2 (Medium)
- [x] **P2-01: Arrow Codec `coerceInt64`의 `NaN` / `Inf` / `int64` 범위 가드 누락**
  - **위치**: `pkg/cdc/arrow_codec.go` (`coerceInt64`)
  - **조치**: `math.IsNaN(v) || math.IsInf(v, 0) || v < float64(math.MinInt64) || v >= float64(math.MaxInt64)` 시 `0, false` 반환.
  - **회귀 테스트**: `pkg/cdc/audit_v098_cdc_test.go` (`TestAuditV098_CoerceInt64_NaNInf`, `-race` PASS).

- [x] **P2-02: `execSysColumnsJoinedWithTypes`의 `strings.Contains` SQL 휴리스틱 (Invariant 12 위반)**
  - **위치**: `pkg/catalog/virtual/mssql.go`, `pkg/catalog/virtual/catalog_lexer.go` (`hasSysTypesTAlias`)
  - **조치**: `inspectCatalogSQL(sql).tokens` 및 `proc.ParseQualifiedIdent` 기반 토큰 검사로 치환해 문자열 리터럴·주석 오염 차단.
  - **회귀 테스트**: `pkg/catalog/virtual/audit_v098_virtual_test.go` (`TestAuditV098_HasSysTypesTAlias`, `-race` PASS).

- [x] **P2-03: `IndexScanIterator.NextChunk` `pkRangeMode` `math.MaxInt64` / `math.MinInt64` 래핑**
  - **위치**: `pkg/execution/scan.go` (`IndexScanIterator.NextChunk`)
  - **조치**: `RawPKRangeBatcher` 경로(`int64(doneKeys) >= rem`) 및 `GetRows` 경로(`s.pkRangeCur == s.pkRangeEnd`)에서 오버플로 전 `s.eof = true`로 종료.

- [x] **P2-04: `WindowIterator.computeWindowAggregate` `evalErr` 조기 반환 데드 코드**
  - **위치**: `pkg/execution/window.go` (`computeWindowAggregate`)
  - **조치**: 5개 `FILTER` 루프에서 `if w.evalErr != nil { return }` 검사를 `continue` 이전으로 이동.

- [x] **P2-05: `memengine.notifyWALHook` 포화 시 구(stale) `pendingHooks` 미정리**
  - **위치**: `pkg/storage/memengine/memengine.go` (`notifyWALHook`)
  - **조치**: `len(e.pendingHooks) >= maxPendingWALHooks` 도달 시 `k < rec.LSN` 엔트리를 정리해 버퍼 포화 상태가 영구 지속되지 않도록 수정.
  - **회귀 테스트**: `pkg/storage/memengine/audit_v098_walhook_test.go` (`TestAuditV098_WALHook_SaturatedBufferDeletesStale`, `-race` PASS).

---

## 3. 추가 릴리즈 전 검증 (`TEST-OCC-FLAT-4`, `GA-VALID-3`)
- **`TEST-OCC-FLAT-4` (Flat 모드 소크 & 가변 길이 UPDATE 단편화/AOF 컴팩션)**:
  - `LIONSQL_SOAK_DURATION=60s go test -v -race -run TestCompact_VarLenUpdateFragmentationAndSoak ./pkg/storage/memengine`: **PASS** (`60.13s`, 데이터 레이스 0건)
- **`GA-VALID-3` (연동 앱 E2E 스모크: Gitea, Metabase, WikiJS, Vaultwarden, Casdoor, GoCD, Umami, Woodpecker, Vikunja)**:
  - `go test -tags wiredtiger ./test/e2e/...`: **PASS** (`test/e2e` `1.793s`, `test/e2e/services` `1.721s`, `test/e2e/tools` `1.550s`)
