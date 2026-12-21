package analyze

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/bealesh/neckbeard/core/profile"
	"github.com/bealesh/neckbeard/schemas"
)

// The repo's own bellwether app is the fixture: a Dockerfile with EXPOSE, a
// DATABASE_URL read, and a /healthz literal.
func TestAnalyzeBellwether(t *testing.T) {
	res, err := Dir("../../bellwether")
	if err != nil {
		t.Fatal(err)
	}
	p := res.Profile

	if len(p.Services) != 1 {
		t.Fatalf("want 1 service (one Dockerfile), got %d", len(p.Services))
	}
	svc := p.Services[0]
	if svc.Port != 8080 {
		t.Errorf("EXPOSE 8080 should be detected, got %d", svc.Port)
	}
	if svc.HealthPath != "/healthz" {
		t.Errorf("health path literal should be detected, got %q", svc.HealthPath)
	}

	var hasPostgres bool
	for _, n := range p.Needs {
		if n.Capability == "postgres" {
			hasPostgres = true
			if len(n.Evidence) == 0 {
				t.Error("postgres need must carry evidence")
			}
		}
	}
	if !hasPostgres {
		t.Error("DATABASE_URL read should yield a postgres need")
	}

	var hasDBSecret bool
	for _, s := range p.Secrets {
		if s.Name == "DATABASE_URL" {
			hasDBSecret = true
		}
		if s.Name == "PORT" || s.Name == "APP_ENV" {
			t.Errorf("%s must not be classified as a secret", s.Name)
		}
	}
	if !hasDBSecret {
		t.Error("DATABASE_URL should surface as a secret NAME")
	}

	// The provision-vs-reference question is never auto-answered (DESIGN §8).
	var modeAssumed bool
	for _, a := range p.Assumptions {
		if a.ID == "postgres-mode" {
			modeAssumed = true
		}
	}
	if !modeAssumed {
		t.Error("postgres provision mode must be flagged as an assumption")
	}
	if len(res.Questions) == 0 {
		t.Error("analysis must surface open questions (traffic, workers, RPO/RTO)")
	}
}

// Drafts are schema-valid but planning still requires resolving their assumptions.
func TestDraftValidatesAgainstSchema(t *testing.T) {
	res, err := Dir("../../bellwether")
	if err != nil {
		t.Fatal(err)
	}
	out, err := yaml.Marshal(res.Profile)
	if err != nil {
		t.Fatal(err)
	}
	if err := schemas.ValidateYAML("app-profile", out); err != nil {
		t.Fatalf("draft profile violates the schema: %v\n%s", err, out)
	}
}

// A health route is detected whichever quote style the source uses; a miss
// falls back to an assumed /healthz the app may not serve.
func TestHealthPathDetectedInAnyQuoteStyle(t *testing.T) {
	for _, tc := range []struct {
		name, file, src, want string
	}{
		{"double-quoted go", "main.go", `mux.HandleFunc("/readyz", ready)`, "/readyz"},
		{"single-quoted express", "server.js", `app.get('/health', (req, res) => res.send('ok'))`, "/health"},
		{"single-quoted flask", "app.py", `@app.route('/healthz')`, "/healthz"},
		{"template literal", "routes.ts", "router.get(`/livez`, live)", "/livez"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFile(t, dir, "Dockerfile", "FROM x\nEXPOSE 3000\n")
			writeFile(t, dir, tc.file, "// routes\n"+tc.src+"\n")
			res, err := Dir(dir)
			if err != nil {
				t.Fatal(err)
			}
			if len(res.Profile.Services) != 1 {
				t.Fatalf("want 1 service, got %+v", res.Profile.Services)
			}
			if got := res.Profile.Services[0].HealthPath; got != tc.want {
				t.Fatalf("health path: want %q, got %q", tc.want, got)
			}
			for _, a := range res.Profile.Assumptions {
				if a.ID == "health-web" {
					t.Errorf("a detected health path must not also be assumed: %q", a.Statement)
				}
			}
			found := false
			for _, f := range res.Profile.Facts {
				if f.ID == "health-web" {
					found = true
					if len(f.Evidence) != 1 || f.Evidence[0].File != tc.file || f.Evidence[0].Line != 2 {
						t.Errorf("health fact must cite %s:2, got %+v", tc.file, f.Evidence)
					}
				}
			}
			if !found {
				t.Error("a detected health path must be recorded as a fact")
			}
		})
	}
}

func TestClassifyEnv(t *testing.T) {
	cases := map[string]envClass{
		"DATABASE_URL":    classPostgres,
		"REDIS_URL":       classRedis,
		"KAFKA_BROKERS":   classUnsupported,
		"MYSQL_HOST":      classUnsupported,
		"S3_BUCKET":       classObjectStorage,
		"SECRET_KEY_BASE": classSecret,
		"STRIPE_API_KEY":  classSecret,
		"SENTRY_DSN":      classSecret,
		"PORT":            classPort,
		"APP_ENV":         classIgnore,
		"LOG_LEVEL":       classIgnore,
	}
	for name, want := range cases {
		if got, _ := classifyEnv(name); got != want {
			t.Errorf("classifyEnv(%s) = %v, want %v", name, got, want)
		}
	}
}

func TestUnsupportedIsNamedNotForced(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "Dockerfile", "FROM x\nEXPOSE 3000\n")
	writeFile(t, dir, "app.js", `const r = process.env.MEMCACHE_URL; const s = process.env.SESSION_SECRET;`)
	res, err := Dir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Profile.Unsupported) != 1 || res.Profile.Unsupported[0].Capability != "memcached" {
		t.Fatalf("memcached must land in unsupported, got %+v", res.Profile.Unsupported)
	}
	for _, n := range res.Profile.Needs {
		if n.Capability == "memcached" {
			t.Error("unsupported capabilities must never become needs")
		}
	}
}

