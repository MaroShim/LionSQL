package proc

import (
	"fmt"
	"strconv"
	"strings"

	"lionsql/pkg/storage"
)

// ParseStatement parses a single statement from the current token position.
func (p *Parser) ParseStatement() (Statement, error) {
	return p.parseStatement()
}

func (p *Parser) parseStatement() (Statement, error) {
	switch p.curToken.Type {
	case TokenBegin:
		if p.peekTokenIs(TokenTry) {
			return p.parseTryCatch()
		}
		if p.peekTokenIs(TokenTransaction) || p.peekTokenIs(TokenTran) {
			return p.parseTx()
		}
		return p.parseBlock()
	case TokenDeclare:
		return p.parseDeclare()
	case TokenOpen:
		return p.parseOpen()
	case TokenFetch:
		return p.parseFetch()
	case TokenClose:
		return p.parseClose()
	case TokenDeallocate:
		return p.parseDeallocate()
	case TokenSet:
		return p.parseSet()
	case TokenIf:
		return p.parseIf()
	case TokenWhile:
		return p.parseWhile()
	case TokenReturn:
		return p.parseReturn()
	case TokenPrint:
		return p.parsePrint()
	case TokenRaiserror:
		return p.parseRaiserror()
	case TokenThrow:
		return p.parseThrow()
	case TokenBreak:
		p.nextToken()
		if p.curTokenIs(TokenSemicolon) {
			p.nextToken()
		}
		return &BreakStmt{}, nil
	case TokenContinue:
		p.nextToken()
		if p.curTokenIs(TokenSemicolon) {
			p.nextToken()
		}
		return &ContinueStmt{}, nil
	case TokenCommit, TokenRollback, TokenSave, TokenSavepoint:
		return p.parseTx()
	case TokenSemicolon:
		p.nextToken() // eat empty statement / stray semicolon
		return &BlockStmt{}, nil
	case TokenSelect:
		return p.parseSelect()
	case TokenWith:
		return p.parseWith()
	case TokenLParen:
		// Parenthesized statement, e.g. (SELECT ...)
		p.nextToken() // eat '('
		stmt, err := p.parseStatement()
		if err != nil {
			return nil, err
		}
		if !p.curTokenIs(TokenRParen) {
			return nil, fmt.Errorf("expected ')', got %s at %d:%d", p.curToken.Literal, p.curToken.Line, p.curToken.Col)
		}
		p.nextToken() // eat ')'
		if p.curTokenIs(TokenSemicolon) {
			p.nextToken()
		}
		return stmt, nil
	case TokenInsert:
		return p.parseInsert()
	case TokenUpdate:
		return p.parseUpdate()
	case TokenDelete:
		return p.parseDelete()
	case TokenTruncate:
		return p.parseTruncate()
	case TokenMerge:
		return p.parseMerge()
	case TokenExec:
		return p.parseExec()
	case TokenGoto:
		return p.parseGoto()
	case TokenWaitfor:
		return p.parseWaitfor()
	case TokenAlter:
		return p.ParseAlterTable()
	case TokenCreate:
		if p.peekTokenIs(TokenTable) {
			return p.ParseCreateTable()
		}
		if p.peekTokenIs(TokenIndex) || p.peekTokenIs(TokenUnique) {
			return p.ParseCreateIndex()
		}
		return nil, fmt.Errorf("unsupported CREATE statement in procedure body: %s at %d:%d",
			p.peekToken.Literal, p.peekToken.Line, p.peekToken.Col)
	case TokenDrop:
		p.nextToken() // eat DROP
		if p.curTokenIs(TokenTable) {
			return p.parseDropTable()
		}
		if p.curTokenIs(TokenIndex) {
			return p.parseDropIndex()
		}
		return nil, fmt.Errorf("unsupported DROP statement in procedure body: %s at %d:%d",
			p.curToken.Literal, p.curToken.Line, p.curToken.Col)
	case TokenIdent:
		if p.peekTokenIs(TokenColon) {
			label := p.curToken.Literal
			p.nextToken() // move to ':'
			p.nextToken() // eat ':'
			return &LabelStmt{Label: label}, nil
		}
		return nil, fmt.Errorf("unexpected token in statement: %s at %d:%d",
			p.curToken.Literal, p.curToken.Line, p.curToken.Col)
	default:
		return nil, fmt.Errorf("unexpected token in statement: %s at %d:%d",
			p.curToken.Literal, p.curToken.Line, p.curToken.Col)
	}
}

