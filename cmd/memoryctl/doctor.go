package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5/pgconn"

	projectmemory "github.com/nunseik/memoryctl/internal/memory"
)

// doctor checks the setup for one project and prints one line per check. It
// only reads from the database.
type doctor struct {
	out            io.Writer
	projectKey     string
	embeddingModel string
	failures       int
}

// runDoctor gives each step its own timeout, so that a database that does not
// answer leaves time to check the embedder.
func runDoctor(ctx context.Context, args []string) error {
	fs := newFlagSet("doctor")
	projectKey := fs.String("project", "", "project key")
	embeddingModel := fs.String("embedding-model", "", "label the project was embedded with, as in memoryctl mcp; checks that the embeddings are up to date and that the embedder works")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*projectKey) == "" {
		return errors.New("doctor requires --project")
	}

	d := &doctor{out: os.Stdout, projectKey: *projectKey, embeddingModel: *embeddingModel}
	d.checkStore(ctx)
	d.checkEmbedder(ctx)
	d.printAgentCommands()
	if d.failures > 0 {
		return fmt.Errorf("doctor: %s failed", plural(d.failures, "check"))
	}
	return nil
}

func (d *doctor) report(status, check, format string, args ...any) {
	if status == "fail" {
		d.failures++
	}
	for i, arg := range args {
		// Errors from PostgreSQL and the embedder can span lines.
		if err, ok := arg.(error); ok {
			args[i] = strings.Join(strings.Fields(err.Error()), " ")
		}
	}
	fmt.Fprintf(d.out, "%-4s  %s: %s\n", status, check, fmt.Sprintf(format, args...))
}

func (d *doctor) checkStore(ctx context.Context) {
	connectCtx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	store, err := openStore(connectCtx)
	if err != nil {
		d.report("fail", "database", "%v", connectionProblem(err))
		d.skipStoreChecks()
		return
	}
	defer store.Close()

	projects, err := store.CountItemsByProject(connectCtx)
	if err != nil {
		d.report("fail", "database", "connected, but %v", projectmemory.ExplainMissingSchema(err))
		d.skipStoreChecks()
		return
	}
	d.report("ok", "database", "connected, and the schema exists")

	d.checkProject(projects)
	d.checkEmbeddings(ctx, store, projects[d.projectKey])
}

func (d *doctor) skipStoreChecks() {
	d.report("skip", "project", "needs the database")
	d.report("skip", "embeddings", "needs the database")
}

// connectionProblem describes why openStore failed, without the password.
func connectionProblem(err error) error {
	if errors.Is(err, projectmemory.ErrNoDatabaseURL) {
		return err
	}
	// The error quotes the URL, and in one that does not parse the password
	// cannot be found reliably to hide it.
	var parseErr *pgconn.ParseConfigError
	if errors.As(err, &parseErr) {
		return errors.New("the database URL is not valid: it must look like postgres://user:password@host:5432/database, with special characters in the password percent-encoded")
	}
	return fmt.Errorf("%w; check that PostgreSQL is running and that MEMORY_DATABASE_URL (or --db) points to it", err)
}

func (d *doctor) checkProject(projects map[string]int) {
	if count := projects[d.projectKey]; count > 0 {
		d.report("ok", "project", "%q has %s", d.projectKey, plural(count, "item"))
		return
	}
	if similar := similarKeys(d.projectKey, projects); len(similar) > 0 {
		for i, key := range similar {
			similar[i] = fmt.Sprintf("%q (%s)", key, plural(projects[key], "item"))
		}
		d.report("warn", "project", "%q has no items; similar keys in this database: %s", d.projectKey, strings.Join(similar, ", "))
		return
	}
	d.report("ok", "project", "%q has no items yet, and no other project here has a similar key", d.projectKey)
}

func (d *doctor) checkEmbeddings(ctx context.Context, store *projectmemory.Store, itemCount int) {
	labelCtx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	labels, err := store.ListEmbeddingLabels(labelCtx, d.projectKey)
	if err != nil {
		d.report("fail", "embeddings", "%v", projectmemory.ExplainMissingSchema(err))
		return
	}
	inUse := make([]string, 0, len(labels))
	hasLabel := false
	for _, label := range labels {
		inUse = append(inUse, fmt.Sprintf("%q (%s)", label.Model, plural(label.Items, "item")))
		hasLabel = hasLabel || label.Model == d.embeddingModel
	}
	labelList := strings.Join(inUse, ", ")

	if d.embeddingModel == "" {
		if len(labels) == 0 {
			d.report("ok", "embeddings", "none; they are optional, for semantic search")
			return
		}
		d.report("ok", "embeddings", "labels in use: %s; pass --embedding-model to check that they are up to date", labelList)
		return
	}
	if itemCount == 0 {
		d.report("ok", "embeddings", "no items to embed")
		return
	}

	outdated, err := store.CountItemsToSync(ctx, d.projectKey, d.embeddingModel, commandTimeout)
	if err != nil {
		d.report("fail", "embeddings", "%v", projectmemory.ExplainMissingSchema(err))
		return
	}
	sync := fmt.Sprintf("memoryctl embed-sync --project %s --all --provider command --model %s", shellQuote(d.projectKey), shellQuote(d.embeddingModel))
	switch {
	case outdated == 0:
		d.report("ok", "embeddings", "up to date for %q; labels in use: %s", d.embeddingModel, labelList)
	case len(labels) > 0 && !hasLabel:
		// Likely a typo in the label: embed-sync would replace good embeddings.
		d.report("warn", "embeddings", "none with the label %q; labels in use: %s; pass one of those, or replace them with: %s", d.embeddingModel, labelList, sync)
	case len(labels) == 0:
		d.report("warn", "embeddings", "none yet; run: %s", sync)
	default:
		d.report("warn", "embeddings", "missing or outdated for %d of %s, which semantic search can miss; labels in use: %s; run: %s", outdated, plural(itemCount, "item"), labelList, sync)
	}
}

