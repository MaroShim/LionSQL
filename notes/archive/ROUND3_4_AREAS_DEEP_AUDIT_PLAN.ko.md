# LionSQL 3차 4대 핵심 고위험 영역 심층 감사 및 완치 계획서 (`ROUND3_4_AREAS_DEEP_AUDIT_PLAN.ko.md`)

## 1. 개요 및 목적
1차 5대 핵심 영역(트랜잭션, 보조 인덱스, 볼케이노 스필, 와이어 단선, 카탈로그 동시성) 및 2차 4대 고위험 시스템(커넥션 풀 오염, 플랜 캐시 DDL 무효화, 쇼트서킷 패일세이프, TDS 어텐션 레이스) 감사를 성공적으로 완수한 데 이어, 엔진의 복잡한 런타임 루프, 캐시 메모리 안전성, 비동기 스트리밍, 수치 연산 경계면에서 발생할 수 있는 **3차 4대 고위험 시스템 결함**을 선제적으로 발굴하고 완치합니다.

본 감사는 동일하게 단일 세션 내 **Dual-AI 2중 적대적 분석(Antigravity Systems Lens × Claude Adversarial Lens)**을 적용하며, 발굴된 모든 취약점은 **엄격한 TDD Red-Green (실패 재현 테스트 ➔ 최소 패치 ➔ Race Sweep ➔ 커밋)** 파이프라인으로 무결성을 검증합니다.

---

## 2. 3차 4대 심층 감사 대상 영역 및 완치 결과

### 영역 1: 재귀 CTE MAXRECURSION 컨텍스트 안전성 및 무한 루프 협력적 취소 방어 (`AUDIT-CTE-RECURSION-CONTEXT-GUARD-1`) [완료]
- **타겟 패키지**: `pkg/engine` (`sqlexec_explain.go`, `cte_recursion_audit_test.go`)
- **감사 결과 및 발굴 결함**:
  1. `parseMaxRecursion`이 `FindTopLevelKeyword` 실패 시 `strings.Index(strings.ToUpper(sql), "MAXRECURSION")`로 폴백하여, 문자열 리터럴(`'MAXRECURSION 0'`) 내부를 오인식해 `maxRecursion`을 0으로 변질시키고 무한 루프를 유발하는 Invariant 12 결함 발굴.
  2. `for iter := 0; ; iter++` 재귀 루프 내부에서 `cs.QueryCtx.Done()` 협력적 취소([RULE:CooperativeAbort]) 검사가 누락되어 있어, 클라이언트가 Attention 패킷을 보내거나 세션이 타임아웃되어도 루프가 중단되지 않고 영구 실행되는 문제 발굴.
  3. `maxRecursion == 0` 지정 시 SQL Server 표준 상한(최대 32,767) 없이 비의도적 무한 루프로 인한 OOM 유발 위험 발굴.
- **완치 조치**:
  - `parseMaxRecursion`에서 최상위 `OPTION` 키워드 및 `sqlutil.FindMatchingParen`을 통해 `OPTION (...)` 힌트 내부만 엄격히 파싱하도록 격리.
  - `maxRecursion == 0`은 SQL Server 명세에 따라 상한 32,767로 정규화([RULE:BoundedRecursion]).
  - `for iter := 0; ; iter++` 루프 진입부마다 `cs.CancelRequested` 및 `cs.QueryCtx.Done()` 검사를 추가하여 즉각적인 협력적 취소 보장.
- **검증**: `pkg/engine/cte_recursion_audit_test.go` 작성, 100% PASS with `-race`.
- **커밋**: `5fe2713d`

