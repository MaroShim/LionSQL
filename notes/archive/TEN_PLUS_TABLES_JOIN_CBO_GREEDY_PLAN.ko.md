# 10+ 다중 테이블 조인 최적화 및 Cost-Based Greedy 아키텍처 설계서

> - **Status**: DONE (Archived)
(`notes/TEN_PLUS_TABLES_JOIN_CBO_GREEDY_PLAN.ko.md`)

> - **문서 상태**: Approved & Registered (Post-1.0 Backlog)
> - **작성일**: 2026-11-28
> - **관련 태스크**: `CBO-GREEDY-JOIN-MIN-CARD-1` (Planner, P1, Post-1.0)
> - **관련 불변식 규칙**: `[RULE:PlanPersistence]`, `[RULE:ContinuousBacklog]`, `[RULE:RadicalKISS]`, `[RULE:LatencyBudget]`, `[RULE:ZeroAllocation]`
> - **설계 목표**: 
>   - 10개 이상의 다중 테이블 조인 쿼리(대형 ERP/CRM, 복합 스타 스키마)에서 쿼리문 작성 순서(문맥 슬라이스 순서)에 따른 조인 순서 왜곡 원천 차단.
>   - 탐욕적 조인 탐색(`optimizeJoinOrderGreedy`) 루프에 **최소 비용/최소 중간 카디널리티(Min-Card)** 평가를 도입하여 중간 결과 폭발(Cartesian Explosion) 방지.
>   - 컴파일 시간 $O(N^2)$ 보장 (20개 테이블 조인도 컴파일 타임 20µs 이하 유지).

---

## 1. 개요 및 문제 분석

### 1.1 현행 2단계 조인 순서 최적화 아키텍처
LionSQL 플래너(`pkg/planner/planner.go`)는 조인할 테이블 개수($N$)에 따라 2단계 전략을 취하고 있다:
1. **$N \le 6$ (기준 테이블 포함 최대 7개 테이블)**:
   - **Selinger Dynamic Programming (DP)** (`optimizeJoinOrderDP`):
   - $2^6 = 64$개 상태 비트마스크 메모이제이션으로 모든 유효 Left-Deep 조인 트리를 전수 비교하여 수학적으로 완벽한 최적 순서를 탐색 (컴파일 < 2µs).
2. **$N \ge 7$ (8, 10, 15+ 다중 테이블)**:
   - 비트마스크 DP 상태 공간의 지수적 폭발($2^{10} = 1,024$, $2^{15} = 32,768$)을 차단하고 16ms 지연 예산(`[RULE:LatencyBudget]`)을 지키기 위해 **`optimizeJoinOrderGreedy`로 자동 폴백**.

### 1.2 현행 Greedy 알고리즘의 치명적 한계
현재 `optimizeJoinOrderGreedy`(`pkg/planner/planner.go:2881-2893`)는 다음과 같이 구현되어 있다:

```go
// 현행 pkg/planner/planner.go:2881
for idx, join := range remaining {
    rSchema := resolveRightSchema(join, rightSchemas)
    if oriented, ok := checkAndOrientJoinKeys(join, tables, rSchema, allSchemas); ok && oriented != nil && oriented.LeftKey != "" {
        if bestIdx == -1 || (oriented.Filter != "" && bestOriented.Filter == "") {
            bestIdx = idx
            bestOriented = oriented
            if oriented.Filter != "" {
                break // 필터가 있으면 후보들 간의 행 수/비용 비교 없이 즉시 채택!
            }
        }
    }
}
```

- **한계점**:
  1. **슬라이스 순서 의존성**: 연결 가능한 조인 후보 테이블들 중에서 단순히 `remaining` 슬라이스에 먼저 나타난 테이블(즉, 사용자가 SQL에 먼저 적은 순서)을 선택함.
  2. **비용 및 행 수 비교 부재**: 만약 연결 가능한 후보 중에 **10건짜리 작은 차원 테이블 A**와 **1,000,000건짜리 대형 팩트 테이블 B**가 있을 때, B가 쿼리에 먼저 적혀 있으면 B를 먼저 조인하여 중간 결과셋이 수백만 건으로 폭발함.
  3. **비정상적인 조인 지연**: 10+ 테이블 환경에서 잘못된 조인 순서로 인해 쿼리 실행 시간이 100배~1,000배 이상 지연될 수 있음.

---

## 2. 해결책: Cost-Based Min-Card Greedy (최소 비용 기반 탐욕법)

### 2.1 아키텍처 설계 (`[RULE:RadicalKISS]`)
복잡하고 컴파일 지연을 유발하는 유전 알고리즘(GEQO)이나 변환 규칙(Memo/Cascades)을 도입할 필요가 없다.
이미 LionSQL에 존재하는 순수 함수형 빌더인 **`buildSingleJoinNode`**를 Greedy 루프 내에서 후보 평가용으로 호출하여, **"조인 후 전체 비용(`candNode.TotalCost`)이 가장 낮은 후보"**를 선택하도록 개선한다.

