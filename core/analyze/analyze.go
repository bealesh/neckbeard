// Package analyze is the deterministic detection layer under the analyzer
// (DESIGN §7, §8): it walks a repository and reports what is mechanically
// observable — Dockerfiles, exposed ports, environment-variable reads, language
// markers — as FACTS with file:line evidence, plus the inferences and assumptions
// those facts support. The agent (plugin skill) refines the draft with judgment
// and turns open questions into confirmed answers; this package never guesses
// silently and never reads secret VALUES.
package analyze

import (
	"bufio"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/bealesh/neckbeard/core/profile"
)

// Result is a draft app profile plus the questions inspection cannot settle.
type Result struct {
	Profile   profile.AppProfile
	Questions []string
	// Truncated reports that the walk stopped at its file limit, so the draft
	// covers only part of the repository (assumption scan-limit).
	Truncated bool
}

var skipDirs = map[string]bool{
	".neckbeard": true, ".agents": true, ".codex": true, ".cursor": true, ".claude": true,
	".git": true, "node_modules": true, "vendor": true, ".terraform": true,
	"dist": true, "build": true, "_build": true, "deps": true, ".next": true,
	"target": true, ".venv": true, "__pycache__": true,
}

const (
	maxFiles    = 5000
	maxFileSize = 1 << 20 // env-scan cap per file
)

// envAccessors match environment reads across the launch languages. The captured
// group is the variable name.
var envAccessors = []*regexp.Regexp{
	regexp.MustCompile(`os\.Getenv\(\s*"([A-Z][A-Z0-9_]+)"\s*\)`),        // Go
	regexp.MustCompile(`os\.LookupEnv\(\s*"([A-Z][A-Z0-9_]+)"\s*\)`),     // Go
	regexp.MustCompile(`process\.env\.([A-Z][A-Z0-9_]+)`),                // Node
	regexp.MustCompile(`process\.env\[["']([A-Z][A-Z0-9_]+)["']\]`),      // Node
	regexp.MustCompile(`(?:^|[^.\w])env\.([A-Z][A-Z0-9_]+)\b`),           // typed env wrappers (outline-style `env.REDIS_URL`)
	regexp.MustCompile(`System\.get_env\(\s*"([A-Z][A-Z0-9_]+)"`),        // Elixir
	regexp.MustCompile(`System\.fetch_env!?\(\s*"([A-Z][A-Z0-9_]+)"`),    // Elixir
	regexp.MustCompile(`ENV\[["']([A-Z][A-Z0-9_]+)["']\]`),               // Ruby
	regexp.MustCompile(`ENV\.fetch[(\s]\s*["']([A-Z][A-Z0-9_]+)["']`),    // Ruby
	regexp.MustCompile(`os\.environ(?:\.get\(|\[)["']([A-Z][A-Z0-9_]+)`), // Python
	regexp.MustCompile(`os\.getenv\(\s*["']([A-Z][A-Z0-9_]+)["']`),       // Python
	regexp.MustCompile(`env::var\(\s*"([A-Z][A-Z0-9_]+)"`),               // Rust
	regexp.MustCompile(`System\.getenv\(\s*"([A-Z][A-Z0-9_]+)"`),         // JVM
	regexp.MustCompile(`\$\{?([A-Z][A-Z0-9_]+)\}?`),                      // shell-ish (weak; only counted in .sh/.env.example)
}

var languageMarkers = map[string]string{
	"go.mod":           "Go",
	"package.json":     "Node.js",
	"mix.exs":          "Elixir",
	"pyproject.toml":   "Python",
	"requirements.txt": "Python",
	"Gemfile":          "Ruby",
	"Cargo.toml":       "Rust",
	"pom.xml":          "JVM (Maven)",
	"build.gradle":     "JVM (Gradle)",
}

// envClass buckets a variable name into workload-contract terms.
type envClass int

const (
	classIgnore envClass = iota
	classPostgres
	classRedis
	classObjectStorage
	classStorageSecret
	classSecret
	classUnsupported
	classPort
)

type unsupportedHit struct{ capability, hint string }

var ignoreEnv = map[string]bool{
	"PORT": true, "HOME": true, "PATH": true, "HOSTNAME": true, "TERM": true,
	"APP_ENV": true, "ENV": true, "NODE_ENV": true, "MIX_ENV": true,
	"RACK_ENV": true, "GO_ENV": true, "ENVIRONMENT": true, "LOG_LEVEL": true,
	"TZ": true, "LANG": true, "USER": true, "PWD": true, "DEBUG": true,
}

func classifyEnv(name string) (envClass, unsupportedHit) {
	n := strings.ToUpper(name)
	switch {
	case n == "PORT":
		return classPort, unsupportedHit{}
	case ignoreEnv[n]:
		return classIgnore, unsupportedHit{}
	case n == "DATABASE_URL" || strings.HasPrefix(n, "POSTGRES") || strings.HasPrefix(n, "PG") && strings.Contains(n, "HOST"):
		return classPostgres, unsupportedHit{}
	case strings.Contains(n, "REDIS"):
		return classRedis, unsupportedHit{}
	case strings.Contains(n, "MEMCACHE"):
		return classUnsupported, unsupportedHit{"memcached", name}
	case strings.Contains(n, "KAFKA") || strings.Contains(n, "AMQP") || strings.Contains(n, "RABBIT") || strings.Contains(n, "SQS_") || strings.Contains(n, "NATS"):
		return classUnsupported, unsupportedHit{"queues", name}
	case strings.Contains(n, "ELASTIC") || strings.HasPrefix(n, "ES_") || strings.Contains(n, "OPENSEARCH"):
		return classUnsupported, unsupportedHit{"elasticsearch", name}
	case strings.Contains(n, "MONGO") || strings.Contains(n, "MYSQL") || strings.Contains(n, "MARIADB") || strings.Contains(n, "CLICKHOUSE"):
		return classUnsupported, unsupportedHit{"non-postgres-database", name}
	case strings.Contains(n, "BUCKET") || strings.HasPrefix(n, "S3_") || strings.HasPrefix(n, "GCS_") || strings.Contains(n, "BLOB_"):
		// A storage prefix says where the value is used, not that it is public.
		// Credential-bearing names (S3_SECRET_ACCESS_KEY, GCS_SERVICE_ACCOUNT_KEY,
		// BLOB_READ_WRITE_TOKEN, ...) carry a secret the operator must supply;
		// only a bare bucket name is a non-secret object-storage need.
		if isCredentialName(n) {
			return classStorageSecret, unsupportedHit{}
		}
		return classObjectStorage, unsupportedHit{}
	case isCredentialName(n):
		return classSecret, unsupportedHit{}
	default:
		return classIgnore, unsupportedHit{}
	}
}

