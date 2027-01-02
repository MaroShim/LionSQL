package proc

import (
	"fmt"
	"strings"
	"sync"

	"lionsql/pkg/sqlutil"
	"lionsql/pkg/storage"
)

// ProcedureFallbackParser represents a pluggable parser invoked when the primary Pratt parser fails.
type ProcedureFallbackParser func(script string) (*CreateProcStmt, error)

var (
	procFallbackMu     sync.RWMutex
	procFallbackParser ProcedureFallbackParser
)

// RegisterProcedureFallback registers a fallback procedure parser (such as ANTLR).
func RegisterProcedureFallback(p ProcedureFallbackParser) {
	procFallbackMu.Lock()
	defer procFallbackMu.Unlock()
	procFallbackParser = p
}

// GetProcedureFallback returns the registered fallback parser, if any.
func GetProcedureFallback() ProcedureFallbackParser {
	procFallbackMu.RLock()
	defer procFallbackMu.RUnlock()
	return procFallbackParser
}

type gotoFixup struct {
	pc            int
	label         string
	tryDepth      int
	tryCatchDepth int
}

// Compiler compiles AST nodes into executable bytecode Programs.
type Compiler struct {
	prog                 *Program
	regCounter           int32
	maxRegisters         int32
	constMap             map[string]int32
	varNames             map[string]bool
	declaredVars         map[string]bool
	varSlots             map[string]int32
	varTypes             map[string]storage.DataType
	slotNames            []string
	loopBreaks           [][]int
	loopContinues        [][]int
	loopTryDepths        []int
	labels               map[string]int
	labelTryDepths       map[string]int
	labelTryCatchDepths  map[string]int
	unresolvedGotos      []gotoFixup
	tryDepth             int
	tryCatchDepth        int
}

// NewCompiler creates a new Compiler instance.
func NewCompiler() *Compiler {
	return &Compiler{
		prog: &Program{
			Instructions: make([]Instruction, 0),
			Constants:    make([]storage.Value, 0),
			AuxData:      make([]any, 0),
			VarNames:     make([]string, 0),
			VarSlots:     make(map[string]int32),
		},
		constMap:        make(map[string]int32),
		varNames:        make(map[string]bool),
		declaredVars:    make(map[string]bool),
		varSlots:        make(map[string]int32),
		varTypes:        make(map[string]storage.DataType),
		slotNames:       make([]string, 0),
		loopBreaks:      make([][]int, 0),
		loopContinues:   make([][]int, 0),
		loopTryDepths:   make([]int, 0),
		labels:              make(map[string]int),
		labelTryDepths:      make(map[string]int),
		labelTryCatchDepths: make(map[string]int),
		unresolvedGotos:     make([]gotoFixup, 0),
	}
}

// Compile parses and compiles a T-SQL script into a bytecode Program.
func Compile(sql string) (*Program, error) {
	trimmed := strings.TrimSpace(sql)

	if sqlutil.HasAnyPrefixKeyword(trimmed,
		"CREATE PROCEDURE", "CREATE PROC",
		"CREATE OR ALTER PROCEDURE", "CREATE OR ALTER PROC",
		"ALTER PROCEDURE", "ALTER PROC") {
		lexer := NewLexer(sql)
		parser := NewParser(lexer)
		stmt, err := parser.ParseProcedure()
		if err != nil {
			if fb := GetProcedureFallback(); fb != nil {
				fbStmt, fbErr := fb(sql)
				if fbErr == nil && fbStmt != nil {
					sqlutil.RecordCompatTrace(sqlutil.TraceAntlrFallback, "tsql", sql)
					return CompileProcedure(fbStmt)
				}
				if fbErr != nil {
					return nil, DiagnoseParseFailure(sql, fmt.Errorf("fallback error: %w", fbErr))
				}
			}
			return nil, DiagnoseParseFailure(sql, err)
		}
		return CompileProcedure(stmt)
	}

	if sqlutil.HasPrefixKeyword(trimmed, "CREATE FUNCTION") {
		stmt, err := ParseFunction(sql)
		if err != nil {
			return nil, DiagnoseParseFailure(sql, err)
		}
		return CompileFunction(stmt)
	}

	if sqlutil.HasPrefixKeyword(trimmed, "CREATE TRIGGER") {
		stmt, err := ParseTrigger(sql)
		if err != nil {
			return nil, DiagnoseParseFailure(sql, err)
		}
		return CompileTrigger(stmt)
	}

	if sqlutil.HasAnyPrefixKeyword(trimmed, "SELECT", "WITH") {
		return CompileQuery(sql)
	}

	if sqlutil.HasAnyPrefixKeyword(trimmed, "INSERT", "UPDATE", "DELETE") {
		return CompileStatement(sql)
	}

	if sqlutil.HasAnyPrefixKeyword(trimmed, "IF", "WHILE", "BEGIN") {
		return CompileAnonymousBlock(sql)
	}

	// Fallback to procedure parser
	l := AcquireLexer(sql)
	defer ReleaseLexer(l)
	p := AcquireParser(l)
	defer ReleaseParser(p)
	stmt, err := p.ParseProcedure()
	if err != nil {
		return nil, DiagnoseParseFailure(sql, err)
	}
	return CompileProcedure(stmt)
}

// CompileFromTokens compiles a pre-tokenized interactive SQL query or DML statement
// without re-lexing, falling back to Compile for DDL/procedural scripts.
func CompileFromTokens(sql string, tokens []Token) (*Program, error) {
	trimmed := strings.TrimSpace(sql)
	if sqlutil.HasAnyPrefixKeyword(trimmed, "SELECT", "WITH") {
		return CompileQueryFromTokens(sql, tokens)
	}
	if sqlutil.HasAnyPrefixKeyword(trimmed, "INSERT", "UPDATE", "DELETE") {
		return CompileStatementFromTokens(sql, tokens)
	}
	return Compile(sql)
}

// CompileAnonymousBlock compiles an ad-hoc control-flow or block statement (IF, WHILE, BEGIN...END) into a VDBE Program.
func CompileAnonymousBlock(sql string) (*Program, error) {
	trimmed := strings.TrimSpace(sql)
	c := NewCompiler()
	c.prog.Name = "ANONYMOUS_BLOCK"
	c.prog.Type = "BLOCK"
	c.prog.QuerySQL = trimmed

	l := AcquireLexer(trimmed)
	defer ReleaseLexer(l)
	p := AcquireParser(l)
	defer ReleaseParser(p)
	for !p.curTokenIs(TokenEOF) {
		if p.curTokenIs(TokenSemicolon) {
			p.nextToken()
			continue
		}
		stmt, err := p.ParseStatement()
		if err != nil {
			return nil, DiagnoseParseFailure(sql, err)
		}
		if stmt != nil {
			if err := c.compileStatement(stmt); err != nil {
				return nil, err
			}
		}
		if p.curTokenIs(TokenSemicolon) {
			p.nextToken()
		}
	}
	if err := c.resolveGotos(); err != nil {
		return nil, err
	}
	return c.finalizeProgram(), nil
}

// CompileStatement compiles an interactive / standalone DML or SQL statement into a VDBE Program.
func CompileStatement(sql string) (*Program, error) {
	trimmed := strings.TrimSpace(sql)
	l := AcquireLexer(trimmed)
	defer ReleaseLexer(l)
	p := AcquireParser(l)
	defer ReleaseParser(p)
	return compileStatementWithParser(sql, trimmed, p)
}

// CompileStatementFromTokens compiles a pre-tokenized DML or SQL statement without re-lexing.
func CompileStatementFromTokens(sql string, tokens []Token) (*Program, error) {
	trimmed := strings.TrimSpace(sql)
	p := AcquireParserFromTokens(sql, tokens)
	defer ReleaseParser(p)
	return compileStatementWithParser(sql, trimmed, p)
}

func compileStatementWithParser(sql, trimmed string, p *Parser) (*Program, error) {
	c := NewCompiler()
	c.prog.Name = "INTERACTIVE_DML"
	c.prog.Type = "DML"
	c.prog.QuerySQL = trimmed

	stmt, err := p.ParseSQLStatement()
	if err != nil {
		return nil, DiagnoseParseFailure(sql, err)
	}
	if len(p.errors) > 0 {
		return nil, DiagnoseParseFailure(sql, fmt.Errorf("syntax error: %s", strings.Join(p.errors, "; ")))
	}
	for p.curTokenIs(TokenSemicolon) {
		p.nextToken()
	}
	if !p.curTokenIs(TokenEOF) {
		return nil, DiagnoseParseFailure(sql, fmt.Errorf("syntax error: unexpected trailing token %q after statement", p.curToken.Literal))
	}
	if err := c.compileStatement(stmt); err != nil {
		return nil, err
	}
	if err := c.resolveGotos(); err != nil {
		return nil, err
	}
	return c.finalizeProgram(), nil
}

