// neckbeard core CLI. Deterministic by design: the agent plugin shells out to this
// binary; judgment lives in the agent, not here.
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/bealesh/neckbeard/core/analyze"
	"github.com/bealesh/neckbeard/core/blueprint"
	"github.com/bealesh/neckbeard/core/catalog"
	"github.com/bealesh/neckbeard/core/config"
	"github.com/bealesh/neckbeard/core/disco"
	"github.com/bealesh/neckbeard/core/estimate"
	"github.com/bealesh/neckbeard/core/ownership"
	"github.com/bealesh/neckbeard/core/planner"
	"github.com/bealesh/neckbeard/core/presets"
	"github.com/bealesh/neckbeard/core/profile"
	"github.com/bealesh/neckbeard/core/release"
	"github.com/bealesh/neckbeard/core/render"
	"github.com/bealesh/neckbeard/core/review"
	"github.com/bealesh/neckbeard/core/skillinstall"
	"github.com/bealesh/neckbeard/core/validate"
	"github.com/bealesh/neckbeard/core/version"
	"github.com/bealesh/neckbeard/schemas"
	"gopkg.in/yaml.v3"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "release":
		err = release.Main(os.Args[2:])
	case "version":
		fmt.Println("neckbeard " + version.String())
	case "doctor":
		err = runDoctor(os.Args[2:])
	case "schema":
		if len(os.Args) != 3 {
			err = fmt.Errorf("usage: neckbeard schema <neckbeard|app-profile|blueprint|environment-manifest>")
		} else {
			var data []byte
			data, err = schemas.Read(os.Args[2])
			if err == nil {
				fmt.Print(string(data))
			}
		}
	case "presets":
		fmt.Print(string(presets.YAML()))
	case "review":
		err = runReview(os.Args[2:])
	case "analyze":
		err = runAnalyze(os.Args[2:])
	case "plan":
		err = runPlan(os.Args[2:])
	case "scaffold":
		err = runScaffold(os.Args[2:])
	case "validate":
		err = runValidate(os.Args[2:])
	case "estimate":
		err = runEstimate(os.Args[2:])
	case "disco":
		err = runDisco(os.Args[2:])
	case "skill":
		err = runSkill(os.Args[2:])
	default:
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error: "+err.Error())
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, `usage: neckbeard <command>

commands:
  release   pin, deploy, promote, or roll back an immutable application image
  doctor    check local prerequisites (-for plan|estimate|validate|all); no cloud access
  schema    print an embedded JSON schema
  presets   print supported tiers, sizing, and usage assumptions
  review    read-only production checks for Next.js and Vercel apps
  analyze   deterministic repo detection → draft app-profile.yaml + open questions
  plan      resolve app profile + config against the catalog into blueprint.yaml
  estimate  cost report from the blueprint (rendered to scratch; no cloud creds)
  scaffold  render the blueprint into the repo under the ownership contract
  validate  V0 static checks over the rendered env roots (fmt, init, validate)
  disco     render app-profile.yaml for Disco (disco.json + docs/disco.md); prototype, issue #33
  skill     install the neckbeard agent skill (Codex CLI, Cursor, any SKILL.md tool)
  version   print version`)
}

func runDisco(args []string) error {
	fs := flag.NewFlagSet("disco", flag.ExitOnError)
	prof := fs.String("profile", "app-profile.yaml", "reviewed app profile")
	project := fs.String("project", "", "Disco project name (required)")
	out := fs.String("out", "disco.json", "disco.json output path")
	runbookOut := fs.String("runbook", "docs/disco.md", "runbook output path")
	force := fs.Bool("force", false, "overwrite existing outputs")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *project == "" {
		return fmt.Errorf("usage: neckbeard disco -project <name> [-profile app-profile.yaml] [-out disco.json] [-runbook docs/disco.md]")
	}
	p, _, err := profile.Load(*prof)
	if err != nil {
		return err
	}
	res, err := disco.Render(p, *project)
	if err != nil {
		return err
	}
	outputs := []struct {
		path string
		data []byte
	}{{*out, res.DiscoJSON}, {*runbookOut, res.Runbook}}
	for i := range outputs {
		outputs[i].path, err = filepath.Abs(outputs[i].path)
		if err != nil {
			return err
		}
		parent, err := discoOutputDirectory(filepath.Dir(outputs[i].path))
		if err != nil {
			return err
		}
		outputs[i].path = filepath.Join(parent, filepath.Base(outputs[i].path))
	}
	if outputs[0].path == outputs[1].path {
		return fmt.Errorf("-out and -runbook are both %s; they must be different files", *out)
	}
	if strings.HasPrefix(outputs[0].path, outputs[1].path+string(filepath.Separator)) || strings.HasPrefix(outputs[1].path, outputs[0].path+string(filepath.Separator)) {
		return fmt.Errorf("-out and -runbook cannot contain one another")
	}
	// check everything before writing anything, so a refusal leaves no partial output
	for _, o := range outputs {
		info, err := os.Lstat(o.path)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if err == nil {
			if !info.Mode().IsRegular() {
				return fmt.Errorf("%s is not a regular file; refusing to overwrite", o.path)
			}
			if !*force {
				return fmt.Errorf("%s already exists; pass -force to overwrite", o.path)
			}
		}
	}
	for _, o := range outputs {
		if err := writeAtomic(o.path, o.data); err != nil {
			return err
		}
		fmt.Println("wrote", o.path)
	}
	return nil
}

