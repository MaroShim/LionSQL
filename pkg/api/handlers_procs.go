package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"lionsql/pkg/catalog"
	"lionsql/pkg/engine"
	"lionsql/pkg/proc"
	"lionsql/pkg/sqlutil"
	"lionsql/pkg/storage"
)

func (s *Server) handleListProcs(w http.ResponseWriter, r *http.Request) {
	procs := s.catalog.ListProcedures()
	writeJSON(w, http.StatusOK, procs)
}

type registerProcReq struct {
	Script string `json:"script"`
}

func (s *Server) handleRegisterProc(w http.ResponseWriter, r *http.Request) {
	var req registerProcReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}

	var procName string
	var paramDefs []catalog.ParamDef
	var disasm string
	var orAlter bool
	var isAlter bool

	if sqlutil.HasPrefixKeyword(req.Script, "CREATE") || sqlutil.HasPrefixKeyword(req.Script, "ALTER") {
		plan, err := s.planCache.GetOrCompile(req.Script)
		if err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		procName = plan.Name
		orAlter = plan.OrAlter
		isAlter = plan.IsAlter
		paramDefs = make([]catalog.ParamDef, len(plan.Params))
		for i, p := range plan.Params {
			paramDefs[i] = catalog.ParamDef{Name: p.Name, Type: p.Type}
		}
		prog, compErr := proc.CompileProcedure(plan)
		if compErr != nil {
			writeError(w, http.StatusBadRequest, compErr)
			return
		}
		disasm = prog.Disassemble()
		s.executor.Cache().PutByName(procName, prog)
	} else {
		writeError(w, http.StatusBadRequest, fmt.Errorf("procedure must begin with CREATE PROCEDURE, ALTER PROCEDURE, or CREATE OR ALTER PROCEDURE (T-SQL)"))
		return
	}

	procMeta := &catalog.Procedure{
		Name:           procName,
		Params:         paramDefs,
		Body:           req.Script,
		BytecodeDisasm: disasm,
	}

	var regErr error
	if isAlter {
		regErr = s.catalog.AlterProcedure(procMeta)
	} else if orAlter {
		regErr = s.catalog.RegisterProcedure(procMeta)
	} else {
		regErr = s.catalog.CreateProcedure(procMeta)
	}

	if regErr != nil {
		if errors.Is(regErr, catalog.ErrProcExists) {
			writeError(w, http.StatusConflict, storage.ClassErrorf(storage.ErrObjectAlreadyExists, "procedure %q already exists. Use 'CREATE OR ALTER PROCEDURE' or 'ALTER PROCEDURE' to replace it", procName))
			return
		}
		if errors.Is(regErr, catalog.ErrProcNotFound) {
			writeError(w, http.StatusNotFound, fmt.Errorf("cannot alter procedure %q because it does not exist", procName))
			return
		}
		writeError(w, http.StatusInternalServerError, regErr)
		return
	}

	msg := fmt.Sprintf("Procedure %q registered and bytecode compiled successfully", procName)
	if isAlter || orAlter {
		msg = fmt.Sprintf("Procedure %q altered and bytecode compiled successfully", procName)
	}

	writeJSON(w, http.StatusCreated, map[string]any{
		"name":            procName,
		"params":          paramDefs,
		"bytecode_disasm": disasm,
		"js_code":         disasm, // backwards-compatible alias for existing clients
		"message":         msg,
	})
}

type execProcReq struct {
	Args map[string]any `json:"args"`
}

func (s *Server) handleExecProc(w http.ResponseWriter, r *http.Request) {
	procName := r.PathValue("name")

	prog, found := s.executor.Cache().GetByName(procName)
	if !found {
		// Try to compile from catalog
		procMeta, err := s.catalog.GetProcedure(procName)
		if err != nil {
			writeError(w, http.StatusNotFound, fmt.Errorf("procedure %q not found", procName))
			return
		}
		prog, err = s.executor.Cache().GetOrCompile(procMeta.Body)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		s.executor.Cache().PutByName(procName, prog)
	}

	var req execProcReq
	if r.Body != nil {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
			writeError(w, http.StatusBadRequest, fmt.Errorf("malformed JSON body: %w", err))
			return
		}
	}
	if req.Args == nil {
		req.Args = make(map[string]any)
	}

	// Normalize arguments so both "@arg" and "arg" work seamlessly
	normalizedArgs := make(map[string]any)
	for k, v := range req.Args {
		normalizedArgs[k] = v
		normalizedArgs[strings.TrimPrefix(k, "@")] = v
	}

	session, err := s.engine.NewSession()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	defer func() { _ = session.Close() }()

	res, err := s.executor.Run(prog, procName, normalizedArgs, session)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"success":     true,
		"return_code": res.ReturnValue,
		"result_sets": res.ResultSets,
		"duration_ms": float64(res.Duration.Microseconds()) / 1000.0,
		"logs":        res.Logs,
	})
}

func convertValue(v any, targetType storage.DataType) storage.Value {
	return engine.ConvertValue(v, targetType)
}
