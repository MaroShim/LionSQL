package proc

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"

	"lionsql/pkg/storage"
)

// parseBracketArrayLiteral parses PostgreSQL ARRAY['a', 'b', ...] bracketed array literals
// into a JSON-encoded string LiteralExpr compatible with storage.ParseStringArray.
func (p *Parser) parseBracketArrayLiteral() Expr {
	raw := p.curToken.Literal
	p.nextToken()
	if len(raw) < 2 {
		p.addError(fmt.Sprintf("malformed ARRAY literal: %q", raw))
		return nil
	}
	inner := strings.TrimSpace(raw[1 : len(raw)-1])
	var elems []string
	if inner != "" {
		sub := NewParser(NewLexer(inner))
		for !sub.curTokenIs(TokenEOF) {
			expr := sub.parseExpression(precLowest)
			if expr == nil || len(sub.errors) > 0 {
				p.addError(fmt.Sprintf("invalid element in ARRAY literal: %s", raw))
				return nil
			}
			if lit, ok := expr.(*LiteralExpr); ok {
				elems = append(elems, lit.Val.String())
			} else {
				elems = append(elems, expr.String())
			}
			if sub.curTokenIs(TokenComma) {
				sub.nextToken()
			} else {
				break
			}
		}
		if !sub.curTokenIs(TokenEOF) {
			p.addError(fmt.Sprintf("unexpected token %q in ARRAY literal", sub.curToken.Literal))
			return nil
		}
	}
	encoded, err := json.Marshal(elems)
	if err != nil {
		p.addError(fmt.Sprintf("failed to encode ARRAY literal: %v", err))
		return nil
	}
	return &LiteralExpr{Val: storage.StringValue(string(encoded))}
}

// ParseExpr parses an expression starting at lowest precedence.
func (p *Parser) ParseExpr() Expr {
	return p.parseExpression(precLowest)
}

// ParseExpression parses an expression starting from the specified precedence level.
func (p *Parser) ParseExpression(precedence int) Expr {
	return p.parseExpression(precedence)
}

const maxExprDepth = 128