func writeFile(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(dir+"/"+name, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Real-repo shapes from the 2026-09-11 dogfood sweep (mastodon, saleor,
// outline): devcontainers and base images must not become draft services, and
// a root Dockerfile wins with the rest surfaced as a plan-gating assumption.
func TestRootDockerfileWinsAndOthersGateAsAssumption(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "Dockerfile", "FROM x\nEXPOSE 3000\n")
	writeFile(t, dir, "Dockerfile.base", "FROM debian\n")
	if err := os.MkdirAll(dir+"/streaming", 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, dir, "streaming/Dockerfile", "FROM node\nEXPOSE 4000\n")
	res, err := Dir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Profile.Services) != 1 || res.Profile.Services[0].Dockerfile != "Dockerfile" {
		t.Fatalf("root Dockerfile must be the single draft service, got %+v", res.Profile.Services)
	}
	found := false
	for _, a := range res.Profile.Assumptions {
		if a.ID == "container-images" {
			found = true
			if !strings.Contains(a.Statement, "Dockerfile.base") || !strings.Contains(a.Statement, "streaming/Dockerfile") {
				t.Errorf("assumption must name the demoted builds, got %q", a.Statement)
			}
		}
	}
	if !found {
		t.Fatal("expected a plan-gating container-images assumption")
	}
}

func TestDotDirectoriesAreNeverServices(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(dir+"/.devcontainer", 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, dir, ".devcontainer/Dockerfile", "FROM x\nEXPOSE 8080\n")
	writeFile(t, dir, "app.js", "process.env.SESSION_SECRET")
	res, err := Dir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Profile.Services) != 0 {
		t.Fatalf("devcontainer Dockerfile must not become a service, got %+v", res.Profile.Services)
	}
}

// Without a root Dockerfile there is no convention to lean on: every candidate
// stays a visible service and the multi-image refusal happens in the workload
// gate, not silently here.
func TestNoRootDockerfileKeepsAllCandidates(t *testing.T) {
	dir := t.TempDir()
	for _, d := range []string{"packaging/debian", "packaging/rpm"} {
		if err := os.MkdirAll(dir+"/"+d, 0o755); err != nil {
			t.Fatal(err)
		}
		writeFile(t, dir, d+"/Dockerfile", "FROM x\n")
	}
	res, err := Dir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Profile.Services) != 2 {
		t.Fatalf("expected both packaging candidates visible, got %+v", res.Profile.Services)
	}
}

// Builds that share a directory must not share a service name: two "docker"
// services failed the workload gate as duplicates, hiding the multi-image
// refusal, and every per-service fact and assumption id appeared twice.
func TestServiceNamesAreUniquePerDockerfile(t *testing.T) {
	cases := []struct {
		name  string
		files []string
		want  []string
	}{
		{"suffix qualifies a shared directory", []string{"docker/Dockerfile", "docker/Dockerfile.prod"}, []string{"docker", "docker-prod"}},
		{"every suffixed build in a directory", []string{"docker/Dockerfile.api", "docker/Dockerfile.worker"}, []string{"docker-api", "docker-worker"}},
		{"same directory name elsewhere is numbered", []string{"apps/web/Dockerfile", "legacy/web/Dockerfile"}, []string{"web", "web-2"}},
		{"distinct names are unchanged", []string{"api/Dockerfile.prod", "worker/Dockerfile"}, []string{"api", "worker"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			for _, f := range tc.files {
				if err := os.MkdirAll(filepath.Join(dir, filepath.Dir(f)), 0o755); err != nil {
					t.Fatal(err)
				}
				writeFile(t, dir, f, "FROM x\nEXPOSE 80\n")
			}
			res, err := Dir(dir)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, s := range res.Profile.Services {
				got = append(got, s.Name)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("service names = %v, want %v", got, tc.want)
			}
			ids := map[string]bool{}
			for _, a := range res.Profile.Assumptions {
				if ids["assumption "+a.ID] {
					t.Errorf("duplicate assumption id %q", a.ID)
				}
				ids["assumption "+a.ID] = true
			}
			for _, f := range res.Profile.Facts {
				if ids["fact "+f.ID] {
					t.Errorf("duplicate fact id %q", f.ID)
				}
				ids["fact "+f.ID] = true
			}
			err = profile.WorkloadError(&res.Profile)
			if err == nil || !strings.Contains(err.Error(), "multi-image") {
				t.Errorf("two builds must reach the multi-image refusal, got %v", err)
			}
		})
	}
}

// The walk stops at maxFiles. Past that point a Dockerfile or env read is
// not absent, only unread; the draft must say so instead of reporting "no
// Dockerfile found" as though the whole repository had been inspected.
func TestScanLimitIsReported(t *testing.T) {
	scanLimit := func(res *Result) *profile.Assumption {
		for i, a := range res.Profile.Assumptions {
			if a.ID == "scan-limit" {
				return &res.Profile.Assumptions[i]
			}
		}
		return nil
	}
	// fill writes n files in a directory that sorts before server/, so the
	// walk reaches them first.
	fill := func(t *testing.T, dir string, n int) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(dir, "assets"), 0o755); err != nil {
			t.Fatal(err)
		}
		for i := range n {
			writeFile(t, dir, fmt.Sprintf("assets/%d.txt", i), "")
		}
	}
	t.Run("over the limit", func(t *testing.T) {
		dir := t.TempDir()
		fill(t, dir, maxFiles)
		if err := os.MkdirAll(filepath.Join(dir, "server"), 0o755); err != nil {
			t.Fatal(err)
		}
		writeFile(t, dir, "server/Dockerfile", "FROM x\nEXPOSE 80\n")
		res, err := Dir(dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Profile.Services) != 0 {
			t.Fatalf("server/Dockerfile is past the limit and should be unread, got %+v", res.Profile.Services)
		}
		if !res.Truncated {
			t.Error("Result.Truncated must be set so the CLI can warn")
		}
		a := scanLimit(res)
		if a == nil {
			t.Fatal("a truncated scan must leave a plan-gating scan-limit assumption")
		}
		if !strings.Contains(a.Statement, fmt.Sprint(maxFiles)) {
			t.Errorf("assumption must name the limit, got %q", a.Statement)
		}
		if !slices.ContainsFunc(res.Questions, func(q string) bool { return strings.Contains(q, "limit") }) {
			t.Errorf("a truncated scan must ask about the unread files, got %q", res.Questions)
		}
	})
	t.Run("at the limit", func(t *testing.T) {
		dir := t.TempDir()
		fill(t, dir, maxFiles-1)
		writeFile(t, dir, "Dockerfile", "FROM x\nEXPOSE 80\n")
		res, err := Dir(dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Profile.Services) != 1 {
			t.Fatalf("the Dockerfile is within the limit, got %+v", res.Profile.Services)
		}
		if res.Truncated {
			t.Error("a complete scan must not set Result.Truncated")
		}
		if a := scanLimit(res); a != nil {
			t.Errorf("a complete scan must not report a scan limit, got %q", a.Statement)
		}
	})
}

