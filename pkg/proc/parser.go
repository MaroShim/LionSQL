package proc

import (
	"fmt"
	"strings"
	"sync"

	"lionsql/pkg/sqlutil"
	"lionsql/pkg/storage"
)

// Precedence levels for Pratt parsing
const (
	_ int = iota
	precLowest
	precOr
	precAnd
	precNot
	precEquals      // = != <> IN BETWEEN LIKE IS
	precLessGreater // < > <= >=
	precBitwiseOr   // | ^
	precBitwiseAnd  // &
	precSum         // + -
	precProduct     // * /
	precJSON        // -> ->>
	precPrefix      // -X, ~X, NOT X
)

// PrecLowest represents the lowest operator precedence level for expression parsing.
const PrecLowest = precLowest

var precedences = map[TokenType]int{
	TokenOr:              precOr,
	TokenAnd:             precAnd,
	TokenBitwiseOr:       precBitwiseOr,
	TokenBitwiseXor:      precBitwiseOr,
	TokenPgXor:           precBitwiseOr,
	TokenBitwiseAnd:      precBitwiseAnd,
	TokenNot:             precEquals,
	TokenIn:              precEquals,
	TokenBetween:         precEquals,
	TokenLike:            precEquals,
	TokenILike:           precEquals,
	TokenOverlap:         precEquals,
	TokenBitwiseNot:      precEquals, // when used in infix position (regex match ~)
	TokenRegexMatch:      precEquals,
	TokenRegexMatchCI:    precEquals,
	TokenNotRegexMatch:   precEquals,
	TokenNotRegexMatchCI: precEquals,
	TokenIs:              precEquals,
	TokenEq:              precEquals,
	TokenNeq:             precEquals,
	TokenLt:              precLessGreater,
	TokenLte:             precLessGreater,
	TokenGt:              precLessGreater,
	TokenGte:             precLessGreater,
	TokenPlus:            precSum,
	TokenMinus:           precSum,
	TokenAsterisk:        precProduct,
	TokenSlash:           precProduct,
	TokenDiv:             precProduct,
	TokenPercent:         precProduct,
	TokenConcat:          precSum,
	TokenJSONExtract:     precJSON,
	TokenJSONExtractText: precJSON,
	TokenJSONPath:        precJSON,
	TokenJSONPathText:    precJSON,
	TokenJSONContains:      precEquals,
	TokenJSONContained:     precEquals,
	TokenJSONKeyExists:     precEquals,
	TokenJSONKeyExistsAny:  precEquals,
	TokenJSONKeyExistsAll:  precEquals,
	TokenTSMatch:           precEquals,
	TokenDoubleColon:     precPrefix,
	TokenCollate:         precPrefix,
}

// Parser parses T-SQL tokens into an AST.
type Parser struct {
	l         *Lexer
	tokens    []Token
	tokIdx    int
	rawInput  string
	curToken  Token
	peekToken Token
	errors    []string
	allowStar bool // true when * is permitted as a primary operand (e.g. SELECT projections or COUNT(*))
	exprDepth int  // current expression recursion depth ([RULE:BoundedRecursion])
}

var parserPool = sync.Pool{
	New: func() any {
		return &Parser{}
	},
}

// AcquireParser returns a pooled Parser bound to l. Callers should return it
// with ReleaseParser when done.
func AcquireParser(l *Lexer) *Parser {
	p := parserPool.Get().(*Parser)
	p.Reset(l)
	return p
}

// ReleaseParser resets and returns a Parser to the internal sync.Pool.
func ReleaseParser(p *Parser) {
	if p == nil {
		return
	}
	p.l = nil
	p.tokens = nil
	p.tokIdx = 0
	p.rawInput = ""
	p.curToken = Token{}
	p.peekToken = Token{}
	p.errors = p.errors[:0]
	p.allowStar = false
	p.exprDepth = 0
	parserPool.Put(p)
}

