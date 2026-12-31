package core

import (
	"fmt"
)

func CLIArgs(a []string) []string {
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
func dispatchMPM(a []string) (any, error) {
	if len(a) == 1 {
		return mpmHelp(), nil
	}
	switch a[1] {
	case "restore":
		return restoreVersion(a[2:], DriveCLI)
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
		return DriveCLI(a[1:])
	}
	return nil, fmt.Errorf("kiln mpm --help")
}