// isCredentialName reports whether a variable name carries credential semantics.
// Prefixes (S3_, GCS_, STRIPE_) say where a value is used; these markers say the
// value itself is a secret the operator must fill. _URL is included last:
// service URLs are usually credentials-bearing, and only the NAME is ever
// surfaced to the operator — values never touch neckbeard.
func isCredentialName(n string) bool {
	return strings.Contains(n, "SECRET") || strings.Contains(n, "TOKEN") ||
		strings.Contains(n, "PASSWORD") || strings.Contains(n, "API_KEY") ||
		strings.HasSuffix(n, "_KEY") || strings.HasSuffix(n, "_DSN") ||
		strings.HasSuffix(n, "_URL")
}

var (
	exposeRe = regexp.MustCompile(`(?i)^\s*EXPOSE\s+(\d+)`)
	// Any string-literal quote: JavaScript, Python and Ruby routes are as often
	// single-quoted (or template literals) as double-quoted.
	healthRe = regexp.MustCompile("[\"'`](/(?:_?healthz?|readyz|livez))[\"'`]")
	dbURLRe  = regexp.MustCompile(`["']DATABASE_URL["']`)
	// Template names only — a real .env may hold values and is never scanned.
	envTemplateRe = regexp.MustCompile(`^\.?env\.(example|sample|template|dist)$`)
	envAssignRe   = regexp.MustCompile(`^([A-Z][A-Z0-9_]+)=`)
)

type envHit struct {
	name string
	ev   profile.Evidence
}

// Dir analyzes a repository directory into a draft profile + open questions.
func Dir(root string) (*Result, error) {
	info, err := os.Stat(root)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%s is not a repository directory", root)
	}
	var (
		dockerfiles   []string           // rel paths
		exposePorts   = map[string]int{} // dockerfile rel path → first EXPOSE
		langs         []profile.Fact
		envHits       = map[string][]profile.Evidence{}
		healthPaths   = map[string]profile.Evidence{}
		dbURLLiterals []profile.Evidence
		fileCount     int
		truncated     bool
	)

	manifestPostgres := readManifestPostgresEvidence(root)
	manifestPgDriver := readManifestPostgresDriverEvidence(root)
	manifestORM := readManifestORMEvidence(root)

	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // unreadable entries are skipped, not fatal
		}
		if d.IsDir() {
			// Dot-directories are tooling by convention (.devcontainer, .github,
			// .circleci …), never deployed application code; a devcontainer
			// Dockerfile must not become a draft service.
			if path != root && (skipDirs[d.Name()] || strings.HasPrefix(d.Name(), ".")) {
				return fs.SkipDir
			}
			return nil
		}
		fileCount++
		if fileCount > maxFiles {
			truncated = true
			return fs.SkipAll
		}
		rel, _ := filepath.Rel(root, path)
		base := d.Name()

		if lang, ok := languageMarkers[base]; ok && filepath.Dir(rel) == "." {
			langs = append(langs, profile.Fact{
				ID:        "lang-" + strings.ToLower(strings.ReplaceAll(lang, " ", "-")),
				Statement: lang + " project (" + base + ")",
				Evidence:  []profile.Evidence{{File: rel}},
			})
		}

		// Dockerfile.dockerignore is BuildKit's per-Dockerfile ignore file, not a
		// container build.
		if strings.HasPrefix(base, "Dockerfile") && !strings.HasSuffix(base, ".dockerignore") {
			dockerfiles = append(dockerfiles, rel)
			scanLines(path, func(line string, n int) {
				if m := exposeRe.FindStringSubmatch(line); m != nil {
					if _, seen := exposePorts[rel]; !seen {
						var p int
						fmt.Sscanf(m[1], "%d", &p)
						exposePorts[rel] = p
					}
				}
			})
			return nil
		}

		// Env-template files (.env.example/.env.sample/.env.template/.env.dist)
		// declare the app's environment surface by convention — names only; real
		// .env files are never read.
		if envTemplateRe.MatchString(base) {
			scanLines(path, func(line string, n int) {
				if m := envAssignRe.FindStringSubmatch(line); m != nil && len(envHits[m[1]]) < 5 {
					envHits[m[1]] = append(envHits[m[1]], profile.Evidence{File: rel, Line: n})
				}
			})
			return nil
		}

		if !isSourceFile(base) {
			return nil
		}
		if info, err := d.Info(); err != nil || info.Size() > maxFileSize {
			return nil
		}
		weakOK := strings.HasSuffix(base, ".sh") || strings.HasSuffix(base, ".env.example")
		scanLines(path, func(line string, n int) {
			for i, re := range envAccessors {
				if i == len(envAccessors)-1 && !weakOK {
					continue // the shell pattern only counts in shell-ish files
				}
				for _, m := range re.FindAllStringSubmatch(line, -1) {
					name := m[1]
					if len(envHits[name]) < 5 {
						envHits[name] = append(envHits[name], profile.Evidence{File: rel, Line: n})
					}
				}
			}
			if m := healthRe.FindStringSubmatch(line); m != nil {
				if _, seen := healthPaths[m[1]]; !seen {
					healthPaths[m[1]] = profile.Evidence{File: rel, Line: n}
				}
			}
			if dbURLRe.MatchString(line) && len(dbURLLiterals) < 5 {
				dbURLLiterals = append(dbURLLiterals, profile.Evidence{File: rel, Line: n})
			}
		})
		return nil
	})
	if err != nil {
		return nil, err
	}

	return synthesize(detection{
		root:             root,
		dockerfiles:      dockerfiles,
		exposePorts:      exposePorts,
		langs:            langs,
		envHits:          envHits,
		healthPaths:      healthPaths,
		dbURLLiterals:    dbURLLiterals,
		composeHits:      readComposeCapabilities(root),
		manifestPostgres: manifestPostgres,
		manifestPgDriver: manifestPgDriver,
		manifestORM:      manifestORM,
		truncated:        truncated,
	})
}

