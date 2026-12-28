package main

import (
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// doctorLine returns the line of one check, such as "ok    project: ...".
func doctorLine(t *testing.T, result cliResult, check string) string {
	t.Helper()
	var found []string
	for _, line := range strings.Split(result.stdout, "\n") {
		if len(line) > 6 && strings.HasPrefix(line[6:], check+": ") {
			found = append(found, line)
		}
	}
	if len(found) != 1 {
		t.Fatalf("%d lines for %s, want 1\nstdout: %s\nstderr: %s", len(found), check, result.stdout, result.stderr)
	}
	return found[0]
}

func checkDoctorLine(t *testing.T, result cliResult, check, status string, contains ...string) {
	t.Helper()
	line := doctorLine(t, result, check)
	if !strings.HasPrefix(line, status+" ") {
		t.Errorf("%s: got %q, want status %s", check, line, status)
	}
	for _, want := range contains {
		if !strings.Contains(line, want) {
			t.Errorf("%s: got %q, want it to contain %q", check, line, want)
		}
	}
}

func checkExit(t *testing.T, result cliResult, want int) {
	t.Helper()
	if result.exitCode != want {
		t.Errorf("exit %d, want %d\nstdout: %s\nstderr: %s", result.exitCode, want, result.stdout, result.stderr)
	}
}

// doctor runs the command in sessions where PostgreSQL refuses every write, so
// each test also checks that it changes nothing.
func (db testDB) doctor(env []string, args ...string) cliResult {
	db.t.Helper()
	parsed, err := url.Parse(strings.TrimPrefix(db.env[0], "MEMORY_DATABASE_URL="))
	if err != nil {
		db.t.Fatal(err)
	}
	query := parsed.Query()
	query.Set("default_transaction_read_only", "on")
	parsed.RawQuery = query.Encode()
	return runCLI(db.t, append([]string{"MEMORY_DATABASE_URL=" + parsed.String()}, env...), append([]string{"doctor"}, args...)...)
}

func TestDoctorDatabaseProblems(t *testing.T) {
	t.Parallel()
	if result := runCLI(t, nil, "doctor"); result.exitCode != 1 || !strings.Contains(result.stderr, "doctor requires --project") {
		t.Errorf("no project: exit %d, stderr %q", result.exitCode, result.stderr)
	}

	for name, tc := range map[string]struct{ url, want string }{
		"not set":        {"", "set MEMORY_DATABASE_URL"},
		"not reachable":  {"postgres://user:s3cret@127.0.0.1:1/memory", "check that PostgreSQL is running"},
		"not valid":      {"postgres://user:s3cret@127.0.0.1:port/memory", "the database URL is not valid"},
		"slash password": {"postgres://user:x/s3cret@127.0.0.1/memory", "the database URL is not valid"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			env := []string{"MEMORY_EMBEDDING_COMMAND=" + fakeEmbedder(3)}
			if tc.url != "" {
				env = append(env, "MEMORY_DATABASE_URL="+tc.url)
			}
			result := runCLI(t, env, "doctor", "--project", "demo", "--embedding-model", "fake")
			checkExit(t, result, 1)
			checkDoctorLine(t, result, "database", "fail", tc.want)
			checkDoctorLine(t, result, "project", "skip")
			checkDoctorLine(t, result, "embeddings", "skip")
			// The other parts are still checked.
			checkDoctorLine(t, result, "embedder", "ok", "vector size 3")
			if strings.Contains(result.stdout+result.stderr, "s3cret") {
				t.Errorf("the password is in the output\nstdout: %s\nstderr: %s", result.stdout, result.stderr)
			}
		})
	}
}