func (p *Parser) parseGoto() (Statement, error) {
	p.nextToken() // eat GOTO
	if !p.curTokenIs(TokenIdent) {
		return nil, fmt.Errorf("expected label name after GOTO, got %s at %d:%d", p.curToken.Literal, p.curToken.Line, p.curToken.Col)
	}
	label := p.curToken.Literal
	p.nextToken()
	if p.curTokenIs(TokenSemicolon) {
		p.nextToken()
	}
	return &GotoStmt{Label: label}, nil
}

func (p *Parser) parseTruncate() (Statement, error) {
	return p.ParseTruncate()
}

func (p *Parser) parseMerge() (Statement, error) {
	startPos := p.curToken.Pos
	endPos := p.curToken.End
	for !p.curTokenIs(TokenEOF) && !p.curTokenIs(TokenSemicolon) && !p.curTokenIs(TokenEnd) {
		endPos = p.curToken.End
		p.nextToken()
	}
	if p.curTokenIs(TokenSemicolon) {
		endPos = p.curToken.End
		p.nextToken() // eat ';'
	}
	var rawSQL string
	src := p.rawInput
	if src == "" && p.l != nil {
		src = p.l.input
	}
	if src != "" && startPos >= 0 && endPos <= len(src) && startPos <= endPos {
		rawSQL = strings.TrimSpace(src[startPos:endPos])
	}
	return &MergeStmt{SQL: rawSQL}, nil
}

func (p *Parser) parseOpen() (Statement, error) {
	p.nextToken() // eat OPEN
	curName := p.curToken.Literal
	p.nextToken()
	if p.curTokenIs(TokenSemicolon) {
		p.nextToken()
	}
	return &OpenCursorStmt{Name: curName}, nil
}

func (p *Parser) parseClose() (Statement, error) {
	p.nextToken() // eat CLOSE
	curName := p.curToken.Literal
	p.nextToken()
	if p.curTokenIs(TokenSemicolon) {
		p.nextToken()
	}
	return &CloseCursorStmt{Name: curName}, nil
}

func (p *Parser) parseDeallocate() (Statement, error) {
	p.nextToken() // eat DEALLOCATE
	for p.curTokenIs(TokenCursor) || strings.EqualFold(p.curToken.Literal, "GLOBAL") || strings.EqualFold(p.curToken.Literal, "LOCAL") {
		p.nextToken()
	}
	curName := p.curToken.Literal
	p.nextToken()
	if p.curTokenIs(TokenSemicolon) {
		p.nextToken()
	}
	return &DeallocateCursorStmt{Name: curName}, nil
}

func (p *Parser) parseFetch() (Statement, error) {
	p.nextToken() // eat FETCH
	for p.curTokenIs(TokenNext) || p.curTokenIs(TokenFrom) || strings.EqualFold(p.curToken.Literal, "GLOBAL") || strings.EqualFold(p.curToken.Literal, "LOCAL") {
		p.nextToken()
	}
	curName := p.curToken.Literal
	p.nextToken()

	if !p.curTokenIs(TokenInto) {
		return nil, fmt.Errorf("expected INTO in FETCH, got %s", p.curToken.Literal)
	}
	p.nextToken()

	intoVars := make([]string, 0)
	for p.curTokenIs(TokenVariable) {
		intoVars = append(intoVars, p.curToken.Literal)
		p.nextToken()
		if p.curTokenIs(TokenComma) {
			p.nextToken()
		} else {
			break
		}
	}

	if p.curTokenIs(TokenSemicolon) {
		p.nextToken()
	}

	return &FetchNextStmt{CursorName: curName, IntoVars: intoVars}, nil
}