// Pratt expression parsing
func (p *Parser) parseExpression(precedence int) Expr {
	p.exprDepth++
	if p.exprDepth > maxExprDepth {
		p.exprDepth--
		p.addError(fmt.Sprintf("expression nesting depth exceeds limit (%d)", maxExprDepth))
		return nil
	}
	defer func() { p.exprDepth-- }()

	prefix := p.parsePrefix()
	if prefix == nil {
		return nil
	}

	leftExp := prefix

	for !p.curTokenIs(TokenSemicolon) && !p.curTokenIs(TokenComma) && !p.curTokenIs(TokenRParen) &&
		(precedence < p.curPrecedence() || (p.curTokenIs(TokenIdent) && isNumericBracketSubscript(p.curToken.Literal) && precedence < precPrefix)) {
		if p.curTokenIs(TokenIdent) {
			if idxVal, ok := parseNumericBracketSubscript(p.curToken.Literal); ok {
				p.nextToken() // eat [N]
				leftExp = &FunctionCallExpr{
					Name: "ARRAY_ELEMENT_AT",
					Args: []Expr{leftExp, &LiteralExpr{Val: storage.IntValue(idxVal)}},
				}
				continue
			}
		}
		if p.curTokenIs(TokenIdent) && strings.EqualFold(p.curToken.Literal, "AT") && strings.EqualFold(p.peekToken.Literal, "TIME") {
			p.nextToken() // eat AT
			p.nextToken() // eat TIME
			if p.curTokenIs(TokenIdent) && strings.EqualFold(p.curToken.Literal, "ZONE") {
				p.nextToken() // eat ZONE
			}
			zoneExp := p.parseExpression(precPrefix)
			leftExp = &FunctionCallExpr{
				Name: "AT_TIME_ZONE",
				Args: []Expr{leftExp, zoneExp},
			}
			continue
		}
		switch p.curToken.Type {
		case TokenIn:
			p.nextToken() // eat IN
			if !p.curTokenIs(TokenLParen) {
				p.addError("expected ( after IN")
				return nil
			}
			p.nextToken() // eat (
			if p.curTokenIs(TokenSelect) {
				p.nextToken() // eat SELECT
				sel, err := p.parseGeneralSelect()
				if err != nil {
					p.addError(err.Error())
					return nil
				}
				if !p.curTokenIs(TokenRParen) {
					p.addError("expected ) closing subquery in IN")
					return nil
				}
				p.nextToken() // eat )
				leftExp = &InExpr{Expr: leftExp, Not: false, Query: sel}
				break
			}
			var list []Expr
			for !p.curTokenIs(TokenRParen) && !p.curTokenIs(TokenEOF) {
				item := p.parseExpression(precLowest)
				if item == nil {
					p.addError("expected expression in IN list")
					return nil
				}
				list = append(list, item)
				if p.curTokenIs(TokenComma) {
					p.nextToken()
					if p.curTokenIs(TokenRParen) {
						p.addError("unexpected trailing comma in IN list")
						return nil
					}
				} else {
					break
				}
			}
			if len(list) == 0 {
				p.addError("syntax error: empty IN list () is not allowed")
				return nil
			}
			if !p.curTokenIs(TokenRParen) {
				p.addError("expected ) closing IN list")
				return nil
			}
			p.nextToken() // eat )
			leftExp = &InExpr{Expr: leftExp, Not: false, List: list}

		case TokenNot:
			p.nextToken() // eat NOT
			if p.curTokenIs(TokenNull) {
				p.nextToken() // eat NULL
				leftExp = &IsNullExpr{Expr: leftExp, Not: true}
				break
			}
			if p.curTokenIs(TokenLike) || p.curTokenIs(TokenILike) {
				isILike := p.curTokenIs(TokenILike)
				p.nextToken() // eat LIKE or ILIKE
				pattern := p.parseExpression(precSum)
				if pattern == nil {
					p.addError("expected pattern expression after NOT LIKE")
					return nil
				}
				var escExpr Expr
				if p.curTokenIs(TokenEscape) || (p.curTokenIs(TokenIdent) && strings.EqualFold(p.curToken.Literal, "ESCAPE")) {
					p.nextToken() // eat ESCAPE
					escExpr = p.parseExpression(precSum)
				}
				leftExp = &LikeExpr{Expr: leftExp, Not: true, Pattern: pattern, Escape: escExpr, CaseInsensitive: isILike}
				break
			}
			if p.curTokenIs(TokenBetween) {
				p.nextToken() // eat BETWEEN
				low := p.parseExpression(precAnd)
				if low == nil || !p.curTokenIs(TokenAnd) {
					p.addError("expected AND after NOT BETWEEN low expression")
					return nil
				}
				p.nextToken() // eat AND
				high := p.parseExpression(precAnd)
				if high == nil {
					p.addError("expected high expression after NOT BETWEEN ... AND")
					return nil
				}
				leftExp = &BetweenExpr{Expr: leftExp, Not: true, Low: low, High: high}
				break
			}
			if p.curTokenIs(TokenIn) {
				p.nextToken() // eat IN
				if !p.curTokenIs(TokenLParen) {
					p.addError("expected ( after NOT IN")
					return nil
				}
				p.nextToken() // eat (
				if p.curTokenIs(TokenSelect) {
					p.nextToken() // eat SELECT
					sel, err := p.parseGeneralSelect()
					if err != nil {
						p.addError(err.Error())
						return nil
					}
					if !p.curTokenIs(TokenRParen) {
						p.addError("expected ) closing subquery in NOT IN")
						return nil
					}
					p.nextToken() // eat )
					leftExp = &InExpr{Expr: leftExp, Not: true, Query: sel}
					break
				}
				var list []Expr
				for !p.curTokenIs(TokenRParen) && !p.curTokenIs(TokenEOF) {
					item := p.parseExpression(precLowest)
					if item == nil {
						p.addError("expected expression in NOT IN list")
						return nil
					}
					list = append(list, item)
					if p.curTokenIs(TokenComma) {
						p.nextToken()
						if p.curTokenIs(TokenRParen) {
							p.addError("unexpected trailing comma in NOT IN list")
							return nil
						}
					} else {
						break
					}
				}
				if len(list) == 0 {
					p.addError("syntax error: empty NOT IN list () is not allowed")
					return nil
				}
				if !p.curTokenIs(TokenRParen) {
					p.addError("expected ) closing NOT IN list")
					return nil
				}
				p.nextToken() // eat )
				leftExp = &InExpr{Expr: leftExp, Not: true, List: list}
				break
			}
			rightExp := p.parseExpression(precedences[TokenNot])
			if rightExp == nil {
				p.addError(fmt.Sprintf("expected expression after NOT at line %d:%d", p.curToken.Line, p.curToken.Col))
				return nil
			}
			leftExp = &BinaryExpr{
				Left:  leftExp,
				Op:    TokenNot,
				Right: rightExp,
			}

		case TokenBetween:
			p.nextToken() // eat BETWEEN
			low := p.parseExpression(precAnd)
			if low == nil || !p.curTokenIs(TokenAnd) {
				p.addError("expected AND after BETWEEN low expression")
				return nil
			}
			p.nextToken() // eat AND
			high := p.parseExpression(precAnd)
			if high == nil {
				p.addError("expected high expression after BETWEEN ... AND")
				return nil
			}
			leftExp = &BetweenExpr{Expr: leftExp, Not: false, Low: low, High: high}

		case TokenLike, TokenILike:
			isILike := p.curTokenIs(TokenILike)
			p.nextToken() // eat LIKE or ILIKE
			pattern := p.parseExpression(precSum)
			if pattern == nil {
				p.addError(fmt.Sprintf("expected pattern expression after LIKE at line %d:%d", p.curToken.Line, p.curToken.Col))
				return nil
			}
			var escExpr Expr
			if p.curTokenIs(TokenEscape) || (p.curTokenIs(TokenIdent) && strings.EqualFold(p.curToken.Literal, "ESCAPE")) {
				p.nextToken() // eat ESCAPE
				escExpr = p.parseExpression(precSum)
			}
			leftExp = &LikeExpr{Expr: leftExp, Not: false, Pattern: pattern, Escape: escExpr, CaseInsensitive: isILike}

		case TokenIs:
			p.nextToken() // eat IS
			isNot := false
			if p.curTokenIs(TokenNot) {
				isNot = true
				p.nextToken() // eat NOT
			}
			if p.curTokenIs(TokenDistinct) {
				p.nextToken() // eat DISTINCT
				if !p.curTokenIs(TokenFrom) {
					return nil
				}
				p.nextToken() // eat FROM
				rightExp := p.parseExpression(precEquals)
				if rightExp == nil {
					return nil
				}
				leftExp = &IsDistinctExpr{Left: leftExp, Right: rightExp, Not: isNot}
				break
			}
			if p.curTokenIs(TokenBool) {
				boolVal := strings.EqualFold(p.curToken.Literal, "TRUE")
				p.nextToken() // eat TRUE/FALSE
				leftExp = &IsDistinctExpr{
					Left:  leftExp,
					Right: &LiteralExpr{Val: storage.BoolValue(boolVal)},
					Not:   !isNot,
				}
				break
			}
			if !p.curTokenIs(TokenNull) && !strings.EqualFold(p.curToken.Literal, "UNKNOWN") {
				return nil
			}
			p.nextToken() // eat NULL or UNKNOWN
			leftExp = &IsNullExpr{Expr: leftExp, Not: isNot}

		case TokenDoubleColon:
			p.nextToken() // eat ::
			if !p.curTokenCanBeType() {
				return nil
			}
			isIntv := strings.EqualFold(p.curToken.Literal, "INTERVAL")
			isRegNs := strings.EqualFold(p.curToken.Literal, "REGNAMESPACE")
			isRegTy := strings.EqualFold(p.curToken.Literal, "REGTYPE")
			dt, prec, scale, isFixed := p.parseTypeSpec()
			leftExp = &CastExpr{
				Expr:           leftExp,
				TargetType:     dt,
				Precision:      prec,
				Scale:          scale,
				Style:          -1,
				Try:            false,
				IsFixed:        isFixed,
				IsInterval:     isIntv,
				IsRegNamespace: isRegNs,
				IsRegType:      isRegTy,
			}

		case TokenCollate:
			p.nextToken() // eat COLLATE
			var collation string
			if p.curTokenIs(TokenIdent) || p.curTokenIs(TokenString) {
				collation = p.curToken.Literal
				p.nextToken()
			} else {
				p.addError(fmt.Sprintf("expected collation name after COLLATE at line %d:%d", p.curToken.Line, p.curToken.Col))
				return nil
			}
			leftExp = &CollateExpr{Expr: leftExp, Collation: collation}

		case TokenEq, TokenNeq, TokenLt, TokenLte, TokenGt, TokenGte:
			if p.peekTokenIs(TokenAll) || p.peekTokenIs(TokenAny) || p.peekTokenIs(TokenSome) {
				op := p.curToken.Type
				p.nextToken() // eat op
				quantifier := p.curToken.Type
				p.nextToken() // eat ALL/ANY/SOME
				if !p.curTokenIs(TokenLParen) {
					p.addError(fmt.Sprintf("expected '(' after %v at line %d:%d", quantifier, p.curToken.Line, p.curToken.Col))
					return nil
				}
				p.nextToken() // eat '('
				if p.curTokenIs(TokenSelect) {
					p.nextToken() // eat SELECT
					sel, err := p.parseGeneralSelect()
					if err != nil {
						return nil
					}
					if !p.curTokenIs(TokenRParen) {
						p.addError("expected ')' after subquery")
						return nil
					}
					p.nextToken() // eat ')'
					leftExp = &QuantifiedComparisonExpr{
						Expr:       leftExp,
						Op:         op,
						Quantifier: quantifier,
						Query:      sel,
					}
				} else {
					var list []Expr
					for !p.curTokenIs(TokenRParen) && !p.curTokenIs(TokenEOF) {
						item := p.parseExpression(precLowest)
						if item != nil {
							list = append(list, item)
						}
						if p.curTokenIs(TokenComma) {
							p.nextToken()
						} else {
							break
						}
					}
					if !p.curTokenIs(TokenRParen) {
						p.addError("expected ')' after list")
						return nil
					}
					p.nextToken() // eat ')'
					leftExp = &QuantifiedComparisonExpr{
						Expr:       leftExp,
						Op:         op,
						Quantifier: quantifier,
						List:       list,
					}
				}
				break
			}
			op := p.curToken.Type
			opPrec := precedences[op]
			p.nextToken()
			rightExp := p.parseExpression(opPrec)
			if rightExp == nil {
				p.addError(fmt.Sprintf("expected expression after operator %v at line %d:%d", op, p.curToken.Line, p.curToken.Col))
				return nil
			}
			leftExp = &BinaryExpr{
				Left:  leftExp,
				Op:    op,
				Right: rightExp,
			}

		default:
			op := p.curToken.Type
			opPrec := precedences[op]
			if p.curTokenIs(TokenIdent) && strings.EqualFold(p.curToken.Literal, "DIV") {
				op = TokenDiv
				opPrec = precProduct
			}
			p.nextToken()
			rightExp := p.parseExpression(opPrec)
			if rightExp == nil {
				p.addError(fmt.Sprintf("expected expression after operator %v at line %d:%d", op, p.curToken.Line, p.curToken.Col))
				return nil
			}
			leftExp = &BinaryExpr{
				Left:  leftExp,
				Op:    op,
				Right: rightExp,
			}
		}
	}

	return leftExp
}

func (p *Parser) curPrecedence() int {
	if prec, ok := precedences[p.curToken.Type]; ok {
		return prec
	}
	if p.curTokenIs(TokenIdent) && strings.EqualFold(p.curToken.Literal, "DIV") {
		return precProduct
	}
	if p.curTokenIs(TokenIdent) && strings.EqualFold(p.curToken.Literal, "AT") && strings.EqualFold(p.peekToken.Literal, "TIME") {
		return precProduct
	}
	return precLowest
}