// <Dockerfile>.dockerignore is BuildKit's per-Dockerfile ignore file. It must
// never become a draft service: beside docker/Dockerfile it produced a second
// "docker" service that failed the workload gate, and beside a root Dockerfile
// it was listed as another container build to ask about.
func TestDockerignoreFilesAreNotContainerBuilds(t *testing.T) {
	t.Run("no root Dockerfile", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.MkdirAll(dir+"/docker", 0o755); err != nil {
			t.Fatal(err)
		}
		writeFile(t, dir, "docker/Dockerfile", "FROM x\nEXPOSE 80\n")
		writeFile(t, dir, "docker/Dockerfile.dockerignore", "node_modules\n")
		res, err := Dir(dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Profile.Services) != 1 || res.Profile.Services[0].Dockerfile != "docker/Dockerfile" {
			t.Fatalf("docker/Dockerfile must be the single draft service, got %+v", res.Profile.Services)
		}
		if err := profile.WorkloadError(&res.Profile); err != nil {
			t.Errorf("draft must pass the workload gate, got %v", err)
		}
	})
	t.Run("root Dockerfile", func(t *testing.T) {
		dir := t.TempDir()
		writeFile(t, dir, "Dockerfile", "FROM x\nEXPOSE 3000\n")
		writeFile(t, dir, "Dockerfile.dockerignore", "node_modules\n")
		writeFile(t, dir, "Dockerfile.prod", "FROM x\n")
		writeFile(t, dir, "Dockerfile.prod.dockerignore", "node_modules\n")
		res, err := Dir(dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Profile.Services) != 1 || res.Profile.Services[0].Dockerfile != "Dockerfile" {
			t.Fatalf("root Dockerfile must be the single draft service, got %+v", res.Profile.Services)
		}
		found := false
		for _, a := range res.Profile.Assumptions {
			if a.ID == "container-images" {
				found = true
				if strings.Contains(a.Statement, ".dockerignore") || !strings.Contains(a.Statement, "Dockerfile.prod") {
					t.Errorf("assumption must name Dockerfile.prod and no ignore file, got %q", a.Statement)
				}
			}
		}
		if !found {
			t.Fatal("expected a container-images assumption for Dockerfile.prod")
		}
		for _, q := range res.Questions {
			if strings.Contains(q, ".dockerignore") {
				t.Errorf("an ignore file is not a container build to ask about: %q", q)
			}
		}
	})
}

func TestTypedEnvWrapperAndTemplateDetection(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "Dockerfile", "FROM x\nEXPOSE 3000\n")
	writeFile(t, dir, "redis.ts", `const tls = (env.REDIS_URL || "").startsWith("rediss://");`)
	writeFile(t, dir, ".env.sample", "AWS_S3_UPLOAD_BUCKET_NAME=bucket_here\nSECRET_KEY=change_me\n")
	writeFile(t, dir, ".env", "REAL_LIVE_TOKEN=supersecret\n")
	res, err := Dir(dir)
	if err != nil {
		t.Fatal(err)
	}
	foundRedis, foundStorage := false, false
	for _, u := range res.Profile.Needs {
		if u.Capability == "redis" {
			foundRedis = true
		}
	}
	for _, n := range res.Profile.Needs {
		if n.Capability == "object-storage" {
			foundStorage = true
		}
	}
	if !foundRedis {
		t.Error("env.REDIS_URL through a typed wrapper must surface as an undecided redis need")
	}
	if !foundStorage {
		t.Error("a bucket variable declared in .env.sample must surface as object storage")
	}
	for _, f := range res.Profile.Facts {
		if strings.Contains(f.Statement, "REAL_LIVE_TOKEN") {
			t.Error("a real .env file must never be scanned")
		}
	}
	for _, s := range res.Profile.Secrets {
		if s.Name == "REAL_LIVE_TOKEN" {
			t.Error("a real .env file must never feed secret names")
		}
	}
}

// The idiomatic environment reads of each launch language must be seen: a
// missed read silently drops the datastore need and the secret name.
func TestIdiomaticEnvReadsAreDetected(t *testing.T) {
	for _, tc := range []struct {
		name, file, src string
	}{
		{"python os.getenv", "settings.py", `REDIS = os.getenv("REDIS_URL")` + "\n" + `KEY = os.getenv( 'STRIPE_API_KEY', '')`},
		{"ruby ENV.fetch", "config.rb", `redis = ENV.fetch("REDIS_URL") { "redis://localhost" }` + "\n" + `key = ENV.fetch 'STRIPE_API_KEY'`},
		{"elixir System.fetch_env!", "runtime.exs", `redis: System.fetch_env!("REDIS_URL")` + "\n" + `{:ok, key} = System.fetch_env("STRIPE_API_KEY")`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFile(t, dir, "Dockerfile", "FROM x\nEXPOSE 3000\n")
			writeFile(t, dir, tc.file, tc.src)
			res, err := Dir(dir)
			if err != nil {
				t.Fatal(err)
			}
			foundRedis := false
			for _, n := range res.Profile.Needs {
				if n.Capability == "redis" {
					foundRedis = true
					if len(n.Evidence) == 0 || n.Evidence[0].File != tc.file || n.Evidence[0].Line != 1 {
						t.Errorf("redis need must cite %s:1, got %+v", tc.file, n.Evidence)
					}
				}
			}
			if !foundRedis {
				t.Error("REDIS_URL read must surface as an undecided redis need")
			}
			secrets := map[string]bool{}
			for _, s := range res.Profile.Secrets {
				secrets[s.Name] = true
			}
			for _, want := range []string{"REDIS_URL", "STRIPE_API_KEY"} {
				if !secrets[want] {
					t.Errorf("%s must surface as a secret name, got %v", want, res.Profile.Secrets)
				}
			}
		})
	}
}

// A mixed-case name is not an environment-variable literal the analyzer claims
// to understand; it must not be truncated into an uppercase prefix. The name is
// chosen so the truncated prefix (STRIPE_SECRET_) would classify as a secret.
func TestEnvReadOfMixedCaseNameIsNotTruncated(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "Dockerfile", "FROM x\nEXPOSE 3000\n")
	writeFile(t, dir, "settings.py", `x = os.getenv("STRIPE_SECRET_Key")`)
	writeFile(t, dir, "config.rb", `x = ENV.fetch("STRIPE_SECRET_Key")`)
	writeFile(t, dir, "runtime.exs", `x = System.fetch_env!("STRIPE_SECRET_Key")`)
	res, err := Dir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range res.Profile.Facts {
		if strings.HasPrefix(f.ID, "env-") {
			t.Errorf("mixed-case name must not yield a truncated env fact, got %+v", f)
		}
	}
	if len(res.Profile.Secrets) != 0 {
		t.Errorf("mixed-case name must not yield a truncated secret name, got %v", res.Profile.Secrets)
	}
}