// Resolve existing parent symlinks even when output directories do not exist yet.
func discoOutputDirectory(dir string) (string, error) {
	resolved, err := filepath.EvalSymlinks(dir)
	if os.IsNotExist(err) {
		if _, statErr := os.Lstat(dir); !os.IsNotExist(statErr) {
			return "", err // an existing dangling symlink is not a missing directory
		}
		parent, err := discoOutputDirectory(filepath.Dir(dir))
		if err != nil {
			return "", err
		}
		return filepath.Join(parent, filepath.Base(dir)), nil
	}
	if err != nil {
		return "", err
	}
	info, err := os.Stat(resolved)
	if err == nil && !info.IsDir() {
		return "", fmt.Errorf("%s is not a directory", dir)
	}
	return resolved, err
}

// writeAtomic writes through a temp file in the same directory and renames it into place.
func writeAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".disco-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Chmod(0o644); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func runAnalyze(args []string) error {
	fs := flag.NewFlagSet("analyze", flag.ExitOnError)
	preview := fs.Bool("preview", false, "show detected workload and questions without writing a profile")
	dir := fs.String("dir", ".", "repository directory to analyze")
	out := fs.String("out", "app-profile.yaml", "draft profile output path")
	force := fs.Bool("force", false, "overwrite an existing profile (it is a reviewed input — prefer refining it)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *preview && (*force || *out != "app-profile.yaml") {
		return fmt.Errorf("-preview cannot be combined with -force or a custom -out")
	}
	if _, err := os.Stat(*out); !*preview && err == nil && !*force {
		return fmt.Errorf("%s already exists — it is a reviewed input (agent-written, user-corrected); refine it in place or pass -force to start over", *out)
	}

	res, err := analyze.Dir(*dir)
	if err != nil {
		return err
	}
	if *preview {
		fmt.Println("Source preview only. No profile written or reviewed.")
		evidence := func(refs []profile.Evidence) string {
			if len(refs) == 0 {
				return ""
			}
			if refs[0].Line == 0 {
				return " — " + refs[0].File
			}
			return fmt.Sprintf(" — %s:%d", refs[0].File, refs[0].Line)
		}
		for _, svc := range res.Profile.Services {
			fmt.Printf("Service: %s (%s) — %s\n", svc.Name, svc.Kind, svc.Dockerfile)
		}
		for _, need := range res.Profile.Needs {
			fmt.Printf("Possible need: %s%s\n", need.Capability, evidence(need.Evidence))
		}
		for _, u := range res.Profile.Unsupported {
			fmt.Printf("Outside catalog: %s%s\n", u.Capability, evidence(u.Evidence))
		}
	} else {
		data, err := yaml.Marshal(res.Profile)
		if err != nil {
			return err
		}
		header := "# DRAFT app profile — deterministic detection only (facts carry evidence;\n# assumptions are loud). Refine with judgment, answer the open questions into\n# `confirmed:`, then run `neckbeard plan`.\n"
		if err := os.WriteFile(*out, append([]byte(header), data...), 0o644); err != nil {
			return err
		}

		fmt.Printf("draft written: %s (%d services, %d needs, %d secrets, %d facts, %d assumptions, %d unsupported)\n\n",
			*out, len(res.Profile.Services), len(res.Profile.Needs), len(res.Profile.Secrets), len(res.Profile.Facts), len(res.Profile.Assumptions), len(res.Profile.Unsupported))
	}
	if res.Truncated {
		// Printed before the workload gate: "no containerized service found"
		// may only mean the Dockerfile was past the limit.
		fmt.Print("warning: the repository scan stopped at its file limit; any Dockerfiles, environment reads, or health paths it did not reach are missing from this draft (assumption scan-limit)\n\n")
	}
	if err := profile.WorkloadError(&res.Profile); err != nil {
		if *preview {
			return err
		}
		return fmt.Errorf("draft saved, but workload needs attention before cloud configuration: %w", err)
	}
	if *preview {
		fmt.Println("Questions to resolve before planning")
	} else {
		fmt.Println("OPEN QUESTIONS — record answers under confirmed using the matching assumption id, and correct the profile fields:")
	}
	for i, q := range res.Questions {
		fmt.Printf("  %d. %s\n", i+1, q)
	}
	return nil
}

