package main

import (
	"encoding/json"
	"github.com/bealesh/neckbeard/core/review"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestReviewCLI(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "neckbeard")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	app := t.TempDir()
	run := func(ok bool, args ...string) string {
		cmd := exec.Command(bin, append([]string{"review"}, args...)...)
		cmd.Dir = app
		out, err := cmd.CombinedOutput()
		if (err == nil) != ok {
			t.Fatal(err, string(out))
		}
		return string(out)
	}
	if !strings.Contains(run(true), "readiness is unknown") {
		t.Fatal("empty review")
	}
	run(false, "extra")
	run(false, "-format", "html")
	run(false, "-dir", "missing")
	for name, body := range map[string]string{"vercel.json": "{", "package.json": `{"dependencies":{"stripe":"1","@supabase/ssr":"1","@supabase/supabase-js":"1","openai":"1","@neondatabase/serverless":"1","next":"1"}}`} {
		if err := os.WriteFile(filepath.Join(app, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	md := run(true, "-format", "markdown")
	if !strings.Contains(md, "# Production review") || !strings.Contains(md, "Incomplete scan") || !strings.Contains(md, "Payment events") {
		t.Fatal(md)
	}
	raw := run(true, "-format", "json")
	var r review.Report
	if err := json.Unmarshal([]byte(raw), &r); err != nil || r.Schema != 1 || r.Skipped != 1 || len(r.Findings) != 6 || raw != run(true, "-format", "json") {
		t.Fatal(err, raw)
	}
	for _, f := range r.Findings {
		if f.Confidence == "" || f.Consequence == "" || f.Evidence == "" || f.Action == "" {
			t.Fatal(f)
		}
	}
	if entries, err := os.ReadDir(app); err != nil || len(entries) != 2 {
		t.Fatal(entries, err)
	}
}
