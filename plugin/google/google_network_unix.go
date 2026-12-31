//go:build !windows

package google

func systemProxy() string { return "" }