// detection is everything the repository walk observed. Each field is raw
// mechanical evidence; synthesize turns it into facts, inferences, needs, and
// questions. Adding a detection source means adding a field here, not a
// positional parameter that a caller can silently transpose (#20).
type detection struct {
	root             string
	dockerfiles      []string
	exposePorts      map[string]int
	langs            []profile.Fact
	envHits          map[string][]profile.Evidence
	healthPaths      map[string]profile.Evidence
	dbURLLiterals    []profile.Evidence
	composeHits      []composeCapability
	manifestPostgres []profile.Evidence
	manifestPgDriver []profile.Evidence
	manifestORM      []profile.Evidence
	truncated        bool // the walk stopped at maxFiles; later files were never read
}

func synthesize(d detection) (*Result, error) {
	root, dockerfiles, exposePorts, langs := d.root, d.dockerfiles, d.exposePorts, d.langs
	envHits, healthPaths, dbURLLiterals := d.envHits, d.healthPaths, d.dbURLLiterals
	composeHits, manifestPostgres, manifestPgDriver, manifestORM := d.composeHits, d.manifestPostgres, d.manifestPgDriver, d.manifestORM
	p := profile.AppProfile{Version: 1}
	var questions []string

	p.Facts = append(p.Facts, langs...)
	sort.Strings(dockerfiles)

	// Everything below is only as complete as the walk. Stopping at the file
	// cap silently would turn "not looked at" into "not there": a Dockerfile
	// or DATABASE_URL read past the cap would simply be absent from the draft.
	if d.truncated {
		p.Assumptions = append(p.Assumptions, profile.Assumption{
			ID:        "scan-limit",
			Statement: fmt.Sprintf("the repository scan stopped after %d files; any Dockerfiles, environment reads, or health paths in files it did not reach are missing from this draft", maxFiles),
		})
		questions = append(questions, fmt.Sprintf("The scan stopped at its %d-file limit: which Dockerfiles, datastores, and environment variables are in the part of the repository it did not reach?", maxFiles))
	}

	// Services: one candidate per Dockerfile. Kind and schedule are judgment calls
	// the agent/user must settle; the draft assumes http so `plan` runs.
	if len(dockerfiles) == 0 {
		questions = append(questions, "No Dockerfile found: the workload contract covers containerized services only — is there a container build, or does one need to be added?")
	}

	// A repository-root Dockerfile is the application image by convention; the
	// rest (Dockerfile.base, packaging/, examples) become a loud, plan-gating
	// assumption instead of synthesized services. Real second images (a
	// separately deployed service) get added back by the agent and are then
	// refused honestly as multi-image. Without a root Dockerfile there is no
	// convention to lean on, so every candidate stays visible.
	if len(dockerfiles) > 1 && slices.Contains(dockerfiles, "Dockerfile") {
		others := make([]string, 0, len(dockerfiles)-1)
		for _, df := range dockerfiles {
			if df != "Dockerfile" {
				others = append(others, df)
			}
		}
		dockerfiles = []string{"Dockerfile"}
		p.Assumptions = append(p.Assumptions, profile.Assumption{
			ID:        "container-images",
			Statement: fmt.Sprintf("using the repository-root Dockerfile as the single application image; other container builds (%s) assumed to be dev, base, or packaging images rather than separately deployed services", strings.Join(others, ", ")),
		})
		questions = append(questions, fmt.Sprintf("Are any of these other container builds separately deployed services: %s? Multi-image applications are not supported and are refused, not squeezed into one image.", strings.Join(others, ", ")))
	}
	healthPath := ""
	for _, hp := range []string{"/healthz", "/health", "/_health", "/readyz", "/livez"} {
		if _, found := healthPaths[hp]; found {
			healthPath = hp
			break
		}
	}
	procs := filterProcfileRoles(readProcfile(root))
	// One image, optional HTTP/worker/cron processes: a root Procfile is mechanical
	// evidence for those roles. Prefer it over inventing a single http draft.
	if len(procs) > 0 && len(dockerfiles) == 1 {
		df := dockerfiles[0]
		port := exposePorts[df]
		procNames := make([]string, 0, len(procs))
		source := procs[0].File
		devNote := ""
		if source == "Procfile.dev" {
			devNote = "; dev process file — confirm these roles exist in production"
		}
		for _, proc := range procs {
			procNames = append(procNames, proc.Name)
			name := sanitizeName(proc.Name)
			kind := procfileKind(proc.Name)
			svc := profile.Service{Name: name, Kind: kind, Dockerfile: df}
			p.Facts = append(p.Facts, profile.Fact{
				ID:        "procfile-" + name,
				Statement: fmt.Sprintf("Procfile process %q runs %q", proc.Name, proc.Command) + devNote,
				Evidence:  []profile.Evidence{{File: proc.File, Line: proc.Line}},
			})
			if kind == "http" {
				applyHTTPServiceDefaults(&p, &questions, &svc, df, port, healthPath, healthPaths)
			} else {
				// Kind is still a draft for the agent/user to confirm; the Procfile
				// name is only medium-confidence evidence of a worker role.
				p.Inferences = append(p.Inferences, profile.Inference{
					ID:         "kind-" + name,
					Statement:  fmt.Sprintf("process %q looks like a worker (Procfile name is not web/http)", proc.Name),
					Confidence: "medium",
					Reasoning:  fmt.Sprintf("%s:%d defines %q as %q; confirm kind (worker vs cron) and any schedule", proc.File, proc.Line, proc.Name, proc.Command),
				})
			}
			p.Services = append(p.Services, svc)
		}
		questions = append(questions,
			fmt.Sprintf("Confirm process roles from the Procfile (%s) — especially non-web kinds and any cron schedules.", strings.Join(procNames, ", ")),
			"Expected sustained traffic, availability objective, and RPO/RTO? These pick the tier.",
			"For each detected datastore: provision new, or reference an existing managed service?",
		)
		p.Assumptions = append(p.Assumptions,
			profile.Assumption{ID: "workload-roles", Statement: fmt.Sprintf("Procfile processes detected (%s); confirm HTTP vs worker vs cron and whether each should ship", strings.Join(procNames, ", ")) + devNote},
			profile.Assumption{ID: "capacity", Statement: "Confirm expected traffic, availability and recovery needs, and select the tier in neckbeard.yaml"},
		)
	} else {
		names := serviceNames(dockerfiles)
		for i, df := range dockerfiles {
			name := names[i]
			svc := profile.Service{Name: name, Kind: "http", Dockerfile: df}
			applyHTTPServiceDefaults(&p, &questions, &svc, df, exposePorts[df], healthPath, healthPaths)
			p.Assumptions = append(p.Assumptions, profile.Assumption{
				ID:        "kind-" + name,
				Statement: fmt.Sprintf("service %q assumed kind=http; workers and cron jobs cannot be detected mechanically", name),
			})
			p.Services = append(p.Services, svc)
		}
		questions = append(questions,
			"Are there background workers or scheduled jobs (and their schedules)? Detection cannot see process roles.",
			"Expected sustained traffic, availability objective, and RPO/RTO? These pick the tier.",
			"For each detected datastore: provision new, or reference an existing managed service?",
		)
		p.Assumptions = append(p.Assumptions,
			profile.Assumption{ID: "workload-roles", Statement: "Confirm HTTP services, workers, and scheduled jobs; one Dockerfile does not establish process roles"},
			profile.Assumption{ID: "capacity", Statement: "Confirm expected traffic, availability and recovery needs, and select the tier in neckbeard.yaml"},
		)
	}

	names := make([]string, 0, len(envHits))
	for n := range envHits {
		names = append(names, n)
	}
	sort.Strings(names)
	seenNeed := map[string]bool{}
	unsupportedByCap := map[string]*pendingUnsupported{}
	var unsupportedOrder []string
	for _, name := range names {
		class, hit := classifyEnv(name)
		ev := envHits[name]
		switch class {
		case classPostgres:
			if !seenNeed["postgres"] {
				p.Needs = append(p.Needs, profile.Need{Capability: "postgres", Mode: "undecided", Evidence: ev})
				p.Assumptions = append(p.Assumptions, profile.Assumption{
					ID:        "postgres-mode",
					Statement: "Database environment variable detected: verify the engine and choose provision or reference; a client does not establish a need for a new database",
				})
				seenNeed["postgres"] = true
			}
			p.Secrets = append(p.Secrets, profile.SecretRef{Name: name})
		case classRedis:
			if !seenNeed["redis"] {
				p.Needs = append(p.Needs, profile.Need{Capability: "redis", Mode: "undecided", Evidence: ev})
				p.Assumptions = append(p.Assumptions, profile.Assumption{ID: "redis-mode", Statement: "Confirm Redis usage and provision on Disco or reference an existing service; cloud Redis provisioning is not implemented. Review persistence, memory, eviction and recovery requirements."})
				seenNeed["redis"] = true
			}
			p.Secrets = append(p.Secrets, profile.SecretRef{Name: name})
		case classStorageSecret:
			p.Secrets = append(p.Secrets, profile.SecretRef{Name: name})
			fallthrough
		case classObjectStorage:
			if !seenNeed["object-storage"] {
				p.Needs = append(p.Needs, profile.Need{Capability: "object-storage", Mode: "undecided", Evidence: ev})
				p.Assumptions = append(p.Assumptions, profile.Assumption{ID: "object-storage-mode", Statement: "Choose provision or reference for the detected object storage"})
				seenNeed["object-storage"] = true
			}
		case classSecret:
			p.Secrets = append(p.Secrets, profile.SecretRef{Name: name})
		case classUnsupported:
			// One finding per capability, with every variable named and evidence merged.
			u := unsupportedByCap[hit.capability]
			if u == nil {
				u = &pendingUnsupported{}
				unsupportedByCap[hit.capability] = u
				unsupportedOrder = append(unsupportedOrder, hit.capability)
			}
			u.vars = append(u.vars, hit.hint)
			if len(u.ev) < 5 {
				u.ev = append(u.ev, ev[0])
			}
		}
		if class != classIgnore && class != classPort && class != classUnsupported {
			p.Facts = append(p.Facts, profile.Fact{
				ID:        "env-" + strings.ToLower(name),
				Statement: fmt.Sprintf("reads environment variable %s", name),
				Evidence:  ev[:1],
			})
		}
	}
	// PostgreSQL is often read through a configuration helper the accessor
	// patterns cannot see; the exact quoted literal "DATABASE_URL" is still a
	// deterministic signal. It lands as an INFERENCE (medium confidence, verify
	// in code) plus an undecided need, never as a fact.
	if !seenNeed["postgres"] && len(dbURLLiterals) > 0 {
		p.Needs = append(p.Needs, profile.Need{Capability: "postgres", Mode: "undecided", Evidence: dbURLLiterals})
		p.Inferences = append(p.Inferences, profile.Inference{
			ID:         "postgres-indirect",
			Statement:  "the app appears to use PostgreSQL configured via DATABASE_URL",
			Confidence: "medium",
			Reasoning:  `"DATABASE_URL" appears as a quoted literal but no direct environment read was detected; it is likely consumed through a configuration helper — verify in the code`,
		})
		p.Assumptions = append(p.Assumptions, profile.Assumption{
			ID:        "postgres-mode",
			Statement: "Database environment variable detected: verify the engine and choose provision or reference; a client does not establish a need for a new database",
		})
		p.Secrets = append(p.Secrets, profile.SecretRef{Name: "DATABASE_URL"})
		seenNeed["postgres"] = true
	}
	// Dependency manifests can hide DATABASE_URL behind helpers (Saleor-style
	// dj-database-url). An allowlisted marker is mechanical evidence: medium-
	// confidence inference + undecided need, never a fact.
	if !seenNeed["postgres"] && len(manifestPostgres) > 0 {
		p.Needs = append(p.Needs, profile.Need{Capability: "postgres", Mode: "undecided", Evidence: manifestPostgres})
		reasoning := "an allowlisted datastore dependency marker was found in a package manifest but no direct DATABASE_URL environment read was detected — verify in the code"
		if hasPackageJSONEvidence(manifestPostgres) {
			reasoning += ". The dependency may be dev-only"
		}
		p.Inferences = append(p.Inferences, profile.Inference{
			ID:         "postgres-manifest",
			Statement:  "the app appears to use PostgreSQL via a dependency that typically reads DATABASE_URL",
			Confidence: "medium",
			Reasoning:  reasoning,
		})
		p.Assumptions = append(p.Assumptions, profile.Assumption{
			ID:        "postgres-mode",
			Statement: "Database dependency found in a package manifest: verify the engine and choose provision or reference; a dependency does not establish a need for a new database.",
		})
		p.Secrets = append(p.Secrets, profile.SecretRef{Name: "DATABASE_URL"})
		seenNeed["postgres"] = true
	}
	// A PostgreSQL-only driver (psycopg, pgx, the pg gem …) is evidence the app
	// can use PostgreSQL. It names no connection variable, and multi-engine apps
	// ship several drivers, so the inference says exactly that and adds no secret.
	// A compose postgres image is the stronger signal (the engine the app runs
	// beside) and keeps the need when both are present.
	composePostgres := slices.ContainsFunc(composeHits, func(h composeCapability) bool { return h.Capability == "postgres" })
	if !seenNeed["postgres"] && !composePostgres && len(manifestPgDriver) > 0 {
		p.Needs = append(p.Needs, profile.Need{Capability: "postgres", Mode: "undecided", Evidence: manifestPgDriver})
		p.Inferences = append(p.Inferences, profile.Inference{
			ID:         "postgres-driver-manifest",
			Statement:  "the app can connect to PostgreSQL: a PostgreSQL driver is a dependency",
			Confidence: "medium",
			Reasoning:  "a PostgreSQL client library was found in a package manifest but no direct DATABASE_URL environment read was detected. The dependency may be optional or dev-only, and the app may support other database engines — verify which engine production uses and which variables carry its connection",
		})
		p.Assumptions = append(p.Assumptions, profile.Assumption{
			ID:        "postgres-mode",
			Statement: "PostgreSQL driver found in a package manifest: verify that production uses PostgreSQL, find the variables the app reads its connection from, and choose provision or reference; a driver does not establish a need for a new database.",
		})
		seenNeed["postgres"] = true
	}
	// prisma/sequelize are multi-engine ORMs: they are not evidence of postgres.
	if !seenNeed["postgres"] && len(manifestORM) > 0 {
		p.Inferences = append(p.Inferences, profile.Inference{
			ID:         "database-orm-manifest",
			Statement:  "a database ORM is present; the engine is unverified — confirm postgres vs another engine, which would be an unsupported finding",
			Confidence: "medium",
			Reasoning:  "prisma or sequelize was found in a package manifest; these ORMs support multiple engines so postgres is not inferred — confirm the engine in the code. The dependency may be dev-only",
		})
	}
	// Compose image services (root docker-compose.yml / compose.yaml) are mechanical
	// evidence of datastores the app runs beside in development. Merge by capability
	// with env/literal/manifest hits — never duplicate a need/unsupported already recorded.
	applyComposeCapabilities(&p, composeHits, seenNeed, unsupportedByCap, &unsupportedOrder)
	for _, capability := range unsupportedOrder {
		u := unsupportedByCap[capability]
		p.Unsupported = append(p.Unsupported, profile.Unsupported{
			Capability:  capability,
			Detected:    formatUnsupportedDetected(u.vars),
			Explanation: fmt.Sprintf("%s is outside the launch workload contract (DESIGN §3.2); neckbeard will not force-fit it onto the catalog", capability),
			Evidence:    u.ev,
		})
	}
	if len(p.Secrets) > 0 && !seenNeed["secrets-cap"] {
		p.Needs = append(p.Needs, profile.Need{Capability: "secrets", Mode: "provision"})
	}
	if len(p.Unsupported) > 0 {
		questions = append(questions, "Unsupported capabilities were detected (see the unsupported section) — how are they handled today, and is a reference to an existing service acceptable?")
	}

	return &Result{Profile: p, Questions: questions, Truncated: d.truncated}, nil
}

