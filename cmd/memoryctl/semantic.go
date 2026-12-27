package main

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"

	projectmemory "github.com/nunseik/memoryctl/internal/memory"
)

const maxExcerptChars = 300

type semanticHitSummary struct {
	ID       int64    `json:"id"`
	Score    float64  `json:"score"`
	ItemType string   `json:"item_type"`
	Status   string   `json:"status"`
	Title    string   `json:"title"`
	Excerpt  string   `json:"excerpt,omitempty"`
	Area     string   `json:"area,omitempty"`
	Platform string   `json:"platform,omitempty"`
	Tags     []string `json:"tags,omitempty"`
}

type semanticQuery struct {
	Text   string
	Type   string
	Status string
	Limit  int
}

func semanticSearch(ctx context.Context, store *projectmemory.Store, embedder projectmemory.Embedder, projectKey string, query semanticQuery) ([]projectmemory.SimilarChunkHit, error) {
	vectors, err := embedder.Embed(ctx, []string{query.Text}, projectmemory.EmbeddingQuery)
	if err != nil {
		return nil, err
	}
	hits, err := store.SemanticSearch(ctx, projectKey, embedder.Name(), vectors[0], query.Limit, query.Type, query.Status)
	if errors.Is(err, projectmemory.ErrNoModelEmbeddings) {
		return nil, fmt.Errorf("project %q has embeddings, but none from model %q: run embed-sync --all with the same --provider and --model", projectKey, embedder.Name())
	}
	if err != nil {
		return nil, err
	}
	for index := range hits {
		hits[index].Chunk.EmbeddingJSON = nil
	}
	return hits, nil
}

func compactSemanticHits(hits []projectmemory.SimilarChunkHit) []semanticHitSummary {
	summaries := make([]semanticHitSummary, 0, len(hits))
	for _, hit := range hits {
		summaries = append(summaries, semanticHitSummary{
			ID:       hit.ItemID,
			Score:    math.Round(hit.Score*1000) / 1000,
			ItemType: hit.ItemType,
			Status:   hit.Status,
			Title:    hit.Title,
			Excerpt:  chunkExcerpt(hit.Chunk.ChunkText),
			Area:     hit.Area,
			Platform: hit.Platform,
			Tags:     trimTags(hit.Tags, 5),
		})
	}
	return summaries
}

// chunkExcerpt returns the start of a chunk on one line, without the header
// ChunkItem puts before the text: the hit has those fields already. For a chunk
// that is only a header, it returns the item's summary, if there is one.
func chunkExcerpt(text string) string {
	if strings.HasPrefix(text, "Title: ") {
		header, body, hasBody := strings.Cut(text, "\n\n")
		if !hasBody {
			_, body, _ = strings.Cut(header, "\nSummary: ")
		}
		text = body
	}
	return truncateText(strings.Join(strings.Fields(text), " "), maxExcerptChars)
}
