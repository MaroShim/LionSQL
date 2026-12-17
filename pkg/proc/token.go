package proc

import (
	"strings"

	"lionsql/pkg/ast"
)

// TokenType aliases ast.TokenType for full backwards compatibility ([REFAC-CODEBASE-MODULAR-ARCHITECTURE-1]).
type TokenType = ast.TokenType

// Token aliases ast.Token for full backwards compatibility.
type Token = ast.Token

const (
	TokenEOF = ast.TokenEOF
	TokenIllegal = ast.TokenIllegal
	TokenIdent = ast.TokenIdent
	TokenVariable = ast.TokenVariable
	TokenInt = ast.TokenInt
	TokenString = ast.TokenString
	TokenBinary = ast.TokenBinary
	TokenFloat = ast.TokenFloat
	TokenBool = ast.TokenBool
	TokenAssign = ast.TokenAssign
	TokenEq = ast.TokenEq
	TokenNeq = ast.TokenNeq
	TokenLt = ast.TokenLt
	TokenLte = ast.TokenLte
	TokenGt = ast.TokenGt
	TokenGte = ast.TokenGte
	TokenPlus = ast.TokenPlus
	TokenMinus = ast.TokenMinus
	TokenAsterisk = ast.TokenAsterisk
	TokenSlash = ast.TokenSlash
	TokenComma = ast.TokenComma
	TokenSemicolon = ast.TokenSemicolon
	TokenColon = ast.TokenColon
	TokenLParen = ast.TokenLParen
	TokenRParen = ast.TokenRParen
	TokenJSONExtract     = ast.TokenJSONExtract
	TokenJSONExtractText = ast.TokenJSONExtractText
	TokenJSONPath        = ast.TokenJSONPath
	TokenJSONPathText    = ast.TokenJSONPathText
	TokenJSONContains = ast.TokenJSONContains
	TokenJSONContained = ast.TokenJSONContained
	TokenJSONKeyExists = ast.TokenJSONKeyExists
	TokenJSONKeyExistsAny = ast.TokenJSONKeyExistsAny
	TokenJSONKeyExistsAll = ast.TokenJSONKeyExistsAll
	TokenTSMatch = ast.TokenTSMatch
	TokenDoubleColon = ast.TokenDoubleColon
	TokenFatArrow = ast.TokenFatArrow
	TokenConcat = ast.TokenConcat
	TokenBitwiseOr = ast.TokenBitwiseOr
	TokenBitwiseAnd = ast.TokenBitwiseAnd
	TokenBitwiseXor = ast.TokenBitwiseXor
	TokenPgXor = ast.TokenPgXor
	TokenBitwiseNot = ast.TokenBitwiseNot
	TokenRegexMatch = ast.TokenRegexMatch
	TokenRegexMatchCI = ast.TokenRegexMatchCI
	TokenNotRegexMatch = ast.TokenNotRegexMatch
	TokenNotRegexMatchCI = ast.TokenNotRegexMatchCI
	TokenCreate = ast.TokenCreate
	TokenAlter = ast.TokenAlter
	TokenProcedure = ast.TokenProcedure
	TokenProc = ast.TokenProc
	TokenAs = ast.TokenAs
	TokenBegin = ast.TokenBegin
	TokenEnd = ast.TokenEnd
	TokenDeclare = ast.TokenDeclare
	TokenSet = ast.TokenSet
	TokenSelect = ast.TokenSelect
	TokenInto = ast.TokenInto
	TokenFrom = ast.TokenFrom
	TokenWhere = ast.TokenWhere
	TokenInsert = ast.TokenInsert
	TokenValues = ast.TokenValues
	TokenUpdate = ast.TokenUpdate
	TokenDelete = ast.TokenDelete
	TokenIf = ast.TokenIf
	TokenElse = ast.TokenElse
	TokenWhile = ast.TokenWhile
	TokenReturn = ast.TokenReturn
	TokenTransaction = ast.TokenTransaction
	TokenTran = ast.TokenTran
	TokenCommit = ast.TokenCommit
	TokenRollback = ast.TokenRollback
	TokenRaiserror = ast.TokenRaiserror
	TokenPrint = ast.TokenPrint
	TokenExec = ast.TokenExec
	TokenAnd = ast.TokenAnd
	TokenOr = ast.TokenOr
	TokenOverlap = ast.TokenOverlap
	TokenNot = ast.TokenNot
	TokenTry = ast.TokenTry
	TokenCatch = ast.TokenCatch
	TokenCase = ast.TokenCase
	TokenWhen = ast.TokenWhen
	TokenThen = ast.TokenThen
	TokenThrow = ast.TokenThrow
	TokenIsNull = ast.TokenIsNull
	TokenCoalesce = ast.TokenCoalesce
	TokenNull = ast.TokenNull
	TokenBreak = ast.TokenBreak
	TokenContinue = ast.TokenContinue
	TokenIn = ast.TokenIn
	TokenBetween = ast.TokenBetween
	TokenLike = ast.TokenLike
	TokenILike = ast.TokenILike
	TokenEscape = ast.TokenEscape
	TokenCollate = ast.TokenCollate
	TokenIs = ast.TokenIs
	TokenCursor = ast.TokenCursor
	TokenOpen = ast.TokenOpen
	TokenFetch = ast.TokenFetch
	TokenNext = ast.TokenNext
	TokenClose = ast.TokenClose
	TokenDeallocate = ast.TokenDeallocate
	TokenFor = ast.TokenFor
	TokenFunction = ast.TokenFunction
	TokenReturns = ast.TokenReturns
	TokenTrigger = ast.TokenTrigger
	TokenOn = ast.TokenOn
	TokenBefore = ast.TokenBefore
	TokenAfter = ast.TokenAfter
	TokenInstead = ast.TokenInstead
	TokenOf = ast.TokenOf
	TokenWith = ast.TokenWith
	TokenJoin = ast.TokenJoin
	TokenInner = ast.TokenInner
	TokenLeft = ast.TokenLeft
	TokenRight = ast.TokenRight
	TokenFull = ast.TokenFull
	TokenOuter = ast.TokenOuter
	TokenCross = ast.TokenCross
	TokenGroup = ast.TokenGroup
	TokenBy = ast.TokenBy
	TokenHaving = ast.TokenHaving
	TokenOrder = ast.TokenOrder
	TokenAsc = ast.TokenAsc
	TokenDesc = ast.TokenDesc
	TokenLimit = ast.TokenLimit
	TokenTable = ast.TokenTable
	TokenTruncate = ast.TokenTruncate
	TokenCascade = ast.TokenCascade
	TokenRestrict = ast.TokenRestrict
	TokenIndex = ast.TokenIndex
	TokenUnique = ast.TokenUnique
	TokenDrop = ast.TokenDrop
	TokenExplain = ast.TokenExplain
	TokenAnalyze = ast.TokenAnalyze
	TokenExists = ast.TokenExists
	TokenCount = ast.TokenCount
	TokenSum = ast.TokenSum
	TokenAvg = ast.TokenAvg
	TokenMin = ast.TokenMin
	TokenMax = ast.TokenMax
	TokenGoto = ast.TokenGoto
	TokenSave = ast.TokenSave
	TokenSavepoint = ast.TokenSavepoint
	TokenDistinct = ast.TokenDistinct
	TokenOutput = ast.TokenOutput
	TokenRollup = ast.TokenRollup
	TokenCube = ast.TokenCube
	TokenGroupingSets = ast.TokenGroupingSets
	TokenOffset = ast.TokenOffset
	TokenRow = ast.TokenRow
	TokenRows = ast.TokenRows
	TokenFirst = ast.TokenFirst
	TokenOnly = ast.TokenOnly
	TokenTop = ast.TokenTop
	TokenPercent = ast.TokenPercent
	TokenTies = ast.TokenTies
	TokenCast = ast.TokenCast
	TokenTryCast = ast.TokenTryCast
	TokenConvert = ast.TokenConvert
	TokenTryConvert = ast.TokenTryConvert
	TokenApply = ast.TokenApply
	TokenOption = ast.TokenOption
	TokenNolock = ast.TokenNolock
	TokenReturning = ast.TokenReturning
	TokenConflict = ast.TokenConflict
	TokenDiv = ast.TokenDiv
	TokenPlusAssign = ast.TokenPlusAssign
	TokenMinusAssign = ast.TokenMinusAssign
	TokenAsteriskAssign = ast.TokenAsteriskAssign
	TokenSlashAssign = ast.TokenSlashAssign
	TokenModuloAssign = ast.TokenModuloAssign
	TokenBitAndAssign = ast.TokenBitAndAssign
	TokenBitXorAssign = ast.TokenBitXorAssign
	TokenBitOrAssign = ast.TokenBitOrAssign
	TokenWaitfor = ast.TokenWaitfor
	TokenDelay = ast.TokenDelay
	TokenTime = ast.TokenTime
	TokenAll = ast.TokenAll
	TokenAny = ast.TokenAny
	TokenSome = ast.TokenSome
	TokenMerge = ast.TokenMerge
	TokenParse = ast.TokenParse
	TokenTryParse = ast.TokenTryParse
	TokenUsing = ast.TokenUsing
)

