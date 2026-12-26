package review

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReview(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "scripts"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "scripts", "bump.js"), []byte("writeFile(x)"), 0600); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"package.json":  `{"dependencies":{"next":"15","next-auth":"5","@vercel/blob":"1","pg":"8"}}`,
		"vercel.json":   `{"crons":[{"path":"/jobs","schedule":"0 0 * * *"}]}`,
		"build-data.js": "writeFile('asset', data)",
		"route.ts":      "fs.writeFileSync(path, upload)\nconst a = process.env.NEXT_PUBLIC_SERVICE_ROLE_KEY || 'private-value'\nconst db = process.env.DATABASE_URL",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	r, err := Scan(dir)
	if err != nil || len(r.Findings) != 7 || r.Findings[0].Priority != 1 || r.Findings[6].Priority != 3 {
		t.Fatal(r, err)
	}
	got := fmt.Sprint(r)
	if strings.Contains(got, "private-value") || !strings.Contains(got, "route.ts:1") || !strings.Contains(got, "route.ts:2") {
		t.Fatal(got)
	}
}

func TestPartialReview(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{"package.json": "{", ".env.js": "writeFile(x)", "large.ts": strings.Repeat("x", 1<<20+1), "build-data.js": "writeFile(x)"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("build-data.js", filepath.Join(dir, "route.js")); err != nil {
		t.Fatal(err)
	}
	r, err := Scan(dir)
	if err != nil || r.Skipped != 2 || len(r.Findings) != 0 {
		t.Fatal(r, err)
	}
}
