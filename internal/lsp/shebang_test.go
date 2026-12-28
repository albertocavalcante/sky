package lsp

import (
	"context"
	"testing"

	"github.com/albertocavalcante/sky/internal/protocol"
)

func TestComputeDiagnostics_LucicfgShebang(t *testing.T) {
	server := newBundledServer()

	lucicfgSrc := "#!/usr/bin/env lucicfg\n\nlucicfg.config()\nluci.project(name = \"demo\", acls = [acl.entry()])\n"
	diags := server.computeDiagnostics(context.Background(), "file:///ws/infra/config/main.star", lucicfgSrc)
	for _, d := range diags {
		if d.Source == "skycheck" {
			t.Errorf("unexpected skycheck diagnostic on valid lucicfg file: %+v", d)
		}
	}

	// Plain .star file checked on the same server must not inherit the lucicfg environment.
	plainSrc := "lucicfg.config()\n"
	plainDiags := server.computeDiagnostics(context.Background(), "file:///ws/plain.star", plainSrc)
	foundUndefined := false
	for _, d := range plainDiags {
		if d.Source == "skycheck" && d.Code.Value == "undefined" && d.Severity == protocol.DiagnosticSeverityError {
			foundUndefined = true
		}
	}
	if !foundUndefined {
		t.Errorf("expected undefined error on plain .star file, got %+v", plainDiags)
	}

	// Typo in a lucicfg file is reported as an unknown-name warning by skycheck.
	typoSrc := "#!/usr/bin/env lucicfg\nlucicgf.config()\n"
	typoDiags := server.computeDiagnostics(context.Background(), "file:///ws/infra/config/typo.star", typoSrc)
	foundUnknown := false
	for _, d := range typoDiags {
		if d.Source == "skycheck" && d.Code.Value == "unknown-name" && d.Severity == protocol.DiagnosticSeverityWarning {
			foundUnknown = true
		}
	}
	if !foundUnknown {
		t.Errorf("expected unknown-name warning in lucicfg file, got %+v", typoDiags)
	}

	// Real unused variable in a lucicfg file is still reported (deduped with skylint).
	unusedSrc := "#!/usr/bin/env lucicfg\ndef f():\n    unused_var = 1\n    return luci.bucket(name = \"ci\")\n"
	unusedDiags := server.computeDiagnostics(context.Background(), "file:///ws/infra/config/unused.star", unusedSrc)
	foundUnused := false
	for _, d := range unusedDiags {
		if d.Code.Value == "unused" || d.Code.Value == "unused-variable" {
			foundUnused = true
		}
	}
	if !foundUnused {
		t.Errorf("expected unused warning in lucicfg file, got %+v", unusedDiags)
	}
}
