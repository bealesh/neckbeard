// Package review maps repository signals to production checks without executing app code.
package review

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	pathpkg "path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

type Finding struct {
	Priority    int    `json:"priority"`
	Check       string `json:"check"`
	Evidence    string `json:"evidence"`
	Confidence  string `json:"confidence"`
	Consequence string `json:"consequence"`
	Action      string `json:"action"`
}
type Report struct {
	Schema    int       `json:"schema"`
	Scope     string    `json:"scope"`
	Stack     []string  `json:"stack"`
	Findings  []Finding `json:"findings"`
	Skipped   int       `json:"skipped"`
	Truncated bool      `json:"truncated"`
}

var consequences = map[string]string{
	"Database recovery":           "A failed restore can turn a bad migration into permanent data loss.",
	"Stored files":                "Private uploads could be exposed or lost when restoring records.",
	"Account boundaries":          "A signed-in user could access another account's records.",
	"Scheduled work":              "Missed or duplicate runs can leave inconsistent records.",
	"Release recovery":            "A previous release may be incompatible with a newer schema.",
	"Public credential candidate": "A privileged value bundled for browsers would be available to visitors.",
	"Local write candidate":       "Instance-local data may disappear on redeploy.",
	"Payment events":              "A retried event could fulfill an order twice.",
	"AI usage":                    "Repeated requests could consume the entire usage budget.",
	"Supabase access":             "Client access without matching database policies could expose private rows.",
}

var public = regexp.MustCompile(`\bNEXT_PUBLIC_[A-Z0-9_]*(SECRET|PRIVATE_KEY|PASSWORD|SERVICE_ROLE|DATABASE_URL|WRITE_TOKEN)[A-Z0-9_]*\b`)

const accountCheck = "Use two test accounts. Request the first account's record as the second through the server endpoint and confirm access is denied."

var sessionCheck = regexp.MustCompile(`\bawait\s+(?:(?:checkAuth|requireAuth|requireUser|verifySession|getServerSession)\s*\(|verifyToken\s*\(\s*session(?:Cookie)?\b)`)
var setupCommand = regexp.MustCompile(`^\s*(?:npx\s+)?(?:tsx|node|ts-node)\s+([a-zA-Z0-9_./-]+)\s*$`)
var writes = regexp.MustCompile(`\b(writeFileSync|writeFile|appendFileSync|appendFile|createWriteStream)\s*\(`)
var database = regexp.MustCompile(`\b(DATABASE_URL|POSTGRES_URL|POSTGRES_PRISMA_URL|SUPABASE_URL)\b`)

