package news

import (
	"encoding/json"
	"os"
	"sort"

	"greeschenko/projectGullveig/internal/utils"
)

// LoadArticles reads a JSON array of articles from path (missing file -> nil).
func LoadArticles(path string) ([]Article, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var arts []Article
	if err := json.Unmarshal(data, &arts); err != nil {
		return nil, err
	}
	return arts, nil
}

// SaveArticles atomically writes articles as JSON.
func SaveArticles(path string, arts []Article) error {
	data, err := json.MarshalIndent(arts, "", "  ")
	if err != nil {
		return err
	}
	return utils.WriteFileAtomic(path, data, 0644)
}

// MergeArticles combines existing and fresh articles, deduplicating by
// normalized link (fresh entries win) and sorting newest first.
func MergeArticles(existing, fresh []Article) []Article {
	seen := map[string]int{}
	out := make([]Article, 0, len(existing)+len(fresh))
	add := func(a Article) {
		k := articleKey(a)
		if k == "" {
			return
		}
		if i, ok := seen[k]; ok {
			out[i] = a
			return
		}
		seen[k] = len(out)
		out = append(out, a)
	}
	for _, a := range existing {
		add(a)
	}
	for _, a := range fresh {
		add(a)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].PublishedAt.After(out[j].PublishedAt) })
	return out
}