func (p *Parser) parseTryCatch() (Statement, error) {
	p.nextToken() // eat BEGIN
	p.nextToken() // eat TRY

	var tryStmts []Statement
	for !p.curTokenIs(TokenEnd) && !p.curTokenIs(TokenEOF) {
		stmt, err := p.parseStatement()
		if err != nil {
			return nil, err
		}
		if stmt != nil {
			tryStmts = append(tryStmts, stmt)
		}
		if p.curTokenIs(TokenSemicolon) {
			p.nextToken()
		}
	}

	if !p.curTokenIs(TokenEnd) {
		return nil, fmt.Errorf("expected END TRY, got %s", p.curToken.Literal)
	}
	p.nextToken() // eat END
	if !p.curTokenIs(TokenTry) {
		return nil, fmt.Errorf("expected TRY after END, got %s", p.curToken.Literal)
	}
	p.nextToken() // eat TRY

	if p.curTokenIs(TokenSemicolon) {
		p.nextToken()
	}

	if !p.curTokenIs(TokenBegin) {
		return nil, fmt.Errorf("expected BEGIN CATCH, got %s", p.curToken.Literal)
	}
	p.nextToken() // eat BEGIN
	if !p.curTokenIs(TokenCatch) {
		return nil, fmt.Errorf("expected CATCH after BEGIN, got %s", p.curToken.Literal)
	}
	p.nextToken() // eat CATCH

	var catchStmts []Statement
	for !p.curTokenIs(TokenEnd) && !p.curTokenIs(TokenEOF) {
		stmt, err := p.parseStatement()
		if err != nil {
			return nil, err
		}
		if stmt != nil {
			catchStmts = append(catchStmts, stmt)
		}
		if p.curTokenIs(TokenSemicolon) {
			p.nextToken()
		}
	}

	if !p.curTokenIs(TokenEnd) {
		return nil, fmt.Errorf("expected END CATCH, got %s", p.curToken.Literal)
	}
	p.nextToken() // eat END
	if !p.curTokenIs(TokenCatch) {
		return nil, fmt.Errorf("expected CATCH after END, got %s", p.curToken.Literal)
	}
	p.nextToken() // eat CATCH

	if p.curTokenIs(TokenSemicolon) {
		p.nextToken()
	}

	return &TryCatchStmt{
		TryBody:   &BlockStmt{Statements: tryStmts},
		CatchBody: &BlockStmt{Statements: catchStmts},
	}, nil
}

func (p *Parser) parseThrow() (Statement, error) {
	p.nextToken() // eat THROW
	var errNum int32 = 50000
	msg := "An error occurred"
	var state byte = 1

	if p.curTokenIs(TokenInt) {
		if n, err := strconv.ParseInt(p.curToken.Literal, 10, 32); err == nil {
			errNum = int32(n)
		}
		p.nextToken() // eat errNum
		if p.curTokenIs(TokenComma) {
			p.nextToken() // eat comma
			if p.curTokenIs(TokenString) {
				msg = p.curToken.Literal
				p.nextToken()
			}
			if p.curTokenIs(TokenComma) {
				p.nextToken()
				if p.curTokenIs(TokenInt) {
					if st, err := strconv.Atoi(p.curToken.Literal); err == nil {
						state = byte(st)
					}
					p.nextToken()
				}
			}
		}
	} else if p.curTokenIs(TokenString) {
		msg = p.curToken.Literal
		p.nextToken()
	}

	if p.curTokenIs(TokenSemicolon) {
		p.nextToken()
	}

	return &ThrowStmt{
		ErrorNumber: errNum,
		Severity:    16,
		State:       state,
		Message:     msg,
	}, nil
}