// CompileStatements compiles an ordered slice of statements into a single batch VDBE Program.
func CompileStatements(name string, stmts []Statement) (*Program, error) {
	c := NewCompiler()
	c.prog.Name = name
	c.prog.Type = "BATCH"
	for _, stmt := range stmts {
		if err := c.compileStatement(stmt); err != nil {
			return nil, err
		}
	}
	if err := c.resolveGotos(); err != nil {
		return nil, err
	}
	return c.finalizeProgram(), nil
}

// CompileQuery compiles an interactive / standalone SELECT or relational query into a VDBE Program containing OpRelQuery.
func CompileQuery(sql string) (*Program, error) {
	trimmed := strings.TrimSpace(sql)
	l := AcquireLexer(trimmed)
	defer ReleaseLexer(l)
	p := AcquireParser(l)
	defer ReleaseParser(p)
	return compileQueryWithParser(trimmed, p)
}

// CompileQueryFromTokens compiles a pre-tokenized SQL query into a VDBE Program without re-lexing.
func CompileQueryFromTokens(sql string, tokens []Token) (*Program, error) {
	trimmed := strings.TrimSpace(sql)
	p := AcquireParserFromTokens(sql, tokens)
	defer ReleaseParser(p)
	return compileQueryWithParser(trimmed, p)
}

func compileQueryWithParser(trimmed string, p *Parser) (*Program, error) {
	c := NewCompiler()
	c.prog.Name = "INTERACTIVE_QUERY"
	c.prog.Type = "QUERY"
	c.prog.QuerySQL = trimmed

	var stmt *GeneralSelectStmt
	var err error
	if p.curTokenIs(TokenSelect) {
		p.nextToken() // eat SELECT
		stmt, err = p.parseGeneralSelect()
	} else {
		var s Statement
		s, err = p.ParseSQLStatement()
		if sel, ok := s.(*GeneralSelectStmt); ok {
			stmt = sel
		}
	}

	if err == nil && len(p.errors) > 0 {
		err = fmt.Errorf("syntax error: %s", strings.Join(p.errors, "; "))
	}
	if err == nil && stmt != nil {
		for p.curTokenIs(TokenSemicolon) {
			p.nextToken()
		}
		if !p.curTokenIs(TokenEOF) {
			return nil, fmt.Errorf("syntax error: unexpected trailing token %q after query", p.curToken.Literal)
		}
		if stmt.RawSQL == "" {
			stmt.RawSQL = trimmed
		}
		if err := c.compileStatement(stmt); err != nil {
			return nil, err
		}
	} else {
		// Emit OpRelQuery with raw SQL for unparsed or complex relational statements
		c.emit(OpRelQuery, 0, 0, 0, &RelQueryData{
			SQL: trimmed,
		})
	}

	return c.finalizeProgram(), nil
}

// CompileProcedure compiles a CreateProcStmt into a Program.
func CompileProcedure(stmt *CreateProcStmt) (*Program, error) {
	c := NewCompiler()
	c.prog.Name = stmt.Name
	c.prog.Type = "PROCEDURE"
	c.prog.Params = stmt.Params

	for _, p := range stmt.Params {
		varName := cleanVarName(p.Name)
		lower := strings.ToLower(varName)
		if c.declaredVars[lower] {
			return nil, fmt.Errorf("The variable name '@%s' has already been declared. Variable names must be unique within a query batch or stored procedure.", varName)
		}
		c.declaredVars[lower] = true
		c.getOrAllocSlot(varName)
		if p.Type == storage.TypeInt {
			c.varTypes[varName] = storage.TypeInt
		} else {
			c.varTypes[varName] = p.Type
		}
	}

	if err := c.compileStatement(stmt.Body); err != nil {
		return nil, err
	}
	if err := c.resolveGotos(); err != nil {
		return nil, err
	}

	return c.finalizeProgram(), nil
}

// CompileFunction compiles a CreateFunctionStmt into a Program.
func CompileFunction(stmt *CreateFunctionStmt) (*Program, error) {
	c := NewCompiler()
	c.prog.Name = stmt.Name
	c.prog.Type = "FUNCTION"
	c.prog.Params = stmt.Params
	c.prog.ReturnType = stmt.ReturnType

	for _, p := range stmt.Params {
		varName := cleanVarName(p.Name)
		lower := strings.ToLower(varName)
		if c.declaredVars[lower] {
			return nil, fmt.Errorf("The variable name '@%s' has already been declared. Variable names must be unique within a query batch or stored procedure.", varName)
		}
		c.declaredVars[lower] = true
		c.getOrAllocSlot(varName)
		if p.Type == storage.TypeInt {
			c.varTypes[varName] = storage.TypeInt
		} else {
			c.varTypes[varName] = p.Type
		}
	}

	if err := c.compileStatement(stmt.Body); err != nil {
		return nil, err
	}
	if err := c.resolveGotos(); err != nil {
		return nil, err
	}

	return c.finalizeProgram(), nil
}

// CompileTrigger compiles a CreateTriggerStmt into a Program.
func CompileTrigger(stmt *CreateTriggerStmt) (*Program, error) {
	c := NewCompiler()
	c.prog.Name = stmt.Name
	c.prog.Type = "TRIGGER"
	c.prog.Table = stmt.Table
	c.prog.Events = stmt.Events

	if err := c.compileStatement(stmt.Body); err != nil {
		return nil, err
	}
	if err := c.resolveGotos(); err != nil {
		return nil, err
	}

	return c.finalizeProgram(), nil
}

func (c *Compiler) finalizeProgram() *Program {
	c.emit(OpReturn, -1, 0, 0, nil)
	c.optimizePeephole()
	c.prog.NumRegisters = c.maxRegisters
	c.prog.VarSlots = c.varSlots
	c.prog.SlotCount = int32(len(c.slotNames))
	c.prog.VarNames = c.slotNames
	c.prog.RetrySafe = c.prog.ComputeRetrySafety()
	return c.prog
}

// optimizePeephole applies static peep-hole optimizations to bytecode instructions:
// 1. Fall-through jump elimination (converting OpJump i+1 to OpNop)
// 2. Jump threading / chaining (trampoline jump elimination)
func (c *Compiler) optimizePeephole() {
	instructions := c.prog.Instructions
	n := len(instructions)

	for i := 0; i < n; i++ {
		inst := &instructions[i]

		// 1. Fall-through jump optimization
		// If an unconditional OpJump jumps to the immediately following instruction (i + 1),
		// it is a no-op fallthrough. Convert it to OpNop.
		if inst.Op == OpJump && int(inst.B) == i+1 {
			inst.Op = OpNop
			continue
		}

		// 2. Jump threading / chaining
		// If a jump instruction targets an instruction that itself is an unconditional OpJump,
		// shortcut directly to the final destination.
		target := -1
		isFused := IsFusedJump(inst.Op)
		if isFused {
			target = int(inst.C)
		} else if inst.Op == OpJump || inst.Op == OpJumpIfFalse || inst.Op == OpJumpIfTrue {
			target = int(inst.B)
		}

		if target >= 0 && target < n {
			visited := 0
			curr := target
			for visited < 32 && curr >= 0 && curr < n && instructions[curr].Op == OpJump {
				next := int(instructions[curr].B)
				if next == curr {
					break
				}
				curr = next
				visited++
			}
			if curr != target && curr >= 0 && curr < n {
				if isFused {
					inst.C = int32(curr)
				} else {
					inst.B = int32(curr)
				}
			}
		}
	}
}

func (c *Compiler) patchJumpTarget(pc int, targetPC int) {
	if pc < 0 || pc >= len(c.prog.Instructions) {
		return
	}
	inst := &c.prog.Instructions[pc]
	if IsFusedJump(inst.Op) {
		inst.C = int32(targetPC)
	} else {
		inst.B = int32(targetPC)
	}
}