func runPlan(args []string) error {
	fs := flag.NewFlagSet("plan", flag.ExitOnError)
	configPath := fs.String("config", "neckbeard.yaml", "path to neckbeard.yaml")
	profilePath := fs.String("profile", "app-profile.yaml", "path to app-profile.yaml")
	catalogPath := fs.String("catalog", "", "external catalog index (default: bundled with this binary)")
	outPath := fs.String("out", "blueprint.yaml", "output blueprint path")
	if err := fs.Parse(args); err != nil {
		return err
	}

	cfg, cfgDigest, err := config.Load(*configPath)
	if err != nil {
		return fmt.Errorf("loading %s: %w", *configPath, err)
	}
	prof, profDigest, err := profile.Load(*profilePath)
	if err != nil {
		return fmt.Errorf("loading %s: %w", *profilePath, err)
	}
	if err := profile.Ready(prof); err != nil {
		return err
	}
	cat, err := catalog.Load(*catalogPath)
	if err != nil {
		return fmt.Errorf("loading %s: %w", *catalogPath, err)
	}
	pre, err := presets.Load()
	if err != nil {
		return err
	}

	bp, err := planner.Plan(planner.Inputs{
		Config:         cfg,
		ConfigDigest:   cfgDigest,
		Profile:        prof,
		ProfileDigest:  profDigest,
		Catalog:        cat,
		Presets:        pre,
		PlannerVersion: version.String(),
	})
	if err != nil {
		return err
	}
	out, err := bp.Finalize()
	if err != nil {
		return err
	}
	// Self-check: the planner's own output must satisfy the published contract.
	if err := schemas.ValidateYAML("blueprint", out); err != nil {
		return fmt.Errorf("internal error: generated blueprint violates its schema: %w", err)
	}
	if err := os.WriteFile(*outPath, out, 0o644); err != nil {
		return err
	}

	printSummary(bp, *outPath)
	return nil
}

func runScaffold(args []string) error {
	fs := flag.NewFlagSet("scaffold", flag.ExitOnError)
	blueprintPath := fs.String("blueprint", "blueprint.yaml", "path to blueprint.yaml")
	root := fs.String("root", ".", "repository root to scaffold into")
	catalogSource := fs.String("catalog-source", render.DefaultCatalogSource, "bundled (default), or an explicit git/local catalog source")
	configPath := fs.String("config", "", "path to neckbeard.yaml (default: <root>/neckbeard.yaml when present); needed to enforce finops.monthly_ceiling")
	if err := fs.Parse(args); err != nil {
		return err
	}

	bp, err := blueprint.Load(*blueprintPath)
	if err != nil {
		return err
	}
	if err := enforceCeiling(*root, *configPath, bp); err != nil {
		return err
	}
	ws, err := render.WriteSet(bp, render.Options{CatalogSource: *catalogSource})
	if err != nil {
		return err
	}
	res, err := ownership.Apply(*root, bp.Hash, ws)
	if err != nil {
		return err
	}

	report := func(label string, paths []string) {
		for _, p := range paths {
			fmt.Printf("%-10s %s\n", label, p)
		}
	}
	report("created", res.Created)
	report("updated", res.Updated)
	report("unchanged", res.Unchanged)
	report("adopted", res.Adopted)
	report("yours", res.SkippedUser)
	report("removed", res.RemovedStale)
	report("kept", res.KeptStale)

	if res.HasConflicts() {
		fmt.Println()
		for _, c := range res.Conflicts {
			fmt.Printf("conflict   %s — %s; fresh render written to %s\n", c.Path, c.Reason, c.NewPath)
		}
		return fmt.Errorf("%d conflict(s): neckbeard never overwrites files it did not just generate — review each <file>%s diff, then either keep your edit (move it to an override or a custom.tf extension point) or replace the file with the %s version and re-run scaffold", len(res.Conflicts), ownership.NewSuffix, ownership.NewSuffix)
	}
	fmt.Printf("\nscaffold complete (blueprint %s)\n", bp.Hash)
	return nil
}