func (p *Parser) parseBlock() (Statement, error) {
	p.nextToken() // eat BEGIN
	var stmts []Statement

	for !p.curTokenIs(TokenEnd) && !p.curTokenIs(TokenEOF) {
		stmt, err := p.parseStatement()
		if err != nil {
			return nil, err
		}
		if stmt != nil {
			stmts = append(stmts, stmt)
		}
		if p.curTokenIs(TokenSemicolon) {
			p.nextToken()
		}
	}

	if !p.curTokenIs(TokenEnd) {
		return nil, fmt.Errorf("expected END at end of block, got %s", p.curToken.Literal)
	}
	p.nextToken() // eat END

	return &BlockStmt{Statements: stmts}, nil
}

func isCursorModifier(lit string) bool {
	upper := strings.ToUpper(lit)
	switch upper {
	case "LOCAL", "GLOBAL", "FORWARD_ONLY", "FAST_FORWARD", "READ_ONLY",
		"STATIC", "DYNAMIC", "KEYSET", "SCROLL", "INSENSITIVE", "TYPE_WARNING":
		return true
	default:
		return false
	}
}

func (p *Parser) parseDeclare() (Statement, error) {
	p.nextToken() // eat DECLARE

	// Check if this is DECLARE @name / name [LOCAL|GLOBAL] [FORWARD_ONLY...] CURSOR ...
	name := p.curToken.Literal
	p.nextToken()

	isCursor := false
	if p.curTokenIs(TokenCursor) {
		isCursor = true
		p.nextToken() // eat CURSOR
	} else if isCursorModifier(p.curToken.Literal) {
		for isCursorModifier(p.curToken.Literal) {
			p.nextToken()
			if p.curTokenIs(TokenCursor) {
				isCursor = true
				p.nextToken() // eat CURSOR
				break
			}
		}
	}

	if isCursor {
		for isCursorModifier(p.curToken.Literal) {
			p.nextToken()
		}
		if !p.curTokenIs(TokenFor) {
			return nil, fmt.Errorf("expected FOR after CURSOR, got %s", p.curToken.Literal)
		}
		p.nextToken() // eat FOR

		if !p.curTokenIs(TokenSelect) {
			return nil, fmt.Errorf("expected SELECT in CURSOR FOR, got %s", p.curToken.Literal)
		}
		p.nextToken() // eat SELECT
		selStmt, err := p.parseGeneralSelect()
		if err != nil {
			return nil, err
		}

		var cols []string
		for _, proj := range selStmt.Projections {
			name := proj.Alias
			if name == "" {
				if colRef, ok := proj.Expr.(*ColumnRefExpr); ok {
					name = colRef.Name
				} else if proj.Expr != nil {
					name = proj.Expr.String()
				}
			}
			cols = append(cols, name)
		}

		if p.curTokenIs(TokenSemicolon) {
			p.nextToken()
		}

		var querySQL string
		if selStmt != nil && (hasWindowFunctions(selStmt.Projections) || hasAggregates(selStmt.Projections) || len(selStmt.Joins) > 0 || len(selStmt.CTEs) > 0) {
			querySQL = selStmt.String()
		}

		return &DeclareCursorStmt{
			Name:     name,
			Table:    selStmt.From.Name,
			Columns:  cols,
			Where:    selStmt.Where,
			OrderBy:  selStmt.OrderBy,
			Select:   selStmt,
			QuerySQL: querySQL,
		}, nil
	}

	// Check for table variable declaration: DECLARE @var TABLE (...)
	if p.curTokenIs(TokenTable) {
		p.nextToken() // eat TABLE
		var cols []ColumnDef
		if p.curTokenIs(TokenLParen) {
			p.nextToken() // eat (
			var err error
			cols, err = p.parseColumnDefs()
			if err != nil {
				return nil, err
			}
			if p.curTokenIs(TokenRParen) {
				p.nextToken()
			}
		}
		if p.curTokenIs(TokenSemicolon) {
			p.nextToken()
		}
		return &DeclareTableStmt{Name: name, Columns: cols}, nil
	}

	// Normal variable declaration
	var stmts []Statement
	varName := name
	for {
		if p.curTokenIs(TokenAs) {
			p.nextToken() // eat optional AS keyword: DECLARE @var AS type
		}
		if !p.curTokenIs(TokenIdent) {
			return nil, fmt.Errorf("expected data type for %s, got %s", varName, p.curToken.Literal)
		}
		rawType := strings.ToUpper(strings.TrimSpace(p.curToken.Literal))
		dt := parseDataType(rawType)
		p.nextToken()

		// Parse optional (length/precision, scale) e.g. VARCHAR(50), DECIMAL(15, 2)
		prec := 0
		if p.curTokenIs(TokenLParen) {
			p.nextToken()
			if p.curTokenIs(TokenInt) {
				if parsedInt, err := strconv.Atoi(p.curToken.Literal); err == nil {
					prec = parsedInt
				}
			}
			for !p.curTokenIs(TokenRParen) && !p.curTokenIs(TokenEOF) {
				p.nextToken()
			}
			if p.curTokenIs(TokenRParen) {
				p.nextToken()
			}
		}
		if dt == storage.TypeInt && prec == 0 {
			switch rawType {
			case "TINYINT":
				prec = 1
			case "SMALLINT", "INT2":
				prec = 2
			case "BIGINT", "INT8":
				prec = 8
			default:
				prec = 4
			}
		}

		var initExpr Expr
		if p.curTokenIs(TokenAssign) || p.curTokenIs(TokenEq) {
			p.nextToken() // eat '=' or ':='
			initExpr = p.parseExpression(precLowest)
		}

		stmts = append(stmts, &DeclareStmt{Name: varName, Type: dt, Precision: prec, Init: initExpr})

		if p.curTokenIs(TokenComma) {
			p.nextToken()
			if !p.curTokenIs(TokenVariable) && !p.curTokenIs(TokenIdent) {
				return nil, fmt.Errorf("expected variable name after comma in DECLARE, got %s", p.curToken.Literal)
			}
			varName = p.curToken.Literal
			p.nextToken()
		} else {
			break
		}
	}

	if p.curTokenIs(TokenSemicolon) {
		p.nextToken()
	}

	if len(stmts) == 1 {
		return stmts[0], nil
	}
	return &BlockStmt{Statements: stmts}, nil
}

