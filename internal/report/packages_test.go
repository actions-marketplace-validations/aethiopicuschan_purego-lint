package report_test

import (
	"bytes"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/aethiopicuschan/purego-lint/internal/report"
	"github.com/aethiopicuschan/purego-lint/pkg/config"
	"github.com/aethiopicuschan/purego-lint/pkg/lint"
	"github.com/aethiopicuschan/purego-lint/pkg/rule"
)

func TestPackages(t *testing.T) {
	result := &lint.Result{Violations: []lint.Violation{
		{Rule: rule.NoUnsafe, Package: "example.com/z"},
		{Rule: rule.NoUnsafe, Package: "example.com/a"},
		{Rule: rule.NoUnsafe, Package: "example.com/z", File: "z_other.go"},
		{Rule: rule.NoCgo, Package: "example.com/z"},
	}}

	var out, diag bytes.Buffer
	if err := report.Packages(&out, &diag, result, true); err != nil {
		t.Fatal(err)
	}
	if diag.Len() != 0 {
		t.Errorf("diagnostics = %q, want empty", diag.String())
	}

	packageOutput, yamlOutput, ok := strings.Cut(out.String(), "\n\n")
	if !ok {
		t.Fatalf("output has no separator before YAML: %q", out.String())
	}
	if want := "example.com/a\nexample.com/z"; packageOutput != want {
		t.Errorf("package output = %q, want %q", packageOutput, want)
	}
	if !strings.HasPrefix(yamlOutput, "exceptions:\n") {
		t.Fatalf("exception output = %q, want exceptions YAML", yamlOutput)
	}

	var suggested struct {
		Exceptions []config.Exception `yaml:"exceptions"`
	}
	if err := yaml.Unmarshal([]byte(yamlOutput), &suggested); err != nil {
		t.Fatalf("unmarshal exception output: %v\n%s", err, yamlOutput)
	}
	want := []config.Exception{
		{Rule: rule.NoUnsafe, Package: "example.com/a", Reason: "TODO: explain why this exception is needed"},
		{Rule: rule.NoCgo, Package: "example.com/z", Reason: "TODO: explain why this exception is needed"},
		{Rule: rule.NoUnsafe, Package: "example.com/z", Reason: "TODO: explain why this exception is needed"},
	}
	if len(suggested.Exceptions) != len(want) {
		t.Fatalf("exceptions = %#v, want %#v", suggested.Exceptions, want)
	}
	for i := range want {
		if suggested.Exceptions[i] != want[i] {
			t.Errorf("exception[%d] = %#v, want %#v", i, suggested.Exceptions[i], want[i])
		}
	}
}

func TestPackagesWithoutExceptions(t *testing.T) {
	result := &lint.Result{Violations: []lint.Violation{
		{Rule: rule.NoUnsafe, Package: "example.com/m"},
	}}
	var out, diag bytes.Buffer
	if err := report.Packages(&out, &diag, result, false); err != nil {
		t.Fatal(err)
	}
	if got, want := out.String(), "example.com/m\n"; got != want {
		t.Errorf("output = %q, want %q", got, want)
	}
	if diag.Len() != 0 {
		t.Errorf("diagnostics = %q, want empty", diag.String())
	}
}
