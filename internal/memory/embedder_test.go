package memory

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

func TestNewEmbedder(t *testing.T) {
	t.Run("EmptyProvider", func(t *testing.T) {
		embedder, err := NewEmbedder("", "", "")
		if err != nil {
			t.Fatalf("Expected no error for empty provider, got error: %v", err)
		}
		if embedder.Name() != "hash-1536" {
			t.Errorf("Expected Name() to be \"hash-1536\", got %s", embedder.Name())
		}
		if embedder.Dimensions() != 1536 {
			t.Errorf("Expected Dimensions() to be 1536, got %d", embedder.Dimensions())
		}
	})

	t.Run("CustomModelName", func(t *testing.T) {
		customName := "my-custom-model"
		provider := "hash"
		embedder, err := NewEmbedder(provider, "", customName)
		if err != nil {
			t.Fatalf("Expected no error for valid provider, got error: %v", err)
		}
		if embedder.Name() != customName {
			t.Errorf("Expected Name() to be \"%s\", got %s", customName, embedder.Name())
		}
	})

	t.Run("UnknownProvider", func(t *testing.T) {
		provider := "unknown_provider"
		_, err := NewEmbedder(provider, "", "")
		if err == nil {
			t.Fatal("Expected an error for unknown provider, got nil")
		}
	})
}

func TestCommandEmbedderSendsEmbeddingPurpose(t *testing.T) {
	for _, testCase := range []struct {
		purpose EmbeddingPurpose
		want    string
	}{
		{purpose: EmbeddingPassage, want: "passage"},
		{purpose: EmbeddingQuery, want: "query"},
	} {
		t.Run(testCase.want, func(t *testing.T) {
			capturePath := filepath.Join(t.TempDir(), "embedding-request.json")
			command := "cat > " + strconv.Quote(capturePath) + `; printf '%s' '{"vectors":[[1.0]]}'`
			embedder, err := NewEmbedder("command", command, "test-model")
			if err != nil {
				t.Fatalf("NewEmbedder: %v", err)
			}

			vectors, err := embedder.Embed(context.Background(), []string{"hello"}, testCase.purpose)
			if err != nil {
				t.Fatalf("Embed: %v", err)
			}
			if len(vectors) != 1 {
				t.Fatalf("got %d vectors, want 1", len(vectors))
			}

			raw, err := os.ReadFile(capturePath)
			if err != nil {
				t.Fatalf("read captured request: %v", err)
			}
			var payload struct {
				Model      string   `json:"model"`
				Dimensions int      `json:"dimensions"`
				Texts      []string `json:"texts"`
				Purpose    string   `json:"purpose"`
			}
			if err := json.Unmarshal(raw, &payload); err != nil {
				t.Fatalf("decode request %s: %v", raw, err)
			}
			if payload.Purpose != testCase.want {
				t.Errorf("purpose = %q, want %q", payload.Purpose, testCase.want)
			}
			if payload.Model != "test-model" || payload.Dimensions != 0 {
				t.Errorf("unexpected model/dimensions: %+v", payload)
			}
			if len(payload.Texts) != 1 || payload.Texts[0] != "hello" {
				t.Errorf("texts = %q, want [hello]", payload.Texts)
			}
		})
	}
}
