package proc

import "lionsql/pkg/ast"

// AST type aliases for seamless backwards compatibility ([REFAC-CODEBASE-MODULAR-ARCHITECTURE-1]).
type (
	Node                     = ast.Node
	Expr                     = ast.Expr
	BaseExpr                 = ast.BaseExpr
	Statement                = ast.Statement
	LiteralExpr              = ast.LiteralExpr
	VariableExpr             = ast.VariableExpr
	ColumnRefExpr            = ast.ColumnRefExpr
	BinaryExpr               = ast.BinaryExpr
	UnaryExpr                = ast.UnaryExpr
	CastExpr                 = ast.CastExpr
	CreateProcStmt           = ast.CreateProcStmt
	CreateFunctionStmt       = ast.CreateFunctionStmt
	CreateTriggerStmt        = ast.CreateTriggerStmt
	ParamDef                 = ast.ParamDef
	BlockStmt                = ast.BlockStmt
	DeclareStmt              = ast.DeclareStmt
	DeclareTableStmt         = ast.DeclareTableStmt
	SetStmt                  = ast.SetStmt
	SetOptionStmt            = ast.SetOptionStmt
	IfStmt                   = ast.IfStmt
	WhileStmt                = ast.WhileStmt
	ReturnStmt               = ast.ReturnStmt
	PrintStmt                = ast.PrintStmt
	ProcError                = ast.ProcError
	RaiseErrorStmt           = ast.RaiseErrorStmt
	TxAction                 = ast.TxAction
	TxStmt                   = ast.TxStmt
	SelectIntoStmt           = ast.SelectIntoStmt
	InsertStmt               = ast.InsertStmt
	UpdateAssignment         = ast.UpdateAssignment
	UpdateStmt               = ast.UpdateStmt
	DeleteStmt               = ast.DeleteStmt
	ExecStmt                 = ast.ExecStmt
	DynamicExecStmt          = ast.DynamicExecStmt
	TryCatchStmt             = ast.TryCatchStmt
	ThrowStmt                = ast.ThrowStmt
	BreakStmt                = ast.BreakStmt
	ContinueStmt             = ast.ContinueStmt
	GotoStmt                 = ast.GotoStmt
	LabelStmt                = ast.LabelStmt
	WaitforStmt              = ast.WaitforStmt
	CaseWhen                 = ast.CaseWhen
	CaseExpr                 = ast.CaseExpr
	FunctionCallExpr         = ast.FunctionCallExpr
	WithinGroupExpr          = ast.WithinGroupExpr
	InExpr                   = ast.InExpr
	BetweenExpr              = ast.BetweenExpr
	LikeExpr                 = ast.LikeExpr
	CollateExpr              = ast.CollateExpr
	IsNullExpr               = ast.IsNullExpr
	IsDistinctExpr           = ast.IsDistinctExpr
	ScalarSubqueryExpr       = ast.ScalarSubqueryExpr
	QuantifiedComparisonExpr = ast.QuantifiedComparisonExpr
	UpdateWhereStmt          = ast.UpdateWhereStmt
	DeleteWhereStmt          = ast.DeleteWhereStmt
	DeclareCursorStmt        = ast.DeclareCursorStmt
	OpenCursorStmt           = ast.OpenCursorStmt
	FetchNextStmt            = ast.FetchNextStmt
	CloseCursorStmt          = ast.CloseCursorStmt
	DeallocateCursorStmt     = ast.DeallocateCursorStmt
	Projection               = ast.Projection
	TableRef                 = ast.TableRef
	JoinClause               = ast.JoinClause
	OrderByItem              = ast.OrderByItem
	CTEClause                = ast.CTEClause
	GroupByModifier          = ast.GroupByModifier
	SetOpBranch              = ast.SetOpBranch
	GeneralSelectStmt        = ast.GeneralSelectStmt
	ColumnDef                = ast.ColumnDef
	CreateTableLikeClause    = ast.CreateTableLikeClause
	CreateTableStmt          = ast.CreateTableStmt
	AlterActionType          = ast.AlterActionType
	AlterTableAction         = ast.AlterTableAction
	AlterTableStmt           = ast.AlterTableStmt
	CreateIndexStmt          = ast.CreateIndexStmt
	DropTableStmt            = ast.DropTableStmt
	DropIndexStmt            = ast.DropIndexStmt
	TruncateStmt             = ast.TruncateStmt
	MergeStmt                = ast.MergeStmt
	CreateViewStmt           = ast.CreateViewStmt
	DropViewStmt             = ast.DropViewStmt
	CreateStatisticsStmt     = ast.CreateStatisticsStmt
	DropStatisticsStmt       = ast.DropStatisticsStmt
	ReindexStmt              = ast.ReindexStmt
	ServerCursorDeclareStmt  = ast.ServerCursorDeclareStmt
	ServerCursorFetchStmt    = ast.ServerCursorFetchStmt
	ExistsExpr               = ast.ExistsExpr
	GeneralInsertStmt        = ast.GeneralInsertStmt
	TupleExpr                = ast.TupleExpr
)

const (
	TxBegin      = ast.TxBegin
	TxCommit     = ast.TxCommit
	TxRollback   = ast.TxRollback
	TxSavepoint  = ast.TxSavepoint
	TxRollbackTo = ast.TxRollbackTo

	GroupByNormal       = ast.GroupByNormal
	GroupByRollup       = ast.GroupByRollup
	GroupByCube         = ast.GroupByCube
	GroupByGroupingSets = ast.GroupByGroupingSets

	AlterAddColumn         = ast.AlterAddColumn
	AlterDropColumn        = ast.AlterDropColumn
	AlterColumnSetDefault  = ast.AlterColumnSetDefault
	AlterColumnDropDefault = ast.AlterColumnDropDefault
	AlterColumnSetNotNull  = ast.AlterColumnSetNotNull
	AlterColumnDropNotNull = ast.AlterColumnDropNotNull
	AlterColumnAddIdentity  = ast.AlterColumnAddIdentity
	AlterColumnDropIdentity = ast.AlterColumnDropIdentity
	AlterColumnType        = ast.AlterColumnType
	AlterRenameTable       = ast.AlterRenameTable
	AlterRenameColumn      = ast.AlterRenameColumn
	AlterAddPrimaryKey     = ast.AlterAddPrimaryKey
	AlterAddUnique         = ast.AlterAddUnique
	AlterAddForeignKey     = ast.AlterAddForeignKey
	AlterAddCheck          = ast.AlterAddCheck
	AlterDropConstraint     = ast.AlterDropConstraint
	AlterValidateConstraint = ast.AlterValidateConstraint
	AlterDropPartition     = ast.AlterDropPartition
	AlterAttachPartition   = ast.AlterAttachPartition
	AlterDetachPartition   = ast.AlterDetachPartition
	AlterPartitionBy       = ast.AlterPartitionBy
	AlterSetStorageParams  = ast.AlterSetStorageParams
)

// ContainsWindowFunction delegates to ast.ContainsWindowFunction.
func ContainsWindowFunction(expr Expr) bool {
	return ast.ContainsWindowFunction(expr)
}

// FormatIdentPath delegates to ast.FormatIdentPath.
func FormatIdentPath(name string) string {
	return ast.FormatIdentPath(name)
}
