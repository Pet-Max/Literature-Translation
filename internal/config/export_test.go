package config

import "testing"

func TestDefaultExportEngineIsWebView2(t *testing.T) {
	if got := Default().Export.Engine; got != "webview2" {
		t.Fatalf("default export engine = %q, want webview2", got)
	}
}

func TestExportEngineDefaultsAndExplicitSelectionSurviveReload(t *testing.T) {
	for _, tc := range []struct {
		name, raw, want string
	}{
		{"new-config", "", "webview2"},
		{"missing-export", `{}`, "webview2"},
		{"missing-engine", `{"export":{"bilingual":true}}`, "webview2"},
		{"empty-engine", `{"export":{"engine":""}}`, "webview2"},
		{"explicit-legacy", `{"export":{"engine":"legacy"}}`, "legacy"},
		{"explicit-webview2", `{"export":{"engine":"webview2"}}`, "webview2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("APPDATA", t.TempDir())
			cfg, err := decodeConfig([]byte(tc.raw))
			if err != nil {
				t.Fatal(err)
			}
			cfg.Normalize()
			if cfg.Export.Engine != tc.want {
				t.Fatalf("normalized engine = %q, want %q", cfg.Export.Engine, tc.want)
			}
			if err := cfg.Save(); err != nil {
				t.Fatal(err)
			}
			reloaded, err := Load()
			if err != nil {
				t.Fatal(err)
			}
			if reloaded.Export.Engine != tc.want {
				t.Fatalf("reloaded engine = %q, want %q", reloaded.Export.Engine, tc.want)
			}
		})
	}
}
