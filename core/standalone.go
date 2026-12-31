package core

import "errors"

const ConfigNamespace = "Kiln-MPM"
const GoogleClientEnv = "KILN_MPM_GOOGLE_CLIENT"
const BundledID, BundledSecret = "", ""

func Dispatch(a []string) (any, error) {
	if len(a) == 0 || len(a) == 1 && (a[0] == "--help" || a[0] == "help") {
		return mpmHelp(), nil
	}
	if a[0] != "mpm" {
		return nil, errors.New("kiln mpm --help")
	}
	return dispatchMPM(a)
}
