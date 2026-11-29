package tool

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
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

func (s Searcher) StartResearch(ctx context.Context, in ResearchRequest) (string, error) {
	if s.TavilyKey == "" {
		return "", errors.New("Tavily is not configured")
	}
	var task ResearchTask
	if err := s.tavilyRequest(ctx, http.MethodPost, "/research", in, &task, http.StatusOK, http.StatusCreated); err != nil {
		return "", err
	}
	if task.ID == "" {
		return "", errors.New("Tavily did not return a research task ID")
	}
	return task.ID, nil
}

func (s Searcher) ResearchStatus(ctx context.Context, id string) (ResearchTask, error) {
	var task ResearchTask
	if id == "" || id == "." || id == ".." {
		return task, errors.New("invalid research task ID")
	}
	err := s.tavilyRequest(ctx, http.MethodGet, "/research/"+url.PathEscape(id), nil, &task, http.StatusOK, http.StatusAccepted)
	return task, err
}