// AcquireParserFromTokens returns a pooled Parser bound to a pre-tokenized slice.
// Callers should return it with ReleaseParser when done.
func AcquireParserFromTokens(rawInput string, tokens []Token) *Parser {
	p := parserPool.Get().(*Parser)
	p.ResetFromTokens(rawInput, tokens)
	return p
}

// NewParserFromTokens creates a Parser that consumes a pre-tokenized slice without re-lexing.
func NewParserFromTokens(rawInput string, tokens []Token) *Parser {
	p := &Parser{}
	p.ResetFromTokens(rawInput, tokens)
	return p
}

// NewParser creates a new Parser.
func NewParser(l *Lexer) *Parser {
	p := &Parser{}
	p.Reset(l)
	return p
}

// Reset reinitializes the Parser for a new Lexer without reallocating the struct or errors slice.
func (p *Parser) Reset(l *Lexer) {
	p.l = l
	p.tokens = nil
	p.tokIdx = 0
	p.rawInput = ""
	p.curToken = Token{}
	p.peekToken = Token{}
	p.errors = p.errors[:0]
	p.allowStar = false
	p.exprDepth = 0
	p.nextToken()
	p.nextToken()
}

// ResetFromTokens reinitializes the Parser to consume pre-scanned tokens without a Lexer.
func (p *Parser) ResetFromTokens(rawInput string, tokens []Token) {
	p.l = nil
	p.tokens = tokens
	p.tokIdx = 0
	p.rawInput = rawInput
	p.curToken = Token{}
	p.peekToken = Token{}
	p.errors = p.errors[:0]
	p.allowStar = false
	p.exprDepth = 0
	p.nextToken()
	p.nextToken()
}

func (p *Parser) nextToken() {
	p.curToken = p.peekToken
	if p.tokens != nil {
		if p.tokIdx < len(p.tokens) {
			p.peekToken = p.tokens[p.tokIdx]
			p.tokIdx++
		} else {
			p.peekToken = Token{Type: TokenEOF}
		}
	} else if p.l != nil {
		p.peekToken = p.l.NextToken()
	} else {
		p.peekToken = Token{Type: TokenEOF}
	}
	if p.curToken.Type == TokenIllegal {
		p.addError(fmt.Sprintf("lexical error: illegal character or unclosed token %q at line %d:%d", p.curToken.Literal, p.curToken.Line, p.curToken.Col))
	}
}



// NextToken advances the parser to the next token.
func (p *Parser) NextToken() {
	p.nextToken()
}

// CurrentToken returns the parser's current token.
func (p *Parser) CurrentToken() Token {
	return p.curToken
}

// CurTokenIs reports whether the current token matches the given type.
func (p *Parser) CurTokenIs(t TokenType) bool {
	return p.curTokenIs(t)
}

func (p *Parser) curTokenIs(t TokenType) bool {
	return p.curToken.Type == t
}

func (p *Parser) peekTokenIs(t TokenType) bool {
	return p.peekToken.Type == t
}

func (p *Parser) expectPeek(t TokenType) bool {
	if p.peekTokenIs(t) {
		p.nextToken()
		return true
	}
	p.peekError(t)
	return false
}

func (p *Parser) peekError(t TokenType) {
	msg := fmt.Sprintf("expected next token to be %v, got %v (%q) at line %d:%d",
		t, p.peekToken.Type, p.peekToken.Literal, p.peekToken.Line, p.peekToken.Col)
	p.errors = append(p.errors, msg)
}

func (p *Parser) addError(msg string) {
	p.errors = append(p.errors, msg)
}

func (p *Parser) Errors() []string {
	return p.errors
}

// Parse parses a CREATE PROCEDURE or ALTER PROCEDURE script.
func Parse(sql string) (*CreateProcStmt, error) {
	l := AcquireLexer(sql)
	defer ReleaseLexer(l)
	p := AcquireParser(l)
	defer ReleaseParser(p)
	stmt, err := p.ParseProcedure()
	if err != nil {
		if fb := GetProcedureFallback(); fb != nil {
			fbStmt, fbErr := fb(sql)
			if fbErr == nil && fbStmt != nil {
				sqlutil.RecordCompatTrace(sqlutil.TraceAntlrFallback, "tsql", sql)
				return fbStmt, nil
			}
		}
		return nil, err
	}
	return stmt, nil
}

