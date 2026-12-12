package cli

import (
	"bytes"
	"testing"

	"mauticgo/internal/platform/module"
	"mauticgo/modules/core/internal/service"
)

func TestVersion(t *testing.T) {
	cmd := Version(service.New(nil, module.BuildInfo{GoVersion: "abc123", MauticVersion: "7.2.2"}))
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs(nil)
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if out.String() != "mautic-go abc123 (Mautic 7.2.2)\n" {
		t.Errorf("output %q", out.String())
	}
	cmd.SetArgs([]string{"extra"})
	if err := cmd.Execute(); err == nil {
		t.Error("version must take no args")
	}
}
