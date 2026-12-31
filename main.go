package main

import (
	"encoding/json"
	"fmt"
	"os"
)

func cliArgs(a []string) []string {
	out := a[:0]
	for i, arg := range a {
		if arg == "--" {
			return append(out, a[i+1:]...)
		}
		if arg != "--json" {
			out = append(out, arg)
		}
	}
	return out
}
func main() {
	a := cliArgs(os.Args[1:])
	v, e := dispatch(a)
	if e != nil {
		json.NewEncoder(os.Stderr).Encode(map[string]string{"error": e.Error()})
		os.Exit(1)
	}
	if v != nil {
		if e = json.NewEncoder(os.Stdout).Encode(v); e != nil {
			os.Exit(1)
		}
	}
}
func dispatchMPM(a []string) (any, error) {
	if len(a) == 1 {
		return mpmHelp(), nil
	}
	switch a[1] {
	case "restore":
		return restoreVersion(a[2:], driveCLI)
	case "record", "verify":
		return versionCommand(a[1], a[2:])
	case "scan":
		if len(a) > 2 {
			return scan(a[2:])
		}
	case "lock":
		if len(a) > 2 {
			m, e := lock(a[2], a[3:])
			return map[string]any{"manifest": m, "sha256": sum(m)}, e
		}
	default:
		return driveCLI(a[1:])
	}
	return nil, fmt.Errorf("kiln mpm --help")
}