func TestDatabaseURLLiteralBecomesInferenceNotFact(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "Dockerfile", "FROM x\nEXPOSE 4000\n")
	writeFile(t, dir, "runtime.exs", `db = get_var_from_path_or_env(dir, "DATABASE_URL")`)
	res, err := Dir(dir)
	if err != nil {
		t.Fatal(err)
	}
	needFound := false
	for _, n := range res.Profile.Needs {
		if n.Capability == "postgres" && n.Mode == "undecided" {
			needFound = true
		}
	}
	if !needFound {
		t.Fatal("quoted DATABASE_URL literal must produce an undecided postgres need")
	}
	inferred := false
	for _, inf := range res.Profile.Inferences {
		if inf.ID == "postgres-indirect" && inf.Confidence == "medium" {
			inferred = true
		}
	}
	if !inferred {
		t.Error("indirect detection must land as a medium-confidence inference, not a fact")
	}
	for _, f := range res.Profile.Facts {
		if strings.Contains(f.Statement, "DATABASE_URL") {
			t.Error("no fact may claim a direct DATABASE_URL read that was not observed")
		}
	}
}

func TestManifestDatastoreHeuristics(t *testing.T) {
	const manifestAssumption = "Database dependency found in a package manifest: verify the engine and choose provision or reference; a dependency does not establish a need for a new database."
	cases := []struct {
		name         string
		files        map[string]string
		wantPostgres bool
		wantDriver   bool
		wantORM      bool
	}{
		{
			name: "python-dj-database-url",
			files: map[string]string{
				"Dockerfile":       "FROM x\nEXPOSE 8000\n",
				"requirements.txt": "Django==4.2\ndj-database-url==2.1.0\n",
			},
			wantPostgres: true,
		},
		{
			name: "python-django-environ-pyproject",
			files: map[string]string{
				"Dockerfile":     "FROM x\nEXPOSE 8000\n",
				"pyproject.toml": "[project]\ndependencies = [\"django-environ>=0.11\"]\n",
			},
			wantPostgres: true,
		},
		{
			name: "node-prisma",
			files: map[string]string{
				"Dockerfile":   "FROM x\nEXPOSE 3000\n",
				"package.json": "{\n  \"dependencies\": {\n    \"prisma\": \"^5.0.0\"\n  }\n}\n",
			},
			wantORM: true,
		},
		{
			name: "node-pg",
			files: map[string]string{
				"Dockerfile":   "FROM x\nEXPOSE 3000\n",
				"package.json": "{\n  \"dependencies\": {\n    \"pg\": \"^8.11.0\"\n  }\n}\n",
			},
			wantPostgres: true,
		},
		{
			name: "node-pg-devDependencies",
			files: map[string]string{
				"Dockerfile":   "FROM x\nEXPOSE 3000\n",
				"package.json": "{\n  \"devDependencies\": {\n    \"pg\": \"^8.11.0\"\n  }\n}\n",
			},
			wantPostgres: true,
		},
		{
			name: "node-sequelize",
			files: map[string]string{
				"Dockerfile":   "FROM x\nEXPOSE 3000\n",
				"package.json": "{\n  \"dependencies\": {\n    \"sequelize\": \"^6.0.0\"\n  }\n}\n",
			},
			wantORM: true,
		},
		{
			name: "node-pg-and-prisma-prefers-postgres",
			files: map[string]string{
				"Dockerfile":   "FROM x\nEXPOSE 3000\n",
				"package.json": "{\n  \"dependencies\": {\n    \"pg\": \"^8.11.0\",\n    \"prisma\": \"^5.0.0\"\n  }\n}\n",
			},
			wantPostgres: true,
		},
		{
			name: "elixir-ecto-and-postgrex",
			files: map[string]string{
				"Dockerfile": "FROM x\nEXPOSE 4000\n",
				"mix.exs":    "defp deps do\n  [{:ecto_sql, \"~> 3.10\"}, {:postgrex, \">= 0.0.0\"}]\nend\n",
			},
			wantPostgres: true,
		},
		{
			name: "elixir-ecto-alone-not-enough",
			files: map[string]string{
				"Dockerfile": "FROM x\nEXPOSE 4000\n",
				"mix.exs":    "defp deps do\n  [{:ecto_sql, \"~> 3.10\"}]\nend\n",
			},
		},
		{
			name: "ruby-activerecord-and-pg",
			files: map[string]string{
				"Dockerfile": "FROM x\nEXPOSE 3000\n",
				"Gemfile":    "gem \"activerecord\", \"~> 7.0\"\ngem \"pg\", \"~> 1.5\"\n",
			},
			wantPostgres: true,
		},
		{
			// Without activerecord, pg is only evidence of a driver: no
			// DATABASE_URL-shaped claim.
			name: "ruby-pg-alone-is-only-a-driver",
			files: map[string]string{
				"Dockerfile": "FROM x\nEXPOSE 3000\n",
				"Gemfile":    "gem \"pg\", \"~> 1.5\"\n",
			},
			wantDriver: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			for name, content := range tc.files {
				writeFile(t, dir, name, content)
			}
			res, err := Dir(dir)
			if err != nil {
				t.Fatal(err)
			}
			needFound, inferred, factClaim, ormInferred, driverInferred := false, false, false, false, false
			var needEv []string
			var reasoning, assumption, ormStatement, ormReasoning string
			for _, n := range res.Profile.Needs {
				if n.Capability == "postgres" && n.Mode == "undecided" {
					needFound = true
					for _, e := range n.Evidence {
						needEv = append(needEv, e.File)
					}
				}
			}
			for _, inf := range res.Profile.Inferences {
				if inf.ID == "postgres-manifest" && inf.Confidence == "medium" {
					inferred = true
					reasoning = inf.Reasoning
				}
				if inf.ID == "postgres-driver-manifest" {
					driverInferred = true
				}
				if inf.ID == "database-orm-manifest" {
					ormInferred = true
					ormStatement = inf.Statement
					ormReasoning = inf.Reasoning
				}
			}
			for _, a := range res.Profile.Assumptions {
				if a.ID == "postgres-mode" {
					assumption = a.Statement
				}
			}
			for _, f := range res.Profile.Facts {
				if strings.Contains(strings.ToLower(f.Statement), "postgres") || strings.Contains(f.Statement, "dj-database-url") {
					factClaim = true
				}
			}
			if tc.wantPostgres {
				if !needFound {
					t.Fatalf("expected undecided postgres need, evidence=%v", needEv)
				}
				if !inferred {
					t.Fatal("expected medium-confidence postgres-manifest inference")
				}
				if factClaim {
					t.Fatal("manifest markers must not become facts")
				}
				if len(needEv) == 0 {
					t.Fatal("postgres need must cite the manifest file as evidence")
				}
				if assumption != manifestAssumption {
					t.Fatalf("manifest postgres-mode must not claim an env var was detected, got %q", assumption)
				}
				if _, ok := tc.files["package.json"]; ok && !strings.Contains(reasoning, "dev-only") {
					t.Fatal("node manifest reasoning must note the dependency may be dev-only")
				}
			} else if inferred || (needFound && !tc.wantDriver) {
				t.Fatalf("must not infer postgres (need=%v inf=%v)", needFound, inferred)
			}
			if driverInferred != tc.wantDriver {
				t.Fatalf("postgres-driver-manifest inference: got %v, want %v", driverInferred, tc.wantDriver)
			}
			if tc.wantORM {
				if !ormInferred {
					t.Fatal("expected database-orm-manifest inference")
				}
				if !strings.Contains(ormStatement, "engine is unverified") {
					t.Fatalf("ORM statement too strong: %q", ormStatement)
				}
				if !strings.Contains(ormReasoning, "dev-only") {
					t.Fatal("ORM reasoning must note the dependency may be dev-only")
				}
			} else if ormInferred {
				t.Fatal("unexpected database-orm-manifest inference")
			}
		})
	}
}

