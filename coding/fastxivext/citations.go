package fastxivext

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultSemanticScholarBatchURL is Semantic Scholar's batch citation endpoint (up to 500 IDs/request).
	DefaultSemanticScholarBatchURL = "https://api.semanticscholar.org/graph/v1/paper/batch?fields=citationCount"
	citationBatchSize              = 500
)

// Citations stores paper citation counts loaded from `citations.tsv`.
// A nil value means Semantic Scholar was queried and did not know the ID.
type Citations struct {
	counts map[string]*uint32
}

// LoadCitations reads `citations.tsv` (`id\tcount` or `id\t`). Missing files return an empty table.
func LoadCitations(path string) *Citations {
	c := &Citations{counts: make(map[string]*uint32)}
	raw, err := os.ReadFile(path)
	if err != nil {
		return c
	}
	for _, line := range strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n") {
		id, val, ok := strings.Cut(line, "\t")
		if !ok || id == "" {
			continue
		}
		val = strings.TrimSpace(val)
		if val == "" {
			c.counts[id] = nil
			continue
		}
		if n, err := strconv.ParseUint(val, 10, 32); err == nil {
			v := uint32(n)
			c.counts[id] = &v
		} else {
			c.counts[id] = nil
		}
	}
	return c
}

// Get returns the citation count for id, if known.
func (c *Citations) Get(id string) (uint32, bool) {
	if c == nil {
		return 0, false
	}
	v, ok := c.counts[id]
	if !ok || v == nil {
		return 0, false
	}
	return *v, true
}

// Len returns the number of tracked IDs (including unknown IDs).
func (c *Citations) Len() int {
	if c == nil {
		return 0
	}
	return len(c.counts)
}

// Empty reports whether no citations have been loaded.
func (c *Citations) Empty() bool {
	return c.Len() == 0
}

