package engine

import (
	"strings"
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/proc"
	"lionsql/pkg/storage/wiredtiger"
)

func TestN8n_WorkerQueries_OutboxAndScheduler(t *testing.T) {
	eng := wiredtiger.New()
	if err := eng.Open(t.TempDir()); err != nil {
		t.Fatalf("open wiredtiger: %v", err)
	}
	defer eng.Close()

	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	sessID := "sess-n8n-worker"
	coord.SetSessionDialect(sessID, DialectPostgres)
	if _, err := coord.ExecuteSessionSQL(sessID, `CREATE TABLE workflow_publication_outbox (id INT PRIMARY KEY, "workflowId" VARCHAR(36), status VARCHAR(32), "updatedAt" TIMESTAMP)`); err != nil {
		t.Fatalf("create outbox: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, `CREATE TABLE scheduled_job (id VARCHAR(36) PRIMARY KEY, enabled BOOL, "nextRunAt" TIMESTAMP, "concurrencyLimit" INT)`); err != nil {
		t.Fatalf("create scheduled_job: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, `CREATE INDEX idx_scheduled_job_next_run ON scheduled_job ("nextRunAt")`); err != nil {
		t.Fatalf("create index scheduled_job: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, `INSERT INTO scheduled_job (id, enabled, "nextRunAt", "concurrencyLimit") VALUES ('j1', true, CURRENT_TIMESTAMP(3), 1)`); err != nil {
		t.Fatalf("insert scheduled_job: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, `CREATE TABLE scheduled_task (id VARCHAR(36) PRIMARY KEY, "jobId" VARCHAR(36), status VARCHAR(32), "runAt" TIMESTAMP, "leaseExpiresAt" TIMESTAMP, "claimedBy" VARCHAR(64), "leaseEpoch" INT)`); err != nil {
		t.Fatalf("create scheduled_task: %v", err)
	}

	t.Run("OutboxClaim_SubqueryForUpdateSkipLocked", func(t *testing.T) {
		q := `UPDATE "workflow_publication_outbox"
			SET "status" = 'in_progress', "updatedAt" = CURRENT_TIMESTAMP(3)
			WHERE "id" = (
				SELECT o."id" FROM "workflow_publication_outbox" o
				WHERE (
					o."status" = 'pending'
					AND NOT EXISTS (
						SELECT 1 FROM "workflow_publication_outbox" ip
						WHERE ip."workflowId" = o."workflowId" AND ip."status" = 'in_progress'
					)
				)
				OR (
					o."status" = 'in_progress'
					AND o."updatedAt" < CURRENT_TIMESTAMP(3) - make_interval(secs => 120)
				)
				ORDER BY o."id" ASC
				LIMIT 1
				FOR UPDATE SKIP LOCKED
			)
			RETURNING *`
		if _, err := coord.ExecuteSessionSQL(sessID, q); err != nil {
			t.Fatalf("outbox claim failed: %v", err)
		}
	})

	t.Run("SchedulerExecutor_CTE_ForNoKeyUpdateOfAliasSkipLocked", func(t *testing.T) {
		q := `WITH candidates AS (
			SELECT t."id", t."jobId", j."concurrencyLimit"
			FROM "scheduled_task" t
			INNER JOIN "scheduled_job" j ON j."id" = t."jobId"
			WHERE t."status" = 'pending'
				AND (j."concurrencyLimit" IS NULL OR EXISTS (
					SELECT 1 FROM "scheduled_job" guard
					WHERE guard."id" = j."id"
					FOR NO KEY UPDATE OF guard SKIP LOCKED
				))
			ORDER BY t."runAt"
			LIMIT 100
			FOR UPDATE OF t SKIP LOCKED
		)
		SELECT * FROM candidates`
		if _, err := coord.ExecuteSessionSQL(sessID, q); err != nil {
			t.Fatalf("scheduler executor CTE failed: %v", err)
		}
	})

	t.Run("SchedulerMaterializer_ConcatCastIntervalArithmetic", func(t *testing.T) {
		// Ensure CastExpr.String() preserves INTERVAL when planner serializes/re-parses predicates.
		expr, ok := proc.ParseExpr(`(18000 || ' milliseconds')::interval`)
		if !ok || expr == nil {
			t.Fatalf("ParseExpr failed")
		}
		if !strings.Contains(strings.ToUpper(expr.String()), "INTERVAL") {
			t.Fatalf("expected CastExpr.String() to preserve INTERVAL, got %q", expr.String())
		}
		rtExpr, rtOK := proc.ParseExpr(expr.String())
		if !rtOK || rtExpr == nil {
			t.Fatalf("round-trip ParseExpr(%q) failed", expr.String())
		}
		if ce, isCast := rtExpr.(*proc.CastExpr); !isCast || !ce.IsInterval {
			t.Fatalf("expected round-trip CastExpr.IsInterval=true for %q, got %#v", expr.String(), rtExpr)
		}

		// Re-parsing CastExpr.String() (CAST(... AS INTERVAL)) must preserve IsInterval.
		qRoundTrip := `SELECT "job"."id"
			FROM "public"."scheduled_job" "job"
			WHERE "job"."enabled" = true
				AND "job"."nextRunAt" IS NOT NULL
				AND "job"."nextRunAt" <= CURRENT_TIMESTAMP(3) + ` + expr.String()
		if _, err := coord.ExecuteSessionSQL(sessID, qRoundTrip); err != nil {
			t.Fatalf("scheduler materializer round-trip CAST(... AS INTERVAL) failed: %v", err)
		}

		q := `SELECT "job"."id"
			FROM "public"."scheduled_job" "job"
			WHERE "job"."enabled" = true
				AND "job"."nextRunAt" IS NOT NULL
				AND "job"."nextRunAt" <= CURRENT_TIMESTAMP(3) + (18000 || ' milliseconds')::interval
			ORDER BY "job"."nextRunAt" ASC
			LIMIT 100
			FOR UPDATE SKIP LOCKED`
		if _, err := coord.ExecuteSessionSQL(sessID, q); err != nil {
			t.Fatalf("scheduler materializer failed: %v", err)
		}
	})
}