func TestDoctorAgentCommands(t *testing.T) {
	t.Parallel()
	bin := t.TempDir()
	writeFile(t, filepath.Join(bin, "memoryctl"), "#!/bin/sh\n")
	if err := os.Chmod(filepath.Join(bin, "memoryctl"), 0o755); err != nil {
		t.Fatal(err)
	}
	onPath := "PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH")
	const dbURL = "postgres://user:s3cret@127.0.0.1:1/memory"

	check := func(result cliResult, want ...string) {
		t.Helper()
		for _, line := range want {
			if !strings.Contains(result.stdout, line+"\n") {
				t.Errorf("missing line %q in:\n%s", line, result.stdout)
			}
		}
		if strings.Contains(result.stdout+result.stderr, "s3cret") {
			t.Errorf("the password is in the output:\n%s%s", result.stdout, result.stderr)
		}
	}

	check(runCLI(t, []string{onPath, "MEMORY_DATABASE_URL=" + dbURL}, "doctor", "--project", "acme-api"),
		`  claude mcp add memoryctl -- memoryctl mcp --project acme-api`,
		`  codex mcp add memoryctl --env "MEMORY_DATABASE_URL=$MEMORY_DATABASE_URL" -- memoryctl mcp --project acme-api`)

	check(runCLI(t, []string{onPath, "MEMORY_EMBEDDING_COMMAND=" + fakeEmbedder(3), "MEMORY_EMBEDDING_DIMENSIONS=3"},
		"doctor", "--project", "it's mine", "--embedding-model", "fake", "--db", dbURL),
		`(first set MEMORY_DATABASE_URL to the URL you passed with --db)`,
		`  claude mcp add memoryctl -- memoryctl mcp --project 'it'\''s mine' --embedding-model fake`,
		`  codex mcp add memoryctl --env "MEMORY_DATABASE_URL=$MEMORY_DATABASE_URL" --env "MEMORY_EMBEDDING_COMMAND=$MEMORY_EMBEDDING_COMMAND" --env "MEMORY_EMBEDDING_DIMENSIONS=$MEMORY_EMBEDDING_DIMENSIONS" -- memoryctl mcp --project 'it'\''s mine' --embedding-model fake`)

	// Without the command, mcp --embedding-model does not start.
	check(runCLI(t, []string{onPath}, "doctor", "--project", "acme-api", "--embedding-model", "fake"),
		`  claude mcp add memoryctl -- memoryctl mcp --project acme-api`)

	// Not on PATH: the path of the binary that is running.
	result := runCLI(t, []string{"PATH=" + t.TempDir()}, "doctor", "--project", "acme-api")
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	check(result, "  claude mcp add memoryctl -- "+shellQuote(executable)+" mcp --project acme-api")
}

func TestIntegrationDoctorMissingSchema(t *testing.T) {
	t.Parallel()
	databaseURL, _ := newTestDatabase(t)
	db := testDB{t: t, env: []string{"MEMORY_DATABASE_URL=" + databaseURL}}
	result := db.doctor(nil, "--project", "demo")
	checkExit(t, result, 1)
	checkDoctorLine(t, result, "database", "fail", "connected, but "+noSchemaMessage)
	checkDoctorLine(t, result, "project", "skip")

	db.ok("init")
	result = db.doctor(nil, "--project", "demo")
	checkExit(t, result, 0)
	checkDoctorLine(t, result, "database", "ok")
	checkDoctorLine(t, result, "project", "ok", `"demo" has no items yet`)
	checkDoctorLine(t, result, "embeddings", "ok", "none; they are optional")
	checkDoctorLine(t, result, "embedder", "ok", "not configured")
}

func TestIntegrationDoctorProject(t *testing.T) {
	t.Parallel()
	db := requireDB(t)
	project := uniqueProject(t)
	db.create("note", "--project", project, "--title", "One")

	result := db.doctor(nil, "--project", project)
	checkExit(t, result, 0)
	checkDoctorLine(t, result, "project", "ok", `has 1 item`)

	typo := strings.ToUpper(project)
	result = db.doctor(nil, "--project", typo)
	checkExit(t, result, 0)
	checkDoctorLine(t, result, "project", "warn", `"`+typo+`" has no items; similar keys in this database: "`+project+`" (1 item)`)
}