func Scan(dir string) (Report, error) {
	r := Report{Schema: 1, Scope: "Source signals only. Live settings and production readiness are unverified.", Stack: []string{}, Findings: []Finding{}}
	track := func(label string) {
		if !slices.Contains(r.Stack, label) {
			r.Stack = append(r.Stack, label)
		}
	}
	seen := map[string]bool{}
	add := func(priority int, check, where, action string) {
		if !seen[check] {
			confidence := "medium"
			if strings.HasSuffix(where, ")") || strings.HasSuffix(where, "vercel.json") {
				confidence = "high"
			}
			r.Findings = append(r.Findings, Finding{Priority: priority, Check: check, Evidence: where, Action: action, Confidence: confidence, Consequence: consequences[check]})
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
	// A package manifest can sort after the script it identifies.
	setupFiles := map[string]bool{}
	type writeSite struct {
		file, where string
		index       int
	}
	var candidates []writeSite
	packages := map[string]bool{".": true}
	skip := func(path string, err error) error {
		if path == "." {
			return err
		}
		r.Skipped++
		return nil
	}
	err = fs.WalkDir(tree, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return skip(path, err)
		}
		name := d.Name()
		if d.IsDir() {
			if path == "." {
				return nil
			}
			// Next.js can serve dot-prefixed routes such as app/.well-known.
			if strings.HasPrefix(name, ".") && name != ".well-known" {
				if strings.Contains("/"+path+"/", "/app/") || strings.Contains("/"+path+"/", "/pages/") {
					r.Skipped++
				}
				return fs.SkipDir
			}
			if name == "node_modules" || name == "__tests__" || name == "__mocks__" || (packages[pathpkg.Dir(path)] && slices.Contains([]string{"dist", "build", "coverage", "tests", "vendor", "out", "e2e", "cypress", "playwright"}, name)) {
				return fs.SkipDir
			}
			if fi, e := fs.Stat(tree, path+"/package.json"); e == nil && fi.Mode().IsRegular() {
				packages[path] = true
			}
			return nil
		}
		stem := strings.TrimSuffix(name, filepath.Ext(name))
		if strings.HasSuffix(stem, ".test") || strings.HasSuffix(stem, ".spec") {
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
			return skip(path, err)
		}
		if info.Size() > 1<<20 {
			r.Skipped++
			return nil
		}
		data, err := fs.ReadFile(tree, path)
		if err != nil {
			return skip(path, err)
		}
		if name == "package.json" || name == "vercel.json" {
			var m struct {
				Dependencies map[string]string
				Scripts      map[string]json.RawMessage
				Crons        []json.RawMessage
			}
			if json.Unmarshal(data, &m) != nil {
				r.Skipped++
				return nil
			}
			if name == "vercel.json" {
				track("Vercel config")
				if len(m.Crons) > 0 {
					add(2, "Scheduled work", path, "Verify request authorization. Replay the same job twice and simulate a missed run. Confirm one durable result and an alert.")
				}
				return nil
			}
			for key, raw := range m.Scripts {
				if key != "setup" && !strings.HasSuffix(key, ":setup") {
					continue
				}
				var command string
				if json.Unmarshal(raw, &command) != nil {
					continue
				}
				if match := setupCommand.FindStringSubmatch(command); match != nil && filepath.IsLocal(match[1]) {
					setupFiles[pathpkg.Join(pathpkg.Dir(path), match[1])] = true
				}
			}
			deps := make([]string, 0, len(m.Dependencies))
			for dep := range m.Dependencies {
				deps = append(deps, dep)
			}
			slices.Sort(deps)
			for _, dep := range deps {
				switch dep {
				case "next":
					track("Next.js")
				case "@vercel/blob", "@vercel/postgres", "@vercel/analytics", "@vercel/functions":
					track("Vercel SDK")
				case "@neondatabase/serverless":
					track("Neon")
				case "@supabase/supabase-js", "@supabase/ssr":
					track("Supabase")
					add(1, "Supabase access", path+" ("+dep+")", "Check row-level policies for each client-facing table. Verify two isolated test accounts can only read their own private rows.")
				case "stripe":
					track("Stripe")
					add(2, "Payment events", path+" (stripe)", "If webhooks change order state, replay a signed sandbox event twice. Verify one fulfillment and one recorded event ID.")
				case "ai", "openai", "@anthropic-ai/sdk", "@ai-sdk/openai":
					track("AI SDK")
					add(2, "AI usage", path+" ("+dep+")", "Confirm server-side per-account limits and a spend cap. Exercise the limit with a stubbed provider and verify excess requests stop before billing.")
				}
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
					add(2, "Account boundaries", path+" ("+dep+")", accountCheck)
				}
			}
			if _, ok := m.Dependencies["next"]; ok {
				add(3, "Release recovery", path+" (next)", "Test a preview with isolated credentials. Roll back the application against the updated schema and verify sign-in and a representative write.")
			}
			return nil
		}
		inComment := false
		parent := pathpkg.Dir(path)
		script := pathpkg.Base(parent) == "scripts" && packages[pathpkg.Dir(parent)]
		checkWrites := !script && !strings.HasPrefix(name, "build-")
		for i, line := range strings.Split(string(data), "\n") {
			line = strings.TrimSpace(line)
			for inComment || strings.HasPrefix(line, "/*") {
				_, rest, closed := strings.Cut(line, "*/")
				inComment = !closed
				line = strings.TrimSpace(rest)
				if inComment {
					break
				}
			}
			if strings.HasPrefix(line, "//") {
				continue
			}
			if line == "" {
				continue
			}
			where := fmt.Sprintf("%s:%d", path, i+1)
			if public.MatchString(line) {
				add(1, "Public credential candidate", where, "Check the browser bundle for privileged values. If exposed, rotate them and move privileged calls to server-only code.")
			}
			if sessionCheck.MatchString(line) {
				add(2, "Account boundaries", where, accountCheck)
			}
			if database.MatchString(line) {
				add(1, "Database recovery", where, restore)
			}
			if checkWrites && writes.MatchString(line) {
				candidates = append(candidates, writeSite{path, where, len(r.Findings)})
				checkWrites = false
			}
		}
		return nil
	})
	for _, site := range candidates {
		if !setupFiles[site.file] {
			add(1, "Local write candidate", site.where, "Trace the destination. For persistent data, verify a test record after replacing the instance with fresh scratch storage. A process restart alone can retain temporary files.")
			// Preserve discovery order among checks of equal priority.
			last := len(r.Findings) - 1
			finding := r.Findings[last]
			copy(r.Findings[site.index+1:], r.Findings[site.index:last])
			r.Findings[site.index] = finding
			break
		}
	}
	slices.Sort(r.Stack)
	slices.SortStableFunc(r.Findings, func(a, b Finding) int { return a.Priority - b.Priority })
	return r, err
}
