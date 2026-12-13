# LionSQL v0.97.0 릴리즈 노트 (`notes/release_notes/RELEASE_NOTES_v0.97.0.ko.md`)

(English Release Notes: [RELEASE_NOTES_v0.97.0.md](https://github.com/MaroShim/LionSQL/blob/main/notes/release_notes/RELEASE_NOTES_v0.97.0.md))

> - **최초 작성일**: 2026-12-13
> - **릴리즈 예정일**: 2026-12-14
> - **릴리즈 버전**: `v0.97.0` (Logical Multi-DB Isolation, Enterprise App Parity, Durability & Parallel Partial Aggregation)
> - **마일스톤 주제**: **Model B 논리적 3계층 네임스페이스(`db.schema.table` & `USE <dbname>`), 10,000행 임계치 `DROP COLUMN` 및 테이블별 내구성/TTL, Redmine·Metabase·n8n·Docmost 호환성, Step 1-A 병렬 부분 집계, Invariant 12 AST 아키텍처 가드**

---

## 1. 릴리즈 하이라이트 개요

LionSQL `v0.97.0`은 `v0.96.0` 이후 누적된 144+ 커밋을 집약하여 **논리적 다중 DB 격리(Model B), 스토리지 진화 및 내구성 제어, 실서비스 OSS 앱 호환성, 결정적 파서/아키텍처 가드 강화**를 달성한 릴리즈입니다:

- **Model B 논리적 3계층 네임스페이스 (`Database.Schema.Table`) 및 Cross-DB 가드**:
  - Stage 1(`3833cc12`)·Stage 2(`33d5ae68`) 논리적 DB 격리(`__db_<dbname>_<schema>_<table>` 매핑)를 구현하고, `USE <dbname>` 세션 컨텍스트를 VDBE VM, PGWire Extended Query, `EXISTS`, DML 검증기 전반에서 일관되게 해석하도록 통합했습니다(`ef855d13`).
  - 단일 인스턴스 PGWire/TDS 다중 서비스 DB 격리 E2E를 검증했고(`3ec1f3d1`), Cross-DB 외래 키 시도는 표준에 맞춰 `Msg 1763` 에러로 차단했습니다(`35e8f17f`).

- **스토리지 스키마 진화, 테이블별 내구성, 행 TTL 및 파티셔닝**:
  - WiredTiger·MemEngine 공통으로 10,000행 임계치 `DROP COLUMN` 정책을 강제했고(`1a9b9c3a`), 활성 트랜잭션 내 `UPDATE` 직후 `DROP COLUMN` 재인코딩 시 발생하던 WiredTiger `-31800` 쓰기 충돌을 수정했습니다(`3e84af51`).
  - 테이블별 3단계 내구성(`SYNC_ALWAYS` / `SYNC_EVERY_SEC` / `MEMORY_ONLY`, `23f9b055`), `TTL_COLUMN` 자동 만료 스위퍼(`bc87bad5`), `ALTER TABLE SET (DURABILITY, TTL_COLUMN)`(`bd33b189`), `ALTER TABLE ... PARTITION BY`(`MaxPartitionsPerTable = 1024`, `74adeb99`, `86f6d045`)을 지원합니다.

- **엔터프라이즈 앱 및 방언 호환성 (Redmine, Metabase, n8n, Docmost, Outline, Plane)**:
  - PostgreSQL `tsvector` / `tsquery` / `ts_rank` 전문 검색과 `BEFORE` 트리거(`83c10054`), 다중 배열 `UNNEST`, JSON 경로 연산자(`#>` / `#>>`), `TIMESTAMPTZ` OID `1184` 및 `RawType` 보존(`08379d42`), 비UTC 로컬 타임존(KST 등)에서의 타임존 없는 날짜 리터럴 UTC 파싱 정규화(`a1d5b293`)를 반영했습니다.
  - Babelfish SLT 32개 스위트를 `DROP DATABASE` / DB 격리 기준으로 재하베스팅했고(`eda79baf`), 외부 Babelfish 호환 통과 기준을 `845` 이상으로 상향했습니다(`0746bb34`).

- **병렬 부분 집계(Step 1-A), HA 복제 및 휴리스틱 정리**:
  - `GatherIterator` 워커 로컬 전역 부분 집계 + VDBE-to-Volcano 대용량 집계 라우팅(`f3306324`)을 구현하고, 워커 기동 전 `AggregateIterator` 초기화 순서 데이터 레이스를 수정했습니다(`76645d52`).
  - `-auto-failover` 자기 자신 쿼럼 제외 및 split-vote 라이브락을 해결했고(`105c4e95`), WiredTiger 복제본 적용 LSN 영속화(`091df71b`)를 적용했습니다.
  - `proc.ParseQualifiedIdent`와 `pkg/sqlutil`로 문자열 SQL 휴리스틱을 제거하고, `sqlutil.CompileCachedRegex` 공용 캐시, `storage.ClassErrorf` / `NewClassSentinel` (`errors.Is`, `HEUR-ERR-SENTINEL-2`로 `TestArchGuard_NoNewErrorStringMatching` 허용 상한 0 달성, `3c08b269`), `go/ast` 기반 `[ARCH-GUARD]` 테스트 4종(`7e495efc`, `ae0df415`)을 구축했으며, `speckit-oracle` `rowsMatch`에 SQL Server `PAD SPACE` `GROUP BY` 정합성을 반영했습니다(`3d94af9d`).

---

## 2. 검증 요약 (Gate 0~6 및 10분 차등 퍼징)

- **Gate 0 / 0.2**: [`AUDIT_v0.97.0_CONSOLIDATED.ko.md`](https://github.com/MaroShim/LionSQL/blob/main/notes/reports/AUDIT_v0.97.0_CONSOLIDATED.ko.md) (미해결 P0 0건) 및 `.slt`/코퍼스 무변조 통과
- **Gate 1 / 1.1**: 전 패키지 단위 테스트, E2E 스위트, `[ARCH-GUARD]` AST 가드, `-race` Semantic Binder 및 `spec_defects` 통과
- **Gate 2**: Memory / WiredTiger 13-Domain 확장 스모크 및 `psql` 라이브 8종 명령 통과
- **Gate 3**: SQLLogicTest 40만+ 쿼리, `test/slt_proc` 1,289 스위트, DualEngine `spec_fuzz` 통과
- **Gate 4**: 32-Worker Chaos `-race` (`10,240 ops`), `kill -9` 크래시 복구(Memory/WiredTiger), Soak 테스트 통과
- **Gate 5**: TPC-C OLTP 벤치마크(`596,055.91 tpmC`, `22,145.30 TPS`, Abort `0.00%`) 통과
- **Gate 6 (1분 외부 오라클 차등 게이트)**:
  - **PG16** (`17,275 ops`): 통과율 `99.97%` (`val_mismatch=0`, `err_mismatch=0.03%`) — **PASS**
  - **SQL Server** (`10,624 ops`): 통과율 `99.97%` (`val_mismatch=0`, `err_mismatch=0.03%`) — **PASS**
- **10분 `-seed 0` 확장 차등 퍼징**:
  - **PG16** (`10m0.853s`, `164,296 ops`): 통과율 `99.96%` (`val_mismatch=0`, `err_mismatch=0.04%`) — **PASS**
  - **SQL Server** (`10m1.084s`, `107,949 ops`): 통과율 `99.77%` (`err_mismatch=0.02%`) — **PASS**