func (p *Parser) parsePrefix() Expr {
	switch p.curToken.Type {
	case TokenInt:
		val, err := strconv.ParseInt(p.curToken.Literal, 10, 64)
		if err != nil {
			expr := &LiteralExpr{Val: storage.DecimalValue(p.curToken.Literal)}
			p.nextToken()
			return expr
		}
		prec := 4
		if val < math.MinInt32 || val > math.MaxInt32 {
			prec = 8
		}
		expr := &LiteralExpr{Val: storage.Value{Type: storage.TypeInt, IVal: val, Precision: prec}}
		p.nextToken()
		return expr
	case TokenFloat:
		if strings.ContainsAny(p.curToken.Literal, "eE") {
			val, _ := strconv.ParseFloat(p.curToken.Literal, 64)
			expr := &LiteralExpr{Val: storage.FloatValue(val)}
			p.nextToken()
			return expr
		}
		expr := &LiteralExpr{Val: storage.DecimalValue(p.curToken.Literal)}
		p.nextToken()
		return expr
	case TokenString:
		expr := &LiteralExpr{Val: storage.StringValue(p.curToken.Literal)}
		p.nextToken()
		return expr
	case TokenBinary:
		expr := &LiteralExpr{Val: storage.BinaryValueFromString(p.curToken.Literal)}
		p.nextToken()
		return expr
	case TokenBool:
		val := strings.ToUpper(p.curToken.Literal) == "TRUE"
		expr := &LiteralExpr{Val: storage.BoolValue(val)}
		p.nextToken()
		return expr
	case TokenNull:
		expr := &LiteralExpr{Val: storage.NullValue(storage.TypeUnknown)}
		p.nextToken()
		return expr
	case TokenCase:
		return p.parseCase()
	case TokenCast:
		return p.parseCast(false)
	case TokenTryCast:
		return p.parseCast(true)
	case TokenConvert:
		return p.parseConvert(false)
	case TokenTryConvert:
		return p.parseConvert(true)
	case TokenParse:
		return p.parseParse(false)
	case TokenTryParse:
		return p.parseParse(true)
	case TokenIsNull, TokenCoalesce:
		funcName := p.curToken.Literal
		p.nextToken()
		if p.curTokenIs(TokenLParen) {
			return p.parseFunctionCall(funcName)
		}
		return &ColumnRefExpr{Name: funcName}
	case TokenAsterisk:
		if !p.allowStar {
			p.addError("unexpected token '*' in expression")
			return nil
		}
		p.nextToken()
		return &ColumnRefExpr{Name: "*"}
	case TokenNext:
		if strings.EqualFold(p.peekToken.Literal, "VALUE") {
			return nil
		}
		funcName := p.curToken.Literal
		p.nextToken()
		return &ColumnRefExpr{Name: funcName}
	case TokenCount, TokenSum, TokenAvg, TokenMin, TokenMax, TokenLeft, TokenRight:
		funcName := p.curToken.Literal
		p.nextToken()
		if p.curTokenIs(TokenLParen) {
			return p.parseFunctionCall(funcName)
		}
		return &ColumnRefExpr{Name: funcName}
	case TokenExists:
		p.nextToken() // eat EXISTS
		if !p.curTokenIs(TokenLParen) {
			p.addError("expected ( after EXISTS")
			return nil
		}
		p.nextToken() // eat (
		if !p.curTokenIs(TokenSelect) {
			p.addError("expected SELECT inside EXISTS subquery")
			return nil
		}
		p.nextToken() // eat SELECT
		sel, err := p.parseGeneralSelect()
		if err != nil {
			p.addError(err.Error())
			return nil
		}
		if !p.curTokenIs(TokenRParen) {
			p.addError("expected ) closing EXISTS subquery")
			return nil
		}
		p.nextToken() // eat )
		return &ExistsExpr{Query: sel, Not: false}
	case TokenVariable:
		varName := p.curToken.Literal
		p.nextToken()
		// XML / UDT variable method invocation: @x.value(...)
		if p.curTokenIs(TokenIdent) && strings.HasPrefix(p.curToken.Literal, ".") {
			methodName := strings.TrimPrefix(p.curToken.Literal, ".")
			p.nextToken()
			if p.curTokenIs(TokenLParen) {
				return p.parseFunctionCall(varName + "." + methodName)
			}
		}
		return &VariableExpr{Name: varName}
	case TokenTime:
		if p.peekTokenIs(TokenString) || p.peekTokenIs(TokenWith) || (p.peekTokenIs(TokenIdent) && strings.EqualFold(p.peekToken.Literal, "WITHOUT")) {
			dt, prec, scale, isFixed := p.parseTypeSpec()
			if p.curTokenIs(TokenString) {
				strVal := p.curToken.Literal
				p.nextToken()
				return &CastExpr{
					Expr:       &LiteralExpr{Val: storage.StringValue(strVal)},
					TargetType: dt,
					Precision:  prec,
					Scale:      scale,
					IsFixed:    isFixed,
				}
			}
			p.addError(fmt.Sprintf("expected string literal after TIME type specification at line %d:%d", p.curToken.Line, p.curToken.Col))
			return nil
		}
		ident := p.curToken.Literal
		p.nextToken()
		if p.curTokenIs(TokenLParen) {
			return p.parseFunctionCall(ident)
		}
		return &ColumnRefExpr{Name: ident}
	case TokenIdent:
		ident := p.curToken.Literal
		if isReservedClauseKeyword(p.curToken.Type) || strings.EqualFold(ident, "XOR") {
			p.addError(fmt.Sprintf("syntax error: unexpected keyword %q in expression", ident))
			return nil
		}
		upperIdent := strings.ToUpper(ident)
		if isTypedLiteralType(upperIdent) && (p.peekTokenIs(TokenString) ||
			(upperIdent == "TIMESTAMP" && (p.peekTokenIs(TokenWith) || (p.peekTokenIs(TokenIdent) && strings.EqualFold(p.peekToken.Literal, "WITHOUT")))) ||
			(upperIdent == "DOUBLE" && p.peekTokenIs(TokenIdent) && strings.EqualFold(p.peekToken.Literal, "PRECISION")) ||
			((upperIdent == "CHARACTER" || upperIdent == "CHAR") && p.peekTokenIs(TokenIdent) && strings.EqualFold(p.peekToken.Literal, "VARYING"))) {
			dt, prec, scale, isFixed := p.parseTypeSpec()
			if p.curTokenIs(TokenString) {
				strVal := p.curToken.Literal
				p.nextToken()
				if upperIdent == "INTERVAL" && p.curTokenIs(TokenIdent) && isIntervalUnitKeyword(p.curToken.Literal) {
					unit := strings.ToUpper(p.curToken.Literal)
					p.nextToken()
					if strings.EqualFold(p.curToken.Literal, "TO") && p.peekTokenIs(TokenIdent) && isIntervalUnitKeyword(p.peekToken.Literal) {
						p.nextToken() // eat TO
						unit = unit + " TO " + strings.ToUpper(p.curToken.Literal)
						p.nextToken()
					}
					strVal = strings.TrimSpace(strVal + " " + unit)
				}
				return &CastExpr{
					Expr:       &LiteralExpr{Val: storage.StringValue(strVal)},
					TargetType: dt,
					Precision:  prec,
					Scale:      scale,
					IsFixed:    isFixed,
					IsInterval: upperIdent == "INTERVAL",
				}
			}
			p.addError(fmt.Sprintf("expected string literal after %s type specification at line %d:%d", upperIdent, p.curToken.Line, p.curToken.Col))
			return nil
		}
		p.nextToken()
		if upperIdent == "ARRAY" && p.curTokenIs(TokenIdent) && strings.HasPrefix(p.curToken.Literal, "[") && strings.HasSuffix(p.curToken.Literal, "]") {
			return p.parseBracketArrayLiteral()
		}
		if p.curTokenIs(TokenLParen) {
			return p.parseFunctionCall(ident)
		}
		if upperIdent == "CURRENT_TIMESTAMP" || upperIdent == "CURRENT_DATE" || upperIdent == "CURRENT_TIME" || upperIdent == "GETDATE" || upperIdent == "CURRENT_CATALOG" || upperIdent == "CURRENT_DATABASE" {
			return &FunctionCallExpr{Name: upperIdent}
		}
		return &ColumnRefExpr{Name: ident}
	case TokenPlus:
		p.nextToken()
		right := p.parseExpression(precPrefix)
		if right == nil {
			p.addError("expected expression after +")
			return nil
		}
		return &UnaryExpr{Op: TokenPlus, Expr: right}
	case TokenMinus:
		p.nextToken()
		if p.curTokenIs(TokenInt) && p.curToken.Literal == "9223372036854775808" {
			p.nextToken()
			return &LiteralExpr{Val: storage.Value{Type: storage.TypeInt, IVal: math.MinInt64, Precision: 8}}
		}
		right := p.parseExpression(precPrefix)
		if right == nil {
			p.addError("expected expression after -")
			return nil
		}
		if lit, ok := right.(*LiteralExpr); ok {
			switch lit.Val.Type {
			case storage.TypeInt:
				neg := -lit.Val.IVal
				prec := 4
				if neg < math.MinInt32 || neg > math.MaxInt32 {
					prec = 8
				}
				return &LiteralExpr{Val: storage.Value{Type: storage.TypeInt, IVal: neg, Precision: prec}}
			case storage.TypeFloat:
				return &LiteralExpr{Val: storage.FloatValue(-lit.Val.FVal)}
			case storage.TypeReal:
				return &LiteralExpr{Val: storage.RealValue(-float32(lit.Val.FVal))}
			case storage.TypeDecimal:
				return &LiteralExpr{Val: storage.DecimalValueFromDecimal(lit.Val.DVal.Neg())}
			}
		}
		return &UnaryExpr{Op: TokenMinus, Expr: right}
	case TokenBitwiseNot:
		p.nextToken()
		right := p.parseExpression(precPrefix)
		if right == nil {
			p.addError("expected expression after ~")
			return nil
		}
		return &UnaryExpr{Op: TokenBitwiseNot, Expr: right}
	case TokenNot:
		p.nextToken() // eat NOT
		if p.curTokenIs(TokenExists) {
			p.nextToken() // eat EXISTS
			if !p.curTokenIs(TokenLParen) {
				p.addError("expected ( after NOT EXISTS")
				return nil
			}
			p.nextToken() // eat (
			if !p.curTokenIs(TokenSelect) {
				p.addError("expected SELECT inside NOT EXISTS")
				return nil
			}
			p.nextToken() // eat SELECT
			sel, err := p.parseGeneralSelect()
			if err != nil {
				p.addError(err.Error())
				return nil
			}
			if !p.curTokenIs(TokenRParen) {
				p.addError("expected ) closing NOT EXISTS")
				return nil
			}
			p.nextToken() // eat )
			return &ExistsExpr{Query: sel, Not: true}
		}
		right := p.parseExpression(precNot)
		if right == nil {
			p.addError("expected expression after NOT")
			return nil
		}
		return &UnaryExpr{Op: TokenNot, Expr: right}
	case TokenSelect:
		p.nextToken() // eat SELECT
		sel, err := p.parseGeneralSelect()
		if err != nil {
			p.addError(err.Error())
			return nil
		}
		if sel == nil || sel.From.Name == "" {
			p.addError("syntax error: invalid or incomplete SELECT expression")
			return nil
		}
		sub := &ScalarSubqueryExpr{
			Query: sel,
			Table: sel.From.Name,
			Where: sel.Where,
		}
		if len(sel.Projections) > 0 {
			sub.Column = sel.Projections[0].String()
		}
		return sub
	case TokenLParen:
		p.nextToken()
		// Check for scalar subquery (SELECT ...)
		if p.curTokenIs(TokenSelect) {
			p.nextToken() // eat SELECT
			sel, err := p.parseGeneralSelect()
			if err == nil && sel != nil && p.curTokenIs(TokenRParen) {
				p.nextToken() // eat )
				if len(sel.Projections) > 1 {
					p.addError("subquery must return only one column (SQLSTATE 42601)")
					return nil
				}
				sub := &ScalarSubqueryExpr{
					Query: sel,
					Table: sel.From.Name,
					Where: sel.Where,
				}
				if len(sel.Projections) > 0 {
					sub.Column = sel.Projections[0].String()
				}
				return sub
			}
			return nil
		}

		firstExp := p.parseExpression(precLowest)
		if firstExp == nil {
			if !p.curTokenIs(TokenRParen) {
				p.peekError(TokenRParen)
			} else {
				p.nextToken() // empty parens ()
			}
			return nil
		}

		if p.curTokenIs(TokenComma) {
			elems := []Expr{firstExp}
			for p.curTokenIs(TokenComma) {
				p.nextToken() // eat ,
				nextExp := p.parseExpression(precLowest)
				if nextExp != nil {
					elems = append(elems, nextExp)
				}
			}
			if !p.curTokenIs(TokenRParen) {
				p.peekError(TokenRParen)
				return nil
			}
			p.nextToken() // eat )
			return &TupleExpr{Elements: elems}
		}

		if !p.curTokenIs(TokenRParen) {
			p.peekError(TokenRParen)
			return nil
		}
		p.nextToken()
		return firstExp
	default:
		return nil
	}
}