// ParseFunction parses a CREATE FUNCTION script.
func ParseFunction(sql string) (*CreateFunctionStmt, error) {
	l := AcquireLexer(sql)
	defer ReleaseLexer(l)
	p := AcquireParser(l)
	defer ReleaseParser(p)
	return p.ParseFunction()
}

// ParseTrigger parses a CREATE TRIGGER script.
func ParseTrigger(sql string) (*CreateTriggerStmt, error) {
	l := AcquireLexer(sql)
	defer ReleaseLexer(l)
	p := AcquireParser(l)
	defer ReleaseParser(p)
	return p.ParseTrigger()
}

// ParseScript parses any CREATE PROCEDURE, CREATE FUNCTION, or CREATE TRIGGER script.
func ParseScript(sql string) (Node, error) {
	l := AcquireLexer(sql)
	defer ReleaseLexer(l)
	p := AcquireParser(l)
	defer ReleaseParser(p)
	return p.ParseScript()
}

// ParseScript parses any CREATE PROCEDURE, CREATE FUNCTION, or CREATE TRIGGER script.
func (p *Parser) ParseScript() (Node, error) {
	if p.curTokenIs(TokenCreate) {
		if p.peekTokenIs(TokenOr) {
			return p.ParseProcedure()
		}
		switch p.peekToken.Type {
		case TokenProcedure, TokenProc:
			return p.ParseProcedure()
		case TokenFunction:
			return p.ParseFunction()
		case TokenTrigger:
			return p.ParseTrigger()
		default:
			return nil, fmt.Errorf("expected PROCEDURE, FUNCTION, or TRIGGER after CREATE, got %s", p.peekToken.Literal)
		}
	} else if p.curTokenIs(TokenAlter) {
		switch p.peekToken.Type {
		case TokenProcedure, TokenProc:
			return p.ParseProcedure()
		case TokenFunction:
			return p.ParseFunction()
		case TokenTrigger:
			return p.ParseTrigger()
		default:
			return nil, fmt.Errorf("expected PROCEDURE, FUNCTION, or TRIGGER after ALTER, got %s", p.peekToken.Literal)
		}
	}
	return nil, fmt.Errorf("expected CREATE or ALTER, got %s", p.curToken.Literal)
}


// CleanSchemaPrefix strips schema/database qualification, brackets, and quotes from identifiers.
// For system catalog views (sys.*, information_schema.*, pg_catalog.*), the system schema prefix is preserved.
// For default user schemas (dbo, public, guest) or multi-part database prefixes ([db].[dbo].[tbl], db..tbl),
// the base table name is returned.
func CleanSchemaPrefix(name string) string {
	s := strings.TrimSpace(name)
	if s == "" {
		return ""
	}
	// If the string is not a standalone identifier (e.g. contains operators or expressions), return as-is.
	if _, _, ok := ParseQualifiedIdent(s); !ok {
		return s
	}
	parts := sqlutil.SplitTopLevel(s, '.')
	var cleanedParts []string
	for _, p := range parts {
		trimmed := sqlutil.CleanIdentifier(p)
		if trimmed != "" {
			cleanedParts = append(cleanedParts, trimmed)
		}
	}
	if len(cleanedParts) == 0 {
		return ""
	}
	if len(cleanedParts) == 1 {
		res := cleanedParts[0]
		if strings.HasPrefix(res, "##") {
			return strings.ToLower(res)
		}
		return res
	}

	last := cleanedParts[len(cleanedParts)-1]
	secondLast := strings.ToLower(cleanedParts[len(cleanedParts)-2])

	// Check for system catalog views
	if secondLast == "sys" || secondLast == "information_schema" || secondLast == "pg_catalog" || secondLast == "system" {
		return secondLast + "." + last
	}

	// Default user schemas: dbo, public, guest
	if secondLast == "dbo" || secondLast == "public" || secondLast == "guest" {
		return last
	}

	// 3 or more real parts (e.g. server.mydb.dbo.accounts, mydb.dbo.accounts):
	// Under LionSQL's instance-level isolation, database catalog prefixes are stripped,
	// returning the target table name.
	if len(cleanedParts) >= 3 {
		return last
	}

	// 2 parts with empty middle (e.g. mydb..accounts): db prefix with default schema, return table
	if len(parts) >= 3 && parts[0] != "" && parts[1] == "" {
		return last
	}

	// 2-part identifier that is not a recognized schema (e.g. alias.column or custom_schema.table):
	// Return normalized form "prefix.suffix"
	return strings.Join(cleanedParts, ".")
}