func embeddingCommandSet() bool {
	return strings.TrimSpace(os.Getenv("MEMORY_EMBEDDING_COMMAND")) != ""
}

func (d *doctor) checkEmbedder(ctx context.Context) {
	switch {
	case !embeddingCommandSet() && d.embeddingModel == "":
		d.report("ok", "embedder", "not configured; it is optional, for semantic search")
		return
	case !embeddingCommandSet():
		d.report("warn", "embedder", "MEMORY_EMBEDDING_COMMAND is not set, and memoryctl mcp --embedding-model needs it")
		return
	case d.embeddingModel == "":
		d.report("skip", "embedder", "pass --embedding-model to test MEMORY_EMBEDDING_COMMAND")
		return
	}

	embedder, err := projectmemory.NewEmbedder("command", "", d.embeddingModel)
	if err != nil {
		d.report("fail", "embedder", "%v", err)
		return
	}
	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	start := time.Now()
	vectors, err := embedder.Embed(ctx, []string{"memoryctl doctor"}, projectmemory.EmbeddingQuery)
	elapsed := time.Since(start)
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		d.report("fail", "embedder", "MEMORY_EMBEDDING_COMMAND took longer than %s", commandTimeout)
	case err != nil:
		d.report("fail", "embedder", "%v; check MEMORY_EMBEDDING_COMMAND", err)
	case len(vectors[0]) == 0:
		d.report("fail", "embedder", "MEMORY_EMBEDDING_COMMAND returned an empty vector")
	default:
		d.report("ok", "embedder", "embedded a short text in %s, vector size %d", elapsed.Round(time.Millisecond), len(vectors[0]))
	}
}

// printAgentCommands refers to environment variables by name, so the output
// holds no password and the commands still work when pasted.
func (d *doctor) printAgentCommands() {
	server := shellQuote(executableName()) + " mcp --project " + shellQuote(d.projectKey)
	codexEnv := ` --env "MEMORY_DATABASE_URL=$MEMORY_DATABASE_URL"`
	// memoryctl mcp does not start with a label but no command.
	if d.embeddingModel != "" && embeddingCommandSet() {
		server += " --embedding-model " + shellQuote(d.embeddingModel)
		codexEnv += ` --env "MEMORY_EMBEDDING_COMMAND=$MEMORY_EMBEDDING_COMMAND"`
		if os.Getenv("MEMORY_EMBEDDING_DIMENSIONS") != "" {
			codexEnv += ` --env "MEMORY_EMBEDDING_DIMENSIONS=$MEMORY_EMBEDDING_DIMENSIONS"`
		}
	}

	fmt.Fprintln(d.out, "\nTo give an agent the MCP server for this project, run one of:")
	if databaseURL != "" {
		fmt.Fprintln(d.out, "(first set MEMORY_DATABASE_URL to the URL you passed with --db)")
	}
	fmt.Fprintf(d.out, "  claude mcp add memoryctl -- %s\n", server)
	fmt.Fprintf(d.out, "  codex mcp add memoryctl%s -- %s\n", codexEnv, server)
}

// executableName is "memoryctl" if the shell finds it, otherwise the path of
// the running binary.
func executableName() string {
	if _, err := exec.LookPath("memoryctl"); err == nil {
		return "memoryctl"
	}
	if path, err := os.Executable(); err == nil {
		return path
	}
	return "memoryctl"
}

var shellSafe = regexp.MustCompile(`^[A-Za-z0-9_@%+=:,./-]+$`)

func shellQuote(value string) string {
	if shellSafe.MatchString(value) {
		return value
	}
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

func plural(count int, noun string) string {
	if count == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", count, noun)
}

const maxSimilarKeys = 5

// similarKeys returns the project keys that key could be a mistyped or
// shortened form of, closest first. Case and punctuation do not count.
func similarKeys(key string, projects map[string]int) []string {
	type candidate struct {
		key      string
		distance int
	}
	wanted := normalizeKey(key)
	var candidates []candidate
	for other := range projects {
		if other == key {
			continue
		}
		normalized := normalizeKey(other)
		distance := editDistance(wanted, normalized)
		shorter := min(len(wanted), len(normalized))
		longer := max(len(wanted), len(normalized))
		contains := shorter >= 3 && (strings.Contains(string(wanted), string(normalized)) || strings.Contains(string(normalized), string(wanted)))
		if contains || distance <= max(1, longer/3) {
			candidates = append(candidates, candidate{other, distance})
		}
	}
	slices.SortFunc(candidates, func(a, b candidate) int {
		if a.distance != b.distance {
			return a.distance - b.distance
		}
		return strings.Compare(a.key, b.key)
	})
	var keys []string
	for _, c := range candidates[:min(len(candidates), maxSimilarKeys)] {
		keys = append(keys, c.key)
	}
	return keys
}

func normalizeKey(key string) []rune {
	var normalized []rune
	for _, r := range strings.ToLower(key) {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			normalized = append(normalized, r)
		}
	}
	return normalized
}

// editDistance is the Levenshtein distance.
func editDistance(a, b []rune) int {
	row := make([]int, len(b)+1)
	for j := range row {
		row[j] = j
	}
	for i := range a {
		diagonal := row[0]
		row[0] = i + 1
		for j := range b {
			cost := diagonal
			if a[i] != b[j] {
				cost = 1 + min(diagonal, row[j], row[j+1])
			}
			diagonal, row[j+1] = row[j+1], cost
		}
	}
	return row[len(b)]
}