// manifestRule maps dependency-manifest markers onto a postgres capability signal.
// anyOf: one marker is enough; allOf: every marker must appear in the same file set.
type manifestRule struct {
	files []string
	anyOf []string
	allOf []string
	match func(line, marker string) bool
}

var postgresManifestRules = []manifestRule{
	{
		files: []string{"requirements.txt", "pyproject.toml"},
		anyOf: []string{"dj-database-url", "django-environ"},
		match: matchPythonManifestDep,
	},
	{
		files: []string{"package.json"},
		anyOf: []string{"pg"},
		match: matchNodeManifestDep,
	},
	{
		files: []string{"mix.exs"},
		allOf: []string{"ecto_sql", "postgrex"},
		match: matchElixirManifestDep,
	},
	{
		files: []string{"Gemfile"},
		allOf: []string{"activerecord", "pg"},
		match: matchRubyManifestDep,
	},
}

// postgresDriverManifestRules name PostgreSQL-only client libraries. A driver
// shows the app can talk to PostgreSQL, not that production does or which
// variables carry the connection, so a hit yields a weaker inference than the
// DATABASE_URL-shaped markers above and no secret name.
var postgresDriverManifestRules = []manifestRule{
	{
		files: []string{"requirements.txt", "pyproject.toml"},
		anyOf: []string{"psycopg", "psycopg2", "psycopg2-binary", "asyncpg", "pg8000"},
		match: matchPythonManifestDep,
	},
	{
		files: []string{"go.mod"},
		anyOf: []string{"github.com/jackc/pgx", "github.com/lib/pq", "gorm.io/driver/postgres"},
		match: matchGoModuleDep,
	},
	{
		files: []string{"Cargo.toml"},
		anyOf: []string{"tokio-postgres"},
		match: matchCargoDep,
	},
	{
		files: []string{"pom.xml", "build.gradle", "build.gradle.kts"},
		anyOf: []string{"org.postgresql"},
		match: matchJVMDep,
	},
	{
		files: []string{"Gemfile"},
		anyOf: []string{"pg"},
		match: matchRubyManifestDep,
	},
	{
		files: []string{"mix.exs"},
		anyOf: []string{"postgrex"},
		match: matchElixirManifestDep,
	},
}

