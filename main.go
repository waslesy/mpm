package main

import (
	"encoding/json"
	"github.com/waslesy/mpm/core"
	_ "github.com/waslesy/mpm/plugin/baidu"
	_ "github.com/waslesy/mpm/plugin/google"
	"os"
)

func main() {
	a := core.CLIArgs(os.Args[1:])
	v, e := core.Dispatch(a)
	if e != nil {
		json.NewEncoder(os.Stderr).Encode(map[string]string{"error": e.Error()})
		os.Exit(1)
	}
	if v != nil {
		if e = json.NewEncoder(os.Stdout).Encode(v); e != nil {
			os.Exit(1)
		}
		if report, ok := v.(interface{ ExitCode() int }); ok && report.ExitCode() != 0 {
			os.Exit(report.ExitCode())
		}
	}
}
