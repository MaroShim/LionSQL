# LionSQL v0.99.3 릴리즈 노트

> - **릴리즈 일자**: 2027-01-02
> - **릴리즈 버전**: `v0.99.3`
> - **기준 커밋**: `f35720a2` (`v0.99.2` 이후 57개 커밋)

---

## 1. 릴리즈 하이라이트

LionSQL `v0.99.3`은 차분 오라클 호환성 강화, 네이티브 fuzz 내성 확보, 적대적 감사 결함 완치, 마이그레이션 관측성 추가에 초점을 맞춘 릴리즈입니다.

1. **정확한 `DECIMAL`/`NUMERIC` 와이어 인코딩 및 스키마 기반 타입 전파 (`ADR-040`)**:
   - TDS 128비트 `TypeDecimalN`/`TypeNumericN` 인코딩 구현 및 서브쿼리·CTE·뷰·`ABS`/`NULLIF`/`COALESCE`/`OUTPUT` 스키마 메타데이터 전파 (`522cd17e`, `cf92a0fc`, `5555f876`).
   - PGWire `CAST(... AS SMALLINT|BIGINT)`, `SUM`/`COALESCE`, 정수 연산 OID 정밀화 (`1d32bf83`, `b12f0e69`).
   - `float64` -> `int64` 축소 변환을 가드하는 **Invariant 20** 추가 (`8f35fe56`).
   - `CheckTsqlNumericCoercion`에서 8,000바이트 초과 비숫자 문자열의 암묵 변환 시 SQL Server 2022와 동일하게 `Msg 8152`(truncation) 반환 (`80cdd963`).
2. **네이티브 Go Fuzz 타깃 20종 및 실결함 수정 (`ADR-042`)**:
   - API, 인증, 가상 카탈로그, CDC, 실행, 플래너, Pratt/ANTLR 파서, `sqlutil`, 스토리지 코덱, WAL 재생, PGWire, TDS 전반에 20개 `func Fuzz*` 타깃 및 `scripts/run_native_fuzz.sh` 추가 (`b6b3a632`).
   - fuzz가 발굴한 실결함 수정: `ParseFilter` 단일 `!`/`&`/`|` 무한 루프(`681a05f4`), `ParseCTEs` 후행 `AS` 패닉(`251fe126`), `ParseCTEs` 잘못된 UTF-8 바이트 오프셋 패닉(`7f86f1de`).
3. **적대적 감사 18건 완치 (`v0.99.2..HEAD`)**:
   - WiredTiger, 엔진, proc, 플래너, PGWire, TDS 전반의 18건 감사 결함 패치(`df49b8e9`) 및 회귀 테스트 추가(`6072f39b`).
   - PK 이동 데드락 방지(`99d62de5`), DDL 세이브포인트 롤백 메타데이터 처리(`5aa5a0f0`), 재기동 시 UDF/트리거 하이드레이션(`469b2a16`, `847daf64`), `docmost` PL/pgSQL 스텁 폴백(`44cb8835`).
4. **Opt-in 호환성·변환 폴백 추적 (`OBS-COMPAT-TRACE-1`, `ADR-041`)**:
   - 기본 비활성 시 `atomic.Bool` 로드 1회 no-op인 4종 카운터(`antlr_fallback`, `plpgsql_stub`, `pg_trigger_rewrite`, `dml_slow_fallback`)와 `-dev` `[COMPAT-TRACE]` 로그 추가 (`8394e9d1`).
5. **아키텍처 문서 및 릴리즈 체크리스트 정비**:
   - `doc/ADR.md`에 `ADR-033` ~ `ADR-052`를 시간순으로 반영하고, `doc/RELEASE_AUTOMATION_GUIDE*.md`에 태그 직전 ADR 동기화 점검 항목을 추가 (`01088a21`).

---

## 2. 검증 결과 요약 (`93e7d144`)

- **Gate 0.2 (오라클 무결성)**: PASS (`*.slt` 및 corpora 무변경)
- **Gate 1 (패키지, E2E, `spec_defects`)**: 43/43 PASS (`1m51s`)
- **Gate 2 / 2B (Smoke & UAT)**: `memory` 13/13, `wiredtiger` 13/13, `uat_100.sh`, `uat_extended.sh` PASS
- **Gate 3 (SLT & Fuzz)**: SQLLogicTest 90/90 (`380,184` queries), `slt_proc`, DualPath, `spec_fuzz 5s` (`1,172` queries, 0 불일치)
- **Gate 4 (Chaos, Crash, Soak)**: `TestTxRigor_` (`-race`), `crashtest` `memory` 3/3 (`4,346` tx) / `wiredtiger` 3/3 (`4,353` tx), `soaktest 5s` (0 err)
- **Gate 5 (TPC-C)**: `memory` `1,008,723 tpmC` / `37,401 TPS` (0 abort), `wiredtiger` `878,805 tpmC` / `32,634 TPS` (0 abort)
- **Gate 6 (라이브 PG16 & MSSQL 오라클)**: PG16 `99.97%` (`-seed -1`) / `99.73%` (`-seed 0`), MSSQL `99.97%` (`-seed -1`) / `99.99%` (`-seed 0`)
- **Gate 7 (실제 Docker 앱)**: 17/17 PASS, 0 FAIL (`154.5s`)
- **네이티브 Go Fuzzing**: 20/20 타깃 PASS
- **GitHub Actions**: `Nightly 6-Gate Release Verification` (`53227034022`), `Dual-Engine & NoREC`, `Static Bug Review` 전부 `success`