func TestManifestHeuristicYieldsToDirectEnvRead(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "Dockerfile", "FROM x\nEXPOSE 8000\n")
	writeFile(t, dir, "requirements.txt", "dj-database-url==2.1.0\n")
	writeFile(t, dir, "app.py", `url = os.environ["DATABASE_URL"]`)
	res, err := Dir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, inf := range res.Profile.Inferences {
		if inf.ID == "postgres-manifest" {
			t.Fatal("direct DATABASE_URL env read must win; no manifest inference")
		}
	}
	found := false
	for _, n := range res.Profile.Needs {
		if n.Capability == "postgres" {
			found = true
		}
	}
	if !found {
		t.Fatal("direct env read should still yield a postgres need")
	}
}

func TestORMHeuristicYieldsToDirectEnvRead(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "Dockerfile", "FROM x\nEXPOSE 3000\n")
	writeFile(t, dir, "package.json", "{\n  \"dependencies\": {\n    \"prisma\": \"^5.0.0\"\n  }\n}\n")
	writeFile(t, dir, "app.js", `const url = process.env.DATABASE_URL`)
	res, err := Dir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, inf := range res.Profile.Inferences {
		if inf.ID == "database-orm-manifest" || inf.ID == "postgres-manifest" {
			t.Fatalf("direct DATABASE_URL env read must win; got %s", inf.ID)
		}
	}
	found := false
	for _, n := range res.Profile.Needs {
		if n.Capability == "postgres" {
			found = true
		}
	}
	if !found {
		t.Fatal("direct env read should still yield a postgres need")
	}
}

