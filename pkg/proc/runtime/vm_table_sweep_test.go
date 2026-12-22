package runtime

import (
	"testing"

	"lionsql/pkg/proc"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

func TestRuntime_VDBE_FeatureSweep(t *testing.T) {
	eng := memengine.New()
	if err := eng.Open(t.TempDir()); err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = eng.Close() }()

	if err := eng.CreateTable(&storage.TableSchema{
		Name: "vdbe_sweep",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "tag", Type: storage.TypeVarChar},
		},
	}); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}

	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	defer func() { _ = sess.Close() }()

	pc := NewPlanCache()
	childSQL := `
CREATE PROCEDURE usp_sweep_child (@inVal INT, @outVal INT OUTPUT) AS
BEGIN
	SET @outVal = @inVal * 2;
	RETURN 77;
END`
	childProg, err := proc.Compile(childSQL)
	if err != nil {
		t.Fatalf("compile child: %v", err)
	}
	pc.PutByName("usp_sweep_child", childProg)

	exec := NewExecutor(pc)

	mainSQL := `
CREATE PROCEDURE usp_sweep_main (@seed INT) AS
BEGIN
	DECLARE @ret INT;
	DECLARE @doubled INT;
	DECLARE @errMsg VARCHAR(200);
	DECLARE @errNum INT;
	DECLARE @errSev INT;
	DECLARE @errState INT;
	DECLARE @errLine INT;
	DECLARE @errProc VARCHAR(100);

	EXEC @ret = usp_sweep_child @inVal = @seed, @outVal = @doubled OUTPUT;

	BEGIN TRANSACTION;
	INSERT INTO vdbe_sweep (id, tag) VALUES (1, 'keep');
	SAVE TRANSACTION sp1;
	INSERT INTO vdbe_sweep (id, tag) VALUES (2, 'discard');
	ROLLBACK TRANSACTION sp1;
	COMMIT TRANSACTION;

	DECLARE @rc INT;
	SET @rc = @@ROWCOUNT;
	DECLARE @tc INT;
	SET @tc = @@TRANCOUNT;

	DECLARE @cid INT;
	DECLARE @ctag VARCHAR(50);
	DECLARE @total INT;
	SET @total = 0;
	DECLARE cur CURSOR FOR SELECT id, tag FROM vdbe_sweep;
	OPEN cur;
	FETCH NEXT FROM cur INTO @cid, @ctag;
	WHILE @@FETCH_STATUS = 0
	BEGIN
		SET @total = @total + @cid;
		FETCH NEXT FROM cur INTO @cid, @ctag;
	END
	CLOSE cur;
	DEALLOCATE cur;

	BEGIN TRY
		RAISERROR('nonfatal %d', 10, 1, 5);
		THROW 50005, 'custom throw', 1;
	END TRY
	BEGIN CATCH
		SET @errNum = ERROR_NUMBER();
		SET @errMsg = ERROR_MESSAGE();
		SET @errSev = ERROR_SEVERITY();
		SET @errState = ERROR_STATE();
		SET @errLine = ERROR_LINE();
		SET @errProc = ERROR_PROCEDURE();
	END CATCH

	IF @doubled > 0
		GOTO done_lbl;
	SET @doubled = -1;
done_lbl:
	SELECT @ret AS ret, @doubled AS doubled, @total AS total, @errNum AS err_num, @errMsg AS err_msg, @tc AS tc, @rc AS rc;
END`

	prog, err := proc.Compile(mainSQL)
	if err != nil {
		t.Fatalf("Compile main: %v", err)
	}
	res, err := exec.Run(prog, "usp_sweep_main", map[string]any{"@seed": int64(21)}, sess)
	if err != nil {
		t.Fatalf("Run main: %v", err)
	}
	if res.RowCount() != 1 {
		t.Fatalf("expected 1 row, got %d", res.RowCount())
	}
}