func isIntervalUnitKeyword(lit string) bool {
	switch strings.ToUpper(lit) {
	case "YEAR", "YEARS", "MONTH", "MONTHS", "WEEK", "WEEKS", "DAY", "DAYS",
		"HOUR", "HOURS", "MINUTE", "MINUTES", "SECOND", "SECONDS",
		"MILLISECOND", "MILLISECONDS", "MICROSECOND", "MICROSECONDS":
		return true
	default:
		return false
	}
}

func isTypedLiteralType(upper string) bool {
	switch upper {
	case "DATE", "TIME", "TIMETZ", "TIMESTAMP", "TIMESTAMPTZ", "DATETIME", "DATETIME2", "SMALLDATETIME", "DATETIMEOFFSET", "INTERVAL",
		"INT", "INTEGER", "BIGINT", "SMALLINT", "TINYINT", "INT2", "INT4", "INT8",
		"NUMERIC", "DECIMAL", "MONEY", "SMALLMONEY", "FLOAT", "FLOAT4", "FLOAT8", "REAL", "DOUBLE",
		"BOOL", "BOOLEAN", "BIT", "CHAR", "CHARACTER", "VARCHAR", "NCHAR", "NVARCHAR", "TEXT", "BPCHAR",
		"UUID", "UNIQUEIDENTIFIER", "GUID", "JSON", "JSONB", "BYTEA", "BINARY", "VARBINARY":
		return true
	default:
		return false
	}
}

func (p *Parser) curTokenCanBeType() bool {
	return p.curTokenIs(TokenIdent) || p.curTokenIs(TokenTime) || p.curTokenIs(TokenRow)
}

func (p *Parser) parseTypeSpec() (storage.DataType, int, int, bool) {
	dt, prec, scale, isFixed, _ := p.parseTypeSpecWithRaw()
	return dt, prec, scale, isFixed
}