func (c *Compiler) compileConditionJump(cond Expr, invert bool) (int, error) {
	if be, ok := cond.(*BinaryExpr); ok {
		var fusedOp OpCode
		isInt := c.isIntegerExpr(be.Left) && c.isIntegerExpr(be.Right)

		switch be.Op {
		case TokenEq:
			if invert {
				if isInt {
					fusedOp = OpJumpIfNeqInt
				} else {
					fusedOp = OpJumpIfNeq
				}
			} else {
				if isInt {
					fusedOp = OpJumpIfEqInt
				} else {
					fusedOp = OpJumpIfEq
				}
			}
		case TokenNeq:
			if invert {
				if isInt {
					fusedOp = OpJumpIfEqInt
				} else {
					fusedOp = OpJumpIfEq
				}
			} else {
				if isInt {
					fusedOp = OpJumpIfNeqInt
				} else {
					fusedOp = OpJumpIfNeq
				}
			}
		case TokenLt:
			if invert {
				if isInt {
					fusedOp = OpJumpIfGteInt
				} else {
					fusedOp = OpJumpIfGte
				}
			} else {
				if isInt {
					fusedOp = OpJumpIfLtInt
				} else {
					fusedOp = OpJumpIfLt
				}
			}
		case TokenLte:
			if invert {
				if isInt {
					fusedOp = OpJumpIfGtInt
				} else {
					fusedOp = OpJumpIfGt
				}
			} else {
				if isInt {
					fusedOp = OpJumpIfLteInt
				} else {
					fusedOp = OpJumpIfLte
				}
			}
		case TokenGt:
			if invert {
				if isInt {
					fusedOp = OpJumpIfLteInt
				} else {
					fusedOp = OpJumpIfLte
				}
			} else {
				if isInt {
					fusedOp = OpJumpIfGtInt
				} else {
					fusedOp = OpJumpIfGt
				}
			}
		case TokenGte:
			if invert {
				if isInt {
					fusedOp = OpJumpIfLtInt
				} else {
					fusedOp = OpJumpIfLt
				}
			} else {
				if isInt {
					fusedOp = OpJumpIfGteInt
				} else {
					fusedOp = OpJumpIfGte
				}
			}
		}

		if fusedOp != 0 {
			leftReg, err := c.compileExpr(be.Left)
			if err != nil {
				return 0, err
			}
			rightReg, err := c.compileExpr(be.Right)
			if err != nil {
				return 0, err
			}
			jmpPC := c.emit(fusedOp, leftReg, rightReg, 0, nil)
			c.freeReg(2)
			return jmpPC, nil
		}
	}

	// General condition fallback
	condReg, err := c.compileExpr(cond)
	if err != nil {
		return 0, err
	}
	op := OpJumpIfFalse
	if !invert {
		op = OpJumpIfTrue
	}
	jmpPC := c.emit(op, condReg, 0, 0, nil)
	c.freeReg(1)
	return jmpPC, nil
}

func isSystemVar(name string) bool {
	if strings.HasPrefix(name, "@@") {
		return true
	}
	clean := cleanVarName(name)
	switch strings.ToUpper(clean) {
	case "ROWCOUNT", "FETCH_STATUS", "TRANCOUNT", "IDENTITY", "ERROR", "VERSION", "SPID":
		return true
	default:
		return false
	}
}

func (c *Compiler) getOrAllocSlot(varName string) int32 {
	if isSystemVar(varName) {
		return -1
	}
	clean := cleanVarName(varName)
	if isSystemVar(clean) {
		return -1
	}
	lower := strings.ToLower(clean)
	if slot, exists := c.varSlots[lower]; exists {
		return slot
	}
	slot := int32(len(c.slotNames))
	c.varSlots[lower] = slot
	c.varSlots[clean] = slot
	c.slotNames = append(c.slotNames, clean)
	c.varNames[clean] = true
	return slot
}

func (c *Compiler) getSlot(varName string) int32 {
	if isSystemVar(varName) {
		return -1
	}
	clean := cleanVarName(varName)
	if isSystemVar(clean) {
		return -1
	}
	lower := strings.ToLower(clean)
	if slot, exists := c.varSlots[lower]; exists {
		return slot
	}
	if slot, exists := c.varSlots[clean]; exists {
		return slot
	}
	return -1
}

func (c *Compiler) allocReg() int32 {
	r := c.regCounter
	c.regCounter++
	if c.regCounter > c.maxRegisters {
		c.maxRegisters = c.regCounter
	}
	return r
}

func (c *Compiler) freeReg(count int32) {
	c.regCounter -= count
	if c.regCounter < 0 {
		c.regCounter = 0
	}
}

func (c *Compiler) emit(op OpCode, a, b, cReg int32, data any) int {
	return c.emitWithFlags(op, 0, a, b, cReg, data)
}

func (c *Compiler) emitWithFlags(op OpCode, flags uint8, a, b, cReg int32, data any) int {
	var aux uint16
	if data != nil {
		aux = c.prog.AddAux(data)
	}
	pc := len(c.prog.Instructions)
	c.prog.Instructions = append(c.prog.Instructions, Instruction{
		Op:    op,
		Flags: flags,
		Aux:   aux,
		A:     a,
		B:     b,
		C:     cReg,
	})
	return pc
}

// EmitForTest is a test helper for building manual bytecode programs.
func (c *Compiler) EmitForTest(op OpCode, a, b, cReg int32, data any) int {
	return c.emit(op, a, b, cReg, data)
}

// FinalizeProgramForTest is a test helper for finalizing manually built programs.
func (c *Compiler) FinalizeProgramForTest() *Program {
	return c.finalizeProgram()
}

func (c *Compiler) currentPC() int {
	return len(c.prog.Instructions)
}

func (c *Compiler) internConst(val storage.Value) int32 {
	key := fmt.Sprintf("%v:%s", val.Type, val.String())
	if idx, ok := c.constMap[key]; ok {
		return idx
	}
	idx := int32(len(c.prog.Constants))
	c.prog.Constants = append(c.prog.Constants, val)
	c.constMap[key] = idx
	return idx
}