var nodeORMManifestRules = []manifestRule{
	{
		files: []string{"package.json"},
		anyOf: []string{"prisma", "sequelize"},
		match: matchNodeManifestDep,
	},
}

func matchPythonManifestDep(line, marker string) bool {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" || strings.HasPrefix(trimmed, "#") {
		return false
	}
	// requirements.txt: package at line start; pyproject: quoted package name.
	re := regexp.MustCompile(`(?i)(^|["'\s])` + regexp.QuoteMeta(marker) + `([="'\[\]\s,~!=<>]|$)`)
	return re.MatchString(line)
}

func matchNodeManifestDep(line, marker string) bool {
	return regexp.MustCompile(`"` + regexp.QuoteMeta(marker) + `"\s*:`).MatchString(line)
}

func matchElixirManifestDep(line, marker string) bool {
	if strings.HasPrefix(strings.TrimSpace(line), "#") {
		return false
	}
	return regexp.MustCompile(`\{:` + regexp.QuoteMeta(marker) + `\b`).MatchString(line)
}

func matchRubyManifestDep(line, marker string) bool {
	if strings.HasPrefix(strings.TrimSpace(line), "#") {
		return false
	}
	return regexp.MustCompile(`gem\s+['"]` + regexp.QuoteMeta(marker) + `['"]`).MatchString(line)
}