func (p *Parser) parseTypeSpecWithRaw() (storage.DataType, int, int, bool, string) {
	firstLit := p.curToken.Literal
	rawType := strings.ToUpper(strings.Trim(firstLit, "[]\"'`"))
	dt := parseDataType(firstLit)
	p.nextToken()
	if (strings.EqualFold(firstLit, "SIGNED") || strings.EqualFold(firstLit, "UNSIGNED")) &&
		p.curTokenIs(TokenIdent) && (strings.EqualFold(p.curToken.Literal, "INTEGER") || strings.EqualFold(p.curToken.Literal, "INT")) {
		rawType = strings.ToUpper(p.curToken.Literal)
		p.nextToken()
	} else if strings.EqualFold(firstLit, "DOUBLE") && p.curTokenIs(TokenIdent) && strings.EqualFold(p.curToken.Literal, "PRECISION") {
		rawType = "DOUBLE PRECISION"
		p.nextToken()
	} else if (strings.EqualFold(firstLit, "CHARACTER") || strings.EqualFold(firstLit, "CHAR")) && p.curTokenIs(TokenIdent) && strings.EqualFold(p.curToken.Literal, "VARYING") {
		dt = storage.TypeVarChar
		rawType = "VARCHAR"
		p.nextToken()
	}
	prec := 0
	scale := 0
	cleanFirst := strings.Trim(firstLit, "[]")
	if strings.EqualFold(cleanFirst, "MONEY") || strings.EqualFold(cleanFirst, "SMALLMONEY") {
		scale = 4
	}
	if p.curTokenIs(TokenLParen) {
		p.nextToken()
		if p.curTokenIs(TokenInt) {
			prec, _ = strconv.Atoi(p.curToken.Literal)
			p.nextToken()
		} else if p.curTokenIs(TokenMax) || (p.curTokenIs(TokenIdent) && strings.EqualFold(p.curToken.Literal, "MAX")) {
			prec = -1 // -1 denotes MAX length in T-SQL
			p.nextToken()
		}
		if p.curTokenIs(TokenComma) {
			p.nextToken()
			if p.curTokenIs(TokenInt) {
				scale, _ = strconv.Atoi(p.curToken.Literal)
				p.nextToken()
			}
		}
		if p.curTokenIs(TokenRParen) {
			p.nextToken()
		}
	}
	if prec == 0 && strings.EqualFold(cleanFirst, "BINARY") {
		prec = 1
	}
	if dt == storage.TypeInt && prec == 0 {
		switch strings.ToUpper(cleanFirst) {
		case "TINYINT":
			prec = 1
		case "SMALLINT", "INT2":
			prec = 2
		case "INT", "INT4", "SIGNED", "UNSIGNED":
			prec = 4
		case "BIGINT", "INTEGER", "INT8":
			prec = 8
		default:
			prec = 4
		}
	}
	// Optional PostgreSQL [WITH | WITHOUT] TIME ZONE suffix
	if p.curTokenIs(TokenWith) || (p.curTokenIs(TokenIdent) && (strings.EqualFold(p.curToken.Literal, "WITH") || strings.EqualFold(p.curToken.Literal, "WITHOUT"))) {
		isWithTZ := p.curTokenIs(TokenWith) || strings.EqualFold(p.curToken.Literal, "WITH")
		p.nextToken()
		if p.curTokenIs(TokenTime) || (p.curTokenIs(TokenIdent) && strings.EqualFold(p.curToken.Literal, "TIME")) {
			p.nextToken()
		}
		if p.curTokenIs(TokenIdent) && strings.EqualFold(p.curToken.Literal, "ZONE") {
			p.nextToken()
		}
		if isWithTZ {
			if rawType == "TIMESTAMP" {
				rawType = "TIMESTAMPTZ"
			} else if rawType == "TIME" {
				rawType = "TIMETZ"
			}
		}
	}
	// Optional PostgreSQL array brackets: ::text[], ::int4[], ::varchar(64)[]
	// Note: '[' in Lexer produces TokenIdent with Literal == "[]" for '[]'.
	isArrayType := false
	for p.curTokenIs(TokenIdent) && (p.curToken.Literal == "[]" || (strings.HasPrefix(p.curToken.Literal, "[") && strings.HasSuffix(p.curToken.Literal, "]"))) {
		isArrayType = true
		p.nextToken()
	}
	if isArrayType {
		// Pass array literals (e.g. '{a,b}'::text[] or '{1,2}'::int4[] in ANY($2::text[])) through as string
		dt = storage.TypeVarChar
	}
	isFixed := strings.EqualFold(cleanFirst, "BINARY") || strings.EqualFold(cleanFirst, "CHAR") || strings.EqualFold(cleanFirst, "NCHAR")
	return dt, prec, scale, isFixed, rawType
}

func (p *Parser) parseCast(try bool) Expr {
	p.nextToken() // eat CAST or TRY_CAST
	if !p.curTokenIs(TokenLParen) {
		return nil
	}
	p.nextToken() // eat (
	expr := p.parseExpression(precLowest)
	if expr == nil {
		return nil
	}
	if !p.curTokenIs(TokenAs) {
		return nil
	}
	p.nextToken() // eat AS
	if !p.curTokenCanBeType() {
		return nil
	}
	isIntv := strings.EqualFold(p.curToken.Literal, "INTERVAL")
	isRegNs := strings.EqualFold(p.curToken.Literal, "REGNAMESPACE")
	isRegTy := strings.EqualFold(p.curToken.Literal, "REGTYPE")
	dt, prec, scale, isFixed := p.parseTypeSpec()
	if !p.curTokenIs(TokenRParen) {
		return nil
	}
	p.nextToken() // eat )
	return &CastExpr{
		Expr:           expr,
		TargetType:     dt,
		Precision:      prec,
		Scale:          scale,
		Style:          -1,
		Try:            try,
		IsFixed:        isFixed,
		IsInterval:     isIntv,
		IsRegNamespace: isRegNs,
		IsRegType:      isRegTy,
	}
}

func (p *Parser) parseConvert(try bool) Expr {
	p.nextToken() // eat CONVERT or TRY_CONVERT
	if !p.curTokenIs(TokenLParen) {
		return nil
	}
	p.nextToken() // eat (
	if !p.curTokenCanBeType() {
		return nil
	}
	dt, prec, scale, isFixed := p.parseTypeSpec()
	if !p.curTokenIs(TokenComma) {
		return nil
	}
	p.nextToken() // eat ,
	expr := p.parseExpression(precLowest)
	if expr == nil {
		return nil
	}
	style := 0
	if p.curTokenIs(TokenComma) {
		p.nextToken() // eat ,
		if p.curTokenIs(TokenInt) {
			style, _ = strconv.Atoi(p.curToken.Literal)
			p.nextToken()
		} else {
			styleExpr := p.parseExpression(precLowest)
			if lit, ok := styleExpr.(*LiteralExpr); ok && lit.Val.Type == storage.TypeInt {
				style = int(lit.Val.IVal)
			}
		}
	}
	if !p.curTokenIs(TokenRParen) {
		return nil
	}
	p.nextToken() // eat )
	return &CastExpr{
		Expr:       expr,
		TargetType: dt,
		Precision:  prec,
		Scale:      scale,
		Style:      style,
		Try:        try,
		IsFixed:    isFixed,
	}
}

// parseParse parses PARSE(string_expr AS data_type [USING culture]) and TRY_PARSE(...)
func (p *Parser) parseParse(try bool) Expr {
	p.nextToken() // eat PARSE or TRY_PARSE
	if !p.curTokenIs(TokenLParen) {
		return nil
	}
	p.nextToken() // eat (
	expr := p.parseExpression(precLowest)
	if expr == nil {
		return nil
	}
	if !p.curTokenIs(TokenAs) {
		return nil
	}
	p.nextToken() // eat AS
	if !p.curTokenCanBeType() {
		return nil
	}
	dt, prec, scale, isFixed := p.parseTypeSpec()
	if p.curTokenIs(TokenUsing) {
		p.nextToken() // eat USING
		if p.curTokenIs(TokenString) || p.curTokenIs(TokenIdent) {
			p.nextToken() // eat culture
		}
	}
	if !p.curTokenIs(TokenRParen) {
		return nil
	}
	p.nextToken() // eat )
	return &CastExpr{
		Expr:       expr,
		TargetType: dt,
		Precision:  prec,
		Scale:      scale,
		Style:      -1,
		Try:        try,
		IsFixed:    isFixed,
	}
}

