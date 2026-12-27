package app

import (
	"testing"

	"literature-translation/internal/config"
)

func TestExportEngineSelectionIsValidatedAndSaved(t *testing.T) {
	a := settingsApp(t)
	if got := a.GetConfig().Export.Engine; got != "webview2" {
		t.Fatalf("default engine = %q, want webview2", got)
	}
	if _, err := a.UpdateSettings(patchJSON(t, "{\"export\":{\"engine\":\"legacy\"}}")); err != nil {
		t.Fatal(err)
	}
	saved, err := config.Load()
	if err != nil || saved.Export.Engine != "legacy" || a.GetConfig().Export.Engine != "legacy" {
		t.Fatal("explicit compatibility selection not retained", err)
	}
	if _, err := a.UpdateSettings(patchJSON(t, "{\"export\":{\"engine\":\"webview2\"}}")); err != nil {
		t.Fatal(err)
	}
	if a.GetConfig().Export.Engine != "webview2" {
		t.Fatal("engine not saved")
	}
	if _, err := a.UpdateSettings(patchJSON(t, "{\"export\":{\"engine\":\"unknown\"}}")); err == nil {
		t.Fatal("accepted unknown engine")
	}
	if a.GetConfig().Export.Engine != "webview2" {
		t.Fatal("invalid patch changed configuration")
	}
}

func TestTypstFormulaFallbackSetting(t *testing.T) {
	a := settingsApp(t)
	if a.GetConfig().Export.TypstFormulaFallback {
		t.Fatal("strict must be the default")
	}
	for _, tc := range []struct {
		patch string
		want  bool
	}{
		{`{"export":{"engine":"typst","typst_formula_fallback":true}}`, true},
		{`{"export":{"engine":"webview2"}}`, true},
		{`{"export":{"typst_formula_fallback":false}}`, false},
	} {
		if _, err := a.UpdateSettings(patchJSON(t, tc.patch)); err != nil {
			t.Fatal(err)
		}
		cfg, err := config.Load()
		if err != nil || cfg.Export.TypstFormulaFallback != tc.want || a.GetConfig().Export.TypstFormulaFallback != tc.want {
			t.Fatalf("fallback setting: %s %v", tc.patch, err)
		}
	}
}