// matchGoModuleDep matches a direct requirement on the module or one of its
// major versions (pgx/v5). Indirect requirements are another module's
// dependency, and replace directives are not requirements.
func matchGoModuleDep(line, marker string) bool {
	if strings.Contains(line, "// indirect") || strings.Contains(line, "=>") {
		return false
	}
	return regexp.MustCompile(`^\s*(?:require\s+)?` + regexp.QuoteMeta(marker) + `(?:/v\d+)?\s+v\d`).MatchString(line)
}

// matchCargoDep matches `name = …`, dotted keys (`name.workspace = true`) and
// `[dependencies.name]` table headers.
func matchCargoDep(line, marker string) bool {
	m := regexp.QuoteMeta(marker)
	return regexp.MustCompile(`^\s*(?:` + m + `\s*(?:\.\s*[\w-]+\s*)?=|\[(?:[\w.-]+\.)?dependencies\.` + m + `\s*\])`).MatchString(line)
}

// matchJVMDep matches the group id in a Maven <groupId> or a Gradle coordinate.
func matchJVMDep(line, marker string) bool {
	trimmed := strings.TrimSpace(line)
	if strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, "/*") || strings.HasPrefix(trimmed, "<!--") {
		return false
	}
	m := regexp.QuoteMeta(marker)
	return regexp.MustCompile(`<groupId>\s*` + m + `\s*</groupId>|["']` + m + `:`).MatchString(line)
}

// readManifestPostgresEvidence scans root dependency manifests for allowlisted
// datastore markers. A hit is evidence only — synthesize turns it into an
// inference, never a fact.
func readManifestPostgresEvidence(root string) []profile.Evidence {
	return readManifestEvidence(root, postgresManifestRules)
}

func readManifestPostgresDriverEvidence(root string) []profile.Evidence {
	return readManifestEvidence(root, postgresDriverManifestRules)
}

func readManifestORMEvidence(root string) []profile.Evidence {
	return readManifestEvidence(root, nodeORMManifestRules)
}

func readManifestEvidence(root string, rules []manifestRule) []profile.Evidence {
	var out []profile.Evidence
	for _, rule := range rules {
		hits := matchManifestRule(root, rule)
		if len(hits) == 0 {
			continue
		}
		out = append(out, hits...)
		if len(out) >= 5 {
			return out[:5]
		}
	}
	return out
}

func hasPackageJSONEvidence(ev []profile.Evidence) bool {
	for _, e := range ev {
		if e.File == "package.json" {
			return true
		}
	}
	return false
}