func (c *Compiler) compileStatement(stmt Statement) error {
	if stmt == nil {
		return nil
	}

	switch s := stmt.(type) {
	case *BlockStmt:
		for _, child := range s.Statements {
			if err := c.compileStatement(child); err != nil {
				return err
			}
		}
		return nil

	case *DeclareTableStmt:
		c.emit(OpDeclareTable, 0, 0, 0, &TableVarData{
			Name:       s.Name,
			Columns:    s.Columns,
			RawColDefs: s.RawColDefs,
		})
		return nil

	case *CreateTableStmt:
		c.emit(OpCreateTable, 0, 0, 0, s)
		return nil

	case *DropTableStmt:
		c.emit(OpDropTable, 0, 0, 0, s)
		return nil

	case *CreateIndexStmt:
		c.emit(OpCreateIndex, 0, 0, 0, s)
		return nil

	case *DropIndexStmt:
		c.emit(OpDropIndex, 0, 0, 0, s)
		return nil

	case *AlterTableStmt:
		c.emit(OpAlterTable, 0, 0, 0, s)
		return nil

	case *DeclareStmt:
		varName := cleanVarName(s.Name)
		lower := strings.ToLower(varName)
		if c.declaredVars[lower] {
			return fmt.Errorf("The variable name '@%s' has already been declared. Variable names must be unique within a query batch or stored procedure.", varName)
		}
		c.declaredVars[lower] = true
		slot := c.getOrAllocSlot(varName)
		if s.Type == storage.TypeInt {
			c.varTypes[varName] = storage.TypeInt
		} else {
			c.varTypes[varName] = s.Type
		}
		if s.Init != nil {
			valReg, err := c.compileExpr(s.Init)
			if err != nil {
				return err
			}
			if s.Type != 0 && s.Type != storage.TypeUnknown {
				c.emit(OpCast, valReg, valReg, 0, &CastData{TargetType: s.Type, Precision: s.Precision})
			}
			c.emit(OpStoreVar, valReg, slot, 0, varName)
			c.freeReg(1)
		}
		return nil

	case *SetStmt:
		valReg, err := c.compileExpr(s.Value)
		if err != nil {
			return err
		}
		varName := cleanVarName(s.Name)
		slot := c.getOrAllocSlot(varName)
		if vType, ok := c.varTypes[varName]; ok && vType != 0 && vType != storage.TypeUnknown {
			c.emit(OpCast, valReg, valReg, 0, &CastData{TargetType: vType})
		} else if c.isIntegerExpr(s.Value) {
			c.varTypes[varName] = storage.TypeInt
		}
		c.emit(OpStoreVar, valReg, slot, 0, varName)
		c.freeReg(1)
		return nil

	case *SetOptionStmt:
		for k, v := range s.Options {
			var bVal bool = true
			if strings.EqualFold(v, "OFF") || v == "0" {
				bVal = false
			}
			reg := c.allocReg()
			cIdx := c.internConst(storage.BoolValue(bVal))
			c.emit(OpLoadConst, reg, cIdx, 0, nil)
			slot := c.getOrAllocSlot(k)
			c.emit(OpStoreVar, reg, slot, 0, strings.ToLower(k))
			c.freeReg(1)
		}
		return nil

	case *IfStmt:
		jmpFalse, err := c.compileConditionJump(s.Condition, true)
		if err != nil {
			return err
		}

		if err := c.compileStatement(s.Then); err != nil {
			return err
		}

		if s.Else != nil {
			jmpEnd := c.emit(OpJump, 0, 0, 0, nil)
			c.patchJumpTarget(jmpFalse, c.currentPC())
			if err := c.compileStatement(s.Else); err != nil {
				return err
			}
			c.patchJumpTarget(jmpEnd, c.currentPC())
		} else {
			c.patchJumpTarget(jmpFalse, c.currentPC())
		}
		return nil

	case *WhileStmt:
		loopStart := c.currentPC()
		c.loopBreaks = append(c.loopBreaks, []int{})
		c.loopContinues = append(c.loopContinues, []int{})
		c.loopTryDepths = append(c.loopTryDepths, c.tryDepth)

		jmpEnd, err := c.compileConditionJump(s.Condition, true)
		if err != nil {
			c.loopTryDepths = c.loopTryDepths[:len(c.loopTryDepths)-1]
			return err
		}

		if err := c.compileStatement(s.Body); err != nil {
			c.loopTryDepths = c.loopTryDepths[:len(c.loopTryDepths)-1]
			return err
		}

		c.emit(OpJump, 0, int32(loopStart), 0, nil)
		endPC := c.currentPC()
		c.patchJumpTarget(jmpEnd, endPC)
		c.loopTryDepths = c.loopTryDepths[:len(c.loopTryDepths)-1]

		breaks := c.loopBreaks[len(c.loopBreaks)-1]
		c.loopBreaks = c.loopBreaks[:len(c.loopBreaks)-1]
		for _, bPC := range breaks {
			c.patchJumpTarget(bPC, endPC)
		}

		continues := c.loopContinues[len(c.loopContinues)-1]
		c.loopContinues = c.loopContinues[:len(c.loopContinues)-1]
		for _, cPC := range continues {
			c.patchJumpTarget(cPC, loopStart)
		}
		return nil

	case *BreakStmt:
		if len(c.loopBreaks) == 0 {
			return fmt.Errorf("BREAK statement outside of loop")
		}
		if len(c.loopTryDepths) > 0 {
			for k := c.loopTryDepths[len(c.loopTryDepths)-1]; k < c.tryDepth; k++ {
				c.emit(OpPopCatch, 0, 0, 0, nil)
			}
		}
		bPC := c.emit(OpJump, 0, 0, 0, nil)
		c.loopBreaks[len(c.loopBreaks)-1] = append(c.loopBreaks[len(c.loopBreaks)-1], bPC)
		return nil

	case *ContinueStmt:
		if len(c.loopContinues) == 0 {
			return fmt.Errorf("CONTINUE statement outside of loop")
		}
		if len(c.loopTryDepths) > 0 {
			for k := c.loopTryDepths[len(c.loopTryDepths)-1]; k < c.tryDepth; k++ {
				c.emit(OpPopCatch, 0, 0, 0, nil)
			}
		}
		cPC := c.emit(OpJump, 0, 0, 0, nil)
		c.loopContinues[len(c.loopContinues)-1] = append(c.loopContinues[len(c.loopContinues)-1], cPC)
		return nil

	case *ReturnStmt:
		if s.Value != nil {
			valReg, err := c.compileExpr(s.Value)
			if err != nil {
				return err
			}
			c.emit(OpReturn, valReg, 0, 0, nil)
			c.freeReg(1)
		} else {
			c.emit(OpReturn, -1, 0, 0, nil)
		}
		return nil

	case *PrintStmt:
		valReg, err := c.compileExpr(s.Expr)
		if err != nil {
			return err
		}
		c.emit(OpPrint, valReg, 0, 0, nil)
		c.freeReg(1)
		return nil

	case *RaiseErrorStmt:
		if len(s.FormatArgs) > 0 {
			var argRegs []int32
			for _, a := range s.FormatArgs {
				r, err := c.compileExpr(a)
				if err != nil {
					return err
				}
				argRegs = append(argRegs, r)
			}
			c.emit(OpRaiserror, int32(s.Severity), int32(s.State), int32(s.Number), &RaiserrorData{
				Message: s.Message,
				ArgRegs: argRegs,
			})
			c.freeReg(int32(len(argRegs)))
		} else {
			c.emit(OpRaiserror, int32(s.Severity), int32(s.State), int32(s.Number), s.Message)
		}
		return nil

	case *ThrowStmt:
		c.emit(OpThrow, int32(s.ErrorNumber), int32(s.State), 0, s.Message)
		return nil

	case *TryCatchStmt:
		catchJump := c.emit(OpPushCatch, 0, 0, 0, nil)
		c.tryDepth++
		c.tryCatchDepth++
		if err := c.compileStatement(s.TryBody); err != nil {
			c.tryDepth--
			c.tryCatchDepth--
			return err
		}
		c.tryDepth--
		c.tryCatchDepth--
		c.emit(OpPopCatch, 0, 0, 0, nil)
		jmpEnd := c.emit(OpJump, 0, 0, 0, nil)

		catchPC := c.currentPC()
		c.prog.Instructions[catchJump].B = int32(catchPC)

		c.tryCatchDepth++
		if err := c.compileStatement(s.CatchBody); err != nil {
			c.tryCatchDepth--
			return err
		}
		c.tryCatchDepth--
		c.prog.Instructions[jmpEnd].B = int32(c.currentPC())
		return nil

	case *TxStmt:
		switch s.Action {
		case TxBegin:
			c.emit(OpTxBegin, 0, 0, 0, nil)
		case TxCommit:
			c.emit(OpTxCommit, 0, 0, 0, nil)
		case TxRollback:
			c.emit(OpTxRollback, 0, 0, 0, nil)
		case TxSavepoint:
			c.emit(OpTxSavepoint, 0, 0, 0, s.Name)
		case TxRollbackTo:
			c.emit(OpTxRollbackTo, 0, 0, 0, s.Name)
		}
		return nil

	case *InsertStmt:
		for _, v := range s.IntoVars {
			c.getOrAllocSlot(cleanVarName(v))
		}
		c.emit(OpInsert, 0, 0, 0, &DMLData{
			Table:         s.Table,
			Columns:       s.Columns,
			ValExprs:      s.Values,
			OutputCols:    s.OutputCols,
			IntoVars:      s.IntoVars,
			IntoTable:     s.IntoTable,
			IntoTableCols: s.IntoTableCols,
		})
		return nil

	case *GeneralInsertStmt:
		for _, v := range s.IntoVars {
			c.getOrAllocSlot(cleanVarName(v))
		}
		if s.Exec != nil {
			c.emit(OpInsert, 0, 0, 0, &DMLData{
				Table:         s.Table,
				Columns:       s.Columns,
				Exec:          s.Exec,
				OutputCols:    s.OutputCols,
				IntoVars:      s.IntoVars,
				IntoTable:     s.IntoTable,
				IntoTableCols: s.IntoTableCols,
			})
			return nil
		}
		if s.Select != nil {
			c.emit(OpInsert, 0, 0, 0, &DMLData{
				Table:         s.Table,
				Columns:       s.Columns,
				Select:        s.Select,
				OutputCols:    s.OutputCols,
				IntoVars:      s.IntoVars,
				IntoTable:     s.IntoTable,
				IntoTableCols: s.IntoTableCols,
			})
			return nil
		}
		for _, tuple := range s.Tuples {
			c.emit(OpInsert, 0, 0, 0, &DMLData{
				Table:         s.Table,
				Columns:       s.Columns,
				ValExprs:      tuple,
				OutputCols:    s.OutputCols,
				IntoVars:      s.IntoVars,
				IntoTable:     s.IntoTable,
				IntoTableCols: s.IntoTableCols,
			})
		}
		return nil

	case *UpdateStmt:
		for _, v := range s.IntoVars {
			c.getOrAllocSlot(cleanVarName(v))
		}
		if s.FromClause != "" {
			c.emit(OpUpdateWhere, 0, 0, 0, &DMLData{
				Table:         s.Table,
				Assignments:   s.Assignments,
				OutputCols:    s.OutputCols,
				IntoVars:      s.IntoVars,
				IntoTable:     s.IntoTable,
				IntoTableCols: s.IntoTableCols,
				RawSQL:        s.String(),
			})
			return nil
		}
		c.emit(OpUpdate, 0, 0, 0, &DMLData{
			Table:         s.Table,
			Assignments:   s.Assignments,
			WhereCol:      s.WhereCol,
			WhereVal:      s.WhereVal,
			OutputCols:    s.OutputCols,
			IntoVars:      s.IntoVars,
			IntoTable:     s.IntoTable,
			IntoTableCols: s.IntoTableCols,
		})
		return nil

	case *UpdateWhereStmt:
		for _, v := range s.IntoVars {
			c.getOrAllocSlot(cleanVarName(v))
		}
		var rawSQL string
		if s.FromClause != "" {
			rawSQL = s.String()
		}
		c.emit(OpUpdateWhere, 0, 0, 0, &DMLData{
			Table:         s.Table,
			Assignments:   s.Assignments,
			WhereExpr:     s.Where,
			OutputCols:    s.OutputCols,
			IntoVars:      s.IntoVars,
			IntoTable:     s.IntoTable,
			IntoTableCols: s.IntoTableCols,
			RawSQL:        rawSQL,
		})
		return nil

	case *DeleteStmt:
		for _, v := range s.IntoVars {
			c.getOrAllocSlot(cleanVarName(v))
		}
		c.emit(OpDelete, 0, 0, 0, &DMLData{
			Table:         s.Table,
			WhereCol:      s.WhereCol,
			WhereVal:      s.WhereVal,
			OutputCols:    s.OutputCols,
			IntoVars:      s.IntoVars,
			IntoTable:     s.IntoTable,
			IntoTableCols: s.IntoTableCols,
		})
		return nil

	case *DeleteWhereStmt:
		for _, v := range s.IntoVars {
			c.getOrAllocSlot(cleanVarName(v))
		}
		rawSQL := ""
		if s.FromClause != "" {
			rawSQL = s.String()
		}
		c.emit(OpDeleteWhere, 0, 0, 0, &DMLData{
			Table:         s.Table,
			WhereExpr:     s.Where,
			OutputCols:    s.OutputCols,
			IntoVars:      s.IntoVars,
			IntoTable:     s.IntoTable,
			IntoTableCols: s.IntoTableCols,
			RawSQL:        rawSQL,
		})
		return nil

	case *TruncateStmt:
		for _, tbl := range s.Tables {
			idx := c.internConst(storage.StringValue(tbl))
			c.emit(OpTruncate, idx, 0, 0, nil)
		}
		return nil

	case *MergeStmt:
		c.emit(OpMerge, 0, 0, 0, &MergeData{
			SQL: s.SQL,
		})
		return nil

	case *SelectIntoStmt:
		intoVar := cleanVarName(s.IntoVar)
		slot := c.getOrAllocSlot(intoVar)
		c.emit(OpSelectInto, 0, slot, 0, &SelectIntoData{
			Column:   s.Column,
			IntoVar:  intoVar,
			Table:    s.Table,
			WhereCol: s.WhereCol,
			WhereVal: s.WhereVal,
		})
		return nil

	case *DeclareCursorStmt:
		querySQL := s.QuerySQL
		if querySQL == "" && s.Select != nil && (hasWindowFunctions(s.Select.Projections) || hasAggregates(s.Select.Projections) || len(s.Select.Joins) > 0 || len(s.Select.CTEs) > 0) {
			querySQL = s.Select.String()
		}
		c.emit(OpCursorOpen, 0, 0, 0, &CursorData{
			Name:      cleanVarName(s.Name),
			Table:     s.Table,
			Columns:   s.Columns,
			WhereExpr: s.Where,
			OrderBy:   s.OrderBy,
			QuerySQL:  querySQL,
		})
		return nil

	case *OpenCursorStmt:
		c.emit(OpCursorOpen, 0, 0, 0, cleanVarName(s.Name))
		return nil

	case *FetchNextStmt:
		var vars []string
		for _, v := range s.IntoVars {
			clean := cleanVarName(v)
			c.getOrAllocSlot(clean)
			vars = append(vars, clean)
		}
		c.emit(OpCursorFetch, 0, 0, 0, &CursorData{
			Name:     cleanVarName(s.CursorName),
			IntoVars: vars,
		})
		return nil

	case *CloseCursorStmt:
		c.emit(OpCursorClose, 0, 0, 0, cleanVarName(s.Name))
		return nil

	case *DeallocateCursorStmt:
		c.emit(OpCursorDealloc, 0, 0, 0, cleanVarName(s.Name))
		return nil

	case *ExecStmt:
		var argRegs []int32
		var outSlots []int32
		allocCount := int32(0)
		for i, a := range s.Args {
			if IsDefaultKeyword(a) {
				argRegs = append(argRegs, -1)
				outSlots = append(outSlots, -1)
				continue
			}
			r, err := c.compileExpr(a)
			if err != nil {
				return err
			}
			argRegs = append(argRegs, r)
			allocCount++
			outSlot := int32(-1)
			if i < len(s.OutVars) && s.OutVars[i] != "" {
				outSlot = c.getOrAllocSlot(s.OutVars[i])
			}
			outSlots = append(outSlots, outSlot)
		}
		destSlot := int32(-1)
		if s.ReturnVar != "" {
			destSlot = c.getOrAllocSlot(s.ReturnVar)
		}
		c.emit(OpCallProc, destSlot, 0, 0, &CallData{
			Name:     s.ProcName,
			ArgRegs:  argRegs,
			ArgNames: s.ArgNames,
			OutSlots: outSlots,
		})
		c.freeReg(allocCount)
		return nil

	case *DynamicExecStmt:
		reg, err := c.compileExpr(s.Expr)
		if err != nil {
			return err
		}
		destSlot := int32(-1)
		if s.ReturnVar != "" {
			destSlot = c.getOrAllocSlot(s.ReturnVar)
		}
		c.emit(OpExecDynamic, reg, destSlot, 0, nil)
		c.freeReg(1)
		return nil

	case *LabelStmt:
		labelKey := strings.ToLower(s.Label)
		if _, exists := c.labels[labelKey]; exists {
			return fmt.Errorf("duplicate label %q", s.Label)
		}
		c.labels[labelKey] = c.currentPC()
		c.labelTryDepths[labelKey] = c.tryDepth
		c.labelTryCatchDepths[labelKey] = c.tryCatchDepth
		return nil

	case *GotoStmt:
		labelKey := strings.ToLower(s.Label)
		if targetPC, exists := c.labels[labelKey]; exists {
			targetTryDepth := c.labelTryDepths[labelKey]
			targetTryCatchDepth := c.labelTryCatchDepths[labelKey]
			if c.tryDepth < targetTryDepth || c.tryCatchDepth < targetTryCatchDepth {
				return fmt.Errorf("GOTO statement cannot reference a label inside a TRY or CATCH block")
			}
			for k := targetTryDepth; k < c.tryDepth; k++ {
				c.emit(OpPopCatch, 0, 0, 0, nil)
			}
			c.emit(OpJump, 0, int32(targetPC), 0, nil)
		} else {
			jmpIdx := c.emit(OpJump, 0, 0, 0, nil)
			c.unresolvedGotos = append(c.unresolvedGotos, gotoFixup{
				pc:            jmpIdx,
				label:         s.Label,
				tryDepth:      c.tryDepth,
				tryCatchDepth: c.tryCatchDepth,
			})
		}
		return nil

	case *WaitforStmt:
		valReg, err := c.compileExpr(s.Value)
		if err != nil {
			return err
		}
		mode := int32(0)
		if s.IsDelay {
			mode = 1
		}
		c.emit(OpWaitfor, valReg, mode, 0, nil)
		c.freeReg(1)
		return nil

	case *GeneralSelectStmt:
		// 0. Variable assignment SELECT (e.g. SELECT @x = 100, @y = 200 or SELECT @price = price FROM items WHERE id = 1)
		isAssign := false
		for _, p := range s.Projections {
			if p.IsAssign {
				isAssign = true
				break
			}
		}

		if isAssign {
			// Case 1: Scalar variable assignment without FROM
			if s.From.Name == "" && len(s.CTEs) == 0 && len(s.Joins) == 0 && len(s.SetOps) == 0 && len(s.GroupBy) == 0 && s.Having == nil && !s.IsExplain {
				for _, p := range s.Projections {
					reg, err := c.compileExpr(p.Expr)
					if err != nil {
						return err
					}
					varName := cleanVarName(p.Alias)
					slot := c.getOrAllocSlot(varName)
					c.emit(OpStoreVar, reg, slot, 0, varName)
					c.freeReg(1)
				}
				return nil
			}

			// Case 2: Variable assignment with FROM clause
			var items []SelectAssignItem
			for _, p := range s.Projections {
				varName := cleanVarName(p.Alias)
				slot := c.getOrAllocSlot(varName)
				items = append(items, SelectAssignItem{
					VarName: varName,
					ExprStr: p.Expr.String(),
					Slot:    slot,
				})
			}
			sql := s.RawSQL
			if sql == "" {
				sql = s.String()
			}
			c.emit(OpSelectAssign, 0, 0, 0, &SelectAssignData{
				SQL:         sql,
				Assignments: items,
			})
			return nil
		}

		// 1. Scalar SELECT without FROM (e.g. SELECT 1 + 1 AS res, 'hello' AS msg, GETDATE())
		if s.From.Name == "" && len(s.CTEs) == 0 && len(s.Joins) == 0 && len(s.SetOps) == 0 && len(s.GroupBy) == 0 && s.Having == nil && !s.IsExplain && !hasAggregates(s.Projections) && !hasWindowFunctions(s.Projections) {
			var colNames []string
			var projRegs []int32

			for _, p := range s.Projections {
				reg, err := c.compileExpr(p.Expr)
				if err != nil {
					return err
				}
				projRegs = append(projRegs, reg)
				name := p.Alias
				if name == "" {
					if colRef, ok := p.Expr.(*ColumnRefExpr); ok {
						name = colRef.Name
					} else {
						name = p.Expr.String()
					}
					name = sqlutil.CleanIdentifier(name)
				}
				colNames = append(colNames, name)
			}

			c.emit(OpResultCols, 0, 0, 0, &ResultColsData{Columns: colNames})

			startReg := int32(0)
			if len(projRegs) > 0 {
				startReg = projRegs[0]
			}
			count := int32(len(projRegs))

			var jmpFalse int = -1
			if s.Where != nil {
				wReg, err := c.compileExpr(s.Where)
				if err != nil {
					return err
				}
				jmpFalse = c.emit(OpJumpIfFalse, wReg, 0, 0, nil)
				c.freeReg(1)
			}

			c.emit(OpResultRow, startReg, count, 0, &ResultRowData{
				Columns:  colNames,
				StartReg: startReg,
				Count:    count,
				Regs:     projRegs,
			})
			c.freeReg(count)

			if jmpFalse != -1 {
				c.patchJumpTarget(jmpFalse, c.currentPC())
			}
			return nil
		}

		// 2. Single-table Point Query (WHERE col = val without joins/groups/aggregates/distinct)
		if s.From.Name != "" && len(s.CTEs) == 0 && len(s.Joins) == 0 && len(s.SetOps) == 0 && len(s.GroupBy) == 0 && s.Having == nil && s.Limit != 0 && s.LimitExpr == nil && s.OffsetExpr == nil && s.Offset == 0 && !hasAggregates(s.Projections) && !hasWindowFunctions(s.Projections) && s.Where != nil && !s.Distinct && !s.IsExplain {
			if whereCol, whereVal, ok := ExtractSimpleEq(s.Where); ok {
				fromTbl := s.From.Name
				if strings.Count(s.From.RawName, ".") >= 2 {
					fromTbl = s.From.RawName
				}
				c.emit(OpPointSelect, 0, 0, 0, &PointSelectData{
					Table:       fromTbl,
					WhereCol:    whereCol,
					WhereVal:    whereVal,
					Projections: s.Projections,
					Limit:       s.Limit,
				})
				return nil
			}
		}

		// 3. Fallback to Volcano relational execution engine
		sql := s.RawSQL
		if sql == "" {
			sql = s.String()
		}
		if c.prog.QuerySQL == "" {
			c.prog.QuerySQL = sql
		}
		var projNames []string
		for _, p := range s.Projections {
			if p.Alias != "" {
				projNames = append(projNames, p.Alias)
			} else if colRef, ok := p.Expr.(*ColumnRefExpr); ok {
				projNames = append(projNames, colRef.Name)
			} else if p.Expr != nil {
				projNames = append(projNames, p.Expr.String())
			}
		}
		c.emit(OpRelQuery, 0, 0, 0, &RelQueryData{
			SQL:         sql,
			Projections: projNames,
		})
		return nil

	default:
		return fmt.Errorf("unsupported statement type: %T", stmt)
	}
}