func (p *Parser) parseCase() Expr {
	p.nextToken() // eat CASE
	var operand Expr
	if !p.curTokenIs(TokenWhen) {
		operand = p.parseExpression(precLowest)
		if operand == nil {
			return nil
		}
	}
	var whens []CaseWhen

	for p.curTokenIs(TokenWhen) {
		p.nextToken() // eat WHEN
		cond := p.parseExpression(precLowest)
		if cond == nil || !p.curTokenIs(TokenThen) {
			return nil
		}
		p.nextToken() // eat THEN
		res := p.parseExpression(precLowest)
		if res == nil {
			return nil
		}
		whens = append(whens, CaseWhen{Condition: cond, Result: res})
	}

	var elseExpr Expr
	if p.curTokenIs(TokenElse) {
		p.nextToken() // eat ELSE
		elseExpr = p.parseExpression(precLowest)
	}

	if !p.curTokenIs(TokenEnd) {
		return nil
	}
	p.nextToken() // eat END

	return &CaseExpr{
		Operand: operand,
		Whens:   whens,
		Else:    elseExpr,
	}
}

func (p *Parser) parseFunctionCall(name string) Expr {
	p.nextToken() // eat (

	if strings.EqualFold(name, "TRIM") {
		isAnsiTrim := false
		trimType := "BOTH"
		currUpper := strings.ToUpper(p.curToken.Literal)
		if currUpper == "BOTH" || currUpper == "LEADING" || currUpper == "TRAILING" {
			isAnsiTrim = true
			trimType = currUpper
			p.nextToken()
		}
		var cutset Expr
		if !isAnsiTrim && !p.curTokenIs(TokenFrom) {
			firstExpr := p.parseExpression(precLowest)
			if p.curTokenIs(TokenFrom) {
				p.nextToken() // eat FROM
				source := p.parseExpression(precLowest)
				if p.curTokenIs(TokenRParen) {
					p.nextToken() // eat )
				}
				return &FunctionCallExpr{
					Name: "TRIM",
					Args: []Expr{firstExpr, source},
				}
			}
			args := []Expr{firstExpr}
			for p.curTokenIs(TokenComma) {
				p.nextToken()
				args = append(args, p.parseExpression(precLowest))
			}
			if p.curTokenIs(TokenRParen) {
				p.nextToken() // eat )
			}
			return &FunctionCallExpr{
				Name: "TRIM",
				Args: args,
			}
		}
		if isAnsiTrim || p.curTokenIs(TokenFrom) {
			if !p.curTokenIs(TokenFrom) {
				cutset = p.parseExpression(precLowest)
			}
			if p.curTokenIs(TokenFrom) {
				p.nextToken() // eat FROM
			}
			source := p.parseExpression(precLowest)
			if p.curTokenIs(TokenRParen) {
				p.nextToken() // eat )
			}
			fnName := "TRIM"
			if trimType == "LEADING" {
				fnName = "LTRIM"
			} else if trimType == "TRAILING" {
				fnName = "RTRIM"
			}
			if cutset == nil {
				cutset = &LiteralExpr{Val: storage.StringValue(" \t\r\n")}
			}
			if fnName == "LTRIM" || fnName == "RTRIM" {
				return &FunctionCallExpr{
					Name: fnName,
					Args: []Expr{source, cutset},
				}
			}
			return &FunctionCallExpr{
				Name: fnName,
				Args: []Expr{cutset, source},
			}
		}
	}

	if strings.EqualFold(name, "EXTRACT") {
		field := p.curToken.Literal
		p.nextToken() // eat field token
		if p.curTokenIs(TokenFrom) {
			p.nextToken() // eat FROM
			source := p.parseExpression(precLowest)
			if p.curTokenIs(TokenRParen) {
				p.nextToken() // eat )
			}
			return &FunctionCallExpr{
				Name: "EXTRACT",
				Args: []Expr{&LiteralExpr{Val: storage.StringValue(field)}, source},
			}
		}
		var args []Expr
		args = append(args, &LiteralExpr{Val: storage.StringValue(field)})
		if p.curTokenIs(TokenComma) {
			p.nextToken()
			for !p.curTokenIs(TokenRParen) && !p.curTokenIs(TokenEOF) {
				arg := p.parseExpression(precLowest)
				if arg != nil {
					args = append(args, arg)
				}
				if p.curTokenIs(TokenComma) {
					p.nextToken()
				} else {
					break
				}
			}
		}
		if p.curTokenIs(TokenRParen) {
			p.nextToken() // eat )
		}
		return &FunctionCallExpr{
			Name: "EXTRACT",
			Args: args,
		}
	}

	if strings.EqualFold(name, "SUBSTRING") {
		strExpr := p.parseExpression(precLowest)
		if p.curTokenIs(TokenFrom) {
			p.nextToken() // eat FROM
			startExpr := p.parseExpression(precLowest)
			var args []Expr
			args = append(args, strExpr, startExpr)
			if p.curTokenIs(TokenFor) || strings.EqualFold(p.curToken.Literal, "FOR") {
				p.nextToken() // eat FOR
				lenExpr := p.parseExpression(precLowest)
				args = append(args, lenExpr)
			}
			if p.curTokenIs(TokenRParen) {
				p.nextToken() // eat )
			}
			return &FunctionCallExpr{
				Name: "SUBSTRING",
				Args: args,
			}
		}
		var args []Expr
		if strExpr != nil {
			args = append(args, strExpr)
		}
		for p.curTokenIs(TokenComma) {
			p.nextToken() // eat ,
			arg := p.parseExpression(precLowest)
			if arg != nil {
				args = append(args, arg)
			}
		}
		if p.curTokenIs(TokenRParen) {
			p.nextToken() // eat )
		}
		return &FunctionCallExpr{
			Name: "SUBSTRING",
			Args: args,
		}
	}

	if strings.EqualFold(name, "POSITION") {
		substrExpr := p.parseExpression(precEquals)
		if p.curTokenIs(TokenIn) {
			p.nextToken() // eat IN
			strExpr := p.parseExpression(precLowest)
			if p.curTokenIs(TokenRParen) {
				p.nextToken() // eat )
			}
			return &FunctionCallExpr{
				Name: "STRPOS",
				Args: []Expr{strExpr, substrExpr},
			}
		}
		var args []Expr
		if substrExpr != nil {
			args = append(args, substrExpr)
		}
		for p.curTokenIs(TokenComma) {
			p.nextToken() // eat ,
			arg := p.parseExpression(precLowest)
			if arg != nil {
				args = append(args, arg)
			}
		}
		if p.curTokenIs(TokenRParen) {
			p.nextToken() // eat )
		}
		return &FunctionCallExpr{
			Name: "CHARINDEX",
			Args: args,
		}
	}

	if strings.EqualFold(name, "JSON_OBJECT") || strings.EqualFold(name, "JSON_OBJECTAGG") {
		var args []Expr
		nullOption := "ABSENT"
		for !p.curTokenIs(TokenRParen) && !p.curTokenIs(TokenEOF) {
			if p.curTokenIs(TokenNull) || (p.curTokenIs(TokenIdent) && strings.EqualFold(p.curToken.Literal, "ABSENT")) {
				if p.peekTokenIs(TokenOn) || (p.peekTokenIs(TokenIdent) && strings.EqualFold(p.peekToken.Literal, "ON")) {
					lit := strings.ToUpper(p.curToken.Literal)
					p.nextToken()
					p.nextToken()
					if p.curTokenIs(TokenNull) || (p.curTokenIs(TokenIdent) && strings.EqualFold(p.curToken.Literal, "NULL")) {
						p.nextToken()
					}
					nullOption = lit
					break
				}
			}

			keyExpr := p.parseExpression(precLowest)
			if keyExpr == nil {
				break
			}
			args = append(args, keyExpr)

			if p.curTokenIs(TokenColon) {
				p.nextToken() // eat :
				valExpr := p.parseExpression(precLowest)
				if valExpr != nil {
					args = append(args, valExpr)
				}
			}

			if p.curTokenIs(TokenNull) || (p.curTokenIs(TokenIdent) && strings.EqualFold(p.curToken.Literal, "ABSENT")) {
				if p.peekTokenIs(TokenOn) || (p.peekTokenIs(TokenIdent) && strings.EqualFold(p.peekToken.Literal, "ON")) {
					lit := strings.ToUpper(p.curToken.Literal)
					p.nextToken()
					p.nextToken()
					if p.curTokenIs(TokenNull) || (p.curTokenIs(TokenIdent) && strings.EqualFold(p.curToken.Literal, "NULL")) {
						p.nextToken()
					}
					nullOption = lit
					break
				}
			}

			if p.curTokenIs(TokenComma) {
				p.nextToken()
			} else {
				break
			}
		}

		if p.curTokenIs(TokenRParen) {
			p.nextToken()
		}
		hasOpt := false
		if len(args) > 0 {
			if lit, ok := args[len(args)-1].(*LiteralExpr); ok && strings.HasPrefix(lit.Val.String(), "__OPT:") {
				hasOpt = true
			}
		}
		if !hasOpt {
			args = append(args, &LiteralExpr{Val: storage.StringValue("__OPT:" + nullOption)})
		}
		return &FunctionCallExpr{Name: strings.ToUpper(name), Args: args}
	}

	if strings.EqualFold(name, "JSON_ARRAY") {
		var args []Expr
		nullOption := "ABSENT"
		for !p.curTokenIs(TokenRParen) && !p.curTokenIs(TokenEOF) {
			if p.curTokenIs(TokenNull) || (p.curTokenIs(TokenIdent) && strings.EqualFold(p.curToken.Literal, "ABSENT")) {
				if p.peekTokenIs(TokenOn) || (p.peekTokenIs(TokenIdent) && strings.EqualFold(p.peekToken.Literal, "ON")) {
					lit := strings.ToUpper(p.curToken.Literal)
					p.nextToken()
					p.nextToken()
					if p.curTokenIs(TokenNull) || (p.curTokenIs(TokenIdent) && strings.EqualFold(p.curToken.Literal, "NULL")) {
						p.nextToken()
					}
					nullOption = lit
					break
				}
			}

			arg := p.parseExpression(precLowest)
			if arg != nil {
				args = append(args, arg)
			}

			if p.curTokenIs(TokenNull) || (p.curTokenIs(TokenIdent) && strings.EqualFold(p.curToken.Literal, "ABSENT")) {
				if p.peekTokenIs(TokenOn) || (p.peekTokenIs(TokenIdent) && strings.EqualFold(p.peekToken.Literal, "ON")) {
					lit := strings.ToUpper(p.curToken.Literal)
					p.nextToken()
					p.nextToken()
					if p.curTokenIs(TokenNull) || (p.curTokenIs(TokenIdent) && strings.EqualFold(p.curToken.Literal, "NULL")) {
						p.nextToken()
					}
					nullOption = lit
					break
				}
			}

			if p.curTokenIs(TokenComma) {
				p.nextToken()
			} else {
				break
			}
		}

		if p.curTokenIs(TokenRParen) {
			p.nextToken()
		}
		args = append(args, &LiteralExpr{Val: storage.StringValue("__OPT:" + nullOption)})
		return &FunctionCallExpr{Name: "JSON_ARRAY", Args: args}
	}

	var args []Expr
	isDistinct := false
	if p.curTokenIs(TokenDistinct) {
		isDistinct = true
		p.nextToken() // eat DISTINCT
		if p.curTokenIs(TokenAsterisk) {
			p.addError("COUNT(DISTINCT *) is not allowed")
			return nil
		}
	} else if p.curTokenIs(TokenAll) || (p.curTokenIs(TokenIdent) && strings.EqualFold(p.curToken.Literal, "ALL")) {
		p.nextToken() // eat ALL
	}

	prevAllowStar := p.allowStar
	if strings.EqualFold(name, "COUNT") || strings.EqualFold(name, "COUNT_BIG") {
		p.allowStar = true
	}
	isMakeInterval := strings.EqualFold(name, "MAKE_INTERVAL")
	var namedMakeInterval map[string]Expr
	for !p.curTokenIs(TokenRParen) && !p.curTokenIs(TokenEOF) {
		var argName string
		if p.curTokenIs(TokenIdent) && p.peekTokenIs(TokenFatArrow) {
			argName = strings.ToLower(p.curToken.Literal)
			p.nextToken() // eat ident
			p.nextToken() // eat =>
		}
		arg := p.parseExpression(precLowest)
		if arg == nil {
			p.addError(fmt.Sprintf("expected argument expression in call to %s", name))
			return nil
		}
		if isMakeInterval && argName != "" {
			if namedMakeInterval == nil {
				namedMakeInterval = make(map[string]Expr)
			}
			namedMakeInterval[argName] = arg
		} else {
			args = append(args, arg)
		}
		if p.curTokenIs(TokenComma) {
			p.nextToken()
			if p.curTokenIs(TokenRParen) {
				p.addError(fmt.Sprintf("unexpected trailing comma in argument list for %s", name))
				return nil
			}
		} else {
			break
		}
	}
	if isMakeInterval && len(namedMakeInterval) > 0 {
		slotNames := []string{"years", "months", "weeks", "days", "hours", "mins", "secs"}
		posArgs := make([]Expr, 7)
		for i, slot := range slotNames {
			if e, ok := namedMakeInterval[slot]; ok {
				posArgs[i] = e
			} else if i < len(args) {
				posArgs[i] = args[i]
			} else {
				posArgs[i] = &LiteralExpr{Val: storage.IntValue(0)}
			}
		}
		args = posArgs
	}
	p.allowStar = prevAllowStar

	var inlineOrderExpr Expr
	inlineOrderDesc := false
	if p.curTokenIs(TokenOrder) || (p.curTokenIs(TokenIdent) && strings.EqualFold(p.curToken.Literal, "ORDER")) {
		p.nextToken() // eat ORDER
		if p.curTokenIs(TokenBy) || (p.curTokenIs(TokenIdent) && strings.EqualFold(p.curToken.Literal, "BY")) {
			p.nextToken() // eat BY
		}
		inlineOrderExpr = p.parseExpression(precLowest)
		if p.curTokenIs(TokenDesc) {
			inlineOrderDesc = true
			p.nextToken()
		} else if p.curTokenIs(TokenAsc) {
			p.nextToken()
		}
		if strings.EqualFold(p.curToken.Literal, "NULLS") {
			p.nextToken()
			if strings.EqualFold(p.curToken.Literal, "FIRST") || strings.EqualFold(p.curToken.Literal, "LAST") {
				p.nextToken()
			}
		}
		// Consume any secondary ORDER BY expressions cleanly if present
		for p.curTokenIs(TokenComma) {
			p.nextToken()
			_ = p.parseExpression(precLowest)
			if p.curTokenIs(TokenDesc) || p.curTokenIs(TokenAsc) {
				p.nextToken()
			}
			if strings.EqualFold(p.curToken.Literal, "NULLS") {
				p.nextToken()
				if strings.EqualFold(p.curToken.Literal, "FIRST") || strings.EqualFold(p.curToken.Literal, "LAST") {
					p.nextToken()
				}
			}
		}
	}

	if !p.curTokenIs(TokenRParen) {
		p.addError(fmt.Sprintf("expected ) closing function %s", name))
		return nil
	}
	p.nextToken() // eat )

	// Zero-argument validation for functions requiring arguments
	upperName := strings.ToUpper(name)
	switch upperName {
	case "COUNT", "SUM", "AVG", "MIN", "MAX", "COALESCE":
		if len(args) == 0 {
			p.addError(fmt.Sprintf("function %s requires at least 1 argument", name))
			return nil
		}
	case "NULLIF":
		if len(args) != 2 {
			p.addError("NULLIF function requires exactly 2 arguments")
			return nil
		}
	case "ROW_NUMBER", "RANK", "DENSE_RANK":
		if len(args) > 0 {
			p.addError(fmt.Sprintf("function %s takes no arguments", name))
			return nil
		}
		if !p.curTokenIs(TokenIdent) || !strings.EqualFold(p.curToken.Literal, "OVER") {
			p.addError(fmt.Sprintf("function %s must have an OVER clause", name))
			return nil
		}
	}

	if isDistinct && len(args) > 1 {
		uFn := strings.ToUpper(name)
		if (uFn != "STRING_AGG" && uFn != "GROUP_CONCAT") || len(args) > 2 {
			p.addError("DISTINCT aggregate function takes at most 1 argument")
			return nil
		}
	}

	fn := &FunctionCallExpr{
		Name:     name,
		Args:     args,
		Distinct: isDistinct,
	}

	if p.curTokenIs(TokenIdent) && strings.EqualFold(p.curToken.Literal, "FILTER") && p.peekTokenIs(TokenLParen) {
		p.nextToken() // eat FILTER
		p.nextToken() // eat (
		if p.curTokenIs(TokenWhere) || (p.curTokenIs(TokenIdent) && strings.EqualFold(p.curToken.Literal, "WHERE")) {
			p.nextToken() // eat WHERE
			fn.Filter = p.parseExpression(precLowest)
			if p.curTokenIs(TokenRParen) {
				p.nextToken() // eat )
			}
		} else {
			fn.Filter = p.parseExpression(precLowest)
			if p.curTokenIs(TokenRParen) {
				p.nextToken() // eat )
			}
		}
	}

	if inlineOrderExpr != nil {
		wg := &WithinGroupExpr{
			Function: fn,
			OrderBy:  inlineOrderExpr,
			Desc:     inlineOrderDesc,
		}
		if p.curTokenIs(TokenIdent) && strings.EqualFold(p.curToken.Literal, "OVER") && p.peekTokenIs(TokenLParen) {
			wg.HasOver = true
			wg.OverClause = p.parseOverClause()
		}
		return wg
	}

	if p.curTokenIs(TokenIdent) && strings.EqualFold(p.curToken.Literal, "WITHIN") {
		p.nextToken() // eat WITHIN
		if p.curTokenIs(TokenGroup) || (p.curTokenIs(TokenIdent) && strings.EqualFold(p.curToken.Literal, "GROUP")) {
			p.nextToken() // eat GROUP
			if p.curTokenIs(TokenLParen) {
				p.nextToken() // eat (
				if p.curTokenIs(TokenOrder) || (p.curTokenIs(TokenIdent) && strings.EqualFold(p.curToken.Literal, "ORDER")) {
					p.nextToken() // eat ORDER
					if p.curTokenIs(TokenBy) || (p.curTokenIs(TokenIdent) && strings.EqualFold(p.curToken.Literal, "BY")) {
						p.nextToken() // eat BY
						orderExpr := p.parseExpression(precLowest)
						isDesc := false
						if p.curTokenIs(TokenDesc) {
							isDesc = true
							p.nextToken()
						} else if p.curTokenIs(TokenAsc) {
							p.nextToken()
						}
						if p.curTokenIs(TokenRParen) {
							p.nextToken() // eat )
						}
						wg := &WithinGroupExpr{
							Function: fn,
							OrderBy:  orderExpr,
							Desc:     isDesc,
						}
						if p.curTokenIs(TokenIdent) && strings.EqualFold(p.curToken.Literal, "OVER") && p.peekTokenIs(TokenLParen) {
							wg.HasOver = true
							wg.OverClause = p.parseOverClause()
						}
						return wg
					}
				}
			}
		}
	}

	if p.curTokenIs(TokenIdent) && strings.EqualFold(p.curToken.Literal, "OVER") && p.peekTokenIs(TokenLParen) {
		fn.HasOver = true
		fn.OverClause = p.parseOverClause()
	}

	return fn
}