// A PostgreSQL-only driver in a dependency manifest is evidence the app can use
// PostgreSQL (paperless-ngx's and healthchecks' psycopg, vikunja's pgx), but
// not of which variables carry the connection: an undecided need and a
// medium-confidence inference, never a fact or a guessed secret name.
func TestPostgresDriverManifests(t *testing.T) {
	const driverAssumption = "PostgreSQL driver found in a package manifest: verify that production uses PostgreSQL, find the variables the app reads its connection from, and choose provision or reference; a driver does not establish a need for a new database."
	cases := []struct {
		name     string
		manifest string
		content  string
		wantLine int // 0: no driver inference
	}{
		{"python-psycopg-extras", "pyproject.toml", "[project]\ndependencies = [\n  \"django>=5\",\n  \"psycopg[c,pool]==3.3.4\",\n]\n", 4},
		{"python-psycopg2-binary", "requirements.txt", "Django==4.2\npsycopg2-binary==2.9.9\n", 2},
		{"python-asyncpg-poetry", "pyproject.toml", "[tool.poetry.dependencies]\nasyncpg = \"^0.29\"\n", 2},
		{"python-commented-out", "requirements.txt", "Django==4.2\n# psycopg==3.2\n", 0},
		{"python-sibling-package-only", "pyproject.toml", "[project]\ndependencies = [\"psycopg-pool==3.2\"]\n", 0},
		{"go-pgx-major-version", "go.mod", "module x\n\nrequire (\n\tgithub.com/jackc/pgx/v5 v5.11.0\n)\n", 4},
		{"go-lib-pq-single-line", "go.mod", "module x\n\nrequire github.com/lib/pq v1.12.3\n", 3},
		{"go-gorm-postgres-driver", "go.mod", "module x\n\nrequire (\n\tgorm.io/driver/postgres v1.6.0\n\tgorm.io/gorm v1.31.0\n)\n", 4},
		{"go-indirect-only", "go.mod", "module x\n\nrequire (\n\tgithub.com/jackc/pgx/v5 v5.11.0 // indirect\n)\n", 0},
		{"go-replace-only", "go.mod", "module x\n\nreplace github.com/lib/pq v1.10.0 => ../pq\n", 0},
		{"go-replace-block-only", "go.mod", "module x\n\nreplace (\n\tgithub.com/lib/pq v1.10.0 => ../pq\n)\n", 0},
		{"go-similar-module-path", "go.mod", "module x\n\nrequire github.com/jackc/pgxlisten v0.0.1\n", 0},
		{"rust-tokio-postgres", "Cargo.toml", "[package]\nname = \"x\"\n\n[dependencies]\ntokio-postgres = { version = \"0.7\" }\n", 5},
		{"rust-dependency-table", "Cargo.toml", "[package]\nname = \"x\"\n\n[dependencies.tokio-postgres]\nversion = \"0.7\"\n", 4},
		{"rust-workspace-dependency", "Cargo.toml", "[package]\nname = \"x\"\n\n[dependencies]\ntokio-postgres.workspace = true\n", 5},
		{"rust-unrelated-crate", "Cargo.toml", "[dependencies]\ntokio-postgres-rustls = \"0.12\"\n", 0},
		{"maven-postgresql", "pom.xml", "<project>\n  <dependency>\n    <groupId>org.postgresql</groupId>\n    <artifactId>postgresql</artifactId>\n  </dependency>\n</project>\n", 3},
		{"gradle-postgresql", "build.gradle", "dependencies {\n    runtimeOnly 'org.postgresql:postgresql:42.7.4'\n}\n", 2},
		{"gradle-kotlin-postgresql", "build.gradle.kts", "dependencies {\n    runtimeOnly(\"org.postgresql:postgresql\")\n}\n", 2},
		{"gradle-commented-out", "build.gradle", "dependencies {\n    // runtimeOnly 'org.postgresql:postgresql:42.7.4'\n}\n", 0},
		{"maven-commented-out", "pom.xml", "<project>\n  <!-- <groupId>org.postgresql</groupId> -->\n</project>\n", 0},
		{"rails-pg", "Gemfile", "gem 'rails', '7.2.3'\ngem 'pg'\n", 2},
		{"ruby-commented-out", "Gemfile", "gem 'rails', '7.2.3'\n# gem 'pg'\ngem 'sqlite3'\n", 0},
		{"elixir-postgrex-alone", "mix.exs", "defp deps do\n  [{:postgrex, \">= 0.0.0\"}]\nend\n", 2},
		{"elixir-commented-out", "mix.exs", "defp deps do\n  [\n    # {:postgrex, \">= 0.0.0\"},\n    {:ecto_sqlite3, \"~> 0.17\"}\n  ]\nend\n", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFile(t, dir, "Dockerfile", "FROM x\nEXPOSE 8000\n")
			writeFile(t, dir, tc.manifest, tc.content)
			res, err := Dir(dir)
			if err != nil {
				t.Fatal(err)
			}
			p := res.Profile
			var need *profile.Need
			for i := range p.Needs {
				if p.Needs[i].Capability == "postgres" {
					need = &p.Needs[i]
				}
			}
			var driver *profile.Inference
			for i := range p.Inferences {
				if p.Inferences[i].ID == "postgres-driver-manifest" {
					driver = &p.Inferences[i]
				}
			}
			if tc.wantLine == 0 {
				if need != nil || driver != nil {
					t.Fatalf("must not infer postgres: need=%v inference=%v", need, driver)
				}
				return
			}
			if need == nil || need.Mode != "undecided" {
				t.Fatalf("want an undecided postgres need, got %+v", p.Needs)
			}
			if len(need.Evidence) != 1 || need.Evidence[0] != (profile.Evidence{File: tc.manifest, Line: tc.wantLine}) {
				t.Fatalf("need must cite %s:%d, got %+v", tc.manifest, tc.wantLine, need.Evidence)
			}
			if driver == nil || driver.Confidence != "medium" {
				t.Fatalf("want a medium-confidence postgres-driver-manifest inference, got %+v", p.Inferences)
			}
			if !strings.Contains(driver.Reasoning, "other database engines") || !strings.Contains(driver.Reasoning, "dev-only") {
				t.Fatalf("driver reasoning must say the app may use another engine and the dependency may be dev-only: %q", driver.Reasoning)
			}
			for _, inf := range p.Inferences {
				if inf.ID == "postgres-manifest" {
					t.Fatal("a driver alone must not claim a DATABASE_URL-shaped connection")
				}
			}
			var assumption string
			for _, a := range p.Assumptions {
				if a.ID == "postgres-mode" {
					assumption = a.Statement
				}
			}
			if assumption != driverAssumption {
				t.Fatalf("postgres-mode must describe the driver evidence, got %q", assumption)
			}
			for _, s := range p.Secrets {
				if s.Name == "DATABASE_URL" {
					t.Fatal("a driver does not name its connection variable; DATABASE_URL must not be guessed")
				}
			}
			for _, f := range p.Facts {
				if strings.Contains(strings.ToLower(f.Statement), "postgres") {
					t.Fatalf("manifest markers must not become facts: %q", f.Statement)
				}
			}
			out, err := yaml.Marshal(p)
			if err != nil {
				t.Fatal(err)
			}
			if err := schemas.ValidateYAML("app-profile", out); err != nil {
				t.Fatalf("draft profile violates the schema: %v\n%s", err, out)
			}
		})
	}
}

// Stronger postgres evidence wins over a bare driver: a direct env read, a
// quoted "DATABASE_URL" literal, a DATABASE_URL-shaped manifest marker, or a
// postgres image in the root compose file (listmonk's shape).
func TestPostgresDriverYieldsToStrongerEvidence(t *testing.T) {
	cases := []struct {
		name  string
		files map[string]string
		want  string // the inference that must carry the postgres need; "" for a fact
	}{
		{
			name: "direct-env-read",
			files: map[string]string{
				"go.mod":  "module x\n\nrequire github.com/jackc/pgx/v5 v5.11.0\n",
				"main.go": `url := os.Getenv("DATABASE_URL")`,
			},
		},
		{
			name: "database-url-literal",
			files: map[string]string{
				"go.mod":    "module x\n\nrequire github.com/jackc/pgx/v5 v5.11.0\n",
				"config.go": `cfg.Load("DATABASE_URL")`,
			},
			want: "postgres-indirect",
		},
		{
			name: "activerecord-and-pg",
			files: map[string]string{
				"Gemfile": "gem \"activerecord\", \"~> 7.0\"\ngem \"pg\", \"~> 1.5\"\n",
			},
			want: "postgres-manifest",
		},
		{
			name: "compose-postgres-image",
			files: map[string]string{
				"go.mod":             "module x\n\nrequire github.com/lib/pq v1.12.3\n",
				"docker-compose.yml": "services:\n  app:\n    build: .\n  db:\n    image: postgres:17-alpine\n",
			},
			want: "compose-postgres",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFile(t, dir, "Dockerfile", "FROM x\nEXPOSE 8000\n")
			for name, content := range tc.files {
				writeFile(t, dir, name, content)
			}
			res, err := Dir(dir)
			if err != nil {
				t.Fatal(err)
			}
			needs := 0
			for _, n := range res.Profile.Needs {
				if n.Capability == "postgres" {
					needs++
				}
			}
			if needs != 1 {
				t.Fatalf("want exactly one postgres need, got %d", needs)
			}
			var got []string
			for _, inf := range res.Profile.Inferences {
				got = append(got, inf.ID)
				if inf.ID == "postgres-driver-manifest" {
					t.Fatal("stronger postgres evidence must win over the driver inference")
				}
			}
			if tc.want != "" && !slices.Contains(got, tc.want) {
				t.Fatalf("want inference %q, got %v", tc.want, got)
			}
		})
	}
}

