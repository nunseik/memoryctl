package memory

import (
	"context"
	"math"
	"testing"
)

func TestHashEmbedder_Embed(t *testing.T) {
	embedder, err := NewEmbedder("hash", "", "")
	if err != nil {
		t.Skip("no embedder available:", err)
	}

	texts := []string{"This is a test sentence for hashing."}
	result, err := embedder.Embed(context.Background(), texts, EmbeddingPassage)
	if err != nil {
		t.Fatalf("Embed returned an unexpected error: %v", err)
	}
	if len(result) != 1 {
		t.Fatalf("expected result length 1, got %d", len(result))
	}
	if len(result[0]) != embedder.Dimensions() {
		t.Fatalf("vector dimension mismatch: got %d, want %d", len(result[0]), embedder.Dimensions())
	}

	// Vector should be normalised (L2 norm ≈ 1.0).
	var sumSq float64
	for _, v := range result[0] {
		sumSq += float64(v) * float64(v)
	}
	if math.Abs(math.Sqrt(sumSq)-1.0) > 1e-6 {
		t.Errorf("vector not normalised: L2 norm = %f", math.Sqrt(sumSq))
	}
}