func TestIntegrationDoctorEmbeddings(t *testing.T) {
	t.Parallel()
	db := requireDB(t)
	project := uniqueProject(t)
	embedder := []string{"MEMORY_EMBEDDING_COMMAND=" + fakeEmbedder(3)}
	sync := "memoryctl embed-sync --project " + project + " --all --provider command --model fake"
	doctor := func(label string) cliResult {
		t.Helper()
		result := db.doctor(embedder, "--project", project, "--embedding-model", label)
		checkExit(t, result, 0) // stale embeddings are only a warning
		return result
	}

	checkDoctorLine(t, doctor("fake"), "embeddings", "ok", "no items to embed")

	db.create("note", "--project", project, "--title", "First")
	checkDoctorLine(t, doctor("fake"), "embeddings", "warn", "none yet; run: "+sync)

	// Only the label matters here, and fakeEmbedder cannot embed two texts at once.
	syncArgs := []string{"embed-sync", "--project", project, "--all", "--provider", "hash", "--model", "fake"}
	db.ok(syncArgs...)
	checkDoctorLine(t, doctor("fake"), "embeddings", "ok", `up to date for "fake"`, `"fake" (1 item)`)

	db.create("note", "--project", project, "--title", "Second")
	checkDoctorLine(t, doctor("fake"), "embeddings", "warn", "missing or outdated for 1 of 2 items", "run: "+sync)

	db.ok(syncArgs...)
	checkDoctorLine(t, doctor("fake"), "embeddings", "ok")
	checkDoctorLine(t, doctor("fkae"), "embeddings", "warn", `none with the label "fkae"`, `"fake" (2 items)`, "pass one of those")

	result := db.doctor(embedder, "--project", project)
	checkExit(t, result, 0)
	checkDoctorLine(t, result, "embeddings", "ok", `labels in use: "fake" (2 items)`)
	checkDoctorLine(t, result, "embedder", "skip")
}

func TestIntegrationDoctorEmbedder(t *testing.T) {
	t.Parallel()
	db := requireDB(t)
	run := func(env ...string) cliResult {
		t.Helper()
		return db.doctor(env, "--project", uniqueProject(t), "--embedding-model", "fake")
	}

	result := run("MEMORY_EMBEDDING_COMMAND=" + fakeEmbedder(3))
	checkExit(t, result, 0)
	checkDoctorLine(t, result, "embedder", "ok", "vector size 3")

	result = run()
	checkExit(t, result, 0)
	checkDoctorLine(t, result, "embedder", "warn", "MEMORY_EMBEDDING_COMMAND is not set")

	for name, tc := range map[string]struct {
		env  []string
		want string
	}{
		"fails":            {[]string{"MEMORY_EMBEDDING_COMMAND=printf 'no\\nserver' >&2; exit 3"}, "exit status 3 (no server)"},
		"empty vector":     {[]string{`MEMORY_EMBEDDING_COMMAND=cat >/dev/null; echo '{"vectors":[[]]}'`}, "returned an empty vector"},
		"wrong dimensions": {[]string{"MEMORY_EMBEDDING_COMMAND=" + fakeEmbedder(3), "MEMORY_EMBEDDING_DIMENSIONS=4"}, "dimension 3, expected 4"},
	} {
		t.Run(name, func(t *testing.T) {
			result := run(tc.env...)
			checkExit(t, result, 1)
			checkDoctorLine(t, result, "embedder", "fail", tc.want)
		})
	}
}

func TestSimilarKeys(t *testing.T) {
	t.Parallel()
	projects := map[string]int{"acme-api": 1, "acme_web": 1, "billing": 1, "api": 1, "x": 1}
	for key, want := range map[string][]string{
		"acme-api": {"api"}, // not itself
		"Acme API": {"acme-api", "api"},
		"acme-ap":  {"acme-api"},
		"amce-api": {"acme-api", "api"},
		"acme":     {"acme-api", "acme_web"},
		"biling":   {"billing"},
		"memory":   nil,
	} {
		if got := similarKeys(key, projects); !slices.Equal(got, want) {
			t.Errorf("%q: got %q, want %q", key, got, want)
		}
	}
}
