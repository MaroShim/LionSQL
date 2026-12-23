# WiredTiger 기본 테이블 정수 PK 순서 보존 바이너리 키(`key_format=u`) 전환 계획 (`v1.10.0`)

> 작성일: 2026-12-23
> Sprint ID: `ARCH-WT-INT-PK-BINARY-KEY-1` (`v1.10.0`, P2, Storage)
> 연계 과제: `ARCH-WT-INDEX-BINARY-KEY-1` ([WT_INDEX_BINARY_KEY_PLAN.ko.md](WT_INDEX_BINARY_KEY_PLAN.ko.md))
> 관련 파일: `pkg/storage/engine.go`, `pkg/storage/wiredtiger/wt_engine.go`, `pkg/storage/wiredtiger/wt_cursor.go`

---

## 1. 배경 및 문제점
현재 WiredTiger 기본 테이블(`.wt`)은 `wt_engine.go` (`CreateTableInTx` 등 3개 지점)에서 **`key_format=S,value_format=u`** 로 생성된다.
- 문자열 키(`key_format=S`)에서는 정수 PK가 문자열 사전순(`"10" < "2"`, `"-1" < "-2"`)으로 정렬된다.
- 이로 인해 `WHERE id BETWEEN 2 AND 10`, `WHERE id > 100`, `ORDER BY id` 같은 **정수 PK 범위 스캔 및 정렬 생략(Sort Elimination)** 시 B+Tree 물리 순서를 그대로 활용할 수 없고, 별도 정렬 또는 풀 스캔이 강제된다.
- 반면 보조 인덱스(`_idx_<Table>.wt`)는 이미 `key_format=u,value_format=u`를 사용하고 있으므로, 기본 테이블도 **`key_format=u`** 로 통일해 **정수 PK의 단조 순차 스캔과 범위 푸시다운**을 지원해야 한다.

---

## 2. 바이너리 PK 인코딩 규격 (`PKKeyCodecV2`)

`TableSchema` (`pkg/storage/engine.go`)에 `KeyCodecVersion int` (`json:"key_codec_version,omitempty"`, `0` = legacy `key_format=S`, `2` = binary `key_format=u`)를 추가한다.

1. **신규 테이블 생성 (`CreateTableInTx`)**:
   - `key_format=u,value_format=u`로 생성하고 `KeyCodecVersion = 2`를 부여한다.
2. **타입별 순서 보존 키 인코딩 (`EncodePrimaryKey`)**:
   - **단일 `TypeInt` PK (가장 흔한 핫패스)**:
     - 8바이트 big-endian: `uint64(v.IVal) ^ 0x8000000000000000`
     - `MinInt64`..`MaxInt64`가 바이트 단위 `memcmp`로 완벽히 단조 정렬된다(내부 `0x00` 포함 허용 — `key_format=u`는 길이 기반 바이너리).
   - **문자열 / 기타 단일 PK (`TypeVarChar`, `TypeUUID`, `TypeDateTime` 등)**:
     - 기존 문자열/정규화 바이트열 그대로 `[]byte`로 저장 (`key_format=u`에서 기존 사전순과 동일).
   - **복합 PK (향후 확장 대비)**:
     - 고정폭 컬럼은 고정 바이트, 가변폭 컬럼은 `0x00` 이스케이프 또는 구분자 규칙으로 `ARCH-WT-INDEX-BINARY-KEY-1`과 동일한 인코더를 재사용한다.
3. **커서 및 락 계층 정합성**:
   - `wt_engine.go`의 `Get`, `Insert`, `Update`, `Delete`, `Scan`, `ScanRange`, `ScanDesc`에서 `schema.KeyCodecVersion >= 2`일 때 `WT_ITEM` 바이너리 키 버퍼(`go_wt_cursor_*_raw` 등 CGo raw 키 API 재사용)를 사용한다.
   - `tryAcquireWriteLockLocked`의 `lockKey`는 `tableName + "\x00" + string(rawKeyBytes)`로 동일 트랜잭션 내 유일성을 유지한다.

---

## 3. 기존 DB 오픈 시 크래시-안전 마이그레이션 (`Engine.Open`)

기존 `v0.99.0` 이하에서 생성된 테이블(`KeyCodecVersion == 0`, `key_format=S`)은 서버 기동 시 자동 마이그레이션한다:
1. **비파괴 Copy-Then-Swap 방식**:
   - `KeyCodecVersion < 2`이고 `PK`에 `TypeInt`가 포함된 테이블(또는 전체 테이블을 `key_format=u`로 통일)에 대해 임시 테이블 `table:__mig_pk_<PhysicalName>` (`key_format=u,value_format=u`)를 생성한다.
   - 기존 `.wt` 파일을 순회하며 `EncodePrimaryKey`로 변환된 키와 기존 `TupleCodecV2` 바이트를 그대로 복사한다(레코드 재인코딩 불필요).
   - 보조 인덱스(`_idx_<PhysicalName>.wt`)가 존재하면 새 PK 포맷에 맞춰 함께 재구축(`ARCH-WT-INDEX-BINARY-KEY-1` 마이그레이션과 단일 패스로 통합 실행).
2. **원자적 커밋 및 정리**:
   - 복사 완료 후 `KeyCodecVersion = 2`를 반영한 `catalog.json`을 임시 파일 + atomic rename으로 갱신한 뒤, 기존 `.wt`를 drop하고 마이그레이션 테이블을 원본 `PhysicalName`으로 전환한다.
   - 마이그레이션 도중 크래시가 발생해도 원본 `.wt`와 `catalog.json`이 보존되어 재기동 시 안전하게 재시도된다(Idempotent).

---

## 4. 플래너 / 실행기 연계 (Sort Elimination & Range Scan)
- `KeyCodecVersion >= 2`인 정수 PK 테이블에서는 `WHERE id >= ? AND id <= ?`, `ORDER BY id [ASC|DESC] LIMIT k`가 추가 정렬 없이 `ScanRange` / `ScanDesc` 커서로 O(log N + k) 직접 실행될 수 있도록 플래너 힌트를 연결한다.

---

## 5. 검증 계획
1. **단위 테스트 (`pkg/storage/wiredtiger`)**: `MinInt64`, `-100`, `-1`, `0`, `1`, `2`, `10`, `MaxInt64` 삽입 후 `Scan`, `ScanRange(low, high)`, `ScanDesc` 순서가 정확한 수치 순서인지 검증.
2. **마이그레이션 테스트**: `key_format=S` 레거시 픽스처를 `Open()`으로 열어 `KeyCodecVersion == 2`로 무손실 변환되고, 중간 크래시 시뮬레이션 후 재오픈 시 멱등 복구되는지 검증.
3. **동시성 & 레이스 검증**: `go test -tags wiredtiger -race ./pkg/storage/wiredtiger/... ./pkg/engine/...` 및 `crashtest` 통과 확인.
