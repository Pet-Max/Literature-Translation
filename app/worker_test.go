package app

import (
	"os"
	"testing"

	"literature-translation/internal/export"
)

func TestMain(m *testing.M) {
	if handled, code := export.HandleWorker(os.Args[1:]); handled {
		os.Exit(code)
	}
	os.Exit(m.Run())
}