var keywords = ast.Keywords

type keywordEntry struct {
	typ   TokenType
	upper string
}

var (
	keywordEntries map[string]keywordEntry
	maxKeywordLen  int
)

func init() {
	keywordEntries = make(map[string]keywordEntry, len(keywords))
	for k, v := range keywords {
		keywordEntries[k] = keywordEntry{typ: v, upper: k}
		if len(k) > maxKeywordLen {
			maxKeywordLen = len(k)
		}
	}
}

// lookupKeyword resolves SQL keywords case-insensitively without heap allocation
// for ASCII identifiers up to maxKeywordLen bytes.
func lookupKeyword(ident string) (TokenType, string, bool) {
	n := len(ident)
	if n == 0 || n > maxKeywordLen {
		return 0, "", false
	}
	if n <= 64 {
		var buf [64]byte
		for i := 0; i < n; i++ {
			c := ident[i]
			if c >= 'a' && c <= 'z' {
				buf[i] = c - ('a' - 'A')
			} else if c < 0x80 {
				buf[i] = c
			} else {
				return 0, "", false
			}
		}
		if entry, ok := keywordEntries[string(buf[:n])]; ok {
			return entry.typ, entry.upper, true
		}
		return 0, "", false
	}
	upper := strings.ToUpper(ident)
	if entry, ok := keywordEntries[upper]; ok {
		return entry.typ, entry.upper, true
	}
	return 0, "", false
}

// IsCompoundAssign delegates to ast.IsCompoundAssign.
func IsCompoundAssign(tok TokenType) (TokenType, bool) {
	return ast.IsCompoundAssign(tok)
}
