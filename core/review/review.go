// Package review maps repository signals to production checks without executing app code.
package review

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

type Finding struct {
	Priority                int
	Check, Evidence, Action string
}
type Report struct {
	Findings  []Finding
	Skipped   int
	Truncated bool
}

var public = regexp.MustCompile(`\bNEXT_PUBLIC_[A-Z0-9_]*(SECRET|PRIVATE_KEY|PASSWORD|SERVICE_ROLE|DATABASE_URL|WRITE_TOKEN)[A-Z0-9_]*\b`)
var writes = regexp.MustCompile(`\b(writeFileSync|writeFile|appendFileSync|appendFile|createWriteStream)\s*\(`)
var database = regexp.MustCompile(`\b(DATABASE_URL|POSTGRES_URL|POSTGRES_PRISMA_URL|SUPABASE_URL)\b`)

func Scan(dir string) (Report, error) {
	var r Report
	seen := map[string]bool{}
	add := func(priority int, check, where, action string) {
		if !seen[check] {
			r.Findings = append(r.Findings, Finding{priority, check, where, action})
			seen[check] = true
		}
	}
	const restore = "Restore a backup into an isolated database. Verify a known record, measure recovery time and confirm previews cannot write production data."
	root, err := os.OpenRoot(dir)
	if err != nil {
		return r, err
	}
	defer root.Close()
	tree := root.FS()
	count := 0
	err = fs.WalkDir(tree, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() {
			if path != "." && (strings.HasPrefix(name, ".") || slices.Contains([]string{"node_modules", "dist", "build", "coverage", "tests", "__tests__", "vendor", "out"}, name)) {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || strings.HasPrefix(name, ".") {
			return nil
		}
		if name != "package.json" && name != "vercel.json" && !slices.Contains([]string{".js", ".jsx", ".mjs", ".cjs", ".ts", ".tsx"}, filepath.Ext(name)) {
			return nil
		}
		count++
		if count > 5000 {
			r.Truncated = true
			return fs.SkipAll
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if info.Size() > 1<<20 {
			r.Skipped++
			return nil
		}
		data, err := fs.ReadFile(tree, path)
		if err != nil {
			return err
		}
		if name == "package.json" || name == "vercel.json" {
			var m struct {
				Dependencies map[string]string
				Crons        []json.RawMessage
			}
			if json.Unmarshal(data, &m) != nil {
				r.Skipped++
				return nil
			}
			if name == "vercel.json" {
				if len(m.Crons) > 0 {
					add(2, "Scheduled work", path, "Verify request authorization. Replay the same job twice and simulate a missed run. Confirm one durable result and an alert.")
				}
				return nil
			}
			for _, dep := range []string{"@neondatabase/serverless", "@vercel/postgres", "@supabase/supabase-js", "pg", "postgres", "@prisma/client", "@libsql/client", "better-sqlite3"} {
				if _, ok := m.Dependencies[dep]; ok {
					add(1, "Database recovery", path+" ("+dep+")", restore)
				}
			}
			for _, dep := range []string{"@vercel/blob", "@aws-sdk/client-s3", "@supabase/storage-js"} {
				if _, ok := m.Dependencies[dep]; ok {
					add(2, "Stored files", path+" ("+dep+")", "Upload a private test file. Verify another account cannot read it and recover a deleted copy alongside its database record.")
				}
			}
			for _, dep := range []string{"next-auth", "@clerk/nextjs", "@auth/core", "@supabase/ssr"} {
				if _, ok := m.Dependencies[dep]; ok {
					add(2, "Account boundaries", path+" ("+dep+")", "Use two test accounts. Request the first account's record as the second through the server endpoint and confirm access is denied.")
				}
			}
			if _, ok := m.Dependencies["next"]; ok {
				add(3, "Release recovery", path+" (next)", "Test a preview with isolated credentials. Roll back the application against the updated schema and verify sign-in and a representative write.")
			}
			return nil
		}
		for i, line := range strings.Split(string(data), "\n") {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, "//") || strings.HasPrefix(line, "*") {
				continue
			}
			where := fmt.Sprintf("%s:%d", path, i+1)
			if public.MatchString(line) {
				add(1, "Public credential candidate", where, "Check the browser bundle for privileged values. If exposed, rotate them and move privileged calls to server-only code.")
			}
			if database.MatchString(line) {
				add(1, "Database recovery", where, restore)
			}
			if !strings.HasPrefix(path, "scripts/") && !strings.HasPrefix(name, "build-") && writes.MatchString(line) {
				add(1, "Local write candidate", where, "Trace the destination. If user data must survive a restart, persist it in durable storage and verify retrieval after redeploy. Temporary files may be intentional.")
			}
		}
		return nil
	})
	slices.SortStableFunc(r.Findings, func(a, b Finding) int { return a.Priority - b.Priority })
	return r, err
}