func matchManifestRule(root string, rule manifestRule) []profile.Evidence {
	want := rule.anyOf
	requireAll := false
	if len(rule.allOf) > 0 {
		want = rule.allOf
		requireAll = true
	}
	found := map[string]profile.Evidence{}
	for _, name := range rule.files {
		path := filepath.Join(root, name)
		if st, err := os.Stat(path); err != nil || st.IsDir() {
			continue
		}
		scanLines(path, func(line string, n int) {
			for _, marker := range want {
				if _, ok := found[marker]; ok {
					continue
				}
				if rule.match(line, marker) {
					found[marker] = profile.Evidence{File: name, Line: n}
				}
			}
		})
	}
	if requireAll {
		if len(found) < len(want) {
			return nil
		}
	} else if len(found) == 0 {
		return nil
	}
	var out []profile.Evidence
	for _, marker := range want {
		if ev, ok := found[marker]; ok {
			out = append(out, ev)
		}
	}
	return out
}

type pendingUnsupported struct {
	vars []string
	ev   []profile.Evidence
}

type composeCapability struct {
	Capability string // postgres | object-storage | redis | queues | non-postgres-database
	AsNeed     bool   // true → undecided need; false → unsupported finding
	Image      string
	Service    string
	File       string
	Line       int
}

// readComposeCapabilities maps well-known images in a root compose file to
// capabilities. Services with a build: key (the app image) are skipped; only
// image-based sidecar services count.
func readComposeCapabilities(root string) []composeCapability {
	var out []composeCapability
	seenCap := map[string]bool{}
	for _, name := range []string{"docker-compose.yml", "docker-compose.yaml", "compose.yaml", "compose.yml"} {
		path := filepath.Join(root, name)
		hits := parseComposeFile(name, path)
		for _, h := range hits {
			if seenCap[h.Capability] {
				continue
			}
			seenCap[h.Capability] = true
			out = append(out, h)
		}
		if len(out) > 0 {
			return out
		}
	}
	return nil
}

func parseComposeFile(rel, path string) []composeCapability {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var doc struct {
		Services map[string]struct {
			Image yaml.Node `yaml:"image"`
			Build any       `yaml:"build"`
		} `yaml:"services"`
	}
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil
	}
	var out []composeCapability
	for name, svc := range doc.Services {
		if svc.Build != nil {
			continue
		}
		if svc.Image.Kind != yaml.ScalarNode {
			continue
		}
		img := strings.TrimSpace(svc.Image.Value)
		if img == "" {
			continue
		}
		cap, asNeed, ok := classifyComposeImage(img)
		if !ok {
			continue
		}
		out = append(out, composeCapability{
			Capability: cap,
			AsNeed:     asNeed,
			Image:      img,
			Service:    name,
			File:       rel,
			Line:       svc.Image.Line,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Line != out[j].Line {
			return out[i].Line < out[j].Line
		}
		return out[i].Service < out[j].Service
	})
	return out
}

func classifyComposeImage(image string) (capability string, asNeed bool, ok bool) {
	base := composeImageName(image)
	switch base {
	case "postgres", "postgis":
		return "postgres", true, true
	case "redis", "valkey":
		return "redis", true, true
	case "rabbitmq":
		return "queues", false, true
	case "minio":
		return "object-storage", true, true
	case "mysql", "mariadb", "mongo", "mongodb", "clickhouse":
		return "non-postgres-database", false, true
	default:
		return "", false, false
	}
}

func formatUnsupportedDetected(vars []string) string {
	var envVars, composeVars []string
	for _, v := range vars {
		if strings.HasPrefix(v, "compose:") {
			composeVars = append(composeVars, strings.TrimPrefix(v, "compose:"))
		} else {
			envVars = append(envVars, v)
		}
	}
	switch {
	case len(envVars) > 0 && len(composeVars) > 0:
		return "environment variables " + strings.Join(envVars, ", ") + "; compose service " + strings.Join(composeVars, ", ")
	case len(composeVars) > 0:
		return "compose services " + strings.Join(composeVars, ", ")
	default:
		return "environment variables " + strings.Join(envVars, ", ")
	}
}

func composeImageName(image string) string {
	image = strings.TrimSpace(image)
	if i := strings.Index(image, "@"); i >= 0 {
		image = image[:i]
	}
	if i := strings.LastIndex(image, "/"); i >= 0 {
		image = image[i+1:]
	}
	if i := strings.LastIndex(image, ":"); i >= 0 {
		image = image[:i]
	}
	return strings.ToLower(image)
}

func applyComposeCapabilities(p *profile.AppProfile, hits []composeCapability, seenNeed map[string]bool, unsupportedByCap map[string]*pendingUnsupported, unsupportedOrder *[]string) {
	for _, h := range hits {
		ev := []profile.Evidence{{File: h.File, Line: h.Line}}
		if h.AsNeed {
			if seenNeed[h.Capability] {
				continue
			}
			p.Needs = append(p.Needs, profile.Need{Capability: h.Capability, Mode: "undecided", Evidence: ev})
			p.Inferences = append(p.Inferences, profile.Inference{
				ID:         "compose-" + h.Capability,
				Statement:  fmt.Sprintf("compose service %q runs image %q (%s)", h.Service, h.Image, h.Capability),
				Confidence: "medium",
				Reasoning:  fmt.Sprintf("%s:%d declares image %q; treat as an undecided %s need and confirm provision vs reference", h.File, h.Line, h.Image, h.Capability),
			})
			switch h.Capability {
			case "postgres":
				p.Assumptions = append(p.Assumptions, profile.Assumption{
					ID:        "postgres-mode",
					Statement: "Database environment variable detected: verify the engine and choose provision or reference; a client does not establish a need for a new database",
				})
			case "redis":
				p.Assumptions = append(p.Assumptions, profile.Assumption{ID: "redis-mode", Statement: "Confirm Redis usage and provision on Disco or reference an existing service; cloud Redis provisioning is not implemented. Review persistence, memory, eviction and recovery requirements."})
			case "object-storage":
				p.Assumptions = append(p.Assumptions, profile.Assumption{ID: "object-storage-mode", Statement: "Choose provision or reference for the detected object storage"})
			}
			seenNeed[h.Capability] = true
			continue
		}
		u := unsupportedByCap[h.Capability]
		if u == nil {
			u = &pendingUnsupported{}
			unsupportedByCap[h.Capability] = u
			*unsupportedOrder = append(*unsupportedOrder, h.Capability)
		}
		hint := fmt.Sprintf("compose:%s(%s)", h.Service, h.Image)
		u.vars = append(u.vars, hint)
		if len(u.ev) < 5 {
			u.ev = append(u.ev, ev[0])
		}
	}
}

