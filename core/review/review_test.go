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

func TestNestedRoutesAndComments(t *testing.T) {
	dir := t.TempDir()
	for file, body := range map[string]string{
		"app/build/route.ts":           "/* NEXT_PUBLIC_SECRET */\n/*\nNEXT_PUBLIC_PASSWORD\n*/\nfs.writeFile(dest, bytes)",
		"app/out/route.ts":             "const key = process.env.NEXT_PUBLIC_PRIVATE_KEY",
		"app/early.test.ts":            "writeFile(dest, bytes)",
		"apps/worker/package.json":     "{}",
		"apps/worker/scripts/build.js": "writeFile(dest, bytes)",
		"build/index.js":               "process.env.DATABASE_URL",
	} {
		p := filepath.Join(dir, file)
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	r, err := Scan(dir)
	if err != nil || len(r.Findings) != 2 || r.Findings[0].Evidence != "app/build/route.ts:5" || r.Findings[1].Evidence != "app/out/route.ts:1" {
		t.Fatal(r, err)
	}
}

func TestUnreadableChild(t *testing.T) {
	dir := t.TempDir()
	locked := filepath.Join(dir, "locked")
	if err := os.Mkdir(locked, 0000); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(locked, 0700)
	if _, err := os.ReadDir(locked); err == nil {
		t.Skip("permissions not enforced")
	}
	if err := os.WriteFile(filepath.Join(dir, "z.js"), []byte("process.env.DATABASE_URL"), 0600); err != nil {
		t.Fatal(err)
	}
	r, err := Scan(dir)
	if err != nil || r.Skipped != 1 || len(r.Findings) != 1 {
		t.Fatal(r, err)
	}
}

func TestWellKnownRoute(t *testing.T) {
	dir := t.TempDir()
	route := filepath.Join(dir, "app", ".well-known", "x")
	if err := os.MkdirAll(route, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(route, "route.ts"), []byte("process.env.DATABASE_URL"), 0600); err != nil {
		t.Fatal(err)
	}
	r, err := Scan(dir)
	if err != nil || len(r.Findings) != 1 || r.Findings[0].Evidence != "app/.well-known/x/route.ts:1" || r.Skipped != 0 {
		t.Fatal(r, err)
	}
}

func TestSetupScriptsAndCustomAuth(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"lib/db/setup.ts": "fs.writeFile(config, data)\nawait checkAuth(request)",
		"package.json":    `{"scripts":{"db:setup":"npx tsx ./lib/db/setup.ts","start":"node server.js"}}`,
		"server.js":       "// await requireAuth(req)\nawait getSessionStats(id)",
	}
	for name, body := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	r, err := Scan(dir)
	if err != nil || len(r.Findings) != 1 || r.Findings[0].Check != "Account boundaries" || r.Findings[0].Evidence != "lib/db/setup.ts:2" {
		t.Fatal(r, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "server.js"), []byte("fs.writeFile(dest, data)"), 0600); err != nil {
		t.Fatal(err)
	}
	r, err = Scan(dir)
	if err != nil || len(r.Findings) != 2 || r.Findings[0].Evidence != "server.js:1" {
		t.Fatal(r, err)
	}
}

func TestSessionChecks(t *testing.T) {
	for line, want := range map[string]bool{
		"return await verifyToken(sessionCookie.value)": true,
		"await verifyToken(session)":                    true,
		"await requireUser()":                           true,
		"await verifyToken(webhook)":                    false,
		"await getSessionStats(id)":                     false,
		"await verifyToken(sessionStats)":               false,
	} {
		if sessionCheck.MatchString(line) != want {
			t.Errorf("unexpected session match for %q", line)
		}
	}
}
