package validate

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The one permitted exclusion is surgical: the exact upstream-missing `queue`
// diagnostic, and only when the flagged line literally is `queue: max`. A real
// error on the same line number, a different queue value, or unparseable
// output must all stay failures.
func TestFilterActionlint(t *testing.T) {
	root := t.TempDir()
	wf := filepath.Join(".github", "workflows", "neckbeard-release.yml")
	if err := os.MkdirAll(filepath.Join(root, filepath.Dir(wf)), 0o755); err != nil {
		t.Fatal(err)
	}
	content := "jobs:\n  a:\n    concurrency:\n      queue: max\n      group: g\n"
	if err := os.WriteFile(filepath.Join(root, wf), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	queueDiag := `{"message":"unexpected key \"queue\" for \"concurrency\" section. expected one of \"cancel-in-progress\", \"group\"","filepath":".github/workflows/neckbeard-release.yml","line":4,"column":7,"kind":"syntax-check"}`
	realDiag := `{"message":"undefined variable \"oops\"","filepath":".github/workflows/neckbeard-release.yml","line":2,"column":3,"kind":"expression"}`

	kept, excluded, err := filterActionlint(root, []byte("["+queueDiag+"]"))
	if err != nil || len(kept) != 0 || excluded != 1 {
		t.Fatalf("queue-only diagnostics must be excluded: kept=%v excluded=%d err=%v", kept, excluded, err)
	}

	kept, excluded, err = filterActionlint(root, []byte("["+queueDiag+","+realDiag+"]"))
	if err != nil || len(kept) != 1 || excluded != 1 || !strings.Contains(kept[0].Message, "oops") {
		t.Fatalf("real diagnostics must survive filtering: kept=%v excluded=%d err=%v", kept, excluded, err)
	}

	// Same diagnostic shape, but the flagged line is not `queue: max`.
	wrongLine := strings.Replace(queueDiag, `"line":4`, `"line":5`, 1)
	kept, excluded, err = filterActionlint(root, []byte("["+wrongLine+"]"))
	if err != nil || len(kept) != 1 || excluded != 0 {
		t.Fatalf("a queue diagnostic on a non-queue-max line must be kept: kept=%v excluded=%d err=%v", kept, excluded, err)
	}

	if _, _, err = filterActionlint(root, []byte("not json")); err == nil {
		t.Fatal("unparseable output must be an error, never silently filtered")
	}
}

func TestPolicyChecksHiddenCatalog(t *testing.T) {
	if _, err := exec.LookPath("checkov"); err != nil {
		t.Skip("checkov unavailable")
	}
	root := t.TempDir()
	for path, content := range map[string]string{
		"infra/envs/dev/main.tf":             "module \"storage\" {\n  source = \"../../../.neckbeard/catalog/storage\"\n}\n",
		".neckbeard/catalog/storage/main.tf": "resource \"aws_ebs_volume\" \"example\" {\n  availability_zone = \"us-east-1a\"\n  encrypted = false\n}\n",
		".checkov.yaml":                      "check:\n  - CKV_AWS_3\nskip-download: true\n",
	} {
		name := filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(name), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	checks := policyChecks(root, []string{"dev"})
	if len(checks) != 1 || checks[0].Status != Failed || !strings.Contains(checks[0].Detail, "CKV_AWS_3") {
		t.Fatalf("expected unencrypted volume in child module, got %+v", checks)
	}
}

func TestPolicyChecksRunFromEachStack(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	for _, dir := range []string{"infra/envs/dev", "infra/bootstrap/dev"} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(".checkov.yaml", nil, 0644); err != nil {
		t.Fatal(err)
	}
	const script = `#!/bin/sh
case "$PWD" in */infra/envs/dev|*/infra/bootstrap/dev) ;; *) exit 1 ;; esac
[ "$1" = -d ] && [ "$2" = . ] || exit 2
while [ "$#" -gt 1 ]; do
  if [ "$1" = --config-file ]; then
    [ "$2" = "${PWD%/infra/*}/.checkov.yaml" ]
    exit $?
  fi
  shift
done
exit 3
`
	if err := os.WriteFile("checkov", []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", root)
	checks := policyChecks(".", []string{"dev"})
	if len(checks) != 2 || checks[0].Status != Passed || checks[1].Status != Passed {
		t.Fatalf("unexpected stack invocations: %+v", checks)
	}
}