### 영역 2: JSON DOM 캐시 슬라이스 경계 방어 및 배열 경로 수정 무결성 (`AUDIT-JSON-CACHE-BOUNDS-PATH-MUTATION-1`) [완료]
- **타겟 패키지**: `pkg/storage` (`json.go`), `pkg/proc` (`builtins_json.go`)
- **감사 결과 및 발굴 결함**:
  1. `pkg/storage/json.go`의 `globalDOMCache.put` FIFO 캐시 퇴거 시 `c.keys = c.keys[evictCount:]` 슬라이스 연산이 `len(c.keys) < evictCount` 상황에서 방어 검사 없이 실행되어 `runtime error: slice bounds out of range` 패닉([RULE:DefensiveIndexing]) 유발 취약점 발굴.
  2. `pkg/proc/builtins_json.go`의 `modifyJSONByPath`(`JSON_MODIFY`)가 객체(`map[string]any`)만 지원하고 루트가 배열(`[]any`)인 경우 수정을 무시하거나, `$[1]`, `$.tags[0]`와 같은 배열 인덱스 접근 경로를 키 이름 문자열(`"tags[0]"`)로 오인식하여 배열 요소를 변경하지 못하는 결함 발굴.
- **완치 조치**:
  - `globalDOMCache.put`에서 `evictCount > len(c.keys)` 경계 검사를 추가하여 슬라이스 범위 초과 패닉 원천 차단.
  - `storage.ParsePathSegments`를 정규화하여 `pkg/proc`과 공용화하고, 재귀적/반복적 경로 변경기(`modifyJSONRecursive`)를 구현하여 루트 배열, 중첩 배열 인덱싱, 요소 삭제(`NULL`), 추가(`APPEND`) 완벽 지원.
- **검증**: `pkg/storage/json_audit_test.go`, `pkg/proc/json_modify_audit_test.go` 작성, 100% PASS with `-race`.
- **커밋**: `e3eef7ab`

### 영역 3: CDC 스트리머 버퍼 포화 시 무음 유실 방지 및 아웃박스 타이머 누수 (`AUDIT-CDC-SUBSCRIBER-BUFFER-SATURATION-1`) [완료]
- **타겟 패키지**: `pkg/cdc` (`streamer.go`, `outbox.go`, `outbox_sinks.go`)
- **감사 결과 및 발굴 결함**:
  1. `Streamer.OnWALRecord`에서 구독자 채널 버퍼 포화 시 `default:` 분기로 이벤트를 완전히 침묵 탈락(Silent Drop)시키는 문제([RULE:ExplicitError]). 유실 여부를 확인할 카운터가 전혀 없었음.
  2. `OutboxDispatcher.dispatchLoop` 재시도 루프 내부에서 `time.After(d.config.MaxBackoff)`를 호출하여 브로커 장애 지속 시 타이머 고루틴 및 힙 메모리가 지속 누수되는 문제([RULE:DeterministicTesting]).
  3. `WebhookSink.Publish` 및 `KafkaRESTSink.Publish`에서 HTTP 2xx 응답 수신 후 `resp.Body`를 드레인하지 않아 TCP 연결 재사용(HTTP Keep-Alive)이 차단되고 소켓 고갈이 일어나는 문제([RULE:HandleHygiene]).
- **완치 조치**:
  - `Streamer` 및 `subscriber`에 `droppedCount atomic.Int64` 및 `DroppedCount() int64` 메서드를 확충하여 버퍼 포화 시 누락 건수를 원자적으로 기록.
  - `OutboxDispatcher` 재시도 루프를 `time.NewTimer`와 `timer.Stop()`으로 교체하여 타이머 누수 완벽 제거.
  - `WebhookSink` 및 `KafkaRESTSink`에 `io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))` 드레인 로직을 추가하여 HTTP Keep-Alive 보장.
  - `duckdb_snapshot_checkpoint_test.go`의 동시성 데이터 레이스를 `safeRecorder`로 동기화.
- **검증**: `pkg/cdc/cdc_saturation_audit_test.go` 작성, 100% PASS with `-race`.
- **커밋**: `5822c15e`