```mermaid
flowchart TD
    subgraph CurrentGreedy [현행: 단순 슬라이스 순서 채택]
        C1["연결된 테이블 후보 3개 발견<br>(Table A: 100만 행, Table B: 50행, Table C: 1만 행)"]
        C1 --> C2["슬라이스 첫 번째인 Table A 채택"]
        C2 --> C3["중간 결과셋 100만 행 폭발 (수 초 지연)"]
    end

    subgraph CostBasedGreedy [개선: Cost-Based Min-Card 채택]
        N1["연결된 테이블 후보 3개 발견"]
        N1 --> N2["buildSingleJoinNode로 3개 후보 가상 평가 (0.3µs)"]
        N2 --> N3["Table B가 TotalCost 최소이므로 Table B 채택"]
        N3 --> N4["중간 결과셋 50행 유지 (1~2ms 초고속 완료)"]
    end
```

### 2.2 구체적 코드 변경 설계 (`pkg/planner/planner.go`)

`optimizeJoinOrderGreedy`의 내부 후보 선별 루프를 단 15줄로 교체한다:

```go
// 개선안: Cost-Based Min-Card Greedy
for len(remaining) > 0 {
    bestIdx := -1
    var bestOriented *JoinInfo
    bestCost := math.MaxFloat64

    // 1. Priority 1: Pick table with join keys connected to availableTables, minimizing TotalCost
    for idx, join := range remaining {
        rSchema := resolveRightSchema(join, rightSchemas)
        if oriented, ok := checkAndOrientJoinKeys(join, tables, rSchema, allSchemas); ok && oriented != nil && oriented.LeftKey != "" {
            candNode, _ := buildSingleJoinNode(currentNode, currentEstimatedRows, oriented, rightSchemas, rightStats, queryHints, q)
            if candNode != nil && (bestIdx == -1 || candNode.TotalCost < bestCost) {
                bestIdx = idx
                bestOriented = oriented
                bestCost = candNode.TotalCost
            }
        }
    }

    // 2. Priority 2: Pick candidate with LeftKey == "" (cross join), minimizing TotalCost
    if bestIdx == -1 {
        for idx, join := range remaining {
            rSchema := resolveRightSchema(join, rightSchemas)
            if oriented, ok := checkAndOrientJoinKeys(join, tables, rSchema, allSchemas); ok && oriented != nil {
                candNode, _ := buildSingleJoinNode(currentNode, currentEstimatedRows, oriented, rightSchemas, rightStats, queryHints, q)
                if candNode != nil && (bestIdx == -1 || candNode.TotalCost < bestCost) {
                    bestIdx = idx
                    bestOriented = oriented
                    bestCost = candNode.TotalCost
                }
            }
        }
    }

    // 3. Fallback: Pick first remaining as cross join
    if bestIdx == -1 {
        bestIdx = 0
        copyJ := *remaining[0]
        copyJ.LeftKey = ""
        copyJ.RightKey = ""
        copyJ.Type = "CROSS"
        bestOriented = &copyJ
    }

    join := bestOriented
    currentNode, currentEstimatedRows = buildSingleJoinNode(currentNode, currentEstimatedRows, join, rightSchemas, rightStats, queryHints, q)
    tables[strings.ToLower(cleanIdent(join.Table))] = true
    if join.Alias != "" {
        tables[strings.ToLower(cleanIdent(join.Alias))] = true
    }

    remaining = append(remaining[:bestIdx], remaining[bestIdx+1:]...)
}
```

---

## 3. 복잡도 및 성능 분석

1. **시간 복잡도**:
   - $N$개 조인에 대해 총 평가 횟수는 $\frac{N(N+1)}{2}$회.
   - $N = 10$일 때: 55회 평가 $\to$ 1회당 약 100ns 소요되므로 **총 컴파일 시간 약 5.5µs**.
   - $N = 20$일 때: 210회 평가 $\to$ **총 컴파일 시간 약 21µs**.
   - 16ms 지연시간 예산(`[RULE:LatencyBudget]`) 대비 **0.13% 미만**으로 완벽히 통제됨.
2. **공간 복잡도**:
   - `buildSingleJoinNode`는 기존 상태를 변이하지 않는 순수 계산 노드이므로 힙 메모리 할당이 거의 없음 (`0-Alloc`에 수렴).
3. **실행 최적화 효과**:
   - 인덱스 유무, 카탈로그 통계의 테이블 행 수(`RowCount`), 필터 선택도(`Selectivity`)가 모두 반영된 `candNode.TotalCost`가 최소인 테이블이 무조건 먼저 조인됨.
   - 작은 차원 테이블이 대형 팩트 테이블보다 먼저 조인되어 중간 카디널리티가 극소화됨.

---

## 4. 스프린트 태스크 등록 및 검증 계획

### 4.1 태스크 등록 (`[RULE:ContinuousBacklog]`)
- **태스크 ID**: `CBO-GREEDY-JOIN-MIN-CARD-1`
- **도메인**: `Planner`
- **우선순위**: `P1`
- **마일스톤**: `Post-1.0`
- **담당 파일**: `pkg/planner/planner.go`, `pkg/planner/cbo_join_test.go`
- **상태**: `PENDING`

### 4.2 단위 테스트 검증 계획
- `TestCBOJoinOrderOptimization_GreedyTenTables_SmallTableFirst` 작성:
  - 10개 테이블 ($N=9$ 조인, `MaxJoinDPThreshold = 6` 초과).
  - 100만 행 테이블 `t_big`을 SQL 조인문 가장 첫 머리에 배치.
  - 10행 테이블 `t_small`을 SQL 조인문 가장 끝에 배치.
  - 플래너 실행 결과 `t_small`이 `t_big`보다 먼저 결합되는지 플랜 트리 순서 검증.