func TestComposeImagesBecomeInferencesAndUnsupported(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "Dockerfile", "FROM x\nEXPOSE 8080\n")
	writeFile(t, dir, "docker-compose.yml", `services:
  web:
    build: .
    ports:
      - "8080:8080"
  db:
    image: postgres:16
  cache:
    image: redis:7
  broker:
    image: rabbitmq:3
  blobs:
    image: minio/minio:latest
  legacy:
    image: mysql:8
`)
	res, err := Dir(dir)
	if err != nil {
		t.Fatal(err)
	}

	needCaps := map[string]bool{}
	for _, n := range res.Profile.Needs {
		needCaps[n.Capability] = true
		if n.Capability == "postgres" || n.Capability == "object-storage" {
			if n.Mode != "undecided" {
				t.Fatalf("%s need must be undecided, got %q", n.Capability, n.Mode)
			}
			if len(n.Evidence) == 0 || n.Evidence[0].File != "docker-compose.yml" {
				t.Fatalf("%s evidence should point at compose file, got %+v", n.Capability, n.Evidence)
			}
		}
	}
	if !needCaps["redis"] {
		t.Error("redis compose image must create an undecided redis need")
	}
	if !needCaps["postgres"] {
		t.Error("postgres compose image must create an undecided postgres need")
	}
	if !needCaps["object-storage"] {
		t.Error("minio compose image must create an undecided object-storage need")
	}

	infIDs := map[string]bool{}
	for _, inf := range res.Profile.Inferences {
		infIDs[inf.ID] = true
		if strings.HasPrefix(inf.ID, "compose-") && inf.Confidence != "medium" {
			t.Errorf("%s confidence want medium, got %s", inf.ID, inf.Confidence)
		}
	}
	if !infIDs["compose-postgres"] || !infIDs["compose-object-storage"] {
		t.Errorf("missing compose inferences: %+v", infIDs)
	}

	unsup := map[string]bool{}
	for _, u := range res.Profile.Unsupported {
		unsup[u.Capability] = true
		if len(u.Evidence) == 0 || u.Evidence[0].File != "docker-compose.yml" {
			t.Errorf("%s unsupported evidence want compose file, got %+v", u.Capability, u.Evidence)
		}
	}
	for _, cap := range []string{"queues", "non-postgres-database"} {
		if !unsup[cap] {
			t.Errorf("compose image should surface unsupported %s", cap)
		}
	}

	// app build: . service must not invent a datastore from itself
	for _, inf := range res.Profile.Inferences {
		if strings.Contains(inf.Statement, `service "web"`) {
			t.Errorf("build:. web service must not map as a datastore inference: %s", inf.Statement)
		}
	}
}

func TestComposeDedupesWithEnvPostgres(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "Dockerfile", "FROM x\nEXPOSE 8080\n")
	writeFile(t, dir, "main.go", `package main; import "os"; var _ = os.Getenv("DATABASE_URL")`)
	writeFile(t, dir, "compose.yaml", `services:
  db:
    image: postgres:16
`)
	res, err := Dir(dir)
	if err != nil {
		t.Fatal(err)
	}
	postgresNeeds := 0
	for _, n := range res.Profile.Needs {
		if n.Capability == "postgres" {
			postgresNeeds++
		}
	}
	if postgresNeeds != 1 {
		t.Fatalf("env+compose must dedupe to one postgres need, got %d", postgresNeeds)
	}
	for _, inf := range res.Profile.Inferences {
		if inf.ID == "compose-postgres" {
			t.Error("compose postgres inference must not fire when env already established the need")
		}
	}
}

func TestComposeImageNameStripsRegistryAndTag(t *testing.T) {
	cases := map[string]string{
		"postgres:16":                 "postgres",
		"postgis/postgis:15-3.4":      "postgis",
		"redis:7-alpine":              "redis",
		"valkey/valkey:8":             "valkey",
		"docker.io/library/mongo:6":   "mongo",
		"minio/minio@sha256:deadbeef": "minio",
	}
	for in, want := range cases {
		if got := composeImageName(in); got != want {
			t.Errorf("composeImageName(%q)=%q want %q", in, got, want)
		}
	}
}

func TestComposeParsesFourSpaceIndent(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "Dockerfile", "FROM x\nEXPOSE 8080\n")
	writeFile(t, dir, "docker-compose.yml", "services:\n    db:\n        image: postgres:16\n")
	res, err := Dir(dir)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, n := range res.Profile.Needs {
		if n.Capability != "postgres" {
			continue
		}
		found = true
		if len(n.Evidence) == 0 || n.Evidence[0].File != "docker-compose.yml" || n.Evidence[0].Line != 3 {
			t.Fatalf("want compose image line 3, got %+v", n.Evidence)
		}
	}
	if !found {
		t.Fatal("4-space compose must still yield a postgres need")
	}
}

func TestComposeDedupesWithQuotedDatabaseURLLiteral(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "Dockerfile", "FROM x\nEXPOSE 4000\n")
	writeFile(t, dir, "runtime.exs", `db = get_var_from_path_or_env(dir, "DATABASE_URL")`)
	writeFile(t, dir, "docker-compose.yml", `services:
  db:
    image: postgres:16
`)
	res, err := Dir(dir)
	if err != nil {
		t.Fatal(err)
	}
	postgresNeeds, postgresModes := 0, 0
	for _, n := range res.Profile.Needs {
		if n.Capability == "postgres" {
			postgresNeeds++
		}
	}
	for _, a := range res.Profile.Assumptions {
		if a.ID == "postgres-mode" {
			postgresModes++
		}
	}
	if postgresNeeds != 1 {
		t.Fatalf("quoted DATABASE_URL + compose must dedupe to one postgres need, got %d", postgresNeeds)
	}
	if postgresModes != 1 {
		t.Fatalf("postgres-mode assumption must not duplicate, got %d", postgresModes)
	}
	for _, inf := range res.Profile.Inferences {
		if inf.ID == "compose-postgres" {
			t.Error("compose postgres inference must not fire when quoted DATABASE_URL already established the need")
		}
	}
}