func (p *Parser) parseSet() (Statement, error) {
	p.nextToken() // eat SET

	// 1. Variable assignment: SET @var = expr or compound SET @var += expr
	if p.curTokenIs(TokenVariable) {
		varName := p.curToken.Literal
		p.nextToken()

		var compoundBinaryOp TokenType
		var isCompound bool
		if op, ok := IsCompoundAssign(p.curToken.Type); ok {
			compoundBinaryOp = op
			isCompound = true
		} else if !p.curTokenIs(TokenEq) && !p.curTokenIs(TokenAssign) {
			return nil, fmt.Errorf("expected = in SET, got %s", p.curToken.Literal)
		}
		p.nextToken()

		expr := p.parseExpression(precLowest)
		if expr == nil {
			return nil, fmt.Errorf("expected expression in SET %s", varName)
		}

		if isCompound {
			expr = &BinaryExpr{
				Left:  &VariableExpr{Name: varName},
				Op:    compoundBinaryOp,
				Right: expr,
			}
		}

		if p.curTokenIs(TokenSemicolon) {
			p.nextToken()
		}

		return &SetStmt{Name: varName, Value: expr}, nil
	}

	// 2. T-SQL Session Options: SET <option> [ON | OFF | value]
	options := make(map[string]string)
	for {
		if p.curTokenIs(TokenSemicolon) || p.curTokenIs(TokenEOF) {
			break
		}
		optName := p.curToken.Literal
		p.nextToken()

		var optVal string = "ON"
		if p.curTokenIs(TokenEq) || p.curTokenIs(TokenAssign) {
			p.nextToken()
			optVal = p.curToken.Literal
			p.nextToken()
		} else if strings.EqualFold(p.curToken.Literal, "ON") || strings.EqualFold(p.curToken.Literal, "OFF") {
			optVal = strings.ToUpper(p.curToken.Literal)
			p.nextToken()
		} else if !p.curTokenIs(TokenComma) && !p.curTokenIs(TokenSemicolon) && !p.curTokenIs(TokenEOF) {
			optVal = p.curToken.Literal
			p.nextToken()
		}
		options[strings.ToUpper(optName)] = optVal

		if p.curTokenIs(TokenComma) {
			p.nextToken()
			continue
		}
		break
	}

	if p.curTokenIs(TokenSemicolon) {
		p.nextToken()
	}

	return &SetOptionStmt{Options: options}, nil
}