func cleanSchemaPrefix(name string) string {
	return CleanSchemaPrefix(name)
}

// preserveQualifiedOrCleanTableName keeps true 3-tier db.schema.table identifiers intact
// (non-empty db and table segments) so engine logical-database resolution can map them to
// __db_<db>_<schema>_<table>, while preserving legacy CleanSchemaPrefix behavior for
// 1-tier, 2-tier, and omitted-segment names (e.g. "..t", ".s.t").
func preserveQualifiedOrCleanTableName(name string) string {
	trimmed := strings.TrimSpace(name)
	if sqlutil.FindTopLevelChar(trimmed, '.') >= 0 {
		parts := sqlutil.SplitTopLevel(trimmed, '.')
		if len(parts) >= 3 {
			dbPart := strings.TrimSpace(parts[len(parts)-3])
			schPart := strings.TrimSpace(parts[len(parts)-2])
			tblPart := strings.TrimSpace(parts[len(parts)-1])
			if dbPart != "" && schPart != "" && tblPart != "" {
				return trimmed
			}
		}
	}
	return CleanSchemaPrefix(trimmed)
}

func isSetOpIdent(tok Token) bool {
	if tok.Type != TokenIdent {
		return false
	}
	return strings.EqualFold(tok.Literal, "UNION") ||
		strings.EqualFold(tok.Literal, "INTERSECT") ||
		strings.EqualFold(tok.Literal, "EXCEPT") ||
		strings.EqualFold(tok.Literal, "MINUS")
}

func isReservedAfterFromOrJoin(tok TokenType) bool {
	switch tok {
	case TokenWhere, TokenGroup, TokenHaving, TokenOrder, TokenLimit,
		TokenJoin, TokenInner, TokenLeft, TokenRight, TokenFull, TokenCross, TokenOuter, TokenApply,
		TokenOn, TokenWith, TokenFor, TokenOffset, TokenFetch, TokenOption,
		TokenSemicolon, TokenRParen, TokenEOF, TokenComma, TokenMerge,
		TokenSet, TokenValues, TokenSelect, TokenInsert, TokenUpdate, TokenDelete:
		return true
	default:
		return false
	}
}

func isReservedAfterProjection(tok TokenType) bool {
	switch tok {
	case TokenFrom, TokenWhere, TokenGroup, TokenHaving, TokenOrder, TokenLimit,
		TokenJoin, TokenInner, TokenLeft, TokenRight, TokenFull, TokenCross, TokenOuter, TokenApply,
		TokenOn, TokenWith, TokenFor, TokenOffset, TokenFetch, TokenOption,
		TokenSemicolon, TokenRParen, TokenEOF, TokenComma,
		TokenSet, TokenValues, TokenSelect, TokenInsert, TokenUpdate, TokenDelete:
		return true
	default:
		return false
	}
}

// isReservedClauseKeyword returns true if the token is an unexpected trailing SQL clause keyword.
// It explicitly excludes punctuation such as semicolons, commas, closing parentheses, and EOF.
func isReservedClauseKeyword(tok TokenType) bool {
	switch tok {
	case TokenFrom, TokenWhere, TokenGroup, TokenHaving, TokenOrder, TokenLimit,
		TokenJoin, TokenInner, TokenLeft, TokenRight, TokenFull, TokenCross, TokenOuter, TokenApply,
		TokenOn, TokenWith, TokenFor, TokenOffset, TokenFetch, TokenOption,
		TokenSet, TokenValues, TokenSelect, TokenInsert, TokenUpdate, TokenDelete,
		TokenReturning, TokenOutput:
		return true
	default:
		return false
	}
}