// ExtractSimpleEq extracts a single column equality predicate (e.g. col = val or val = col).
func exprHasColumnRef(expr Expr) bool {
	switch e := expr.(type) {
	case nil:
		return false
	case *ColumnRefExpr:
		return true
	case *BinaryExpr:
		return exprHasColumnRef(e.Left) || exprHasColumnRef(e.Right)
	case *UnaryExpr:
		return exprHasColumnRef(e.Expr)
	case *FunctionCallExpr:
		for _, a := range e.Args {
			if exprHasColumnRef(a) {
				return true
			}
		}
		return false
	case *CastExpr:
		return exprHasColumnRef(e.Expr)
	default:
		return false
	}
}

func ExtractSimpleEq(expr Expr) (string, Expr, bool) {
	if expr == nil {
		return "", nil, false
	}
	if bin, ok := expr.(*BinaryExpr); ok && bin.Op == TokenEq {
		if colRef, ok := bin.Left.(*ColumnRefExpr); ok && !exprHasColumnRef(bin.Right) {
			return cleanVarName(colRef.Name), bin.Right, true
		} else if colRef, ok := bin.Right.(*ColumnRefExpr); ok && !exprHasColumnRef(bin.Left) {
			return cleanVarName(colRef.Name), bin.Left, true
		}
	}
	return "", nil, false
}