func (p *Parser) parseIf() (Statement, error) {
	p.nextToken() // eat IF
	cond := p.parseExpression(precLowest)
	if cond == nil {
		return nil, fmt.Errorf("expected condition in IF")
	}

	thenStmt, err := p.parseStatement()
	if err != nil {
		return nil, err
	}
	if p.curTokenIs(TokenSemicolon) {
		p.nextToken()
	}

	var elseStmt Statement
	if p.curTokenIs(TokenElse) {
		p.nextToken() // eat ELSE
		elseStmt, err = p.parseStatement()
		if err != nil {
			return nil, err
		}
		if p.curTokenIs(TokenSemicolon) {
			p.nextToken()
		}
	}

	return &IfStmt{
		Condition: cond,
		Then:      thenStmt,
		Else:      elseStmt,
	}, nil
}

func (p *Parser) parseWhile() (Statement, error) {
	p.nextToken() // eat WHILE
	cond := p.parseExpression(precLowest)
	if cond == nil {
		return nil, fmt.Errorf("expected condition in WHILE")
	}

	body, err := p.parseStatement()
	if err != nil {
		return nil, err
	}
	if p.curTokenIs(TokenSemicolon) {
		p.nextToken()
	}

	return &WhileStmt{
		Condition: cond,
		Body:      body,
	}, nil
}

func (p *Parser) parseReturn() (Statement, error) {
	p.nextToken() // eat RETURN
	var val Expr
	if !p.curTokenIs(TokenSemicolon) && !p.curTokenIs(TokenEnd) && !p.curTokenIs(TokenEOF) {
		val = p.parseExpression(precLowest)
	}
	if p.curTokenIs(TokenSemicolon) {
		p.nextToken()
	}
	return &ReturnStmt{Value: val}, nil
}

func (p *Parser) parsePrint() (Statement, error) {
	p.nextToken() // eat PRINT
	expr := p.parseExpression(precLowest)
	if p.curTokenIs(TokenSemicolon) {
		p.nextToken()
	}
	return &PrintStmt{Expr: expr}, nil
}

