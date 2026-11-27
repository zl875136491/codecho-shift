// Package searchindex implements project-local lexical retrieval.
package searchindex

import (
	"crypto/sha256"
	"encoding/json"
	"math"
	"slices"
	"strings"
	"sync"
	"unicode"
)

type Entry struct {
	ID        string      `json:"id"`
	Kind      string      `json:"kind"`
	Authority string      `json:"authority"`
	Title     string      `json:"title"`
	Text      string      `json:"excerpt"`
	Source    string      `json:"source"`
	Line      int         `json:"line,omitempty"`
	Neighbors []Reference `json:"related_evidence,omitempty"`
	Aliases   string      `json:"-" `
	Related   []string    `json:"related,omitempty"`
}

type Reference struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"`
	Title  string `json:"title"`
	Source string `json:"source"`
}

type indexedEntry struct {
	entry  Entry
	length int
}

type Index struct {
	entries  []indexedEntry
	postings map[string]map[int]int
	average  float64
}

func New(entries []Entry) *Index {
	x := &Index{postings: make(map[string]map[int]int)}
	for i, entry := range entries {
		body := terms(entry.Text)
		title := terms(entry.ID + " " + entry.Title + " " + entry.Aliases + " " + entry.Source)
		for _, t := range append(append(body, title...), title...) {
			posting := x.postings[t]
			if posting == nil {
				posting = make(map[int]int)
				x.postings[t] = posting
			}
			posting[i]++
		}
		length := max(1, len(body)+2*len(title))
		x.entries = append(x.entries, indexedEntry{entry, length})
		x.average += float64(length)
	}
	x.average /= float64(max(1, len(entries)))
	return x
}

// terms keeps file/symbol components and emits adjacent Han pairs. Single Han
// characters are indexed with a lower weight for short and mixed queries.
func terms(text string) []string {
	var out []string
	var word []rune
	var previousHan rune
	flush := func() {
		if len(word) > 0 {
			out = append(out, string(word))
			word = word[:0]
		}
	}
	for _, r := range strings.ToLower(text) {
		if unicode.Is(unicode.Han, r) {
			flush()
			out = append(out, string(r))
			if previousHan != 0 {
				out = append(out, string([]rune{previousHan, r}))
			}
			previousHan = r
			continue
		}
		previousHan = 0
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			word = append(word, r)
		} else {
			flush()
		}
	}
	flush()
	return out
}

type scored struct {
	id    int
	score float64
}

func (x *Index) rank(query string, kinds map[string]bool) []scored {
	scores := make(map[int]float64)
	matched := make(map[int]int)
	tokens := terms(query)
	seen := make(map[string]bool)
	for _, t := range tokens {
		if seen[t] {
			continue
		}
		seen[t] = true
		posting := x.postings[t]
		if len(posting) == 0 {
			continue
		}
		idf := math.Log1p((float64(len(x.entries)-len(posting)) + .5) / (float64(len(posting)) + .5))
		runes := []rune(t)
		weak := len(runes) == 1 && len(tokens) > 1 && unicode.Is(unicode.Han, runes[0])
		if weak {
			idf *= .2
		}
		for i, count := range posting {
			entry := x.entries[i]
			if len(kinds) != 0 && !kinds[entry.entry.Kind] {
				continue
			}
			if !weak {
				matched[i]++
			}
			tf := float64(count)
			scores[i] += idf * (tf * 2.2) / (tf + 1.2*(.25+.75*float64(entry.length)/x.average))
		}
	}
	needle := strings.ToLower(strings.TrimSpace(query))
	for i := range scores {
		entry := x.entries[i].entry
		title := strings.ToLower(entry.Title)
		scores[i] += 2 * float64(matched[i])
		switch {
		case strings.EqualFold(entry.ID, needle), title == needle:
			scores[i] += 20
		case needle != "" && strings.Contains(title+" "+strings.ToLower(entry.Aliases+" "+entry.Source), needle):
			scores[i] += 8
		case needle != "" && strings.Contains(strings.ToLower(entry.Text), needle):
			scores[i] += 3
		}
	}
	ranked := make([]scored, 0, len(scores))
	for i, score := range scores {
		ranked = append(ranked, scored{i, score})
	}
	sortScores(ranked)
	return ranked
}

func sortScores(ranked []scored) {
	slices.SortFunc(ranked, func(a, b scored) int {
		if a.score > b.score {
			return -1
		}
		if a.score < b.score {
			return 1
		}
		return a.id - b.id
	})
}

// Search combines independent query rankings so a common term cannot swallow
// all the results for another term in the same request.
func (x *Index) Search(queries []string, kinds map[string]bool, limit int) []Entry {
	if limit <= 0 {
		return nil
	}
	combined := make(map[int]float64)
	for _, q := range queries {
		for rank, item := range x.rank(q, kinds) {
			combined[item.id] += 1 / float64(12+rank)
		}
	}
	ranked := make([]scored, 0, len(combined))
	for i, score := range combined {
		ranked = append(ranked, scored{i, score})
	}
	sortScores(ranked)
	out := make([]Entry, 0, min(limit, len(ranked)))
	for _, item := range ranked[:min(limit, len(ranked))] {
		out = append(out, x.entries[item.id].entry)
	}
	return out
}

// Cache is bounded and keys derived indexes by the exact scoped corpus.
type Cache struct {
	mu    sync.Mutex
	items [8]cachedIndex
	next  int
}

type cachedIndex struct {
	key   [32]byte
	index *Index
}

func (c *Cache) Get(entries []Entry) *Index {
	data, _ := json.Marshal(entries)
	hasher := sha256.New()
	hasher.Write(data)
	for _, entry := range entries {
		hasher.Write([]byte{0})
		hasher.Write([]byte(entry.Aliases))
	}
	var key [32]byte
	copy(key[:], hasher.Sum(nil))
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, item := range c.items {
		if item.index != nil && item.key == key {
			return item.index
		}
	}
	index := New(entries)
	c.items[c.next] = cachedIndex{key, index}
	c.next = (c.next + 1) % len(c.items)
	return index
}