var aggregateFuncNames = map[string]bool{
	"COUNT":             true,
	"SUM":               true,
	"AVG":               true,
	"MIN":               true,
	"MAX":               true,
	"STRING_AGG":        true,
	"GROUP_CONCAT":      true,
	"PERCENTILE_CONT":   true,
	"PERCENTILE_DISC":   true,
	"APPROX_PERCENTILE": true,
	"MEDIAN":            true,
	"JSON_AGG":          true,
	"JSONB_AGG":         true,
	"JSON_ARRAYAGG":     true,
	"JSON_OBJECTAGG":    true,
}

func exprHasAggregate(e Expr, depth int) bool {
	if e == nil || depth > 64 {
		return false
	}
	switch n := e.(type) {
	case *FunctionCallExpr:
		if aggregateFuncNames[strings.ToUpper(n.Name)] {
			return true
		}
		for _, a := range n.Args {
			if exprHasAggregate(a, depth+1) {
				return true
			}
		}
	case *WithinGroupExpr:
		return true
	case *BinaryExpr:
		return exprHasAggregate(n.Left, depth+1) || exprHasAggregate(n.Right, depth+1)
	case *UnaryExpr:
		return exprHasAggregate(n.Expr, depth+1)
	case *CastExpr:
		return exprHasAggregate(n.Expr, depth+1)
	case *CaseExpr:
		if exprHasAggregate(n.Operand, depth+1) || exprHasAggregate(n.Else, depth+1) {
			return true
		}
		for _, w := range n.Whens {
			if exprHasAggregate(w.Condition, depth+1) || exprHasAggregate(w.Result, depth+1) {
				return true
			}
		}
	case *InExpr:
		if exprHasAggregate(n.Expr, depth+1) {
			return true
		}
		for _, item := range n.List {
			if exprHasAggregate(item, depth+1) {
				return true
			}
		}
	case *BetweenExpr:
		return exprHasAggregate(n.Expr, depth+1) || exprHasAggregate(n.Low, depth+1) || exprHasAggregate(n.High, depth+1)
	case *IsNullExpr:
		return exprHasAggregate(n.Expr, depth+1)
	}
	return false
}

func exprHasWindow(e Expr, depth int) bool {
	if e == nil || depth > 64 {
		return false
	}
	switch n := e.(type) {
	case *FunctionCallExpr:
		if n.HasOver {
			return true
		}
		for _, a := range n.Args {
			if exprHasWindow(a, depth+1) {
				return true
			}
		}
	case *WithinGroupExpr:
		if n.HasOver {
			return true
		}
	case *BinaryExpr:
		return exprHasWindow(n.Left, depth+1) || exprHasWindow(n.Right, depth+1)
	case *UnaryExpr:
		return exprHasWindow(n.Expr, depth+1)
	case *CastExpr:
		return exprHasWindow(n.Expr, depth+1)
	case *CaseExpr:
		if exprHasWindow(n.Operand, depth+1) || exprHasWindow(n.Else, depth+1) {
			return true
		}
		for _, w := range n.Whens {
			if exprHasWindow(w.Condition, depth+1) || exprHasWindow(w.Result, depth+1) {
				return true
			}
		}
	}
	return false
}

func hasAggregates(projections []Projection) bool {
	for _, p := range projections {
		if exprHasAggregate(p.Expr, 0) {
			return true
		}
	}
	return false
}

func hasWindowFunctions(projections []Projection) bool {
	for _, p := range projections {
		if exprHasWindow(p.Expr, 0) {
			return true
		}
	}
	return false
}

func (c *Compiler) resolveGotos() error {
	for _, fix := range c.unresolvedGotos {
		labelKey := strings.ToLower(fix.label)
		targetPC, ok := c.labels[labelKey]
		if !ok {
			return fmt.Errorf("label %q is not defined", fix.label)
		}
		targetTryDepth := c.labelTryDepths[labelKey]
		targetTryCatchDepth := c.labelTryCatchDepths[labelKey]
		if fix.tryDepth < targetTryDepth || fix.tryCatchDepth < targetTryCatchDepth {
			return fmt.Errorf("GOTO statement cannot reference a label inside a TRY or CATCH block")
		}
		if fix.tryDepth > targetTryDepth {
			trampolinePC := c.currentPC()
			for k := 0; k < fix.tryDepth-targetTryDepth; k++ {
				c.emit(OpPopCatch, 0, 0, 0, nil)
			}
			c.emit(OpJump, 0, int32(targetPC), 0, nil)
			c.prog.Instructions[fix.pc].B = int32(trampolinePC)
		} else {
			c.prog.Instructions[fix.pc].B = int32(targetPC)
		}
	}
	return nil
}