func (p *Parser) parseRaiserror() (Statement, error) {
	p.nextToken() // eat RAISERROR
	if !p.curTokenIs(TokenLParen) {
		return nil, fmt.Errorf("expected ( after RAISERROR")
	}
	p.nextToken()

	var errNum int32 = 50000
	msg := ""
	var sev byte = 16
	var state byte = 1

	if p.curTokenIs(TokenString) {
		msg = p.curToken.Literal
		p.nextToken()
	} else if p.curTokenIs(TokenInt) {
		if n, err := strconv.ParseInt(p.curToken.Literal, 10, 32); err == nil {
			errNum = int32(n)
			msg = fmt.Sprintf("Error %d", errNum)
		}
		p.nextToken()
	} else {
		return nil, fmt.Errorf("expected string message or error number in RAISERROR")
	}

	if p.curTokenIs(TokenComma) {
		p.nextToken()
		if p.curTokenIs(TokenInt) {
			if sVal, err := strconv.Atoi(p.curToken.Literal); err == nil {
				sev = byte(sVal)
			}
			p.nextToken()
		} else {
			p.parseExpression(precLowest)
		}
	}

	if p.curTokenIs(TokenComma) {
		p.nextToken()
		if p.curTokenIs(TokenInt) {
			if stVal, err := strconv.Atoi(p.curToken.Literal); err == nil {
				state = byte(stVal)
			}
			p.nextToken()
		} else {
			p.parseExpression(precLowest)
		}
	}

	// Parse any format arguments if present
	var formatArgs []Expr
	for p.curTokenIs(TokenComma) {
		p.nextToken()
		arg := p.parseExpression(precLowest)
		if arg != nil {
			formatArgs = append(formatArgs, arg)
		}
	}

	if !p.curTokenIs(TokenRParen) {
		return nil, fmt.Errorf("expected ) after RAISERROR")
	}
	p.nextToken()

	// Optional WITH NOWAIT / WITH LOG / WITH SETERROR
	if p.curTokenIs(TokenWith) {
		p.nextToken()
		for !p.curTokenIs(TokenSemicolon) && !p.curTokenIs(TokenEnd) && !p.curTokenIs(TokenEOF) {
			if p.curTokenIs(TokenIdent) || p.curTokenIs(TokenComma) {
				p.nextToken()
			} else {
				break
			}
		}
	}

	if p.curTokenIs(TokenSemicolon) {
		p.nextToken()
	}

	return &RaiseErrorStmt{
		Number:     errNum,
		Severity:   sev,
		State:      state,
		Message:    msg,
		FormatArgs: formatArgs,
	}, nil
}

func (p *Parser) parseTx() (Statement, error) {
	switch p.curToken.Type {
	case TokenBegin:
		p.nextToken() // eat BEGIN
		p.nextToken() // eat TRAN / TRANSACTION
		if p.curTokenIs(TokenSemicolon) {
			p.nextToken()
		}
		return &TxStmt{Action: TxBegin}, nil
	case TokenSave, TokenSavepoint:
		isSavepointKw := p.curTokenIs(TokenSavepoint)
		p.nextToken() // eat SAVE / SAVEPOINT
		if !isSavepointKw && (p.curTokenIs(TokenTran) || p.curTokenIs(TokenTransaction)) {
			p.nextToken() // eat TRAN / TRANSACTION
		}
		if !p.curTokenIs(TokenIdent) {
			return nil, fmt.Errorf("expected savepoint name, got %s", p.curToken.Literal)
		}
		spName := p.curToken.Literal
		p.nextToken()
		if p.curTokenIs(TokenSemicolon) {
			p.nextToken()
		}
		return &TxStmt{Action: TxSavepoint, Name: spName}, nil
	case TokenCommit:
		p.nextToken() // eat COMMIT
		if p.curTokenIs(TokenTran) || p.curTokenIs(TokenTransaction) {
			p.nextToken()
		}
		if p.curTokenIs(TokenSemicolon) {
			p.nextToken()
		}
		return &TxStmt{Action: TxCommit}, nil
	case TokenRollback:
		p.nextToken() // eat ROLLBACK
		if p.curTokenIs(TokenTran) || p.curTokenIs(TokenTransaction) {
			p.nextToken()
		}
		var spName string
		if p.curTokenIs(TokenIdent) {
			spName = p.curToken.Literal
			p.nextToken()
		}
		if p.curTokenIs(TokenSemicolon) {
			p.nextToken()
		}
		if spName != "" && !strings.EqualFold(spName, "WORK") {
			return &TxStmt{Action: TxRollbackTo, Name: spName}, nil
		}
		return &TxStmt{Action: TxRollback}, nil
	default:
		return nil, fmt.Errorf("invalid transaction statement")
	}
}