type procEntry struct {
	Name    string
	Command string
	File    string
	Line    int
}

// readProcfile falls back to Procfile.dev only when Procfile is absent.
func readProcfile(root string) []procEntry {
	for _, name := range []string{"Procfile", "Procfile.dev"} {
		path := filepath.Join(root, name)
		data, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil
		}
		var out []procEntry
		for i, line := range strings.Split(string(data), "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			namePart, cmd, ok := strings.Cut(line, ":")
			if !ok {
				continue
			}
			procName := strings.TrimSpace(namePart)
			cmd = strings.TrimSpace(cmd)
			if procName == "" || cmd == "" {
				continue
			}
			out = append(out, procEntry{Name: procName, Command: cmd, File: name, Line: i + 1})
		}
		return out
	}
	return nil
}

func procfileIgnored(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "release", "migrate":
		return true
	default:
		return false
	}
}

func filterProcfileRoles(procs []procEntry) []procEntry {
	var out []procEntry
	for _, proc := range procs {
		if procfileIgnored(proc.Name) {
			continue
		}
		out = append(out, proc)
	}
	return out
}

func procfileKind(name string) string {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "web", "www", "http", "https", "api", "server", "app":
		return "http"
	default:
		return "worker"
	}
}

// applyHTTPServiceDefaults fills port and health_path on an HTTP service draft.
func applyHTTPServiceDefaults(p *profile.AppProfile, questions *[]string, svc *profile.Service, df string, port int, healthPath string, healthPaths map[string]profile.Evidence) {
	if port != 0 {
		svc.Port = port
		p.Facts = append(p.Facts, profile.Fact{
			ID:        "expose-" + svc.Name,
			Statement: fmt.Sprintf("%s EXPOSEs port %d", df, port),
			Evidence:  []profile.Evidence{{File: df}},
		})
	} else {
		svc.Port = 8080
		p.Assumptions = append(p.Assumptions, profile.Assumption{
			ID:        "port-" + svc.Name,
			Statement: fmt.Sprintf("service %q assumed to listen on 8080 (no EXPOSE found)", svc.Name),
		})
		*questions = append(*questions, fmt.Sprintf("What port does %q listen on?", svc.Name))
	}
	if healthPath != "" {
		svc.HealthPath = healthPath
		ev := healthPaths[healthPath]
		p.Facts = append(p.Facts, profile.Fact{
			ID:        "health-" + svc.Name,
			Statement: fmt.Sprintf("health-check path %q referenced in source", healthPath),
			Evidence:  []profile.Evidence{ev},
		})
	} else {
		svc.HealthPath = "/healthz"
		p.Assumptions = append(p.Assumptions, profile.Assumption{
			ID:        "health-" + svc.Name,
			Statement: fmt.Sprintf("service %q assumed to serve /healthz (no health path found in source)", svc.Name),
		})
		*questions = append(*questions, fmt.Sprintf("What is %q's health-check path?", svc.Name))
	}
}

func serviceNameFor(dockerfile string, i int) string {
	dir := filepath.Dir(dockerfile)
	if dir != "." {
		return sanitizeName(filepath.Base(dir))
	}
	if suffix := dockerfileSuffix(dockerfile); suffix != "" {
		return sanitizeName(suffix)
	}
	if i == 0 {
		return "web"
	}
	return fmt.Sprintf("web-%d", i)
}

// dockerfileSuffix is what follows "Dockerfile" in a build's file name: "prod"
// for Dockerfile.prod, "" for a plain Dockerfile.
func dockerfileSuffix(dockerfile string) string {
	return strings.TrimLeft(strings.TrimPrefix(filepath.Base(dockerfile), "Dockerfile"), ".-_")
}

// serviceNames names one draft service per Dockerfile. Builds that share a
// directory (docker/Dockerfile beside docker/Dockerfile.prod) would otherwise
// share its name, and a duplicate name fails the workload gate before the
// multi-image refusal can say what is actually wrong. A colliding name is
// qualified with the build's own suffix (docker-prod), then numbered.
func serviceNames(dockerfiles []string) []string {
	names := make([]string, len(dockerfiles))
	count := map[string]int{}
	for i, df := range dockerfiles {
		names[i] = serviceNameFor(df, i)
		count[names[i]]++
	}
	for i, df := range dockerfiles {
		if count[names[i]] < 2 || filepath.Dir(df) == "." {
			continue
		}
		if suffix := dockerfileSuffix(df); suffix != "" {
			names[i] = sanitizeName(names[i] + "-" + suffix)
		}
	}
	used := map[string]bool{}
	for i, name := range names {
		for n := 2; used[names[i]]; n++ {
			names[i] = fmt.Sprintf("%s-%d", name, n)
		}
		used[names[i]] = true
	}
	return names
}

func sanitizeName(s string) string {
	s = strings.ToLower(s)
	var b strings.Builder
	for _, r := range s {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' {
			b.WriteRune(r)
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "web"
	}
	return out
}

func isSourceFile(name string) bool {
	for _, ext := range []string{".go", ".js", ".ts", ".jsx", ".tsx", ".mjs", ".ex", ".exs", ".rb", ".py", ".rs", ".java", ".kt", ".sh", ".yml", ".yaml", ".toml"} {
		if strings.HasSuffix(name, ext) {
			return true
		}
	}
	return strings.HasSuffix(name, ".env.example")
}

func scanLines(path string, fn func(line string, n int)) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 256*1024)
	n := 0
	for sc.Scan() {
		n++
		fn(sc.Text(), n)
	}
}