func TestRedisEnvAndComposeCreateOneNeed(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "Dockerfile", "FROM x\nEXPOSE 8080\n")
	writeFile(t, dir, "app.js", `const r = process.env.REDIS_URL;`)
	writeFile(t, dir, "docker-compose.yml", "services:\n  cache:\n    image: redis:7\n")
	res, err := Dir(dir)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, n := range res.Profile.Needs {
		if n.Capability == "redis" {
			count++
			if n.Mode != "undecided" || len(n.Evidence) == 0 {
				t.Fatalf("bad Redis need: %+v", n)
			}
		}
	}
	if count != 1 || len(res.Profile.Unsupported) != 0 {
		t.Fatalf("needs=%+v unsupported=%+v", res.Profile.Needs, res.Profile.Unsupported)
	}
}

func TestProcfileExpandsProcessRoles(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "Dockerfile", "FROM x\nEXPOSE 3000\n")
	writeFile(t, dir, "Procfile", "web: bundle exec puma\nworker: bundle exec sidekiq\n")
	res, err := Dir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Profile.Services) != 2 {
		t.Fatalf("expected web+worker services from Procfile, got %+v", res.Profile.Services)
	}
	byName := map[string]profile.Service{}
	for _, s := range res.Profile.Services {
		byName[s.Name] = s
	}
	web, ok := byName["web"]
	if !ok || web.Kind != "http" || web.Port != 3000 || web.Dockerfile != "Dockerfile" {
		t.Fatalf("web service: %+v", web)
	}
	worker, ok := byName["worker"]
	if !ok || worker.Kind != "worker" || worker.Dockerfile != "Dockerfile" {
		t.Fatalf("worker service: %+v", worker)
	}
	if len(web.Command) != 0 || len(worker.Command) != 0 {
		t.Fatalf("Procfile commands must not become container args, web=%v worker=%v", web.Command, worker.Command)
	}
	inferred := false
	for _, inf := range res.Profile.Inferences {
		if inf.ID == "kind-worker" && inf.Confidence == "medium" {
			inferred = true
		}
	}
	if !inferred {
		t.Fatal("expected medium-confidence worker-role inference")
	}
	named := false
	for _, a := range res.Profile.Assumptions {
		if a.ID == "workload-roles" && strings.Contains(a.Statement, "web") && strings.Contains(a.Statement, "worker") {
			named = true
		}
	}
	if !named {
		t.Fatal("workload-roles assumption must name Procfile entries")
	}
	for _, q := range res.Questions {
		if strings.Contains(q, "Procfile") && strings.Contains(q, "worker") {
			return
		}
	}
	t.Fatal("open questions must name discovered Procfile processes")
}

func TestProcfileDevUsedWhenProcfileMissing(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "Dockerfile", "FROM x\nEXPOSE 8080\n")
	writeFile(t, dir, "Procfile.dev", "web: npm start\nclock: bundle exec clockwork\n")
	res, err := Dir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Profile.Services) != 2 {
		t.Fatalf("Procfile.dev should expand roles, got %+v", res.Profile.Services)
	}
	foundClock := false
	for _, s := range res.Profile.Services {
		if s.Name == "clock" && s.Kind == "worker" {
			foundClock = true
		}
		if len(s.Command) != 0 {
			t.Fatalf("Procfile.dev command must not become container args: %+v", s.Command)
		}
	}
	if !foundClock {
		t.Fatalf("clock process missing: %+v", res.Profile.Services)
	}
	devNoted := false
	for _, f := range res.Profile.Facts {
		if strings.Contains(f.Statement, "dev process file") && strings.Contains(f.Statement, "confirm these roles exist in production") {
			devNoted = true
		}
	}
	if !devNoted {
		t.Fatal("Procfile.dev facts must say it is a dev process file")
	}
	assumed := false
	for _, a := range res.Profile.Assumptions {
		if a.ID == "workload-roles" && strings.Contains(a.Statement, "dev process file") {
			assumed = true
		}
	}
	if !assumed {
		t.Fatal("Procfile.dev workload-roles assumption must say it is a dev process file")
	}
}

func TestProcfileIgnoresReleaseAndMigrate(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "Dockerfile", "FROM x\nEXPOSE 8080\n")
	writeFile(t, dir, "Procfile", "web: bundle exec puma\nrelease: rake db:migrate\nmigrate: python manage.py migrate\nworker: bundle exec sidekiq\n")
	res, err := Dir(dir)
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]profile.Service{}
	for _, s := range res.Profile.Services {
		byName[s.Name] = s
	}
	if _, ok := byName["release"]; ok {
		t.Fatal("release process must not become a service")
	}
	if _, ok := byName["migrate"]; ok {
		t.Fatal("migrate process must not become a service")
	}
	if byName["web"].Kind != "http" || byName["worker"].Kind != "worker" {
		t.Fatalf("expected web+worker, got %+v", res.Profile.Services)
	}
	if len(res.Profile.Services) != 2 {
		t.Fatalf("expected only web+worker, got %+v", res.Profile.Services)
	}
}

func TestProductionProcfileTakesPrecedence(t *testing.T) {
	for _, production := range []string{"", "# no production roles\n", "web: sh -c 'run app'\n", "release: rake db:migrate\n"} {
		t.Run(production, func(t *testing.T) {
			dir := t.TempDir()
			writeFile(t, dir, "Dockerfile", "FROM x\nEXPOSE 8080\n")
			writeFile(t, dir, "Procfile", production)
			writeFile(t, dir, "Procfile.dev", "web: npm start\nwatcher: npm run watch\n")
			res, err := Dir(dir)
			if err != nil {
				t.Fatal(err)
			}
			for _, s := range res.Profile.Services {
				if s.Name == "watcher" || len(s.Command) != 0 {
					t.Fatalf("development role or command leaked into draft: %+v", s)
				}
			}
			for _, fact := range res.Profile.Facts {
				for _, ev := range fact.Evidence {
					if ev.File == "Procfile.dev" {
						t.Fatalf("production Procfile present, but used development evidence: %+v", fact)
					}
				}
			}
		})
	}
}
