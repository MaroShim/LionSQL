package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"lionsql/pkg/compatcheck"
)

func runCheckCommand(args []string) error {
	fs := flag.NewFlagSet("check", flag.ContinueOnError)
	dialect := fs.String("dialect", "tsql", "SQL dialect mode: tsql or postgres")
	asJSON := fs.Bool("json", false, "Emit JSON report")
	strict := fs.Bool("strict", false, "Exit non-zero if any statement fails")
	maxItems := fs.Int("max-items", 50, "Maximum findings printed in text summary")
	if err := fs.Parse(args); err != nil {
		return err
	}
	targets := fs.Args()
	if len(targets) == 0 {
		return fmt.Errorf("usage: lionsql check [-dialect tsql|postgres] [-json] [-strict] <file.sql|dir> [...]")
	}

	rep, err := compatcheck.CheckPaths(targets, *dialect)
	if err != nil {
		return err
	}

	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(rep); err != nil {
			return err
		}
	} else {
		compatcheck.WriteSummary(os.Stdout, rep, *maxItems)
	}

	if *strict && rep.Errors > 0 {
		return fmt.Errorf("compatibility check found %d error statement(s)", rep.Errors)
	}
	return nil
}