// ParseDataType maps SQL data type names to internal storage.DataType.
func ParseDataType(s string) storage.DataType {
	switch strings.ToUpper(strings.Trim(strings.TrimSpace(s), "[]\"'`")) {
	case "INT", "INTEGER", "BIGINT", "SMALLINT", "TINYINT", "IDENTITY", "SERIAL", "BIGSERIAL", "SMALLSERIAL", "INT2", "INT4", "INT8", "SIGNED", "UNSIGNED", "ROWVERSION":
		return storage.TypeInt
	case "VARCHAR", "TEXT", "NVARCHAR", "CHAR", "NCHAR", "BPCHAR", "SYSNAME", "CHARACTER VARYING":
		return storage.TypeVarChar
	case "REAL", "FLOAT4":
		return storage.TypeReal
	case "FLOAT", "DOUBLE", "FLOAT8", "DOUBLE PRECISION":
		return storage.TypeFloat
	case "DECIMAL", "NUMERIC", "MONEY", "SMALLMONEY":
		return storage.TypeDecimal
	case "BIT", "BOOL", "BOOLEAN":
		return storage.TypeBool
	case "DATETIME", "TIMESTAMP", "TIMESTAMPTZ", "DATETIME2", "SMALLDATETIME", "DATETIMEOFFSET", "TIMESTAMP WITH TIME ZONE", "TIMESTAMP WITHOUT TIME ZONE":
		return storage.TypeDateTime
	case "DATE":
		return storage.TypeDate
	case "TIME", "TIMETZ", "TIME WITH TIME ZONE", "TIME WITHOUT TIME ZONE":
		return storage.TypeTime
	case "UUID", "UNIQUEIDENTIFIER", "GUID":
		return storage.TypeUUID
	case "VARBINARY", "BINARY", "BYTEA", "BLOB", "IMAGE":
		return storage.TypeBinary
	case "JSON", "JSONB":
		return storage.TypeJSON
	default:
		return storage.TypeVarChar
	}
}

func parseDataType(s string) storage.DataType {
	return ParseDataType(s)
}


// ParseSQL parses a single interactive or procedural SQL statement into an AST Statement.
func ParseSQL(sql string) (Statement, error) {
	l := AcquireLexer(sql)
	defer ReleaseLexer(l)
	p := AcquireParser(l)
	defer ReleaseParser(p)
	stmt, err := p.ParseSQLStatement()
	if err != nil {
		return nil, err
	}
	if len(p.errors) > 0 {
		return nil, fmt.Errorf("syntax error: %s", strings.Join(p.errors, "; "))
	}
	// Assert no trailing garbage tokens after statement
	for p.curTokenIs(TokenSemicolon) {
		p.nextToken()
	}
	if !p.curTokenIs(TokenEOF) {
		return nil, fmt.Errorf("syntax error: unexpected trailing token %q after statement", p.curToken.Literal)
	}
	return stmt, nil
}

// ParseExpr parses a SQL expression using pooled Lexer and Parser instances,
// returning (expr, true) when parsing succeeds without lexical/syntax errors.
func ParseExpr(expr string) (Expr, bool) {
	l := AcquireLexer(expr)
	defer ReleaseLexer(l)
	p := AcquireParser(l)
	defer ReleaseParser(p)
	parsed := p.ParseExpr()
	if parsed == nil || len(p.errors) > 0 {
		return nil, false
	}
	return parsed, true
}

// ParseExprLowest parses a SQL expression at PrecLowest using pooled Lexer and Parser instances.
func ParseExprLowest(expr string) Expr {
	l := AcquireLexer(expr)
	defer ReleaseLexer(l)
	p := AcquireParser(l)
	defer ReleaseParser(p)
	return p.ParseExpression(PrecLowest)
}