func runEstimate(args []string) error {
	fs := flag.NewFlagSet("estimate", flag.ExitOnError)
	configPath := fs.String("config", "neckbeard.yaml", "path to neckbeard.yaml")
	blueprintPath := fs.String("blueprint", "blueprint.yaml", "path to blueprint.yaml")
	catalogSource := fs.String("catalog-source", render.DefaultCatalogSource, "bundled (default), or an explicit git/local catalog source")
	infracostBin := fs.String("infracost-bin", "", "infracost 0.10.x binary (default: infracost-0.10, then infracost, from PATH)")
	root := fs.String("root", ".", "application root containing user-owned Terraform extensions")
	planPath := fs.String("plan", "", "optional authenticated Terraform/OpenTofu plan JSON (requires -env)")
	environment := fs.String("env", "", "estimate only this environment")
	outPath := fs.String("out", "costs/estimate.md", "report output path")
	if err := fs.Parse(args); err != nil {
		return err
	}

	cfg, cfgDigest, err := config.Load(*configPath)
	if err != nil {
		return fmt.Errorf("loading %s: %w", *configPath, err)
	}
	bp, err := blueprint.Load(*blueprintPath)
	if err != nil {
		return err
	}

	res, err := estimate.Run(estimate.Options{
		Config: cfg, ConfigDigest: cfgDigest, Blueprint: bp, Root: *root, PlanPath: *planPath, Environment: *environment,
		CatalogSource: *catalogSource, InfracostBin: *infracostBin,
	})
	if err != nil {
		return err
	}
	report := estimate.Report(res, cfg, bp, time.Now())
	if err := os.MkdirAll(filepath.Dir(*outPath), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(*outPath, report, 0o644); err != nil {
		return err
	}

	for _, e := range res.Envs {
		fmt.Printf("env %-4s baseline %8.2f   expected %8.2f   range %.2f–%.2f %s/mo\n",
			e.Env+":", e.Costs["baseline"], e.Costs["expected"], e.Costs["low"], e.Costs["high"], res.Currency)
	}
	var total float64
	for _, e := range res.Envs {
		total += e.Costs["expected"]
	}
	label := "expected modeled total"
	if !res.Complete() {
		label = "PARTIAL subtotal (missing billable components)"
	}
	fmt.Printf("\n%s: %.2f %s/mo (%.2f/yr) — full report: %s\n", label, total, res.Currency, total*12, *outPath)
	fmt.Println("estimates ride on section 2's usage assumptions; budget alerts notify, they don't cap")

	// The sidecar is what scaffold checks a ceiling against: same blueprint, or
	// no deal. Written even without a ceiling so adding one later just works.
	summaryPath := estimate.SummaryPath(*outPath)
	if err := estimate.WriteSummary(summaryPath, estimate.Summarize(res, bp.Hash, time.Now())); err != nil {
		return err
	}
	if cfg.FinOps.MonthlyCeiling > 0 {
		if err := estimate.CheckCeiling(summaryPath, bp.Hash, cfg.FinOps.MonthlyCeiling, *root); err != nil {
			return err
		}
		fmt.Printf("ceiling: %.2f %s/mo — expected total is under it\n", cfg.FinOps.MonthlyCeiling, res.Currency)
	}
	return nil
}

func runSkill(args []string) error {
	if len(args) < 1 || args[0] != "install" {
		return fmt.Errorf("usage: neckbeard skill install [-target agents|codex|cursor] [-scope project|user]")
	}
	fs := flag.NewFlagSet("skill install", flag.ExitOnError)
	target := fs.String("target", "agents", "agents (open standard: Codex, Cursor, and others read it) | codex | cursor")
	scope := fs.String("scope", "project", "project (this repo) | user (your home directory)")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	root := "."
	if *scope == "user" {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		root = home
	} else if *scope != "project" {
		return fmt.Errorf("scope must be project or user")
	}

	written, err := skillinstall.Install(root, skillinstall.Target(*target))
	if err != nil {
		return err
	}
	for _, p := range written {
		fmt.Printf("installed  %s\n", filepath.Join(root, p))
	}
	fmt.Println("\nInvoke it from your agent (Codex: /skills or $neckbeard; Cursor: the skill loads on demand, /neckbeard-analyze for the command).")
	fmt.Println("Claude Code users: /plugin marketplace add bealesh/neckbeard && /plugin install neckbeard@neckbeard")
	return nil
}

func runValidate(args []string) error {
	fs := flag.NewFlagSet("validate", flag.ExitOnError)
	blueprintPath := fs.String("blueprint", "blueprint.yaml", "path to blueprint.yaml")
	root := fs.String("root", ".", "repository root containing infra/envs/")
	if err := fs.Parse(args); err != nil {
		return err
	}

	bp, err := blueprint.Load(*blueprintPath)
	if err != nil {
		return err
	}
	envs := make([]string, 0, len(bp.Environments))
	for _, e := range bp.Environments {
		envs = append(envs, e.Name)
	}

	checks, err := validate.StaticV0(*root, envs)
	if err != nil {
		return err
	}
	fmt.Printf("%-3s  %-13s  %-32s  %s\n", "LVL", "STATUS", "CHECK", "DETAIL")
	for _, c := range checks {
		name := c.Name
		if c.Env != "" {
			name = c.Name + " [" + c.Env + "]"
		}
		fmt.Printf("%-3s  %-13s  %-32s  %s\n", c.Level, c.Status, name, c.Detail)
	}
	if validate.AnyFailed(checks) {
		return fmt.Errorf("V0 static validation failed")
	}
	fmt.Println("\nV0 static checks passed. Passing V0 proves syntax, schema, and policy conformance only — not deployability or runtime behavior (V1/V2 not exercised).")
	return nil
}

// printSummary shows topology consequences before anything is generated (DESIGN §4.2).
func printSummary(bp *blueprint.Blueprint, outPath string) {
	fmt.Printf("app:   %s (org %s)\n", bp.App, bp.Org)
	fmt.Printf("lane:  %s / %s / %s / tier %s / region %s\n", bp.Cloud, bp.VCS, bp.Runtime, bp.Tier, bp.Region)
	fmt.Printf("pins:  catalog %s, opentofu %s, planner %s\n\n", bp.Pins.Catalog, bp.Pins.OpenTofu, bp.Pins.Planner)
	for _, env := range bp.Environments {
		names := make([]string, 0, len(env.Modules))
		for _, m := range env.Modules {
			names = append(names, m.Name)
		}
		fmt.Printf("env %-4s %d modules: %s\n", env.Name+":", len(env.Modules), strings.Join(names, ", "))
	}
	if len(bp.References) > 0 {
		fmt.Println()
		for _, r := range bp.References {
			fmt.Printf("reference: %s via secret %q (existing service; not provisioned)\n", r.Capability, r.SecretName)
		}
	}
	if len(bp.Decisions) > 0 {
		fmt.Println()
		for _, d := range bp.Decisions {
			fmt.Println("decision: " + d)
		}
	}
	if len(bp.Warnings) > 0 {
		fmt.Println()
		for _, w := range bp.Warnings {
			fmt.Println("warning: " + w)
		}
	}
	fmt.Printf("\nblueprint: %s (%s)\n", outPath, bp.Hash)
	fmt.Println("next: `neckbeard estimate` to see cost consequences before scaffolding")
}

// enforceCeiling is scaffold's half of finops.monthly_ceiling: the only point
// where a spending limit can actually be enforced is before the resources
// exist. The config must be the one the blueprint was planned from, and the
// estimate sidecar must be for this exact blueprint; otherwise refuse.
func enforceCeiling(root, configPath string, bp *blueprint.Blueprint) error {
	if configPath == "" {
		configPath = filepath.Join(root, "neckbeard.yaml")
		if _, err := os.Stat(configPath); err != nil {
			return nil // no config alongside the blueprint: nothing to enforce (plan already read it)
		}
	}
	cfg, digest, err := config.Load(configPath)
	if err != nil {
		return fmt.Errorf("loading %s: %w", configPath, err)
	}
	if digest != bp.GeneratedFrom.NeckbeardYAML {
		return fmt.Errorf("blueprint was planned from a different neckbeard.yaml (recorded %s, %s is %s): re-run `neckbeard plan`", bp.GeneratedFrom.NeckbeardYAML, configPath, digest)
	}
	return estimate.CheckCeiling(filepath.Join(root, "costs", "estimate.json"), bp.Hash, cfg.FinOps.MonthlyCeiling, root)
}

func runReview(args []string) error {
	flags := flag.NewFlagSet("review", flag.ContinueOnError)
	dir := flags.String("dir", ".", "application directory")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("usage: neckbeard review [-dir path]")
	}
	report, err := review.Scan(*dir)
	if err != nil {
		return err
	}
	fmt.Println("Production review • source signals only • live settings unverified")
	if report.Truncated || report.Skipped > 0 {
		fmt.Printf("Incomplete scan: file limit reached=%t, oversized or invalid files skipped=%d\n", report.Truncated, report.Skipped)
	}
	if len(report.Findings) == 0 {
		fmt.Println("No matching signals. Production readiness is unknown.")
	}
	for i, f := range report.Findings {
		fmt.Printf("\n%d. %s — %s\n   %s\n", i+1, f.Check, f.Evidence, f.Action)
	}
	return nil
}