### 영역 4: 볼케이노 Decimal 모듈로 및 LIKE 대괄호 와일드카드 패일세이프 (`AUDIT-LIKE-BRACKET-DECIMAL-MODULO-FAILSAFE-1`) [완료]
- **타겟 패키지**: `pkg/execution` (`eval.go`), `pkg/storage` (`decimal.go`), `pkg/sqlutil` (`like.go`)
- **감사 결과 및 발굴 결함**:
  1. `pkg/execution/eval.go`의 Decimal 이항 연산자 평가에서 `proc.TokenPercent`(`%`)가 누락되어, Decimal 모듈로 연산(`10.5 % 3.0`) 수행 시 에러나 결과 없이 `nil, false`로 침묵 실패하는 결함 발굴.
  2. `storage.Decimal`에 `Mod` 연산자 메서드가 부재하여 고정밀 모듈로 계산 불가 및 0으로 나누기 검증 부재.
  3. `pkg/sqlutil/like.go`의 `matchBracket`에서 닫히지 않은 대괄호(`'['`)를 만났을 때 `false, pIdx, true`를 반환하여 선행 `%`가 존재할 경우 불필요한 백트래킹 루프가 반복되고 `"[abc"` 패턴이 리터럴 `"[abc"`와도 매칭되지 않던 결함 발굴.
- **완치 조치**:
  - `storage.Decimal`에 `Mod(other Decimal) (Decimal, error)` 메서드를 구현하여 `new(big.Int).Rem` 기반 정확한 스케일 정렬 모듈로 연산 및 `ErrDivisionByZero` 패일세이프 확립.
  - `pkg/execution/eval.go`에 `proc.TokenPercent` Decimal 분기를 추가하여 런타임 수식 평가 완료.
  - `pkg/sqlutil/like.go`의 `matchBracket`에서 닫히지 않은 대괄호 감지 시 `isBracket = false`를 반환하여 리터럴 `'['` 매칭으로 정상 폴백하도록 방어.
- **검증**: `pkg/execution/decimal_modulo_audit_test.go`, `pkg/sqlutil/like_audit_test.go` 작성, 100% PASS with `-race`.
- **커밋**: `27fe94a2`

---

## 3. 다차원 검증 기법 (Dual-AI 4대 축 통합 실행 결과)

| 검증 축 | 기법 및 도구 | 주요 실행 결과 |
| :--- | :--- | :--- |
| **축 1: 정적 불변식 추적** | AST/콜그래프 분석, 정적 락 DAG 추적 | CTE 재귀 루프 취소 전파 경로, JSON 캐시 퇴거 슬라이스 인덱스 경계 분석 완료 |
| **축 2: 적대적 결함 주입** | 리터럴 오염 주입, 소켓 백프레셔, 퍼징 | `'MAXRECURSION 0'` 리터럴 쿼리, CDC 버퍼 포화 스트레스, 닫히지 않은 LIKE 브래킷 전수 검증 |
| **축 3: 동적 하네스 실측** | `go test -race`, 동시성 하네스 | 고동시성 환경 레이스 컨디션 0건 확인, 순수 메모리 파이프 기반 무결점 통과 |
| **축 4: 전수 TDD Red-Green 완치** | 엄격한 Red-Green 파이프라인 | 4대 영역 전수 실패 재현 테스트(RED) 작성 ➔ 최소 단위 패치 ➔ 성공(GREEN) ➔ 3-Stage Pipeline Commit |

---

## 4. 최종 스프린트 태스크 상태 (Dual-Sync 완결)

- [x] `AUDIT-CTE-RECURSION-CONTEXT-GUARD-1` (DONE, commit `5fe2713d`)
- [x] `AUDIT-JSON-CACHE-BOUNDS-PATH-MUTATION-1` (DONE, commit `e3eef7ab`)
- [x] `AUDIT-CDC-SUBSCRIBER-BUFFER-SATURATION-1` (DONE, commit `5822c15e`)
- [x] `AUDIT-LIKE-BRACKET-DECIMAL-MODULO-FAILSAFE-1` (DONE, commit `27fe94a2`)
