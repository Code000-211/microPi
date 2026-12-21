package fastxivext

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/coding/extension"
)

const (
	defaultArxivBaseURL  = "https://arxiv.org"
	maxFetchedPaperBytes = 128 << 20 // 128 MiB safety cap
)

var (
	newArxivIDRe = regexp.MustCompile(`^[0-9]{4}\.[0-9]{4,5}(v[0-9]+)?$`)
	oldArxivIDRe = regexp.MustCompile(`^[a-z-]+(\.[A-Z]{2})?/[0-9]{7}(v[0-9]+)?$`)
)

// FetchedPaper describes a locally downloaded arXiv PDF or LaTeX source bundle.
type FetchedPaper struct {
	ID      string `json:"id"`
	Format  string `json:"format"`
	URL     string `json:"url"`
	Path    string `json:"path"`
	Bytes   int64  `json:"bytes"`
	Cached  bool   `json:"cached,omitempty"`
}

func normalizeArxivID(raw string) (string, error) {
	id := strings.TrimSpace(raw)
	if len(id) >= 6 && strings.EqualFold(id[:6], "arxiv:") {
		id = strings.TrimSpace(id[6:])
	}
	if id == "" {
		return "", errors.New("arXiv ID is required")
	}
	if strings.Contains(id, "..") || strings.ContainsAny(id, " \t\r\n\\") {
		return "", fmt.Errorf("invalid arXiv ID %q", raw)
	}
	if !newArxivIDRe.MatchString(id) && !oldArxivIDRe.MatchString(id) {
		return "", fmt.Errorf("invalid arXiv ID %q", raw)
	}
	return id, nil
}

func safePaperFilename(id, format string) string {
	safe := strings.ReplaceAll(id, "/", "_")
	if format == "source" {
		return safe + ".tar.gz"
	}
	return safe + ".pdf"
}

// FetchPaper downloads an arXiv paper's PDF or LaTeX source archive into destDir
// (defaulting to <dataDir>/papers). Existing non-empty files are reused.
func FetchPaper(ctx context.Context, client *http.Client, baseURL, dataDir, rawID, format, destDir string) (FetchedPaper, error) {
	id, err := normalizeArxivID(rawID)
	if err != nil {
		return FetchedPaper{}, err
	}
	fmtNorm := strings.ToLower(strings.TrimSpace(format))
	if fmtNorm == "" {
		fmtNorm = "pdf"
	}
	if fmtNorm != "pdf" && fmtNorm != "source" {
		return FetchedPaper{}, fmt.Errorf("unsupported format %q (use pdf or source)", format)
	}
	if strings.TrimSpace(baseURL) == "" {
		baseURL = defaultArxivBaseURL
	}
	baseURL = strings.TrimRight(baseURL, "/")

	var dlURL string
	if fmtNorm == "source" {
		dlURL = baseURL + "/e-print/" + id
	} else {
		dlURL = baseURL + "/pdf/" + id + ".pdf"
	}

	targetDir := strings.TrimSpace(destDir)
	if targetDir == "" {
		targetDir = filepath.Join(dataDir, "papers")
	}
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return FetchedPaper{}, fmt.Errorf("create papers dir: %w", err)
	}
	outPath := filepath.Join(targetDir, safePaperFilename(id, fmtNorm))
	if info, statErr := os.Stat(outPath); statErr == nil && !info.IsDir() && info.Size() > 0 {
		return FetchedPaper{
			ID:     id,
			Format: fmtNorm,
			URL:    dlURL,
			Path:   outPath,
			Bytes:  info.Size(),
			Cached: true,
		}, nil
	}

	if client == nil {
		client = &http.Client{Timeout: 60 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, dlURL, nil)
	if err != nil {
		return FetchedPaper{}, err
	}
	req.Header.Set("User-Agent", "microPi-fastxiv/1.0")

	resp, err := client.Do(req)
	if err != nil {
		return FetchedPaper{}, fmt.Errorf("download %s: %w", dlURL, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return FetchedPaper{}, fmt.Errorf("download %s: HTTP %d", dlURL, resp.StatusCode)
	}

	tmpPath := outPath + ".tmp"
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return FetchedPaper{}, err
	}
	n, copyErr := io.Copy(f, io.LimitReader(resp.Body, maxFetchedPaperBytes+1))
	closeErr := f.Close()
	if copyErr != nil {
		_ = os.Remove(tmpPath)
		return FetchedPaper{}, fmt.Errorf("write %s: %w", outPath, copyErr)
	}
	if closeErr != nil {
		_ = os.Remove(tmpPath)
		return FetchedPaper{}, closeErr
	}
	if n > maxFetchedPaperBytes {
		_ = os.Remove(tmpPath)
		return FetchedPaper{}, fmt.Errorf("paper exceeds %d byte limit", maxFetchedPaperBytes)
	}
	if n == 0 {
		_ = os.Remove(tmpPath)
		return FetchedPaper{}, errors.New("downloaded file was empty")
	}
	if err := os.Rename(tmpPath, outPath); err != nil {
		_ = os.Remove(tmpPath)
		return FetchedPaper{}, err
	}
	return FetchedPaper{
		ID:     id,
		Format: fmtNorm,
		URL:    dlURL,
		Path:   outPath,
		Bytes:  n,
	}, nil
}

func makeFetchTool(ctrl *controller) extension.ToolDefinition {
	return extension.ToolDefinition{
		Name:          "arxiv_fetch",
		Label:         "arXiv Fetch",
		Description:   "Download an arXiv paper's PDF or LaTeX source bundle locally (defaults to <fastxiv dataDir>/papers). Reuses already-downloaded files.",
		ExecutionMode: "parallel",
		DefaultActive: new(false),
		Parameters: json.RawMessage(`{
			"type": "object",
			"properties": {
				"id": {"type": "string", "description": "arXiv ID, e.g. 2408.11850 or hep-th/9901001."},
				"format": {"type": "string", "enum": ["pdf", "source"], "description": "Download format: pdf (default) or source (LaTeX e-print archive)."},
				"destDir": {"type": "string", "description": "Optional destination directory (defaults to <dataDir>/papers)."}
			},
			"required": ["id"]
		}`),
		Execute: func(ctx context.Context, _ string, params json.RawMessage, _ extension.AgentToolUpdateCallback) (extension.AgentToolResult, error) {
			var args struct {
				ID      string `json:"id"`
				Format  string `json:"format"`
				DestDir string `json:"destDir"`
			}
			if err := json.Unmarshal(params, &args); err != nil {
				return extension.AgentToolResult{}, fmt.Errorf("invalid arguments: %w", err)
			}
			s := LoadSettings()
			res, err := FetchPaper(ctx, ctrl.httpClient, ctrl.arxivBaseURL, s.DataDir, args.ID, args.Format, args.DestDir)
			if err != nil {
				return extension.AgentToolResult{}, err
			}
			status := "Downloaded"
			if res.Cached {
				status = "Cached"
			}
			text := fmt.Sprintf("%s %s (%s, %d bytes): %s", status, res.ID, res.Format, res.Bytes, res.Path)
			return extension.AgentToolResult{
				Content: []ai.ToolResultMessageContent{ai.TextContent{Text: text}},
				Details: res,
			}, nil
		},
	}
}
