package memory

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"math"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const DefaultEmbeddingDimensions = 1536

// EmbeddingPurpose tells asymmetric retrieval models how a text will be used.
type EmbeddingPurpose string

const (
	EmbeddingPassage EmbeddingPurpose = "passage"
	EmbeddingQuery   EmbeddingPurpose = "query"
)

type Embedder interface {
	Name() string
	Dimensions() int
	Embed(ctx context.Context, texts []string, purpose EmbeddingPurpose) ([][]float32, error)
}

type HashEmbedder struct {
	model      string
	dimensions int
}

type CommandEmbedder struct {
	command    string
	model      string
	dimensions int
}

func NewEmbedder(provider string, command string, model string) (Embedder, error) {
	provider = strings.TrimSpace(strings.ToLower(provider))
	switch provider {
	case "", "hash":
		name := strings.TrimSpace(model)
		if name == "" {
			name = "hash-1536"
		}
		return HashEmbedder{model: name, dimensions: DefaultEmbeddingDimensions}, nil
	case "command":
		command = strings.TrimSpace(command)
		if command == "" {
			command = strings.TrimSpace(os.Getenv("MEMORY_EMBEDDING_COMMAND"))
		}
		if command == "" {
			return nil, fmt.Errorf("provider=command requires --command or MEMORY_EMBEDDING_COMMAND")
		}
		if strings.TrimSpace(model) == "" {
			model = "external-command"
		}
		// 0 means "accept whatever dimension the command returns" (each batch
		// must be internally consistent). External models have their own
		// dimensionality; set MEMORY_EMBEDDING_DIMENSIONS to assert a specific one.
		dimensions := 0
		if raw := strings.TrimSpace(os.Getenv("MEMORY_EMBEDDING_DIMENSIONS")); raw != "" {
			parsed, err := strconv.Atoi(raw)
			if err != nil || parsed < 0 {
				return nil, fmt.Errorf("invalid MEMORY_EMBEDDING_DIMENSIONS %q", raw)
			}
			dimensions = parsed
		}
		return CommandEmbedder{command: command, model: model, dimensions: dimensions}, nil
	default:
		return nil, fmt.Errorf("unknown embedding provider %q", provider)
	}
}

func (e HashEmbedder) Name() string       { return e.model }
func (e HashEmbedder) Dimensions() int    { return e.dimensions }
func (e CommandEmbedder) Name() string    { return e.model }
func (e CommandEmbedder) Dimensions() int { return e.dimensions }

func (e HashEmbedder) Embed(_ context.Context, texts []string, _ EmbeddingPurpose) ([][]float32, error) {
	vectors := make([][]float32, 0, len(texts))
	for _, text := range texts {
		vector := make([]float32, e.dimensions)
		tokens := tokenizeForEmbedding(text)
		for index, token := range tokens {
			idx := hashIndex(token, e.dimensions)
			sign := float32(1)
			if hashIndex(token+"#sign", 2) == 0 {
				sign = -1
			}
			weight := float32(1.0)
			if index > 0 {
				bigram := tokens[index-1] + "|" + token
				bigramIdx := hashIndex(bigram, e.dimensions)
				vector[bigramIdx] += 0.5 * sign
			}
			vector[idx] += weight * sign
		}
		normalizeVector(vector)
		vectors = append(vectors, vector)
	}
	return vectors, nil
}

func (e CommandEmbedder) Embed(ctx context.Context, texts []string, purpose EmbeddingPurpose) ([][]float32, error) {
	payload := map[string]any{
		"model":      e.model,
		"dimensions": e.dimensions,
		"texts":      texts,
		"purpose":    purpose,
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}

	cmd := exec.CommandContext(ctx, "sh", "-lc", e.command)
	cmd.Stdin = bytes.NewReader(encoded)
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	// Cancelling kills only the shell. Do not wait for a child that still holds
	// its output open.
	cmd.WaitDelay = time.Second
	if err := cmd.Run(); err != nil {
		detail := strings.TrimSpace(stderr.String())
		if detail == "" {
			detail = "no error output; the embedder may not be running"
		}
		return nil, fmt.Errorf("run embedding command: %w (%s)", err, detail)
	}

	var response struct {
		Vectors [][]float64 `json:"vectors"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &response); err != nil {
		return nil, fmt.Errorf("parse embedding command output: %w", err)
	}
	if len(response.Vectors) != len(texts) {
		return nil, fmt.Errorf("embedding command returned %d vectors for %d texts", len(response.Vectors), len(texts))
	}

	vectors := make([][]float32, 0, len(response.Vectors))
	expected := e.dimensions
	for _, vector64 := range response.Vectors {
		if expected == 0 {
			expected = len(vector64) // infer from the first vector in the batch
		}
		if len(vector64) != expected {
			return nil, fmt.Errorf("embedding command returned inconsistent dimension %d, expected %d", len(vector64), expected)
		}
		vector := make([]float32, len(vector64))
		for i, value := range vector64 {
			vector[i] = float32(value)
		}
		normalizeVector(vector)
		vectors = append(vectors, vector)
	}
	return vectors, nil
}

func tokenizeForEmbedding(text string) []string {
	tokens := embeddingTokenRegex.FindAllString(strings.ToLower(text), -1)
	if len(tokens) == 0 {
		return []string{"empty"}
	}
	return tokens
}

func hashIndex(text string, mod int) int {
	h := fnv.New32a()
	_, _ = h.Write([]byte(text))
	return int(h.Sum32() % uint32(mod))
}

func normalizeVector(vector []float32) {
	var sum float64
	for _, value := range vector {
		sum += float64(value * value)
	}
	if sum == 0 {
		return
	}
	norm := float32(math.Sqrt(sum))
	for i := range vector {
		vector[i] /= norm
	}
}

var embeddingTokenRegex = regexp.MustCompile(`[\pL\pN_]+`)