// Save writes citations.tsv atomically in sorted ID order.
func (c *Citations) Save(path string) error {
	ids := make([]string, 0, len(c.counts))
	for id := range c.counts {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var b strings.Builder
	b.Grow(len(ids) * 20)
	for _, id := range ids {
		b.WriteString(id)
		b.WriteByte('\t')
		if v := c.counts[id]; v != nil {
			b.WriteString(strconv.FormatUint(uint64(*v), 10))
		}
		b.WriteByte('\n')
	}
	return writeFileAtomic(path, []byte(b.String()))
}

// CitationPrior computes FastXiV's citation prior: `weight * log10(1 + citations / max(1, ageYears))`.
func CitationPrior(weight float64, cites uint32, hasCites bool, id string, now time.Time) float64 {
	if weight <= 0 || !hasCites {
		return 0
	}
	y, m, ok := IDMonth(id)
	if !ok {
		return 0
	}
	paperMonths := float64(y-1990)*12.0 + float64(m-1)
	nowMonths := float64(now.Unix())/(365.2425*86400.0/12.0) - 20.0*12.0
	years := math.Max(1.0, (nowMonths-paperMonths)/12.0)
	return weight * math.Log10(1.0+float64(cites)/years)
}

// CitationFetchOptions configures Semantic Scholar batch citation fetching.
type CitationFetchOptions struct {
	BatchURL    string
	MissingOnly bool
	Delay       time.Duration
	APIKey      string
	Client      *http.Client
	OnProgress  func(batch, totalBatches, known, asked int)
}

// FetchCitations updates `citations.tsv` for all papers under corpusDir.
func FetchCitations(ctx context.Context, dataDir string, opts CitationFetchOptions) (known, asked int, err error) {
	citesFile := filepath.Join(dataDir, "citations.tsv")
	cites := LoadCitations(citesFile)
	ids := corpusPaperIDs(filepath.Join(dataDir, "corpus"))
	if opts.MissingOnly {
		filtered := ids[:0]
		for _, id := range ids {
			if _, exists := cites.counts[id]; !exists {
				filtered = append(filtered, id)
			}
		}
		ids = filtered
	}
	if len(ids) == 0 {
		if err := cites.Save(citesFile); err != nil {
			return 0, 0, err
		}
		return 0, 0, nil
	}
	batchURL := opts.BatchURL
	if batchURL == "" {
		batchURL = DefaultSemanticScholarBatchURL
	}
	delay := opts.Delay
	if delay == 0 {
		delay = 1500 * time.Millisecond
	}
	client := opts.Client
	if client == nil {
		client = &http.Client{Timeout: 120 * time.Second}
	}
	totalBatches := (len(ids) + citationBatchSize - 1) / citationBatchSize
	for i := 0; i < totalBatches; i++ {
		if err := ctx.Err(); err != nil {
			_ = cites.Save(citesFile)
			return known, asked, err
		}
		start := i * citationBatchSize
		end := min(start+citationBatchSize, len(ids))
		chunk := ids[start:end]
		counts, err := fetchCitationBatch(ctx, client, batchURL, chunk, opts.APIKey)
		if err != nil {
			_ = cites.Save(citesFile)
			return known, asked, err
		}
		for j, id := range chunk {
			cites.counts[id] = counts[j]
			if counts[j] != nil {
				known++
			}
		}
		asked += len(chunk)
		if i%20 == 19 || i+1 == totalBatches {
			if err := cites.Save(citesFile); err != nil {
				return known, asked, err
			}
			if opts.OnProgress != nil {
				opts.OnProgress(i+1, totalBatches, known, asked)
			}
		}
		if i+1 < totalBatches && delay > 0 {
			select {
			case <-ctx.Done():
				_ = cites.Save(citesFile)
				return known, asked, ctx.Err()
			case <-time.After(delay):
			}
		}
	}
	return known, asked, nil
}

func corpusPaperIDs(corpusDir string) []string {
	var out []string
	months, err := os.ReadDir(corpusDir)
	if err != nil {
		return out
	}
	for _, m := range months {
		if !m.IsDir() {
			continue
		}
		files, err := os.ReadDir(filepath.Join(corpusDir, m.Name()))
		if err != nil {
			continue
		}
		for _, f := range files {
			if f.IsDir() || !strings.HasSuffix(f.Name(), ".md") {
				continue
			}
			if id, ok := IDOfPath(f.Name()); ok {
				out = append(out, id)
			}
		}
	}
	sort.Strings(out)
	return out
}

func fetchCitationBatch(ctx context.Context, client *http.Client, batchURL string, ids []string, apiKey string) ([]*uint32, error) {
	reqIDs := make([]string, len(ids))
	for i, id := range ids {
		reqIDs[i] = "ARXIV:" + id
	}
	payload, err := json.Marshal(map[string]any{"ids": reqIDs})
	if err != nil {
		return nil, err
	}
	backoff := 5 * time.Second
	var lastErr error
	for attempt := 0; attempt < 8; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, batchURL, bytes.NewReader(payload))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", "microPi-fastxiv/1.0")
		if apiKey != "" {
			req.Header.Set("x-api-key", apiKey)
		}
		resp, err := client.Do(req)
		if err != nil {
			lastErr = err
		} else {
			body, readErr := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK && readErr == nil {
				var rows []json.RawMessage
				if err := json.Unmarshal(body, &rows); err != nil {
					return nil, fmt.Errorf("parse Semantic Scholar batch JSON: %w", err)
				}
				if len(rows) != len(ids) {
					return nil, fmt.Errorf("asked Semantic Scholar for %d papers, got %d", len(ids), len(rows))
				}
				out := make([]*uint32, len(rows))
				for i, row := range rows {
					var item struct {
						CitationCount *uint32 `json:"citationCount"`
					}
					if err := json.Unmarshal(row, &item); err == nil && item.CitationCount != nil {
						v := *item.CitationCount
						out[i] = &v
					}
				}
				return out, nil
			}
			if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
				lastErr = fmt.Errorf("HTTP %d", resp.StatusCode)
			} else if readErr != nil {
				lastErr = readErr
			} else {
				return nil, fmt.Errorf("Semantic Scholar HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
			}
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, 2*time.Minute)
	}
	return nil, fmt.Errorf("giving up on Semantic Scholar batch: %w", lastErr)
}