func (p *Parser) isStatementBoundary() bool {
	switch p.curToken.Type {
	case TokenSemicolon, TokenEnd, TokenEOF,
		TokenSelect, TokenWith, TokenInsert, TokenUpdate, TokenDelete, TokenTruncate, TokenMerge,
		TokenDeclare, TokenSet, TokenIf, TokenElse, TokenWhile, TokenBegin, TokenReturn,
		TokenPrint, TokenRaiserror, TokenThrow, TokenBreak, TokenContinue,
		TokenCommit, TokenRollback, TokenSave, TokenSavepoint,
		TokenOpen, TokenFetch, TokenClose, TokenDeallocate,
		TokenExec, TokenGoto, TokenWaitfor, TokenAlter, TokenCreate, TokenDrop:
		return true
	}
	return false
}

func (p *Parser) parseExec() (Statement, error) {
	p.nextToken() // eat EXEC
	var returnVar string
	if p.curTokenIs(TokenVariable) {
		returnVar = p.curToken.Literal
		p.nextToken() // eat @var
		if !p.curTokenIs(TokenAssign) && !p.curTokenIs(TokenEq) {
			return nil, fmt.Errorf("expected '=' after return variable in EXEC, got %s", p.curToken.Literal)
		}
		p.nextToken() // eat '='
	}

	if p.curTokenIs(TokenLParen) {
		p.nextToken() // eat '('
		expr := p.parseExpression(precLowest)
		if expr == nil {
			return nil, fmt.Errorf("expected expression in dynamic EXEC")
		}
		if !p.curTokenIs(TokenRParen) {
			return nil, fmt.Errorf("expected ')' after dynamic EXEC expression, got %s", p.curToken.Literal)
		}
		p.nextToken() // eat ')'
		if p.curTokenIs(TokenSemicolon) {
			p.nextToken()
		}
		return &DynamicExecStmt{Expr: expr, ReturnVar: returnVar}, nil
	}
	if !p.curTokenIs(TokenIdent) {
		return nil, fmt.Errorf("expected procedure name in EXEC, got %s", p.curToken.Literal)
	}
	name := cleanSchemaPrefix(p.curToken.Literal)
	p.nextToken()

	var args []Expr
	var argNames []string
	var outVars []string
	for !p.isStatementBoundary() {
		arg := p.parseExpression(precLowest)
		argName := ""
		outVar := ""
		if bin, ok := arg.(*BinaryExpr); ok && (bin.Op == TokenEq || bin.Op == TokenAssign) {
			if v, ok := bin.Left.(*VariableExpr); ok {
				argName = v.Name
			}
			arg = bin.Right
		}
		if p.curTokenIs(TokenOutput) || (p.curTokenIs(TokenIdent) && strings.EqualFold(p.curToken.Literal, "OUT")) {
			p.nextToken() // eat OUTPUT / OUT
			if v, ok := arg.(*VariableExpr); ok {
				outVar = v.Name
			}
		}
		if arg != nil {
			args = append(args, arg)
			argNames = append(argNames, argName)
			outVars = append(outVars, outVar)
		}
		if p.curTokenIs(TokenComma) {
			p.nextToken()
		} else {
			break
		}
	}

	if p.curTokenIs(TokenSemicolon) {
		p.nextToken()
	}

	return &ExecStmt{ProcName: name, Args: args, ArgNames: argNames, OutVars: outVars, ReturnVar: returnVar}, nil
}

func (p *Parser) parseWaitfor() (Statement, error) {
	p.nextToken() // eat WAITFOR

	isDelay := true
	if p.curTokenIs(TokenDelay) {
		isDelay = true
		p.nextToken()
	} else if p.curTokenIs(TokenTime) {
		isDelay = false
		p.nextToken()
	} else {
		return nil, fmt.Errorf("expected DELAY or TIME after WAITFOR, got %s", p.curToken.Literal)
	}

	valExpr := p.parseExpression(precLowest)
	if valExpr == nil {
		return nil, fmt.Errorf("expected time expression after WAITFOR")
	}

	if p.curTokenIs(TokenSemicolon) {
		p.nextToken()
	}

	return &WaitforStmt{
		IsDelay: isDelay,
		Value:   valExpr,
	}, nil
}

