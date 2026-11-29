package tool

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
)

// ResearchRequest asks for a single structured result through Tavily Research.
type ResearchRequest struct {
	Input        string         `json:"input"`
	Model        string         `json:"model"`
	OutputSchema map[string]any `json:"output_schema"`
}

type ResearchTask struct {
	ID      string          `json:"request_id"`
	Status  string          `json:"status"`
	Content json.RawMessage `json:"content"`
	Sources []struct {
		URL string `json:"url"`
	} `json:"sources"`
}

// The durable receipt stores a credential slot, never the credential itself.
// Unprefixed receipts belong to the primary key, including older runs.
const tavilyBackupReceiptPrefix = "key2:"

func (s Searcher) StartResearch(ctx context.Context, in ResearchRequest) (string, error) {
	var task ResearchTask
	backup, err := s.tavilyWithFallback(ctx, "/research", in, &task, http.StatusOK, http.StatusCreated)
	if err != nil {
		return "", err
	}
	if task.ID == "" {
		return "", errors.New("Tavily did not return a research task ID")
	}
	if backup {
		return tavilyBackupReceiptPrefix + task.ID, nil
	}
	return task.ID, nil
}

func (s Searcher) ResearchStatus(ctx context.Context, id string) (ResearchTask, error) {
	key := s.TavilyKey
	if providerID, backup := strings.CutPrefix(id, tavilyBackupReceiptPrefix); backup {
		id, key = providerID, s.TavilyKey2
	}
	var task ResearchTask
	if id == "" || id == "." || id == ".." {
		return task, errors.New("invalid research task ID")
	}
	err := s.tavilyRequest(ctx, key, http.MethodGet, "/research/"+url.PathEscape(id), nil, &task, http.StatusOK, http.StatusAccepted)
	return task, err
}