func (p *Parser) parseOverClause() string {
	p.nextToken() // eat OVER
	if !p.curTokenIs(TokenLParen) {
		return ""
	}
	p.nextToken() // eat (
	depth := 1
	var parts []string
	for depth > 0 && !p.curTokenIs(TokenEOF) {
		if p.curTokenIs(TokenLParen) {
			depth++
			parts = append(parts, "(")
		} else if p.curTokenIs(TokenRParen) {
			depth--
			if depth == 0 {
				p.nextToken() // eat closing )
				break
			}
			parts = append(parts, ")")
		} else if p.curTokenIs(TokenString) {
			parts = append(parts, "'"+strings.ReplaceAll(p.curToken.Literal, "'", "''")+"'")
		} else {
			parts = append(parts, p.curToken.Literal)
		}
		p.nextToken()
	}
	var sb strings.Builder
	for i, tok := range parts {
		if i > 0 {
			prev := parts[i-1]
			if tok != "," && tok != ")" && tok != "." && prev != "(" && prev != "." {
				sb.WriteByte(' ')
			}
		}
		sb.WriteString(tok)
	}
	return sb.String()
}


// ExtractJSONExprInfo inspects an expression to determine if it represents a JSON extraction
// expression such as:
//   - col->>'key'
//   - col->'a'->>'b'
//   - col->'tags'->>0
//   - JSON_VALUE(col, '$.path')
// It returns the column name, normalized JSON path (starting with $), and true if recognized.
func ExtractJSONExprInfo(expr Expr) (colName, jsonPath string, ok bool) {
	if expr == nil {
		return "", "", false
	}
	switch e := expr.(type) {
	case *BinaryExpr:
		if e.Op != TokenJSONExtract && e.Op != TokenJSONExtractText {
			return "", "", false
		}
		var segments []string
		curr := e
		for {
			var seg string
			switch r := curr.Right.(type) {
			case *LiteralExpr:
				if r.Val.Type == storage.TypeVarChar {
					seg = "." + r.Val.SVal
				} else if r.Val.Type == storage.TypeInt {
					seg = fmt.Sprintf("[%d]", r.Val.IVal)
				} else {
					seg = "." + r.Val.String()
				}
			case *ColumnRefExpr:
				seg = "." + cleanSchemaPrefix(r.Name)
			default:
				return "", "", false
			}
			segments = append([]string{seg}, segments...)

			if leftBin, isBin := curr.Left.(*BinaryExpr); isBin && (leftBin.Op == TokenJSONExtract || leftBin.Op == TokenJSONExtractText) {
				curr = leftBin
			} else if leftCol, isCol := curr.Left.(*ColumnRefExpr); isCol {
				colName = cleanSchemaPrefix(leftCol.Name)
				break
			} else {
				return "", "", false
			}
		}

		var pathBuilder strings.Builder
		pathBuilder.WriteString("$")
		for _, seg := range segments {
			pathBuilder.WriteString(seg)
		}
		return colName, pathBuilder.String(), true

	case *FunctionCallExpr:
		if strings.EqualFold(e.Name, "JSON_VALUE") && len(e.Args) >= 2 {
			if colRef, isCol := e.Args[0].(*ColumnRefExpr); isCol {
				colName = cleanSchemaPrefix(colRef.Name)
				if lit, isLit := e.Args[1].(*LiteralExpr); isLit {
					rawPath := lit.Val.SVal
					if rawPath == "" && !lit.Val.IsNull {
						rawPath = lit.Val.String()
					}
					rawPath = strings.TrimSpace(rawPath)
					if !strings.HasPrefix(rawPath, "$") {
						if strings.HasPrefix(rawPath, "[") {
							rawPath = "$" + rawPath
						} else {
							rawPath = "$." + rawPath
						}
					}
					return colName, rawPath, true
				}
			}
		}
	}
	return "", "", false
}

func isNumericBracketSubscript(lit string) bool {
	_, ok := parseNumericBracketSubscript(lit)
	return ok
}

func parseNumericBracketSubscript(lit string) (int64, bool) {
	if len(lit) < 3 || lit[0] != '[' || lit[len(lit)-1] != ']' {
		return 0, false
	}
	inner := lit[1 : len(lit)-1]
	for i := 0; i < len(inner); i++ {
		if inner[i] < '0' || inner[i] > '9' {
			return 0, false
		}
	}
	v, err := strconv.ParseInt(inner, 10, 64)
	if err != nil || v < 1 {
		return 0, false
	}
	return v, true
}