func (c *Compiler) isIntegerExpr(e Expr) bool {
	if e == nil {
		return false
	}
	switch expr := e.(type) {
	case *LiteralExpr:
		return expr.Val.Type == storage.TypeInt && !expr.Val.IsNull
	case *VariableExpr:
		t, ok := c.varTypes[cleanVarName(expr.Name)]
		return ok && t == storage.TypeInt
	case *BinaryExpr:
		switch expr.Op {
		case TokenPlus, TokenMinus, TokenAsterisk, TokenBitwiseOr, TokenBitwiseAnd, TokenBitwiseXor, TokenPgXor:
			return c.isIntegerExpr(expr.Left) && c.isIntegerExpr(expr.Right)
		}
	case *UnaryExpr:
		if expr.Op == TokenMinus || expr.Op == TokenPlus || expr.Op == TokenBitwiseNot {
			return c.isIntegerExpr(expr.Expr)
		}
	}
	return false
}

func isExprCollateCS(expr Expr) bool {
	if expr == nil {
		return false
	}
	if c, ok := expr.(*CollateExpr); ok {
		return sqlutil.IsCaseSensitiveCollation(c.Collation)
	}
	return false
}

func (c *Compiler) compileExpr(expr Expr) (int32, error) {
	if expr == nil {
		r := c.allocReg()
		cIdx := c.internConst(storage.NullValue(storage.TypeUnknown))
		c.emit(OpLoadConst, r, cIdx, 0, nil)
		return r, nil
	}

	switch e := expr.(type) {
	case *LiteralExpr:
		r := c.allocReg()
		cIdx := c.internConst(e.Val)
		c.emit(OpLoadConst, r, cIdx, 0, nil)
		return r, nil

	case *VariableExpr:
		r := c.allocReg()
		varName := cleanVarName(e.Name)
		slot := c.getOrAllocSlot(varName)
		c.emit(OpLoadVar, r, slot, 0, varName)
		return r, nil

	case *ColumnRefExpr:
		r := c.allocReg()
		varName := cleanVarName(e.Name)
		slot := c.getSlot(varName)
		c.emit(OpLoadVar, r, slot, 0, varName)
		return r, nil

	case *UnaryExpr:
		valReg, err := c.compileExpr(e.Expr)
		if err != nil {
			return 0, err
		}
		switch e.Op {
		case TokenPlus:
			// Unary + is a numeric no-op
		case TokenMinus:
			c.emit(OpNeg, valReg, valReg, 0, nil)
		case TokenNot:
			c.emit(OpNot, valReg, valReg, 0, nil)
		case TokenBitwiseNot:
			c.emit(OpBitNot, valReg, valReg, 0, nil)
		default:
			return 0, fmt.Errorf("unsupported unary operator: %v", e.Op)
		}
		return valReg, nil

	case *BinaryExpr:
		leftReg, err := c.compileExpr(e.Left)
		if err != nil {
			return 0, err
		}
		rightReg, err := c.compileExpr(e.Right)
		if err != nil {
			return 0, err
		}
		isInt := c.isIntegerExpr(e.Left) && c.isIntegerExpr(e.Right)
		switch e.Op {
		case TokenPlus:
			if isInt {
				c.emit(OpAddInt, leftReg, leftReg, rightReg, nil)
			} else {
				c.emit(OpAdd, leftReg, leftReg, rightReg, nil)
			}
		case TokenMinus:
			if isInt {
				c.emit(OpSubInt, leftReg, leftReg, rightReg, nil)
			} else {
				c.emit(OpSub, leftReg, leftReg, rightReg, nil)
			}
		case TokenAsterisk:
			if isInt {
				c.emit(OpMulInt, leftReg, leftReg, rightReg, nil)
			} else {
				c.emit(OpMul, leftReg, leftReg, rightReg, nil)
			}
		case TokenSlash:
			c.emit(OpDiv, leftReg, leftReg, rightReg, nil)
		case TokenDiv:
			c.emit(OpIntDiv, leftReg, leftReg, rightReg, nil)
		case TokenPercent:
			c.emit(OpMod, leftReg, leftReg, rightReg, nil)
		case TokenEq:
			if isInt {
				c.emit(OpEqInt, leftReg, leftReg, rightReg, nil)
			} else {
				var flags uint8
				if isExprCollateCS(e.Left) || isExprCollateCS(e.Right) {
					flags = 1
				}
				c.emitWithFlags(OpEq, flags, leftReg, leftReg, rightReg, nil)
			}
		case TokenNeq:
			if isInt {
				c.emit(OpNeqInt, leftReg, leftReg, rightReg, nil)
			} else {
				var flags uint8
				if isExprCollateCS(e.Left) || isExprCollateCS(e.Right) {
					flags = 1
				}
				c.emitWithFlags(OpNeq, flags, leftReg, leftReg, rightReg, nil)
			}
		case TokenLt:
			if isInt {
				c.emit(OpLtInt, leftReg, leftReg, rightReg, nil)
			} else {
				c.emit(OpLt, leftReg, leftReg, rightReg, nil)
			}
		case TokenLte:
			if isInt {
				c.emit(OpLteInt, leftReg, leftReg, rightReg, nil)
			} else {
				c.emit(OpLte, leftReg, leftReg, rightReg, nil)
			}
		case TokenGt:
			if isInt {
				c.emit(OpGtInt, leftReg, leftReg, rightReg, nil)
			} else {
				c.emit(OpGt, leftReg, leftReg, rightReg, nil)
			}
		case TokenGte:
			if isInt {
				c.emit(OpGteInt, leftReg, leftReg, rightReg, nil)
			} else {
				c.emit(OpGte, leftReg, leftReg, rightReg, nil)
			}
		case TokenAnd:
			c.emit(OpAnd, leftReg, leftReg, rightReg, nil)
		case TokenOr:
			c.emit(OpOr, leftReg, leftReg, rightReg, nil)
		case TokenBitwiseOr:
			c.emit(OpBitOr, leftReg, leftReg, rightReg, nil)
		case TokenBitwiseAnd:
			c.emit(OpBitAnd, leftReg, leftReg, rightReg, nil)
		case TokenBitwiseXor:
			c.emit(OpBitXor, leftReg, leftReg, rightReg, nil)
		case TokenPgXor:
			c.emitWithFlags(OpBitXor, 1, leftReg, leftReg, rightReg, nil)
		case TokenBitwiseNot, TokenRegexMatch:
			c.emitWithFlags(OpLike, 8, leftReg, leftReg, rightReg, nil)
		case TokenRegexMatchCI:
			c.emitWithFlags(OpLike, 12, leftReg, leftReg, rightReg, nil)
		case TokenNotRegexMatch:
			c.emitWithFlags(OpLike, 8, leftReg, leftReg, rightReg, nil)
			c.emit(OpNot, leftReg, leftReg, 0, nil)
		case TokenNotRegexMatchCI:
			c.emitWithFlags(OpLike, 12, leftReg, leftReg, rightReg, nil)
			c.emit(OpNot, leftReg, leftReg, 0, nil)
		default:
			return 0, fmt.Errorf("unsupported binary operator: %v", e.Op)
		}
		c.freeReg(1)
		return leftReg, nil

	case *InExpr:
		if len(e.List) == 1 {
			if colRef, ok := e.List[0].(*ColumnRefExpr); ok && sqlutil.IsSubqueryHashSetToken(colRef.Name) {
				valReg, err := c.compileExpr(e.Expr)
				if err != nil {
					return 0, err
				}
				c.emit(OpSubqueryHashSetIn, valReg, valReg, 0, &CallData{
					Name: colRef.Name,
				})
				if e.Not {
					c.emit(OpNot, valReg, valReg, 0, nil)
				}
				return valReg, nil
			}
		}
		valReg, err := c.compileExpr(e.Expr)
		if err != nil {
			return 0, err
		}
		var itemRegs []int32
		for _, item := range e.List {
			ir, err := c.compileExpr(item)
			if err != nil {
				return 0, err
			}
			itemRegs = append(itemRegs, ir)
		}
		c.emit(OpIn, valReg, valReg, int32(len(itemRegs)), &CallData{
			ArgRegs: itemRegs,
		})
		c.freeReg(int32(len(itemRegs)))
		if e.Not {
			c.emit(OpNot, valReg, valReg, 0, nil)
		}
		return valReg, nil

	case *BetweenExpr:
		valReg, err := c.compileExpr(e.Expr)
		if err != nil {
			return 0, err
		}
		lowReg, err := c.compileExpr(e.Low)
		if err != nil {
			return 0, err
		}
		highReg, err := c.compileExpr(e.High)
		if err != nil {
			return 0, err
		}
		var flags uint8
		if e.Not {
			flags = 1
		}
		c.emitWithFlags(OpBetween, flags, valReg, lowReg, highReg, nil)
		c.freeReg(2)
		return valReg, nil

	case *LikeExpr:
		valReg, err := c.compileExpr(e.Expr)
		if err != nil {
			return 0, err
		}
		patReg, err := c.compileExpr(e.Pattern)
		if err != nil {
			return 0, err
		}
		var flags uint8
		if e.Not {
			flags |= 1
		}
		if e.CaseInsensitive {
			flags |= 4 // explicit ILIKE
		}
		var aux any
		if e.Escape != nil {
			escReg, err := c.compileExpr(e.Escape)
			if err != nil {
				return 0, err
			}
			aux = escReg
			c.emitWithFlags(OpLike, flags, valReg, valReg, patReg, aux)
			c.freeReg(2)
		} else {
			c.emitWithFlags(OpLike, flags, valReg, valReg, patReg, nil)
			c.freeReg(1)
		}
		return valReg, nil

	case *CollateExpr:
		return c.compileExpr(e.Expr)

	case *IsNullExpr:
		valReg, err := c.compileExpr(e.Expr)
		if err != nil {
			return 0, err
		}
		if e.Not {
			c.emit(OpIsNotNull, valReg, valReg, 0, nil)
		} else {
			c.emit(OpIsNull, valReg, valReg, 0, nil)
		}
		return valReg, nil

	case *IsDistinctExpr:
		leftReg, err := c.compileExpr(e.Left)
		if err != nil {
			return 0, err
		}
		rightReg, err := c.compileExpr(e.Right)
		if err != nil {
			return 0, err
		}
		r := c.allocReg()
		if e.Not {
			c.emit(OpIsNotDistinct, r, leftReg, rightReg, nil)
		} else {
			c.emit(OpIsDistinct, r, leftReg, rightReg, nil)
		}
		return r, nil

	case *CaseExpr:
		if err := validateCaseBranchResultTypes(e, nil, nil, nil); err != nil {
			return 0, err
		}
		r := c.allocReg()
		var endJumps []int

		var opReg int32 = -1
		if e.Operand != nil {
			var err error
			opReg, err = c.compileExpr(e.Operand)
			if err != nil {
				return 0, err
			}
		}

		for _, w := range e.Whens {
			var jmpNext int
			if opReg >= 0 {
				valReg, err := c.compileExpr(w.Condition)
				if err != nil {
					return 0, err
				}
				cmpReg := c.allocReg()
				c.emit(OpEq, cmpReg, opReg, valReg, nil)
				jmpNext = c.emit(OpJumpIfFalse, cmpReg, 0, 0, nil)
				c.freeReg(2)
			} else {
				condReg, err := c.compileExpr(w.Condition)
				if err != nil {
					return 0, err
				}
				jmpNext = c.emit(OpJumpIfFalse, condReg, 0, 0, nil)
				c.freeReg(1)
			}

			resReg, err := c.compileExpr(w.Result)
			if err != nil {
				return 0, err
			}
			c.emit(OpCopy, r, resReg, 0, nil)
			c.freeReg(1)

			endJmp := c.emit(OpJump, 0, 0, 0, nil)
			endJumps = append(endJumps, endJmp)
			c.prog.Instructions[jmpNext].B = int32(c.currentPC())
		}

		if opReg >= 0 {
			c.freeReg(1)
		}

		if e.Else != nil {
			elseReg, err := c.compileExpr(e.Else)
			if err != nil {
				return 0, err
			}
			c.emit(OpCopy, r, elseReg, 0, nil)
			c.freeReg(1)
		} else {
			cIdx := c.internConst(storage.NullValue(storage.TypeUnknown))
			c.emit(OpLoadConst, r, cIdx, 0, nil)
		}

		endPC := c.currentPC()
		for _, jmp := range endJumps {
			c.prog.Instructions[jmp].B = int32(endPC)
		}
		return r, nil

	case *FunctionCallExpr:
		fnName := strings.ToUpper(e.Name)
		if err := ValidateBuiltinArity(fnName, len(e.Args)); err != nil {
			return 0, err
		}
		if IsAggregateFunctionName(fnName) {
			return 0, fmt.Errorf("aggregate function %s is not supported in scalar VDBE expression", fnName)
		}
		if fnName == "MAKE_INTERVAL" {
			return 0, fmt.Errorf("make_interval requires row evaluator")
		}
		if fnName == "IIF" && len(e.Args) == 3 {
			if lit, ok := e.Args[0].(*LiteralExpr); ok && lit.Val.IsNull {
				return 0, fmt.Errorf("An expression of non-boolean type specified in a context where a condition is expected, near ','.")
			}
			return c.compileExpr(&CaseExpr{
				Whens: []CaseWhen{{Condition: e.Args[0], Result: e.Args[1]}},
				Else:  e.Args[2],
			})
		}
		if (fnName == "COALESCE" || fnName == "IFNULL" || fnName == "NVL") && len(e.Args) > 0 {
			if fnName == "COALESCE" {
				if err := ValidateCoalesceLiteralTypes(e.Args); err != nil {
					return 0, err
				}
			}
			r := c.allocReg()
			var endJumps []int
			for i, a := range e.Args {
				argReg, err := c.compileExpr(a)
				if err != nil {
					return 0, err
				}
				c.emit(OpCopy, r, argReg, 0, nil)
				c.freeReg(1)
				if i < len(e.Args)-1 {
					chkReg := c.allocReg()
					c.emit(OpIsNotNull, chkReg, r, 0, nil)
					jmpNotNull := c.emit(OpJumpIfTrue, chkReg, 0, 0, nil)
					c.freeReg(1)
					endJumps = append(endJumps, jmpNotNull)
				}
			}
			endPC := c.currentPC()
			for _, jmp := range endJumps {
				c.prog.Instructions[jmp].B = int32(endPC)
			}
			return r, nil
		}
		var argRegs []int32
		for _, a := range e.Args {
			ar, err := c.compileExpr(a)
			if err != nil {
				return 0, err
			}
			argRegs = append(argRegs, ar)
		}
		var r int32
		if len(argRegs) > 0 {
			r = argRegs[0]
			if len(argRegs) > 1 {
				c.freeReg(int32(len(argRegs) - 1))
			}
		} else {
			r = c.allocReg()
		}
		if isBuiltinFunction(fnName) {
			c.emit(OpCallBuiltin, r, int32(len(argRegs)), 0, &CallData{
				Name:    fnName,
				ArgRegs: argRegs,
			})
		} else {
			c.emit(OpCallUDF, r, int32(len(argRegs)), 0, &CallData{
				Name:    e.Name,
				ArgRegs: argRegs,
			})
		}
		return r, nil

	case *ScalarSubqueryExpr:
		col := e.Column
		tbl := e.Table
		whereVal := e.Where
		if e.Query != nil {
			if len(e.Query.Projections) > 0 {
				col = e.Query.Projections[0].String()
			}
			tbl = e.Query.From.Name
			whereVal = e.Query.Where
		}
		if tbl == "" {
			if e.Query != nil && len(e.Query.Projections) > 0 && e.Query.Projections[0].Expr != nil {
				return c.compileExpr(e.Query.Projections[0].Expr)
			}
		}
		r := c.allocReg()
		c.emit(OpSelectInto, r, 0, 0, &SelectIntoData{
			Column:        col,
			Table:         tbl,
			WhereVal:      whereVal,
			EnforceScalar: true,
		})
		return r, nil

	case *ExistsExpr:
		tbl := ""
		var whereVal Expr
		if e.Query != nil {
			tbl = e.Query.From.Name
			whereVal = e.Query.Where
		}
		r := c.allocReg()
		subReg := c.allocReg()
		c.emit(OpSelectInto, subReg, 0, 0, &SelectIntoData{
			Column:   "1",
			Table:    tbl,
			WhereVal: whereVal,
		})
		if !e.Not {
			c.emit(OpIsNotNull, r, subReg, 0, nil)
		} else {
			c.emit(OpIsNull, r, subReg, 0, nil)
		}
		c.freeReg(1)
		return r, nil

	case *CastExpr:
		if e.IsInterval {
			return 0, fmt.Errorf("interval cast requires row evaluator")
		}
		srcReg, err := c.compileExpr(e.Expr)
		if err != nil {
			return 0, err
		}
		c.emit(OpCast, srcReg, srcReg, 0, &CastData{
			TargetType:     e.TargetType,
			Precision:      e.Precision,
			Scale:          e.Scale,
			Style:          e.Style,
			Try:            e.Try,
			IsFixed:        e.IsFixed,
			IsRegNamespace: e.IsRegNamespace,
			IsRegType:      e.IsRegType,
		})
		return srcReg, nil

	default:
		return 0, fmt.Errorf("unsupported expression: %T", expr)
	}
}

func isBuiltinFunction(name string) bool {
	return IsBuiltinFunction(name)
}

func cleanVarName(name string) string {
	name = strings.TrimSpace(name)
	if strings.HasPrefix(name, "@@") {
		return name
	}
	name = strings.TrimPrefix(name, "@")
	name = strings.Trim(name, "[]\"'`")
	if strings.HasPrefix(strings.ToLower(name), "dbo.") {
		name = name[4:]
	}
	return strings.Trim(name, "[]\"'`")
}

// IsDefaultKeyword reports whether an expression is the literal DEFAULT keyword.
func IsDefaultKeyword(e Expr) bool {
	if col, ok := e.(*ColumnRefExpr); ok {
		return strings.EqualFold(col.Name, "DEFAULT")
	}
	return false
}
