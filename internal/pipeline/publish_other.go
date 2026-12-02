//go:build !windows

package pipeline

func isLockedPDF(_ string, _ error) bool { return false }
