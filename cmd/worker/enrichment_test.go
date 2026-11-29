package main

import (
	"context"
	"crypto/rand"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"nomanqureshi.dev/hpyo-agent/internal/executor"
	"nomanqureshi.dev/hpyo-agent/internal/tool"
)

func TestEnrichmentSubmitsEachRowAtMostOnce(t *testing.T) {
	dsn := os.Getenv("HYPO_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set HYPO_TEST_DATABASE_URL to test enrichment submission receipts")
	}
	ctx := t.Context()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	admin, err := pgx.ConnectConfig(ctx, cfg.ConnConfig.Copy())
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close(context.Background())
	schema := "enrichment_test_" + rand.Text()
	identifier := pgx.Identifier{schema}.Sanitize()
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+identifier); err != nil {
		t.Fatal(err)
	}
	defer admin.Exec(context.Background(), "DROP SCHEMA "+identifier+" CASCADE")
	cfg.ConnConfig.RuntimeParams["search_path"] = identifier
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if _, err := pool.Exec(ctx, `CREATE TABLE tool_ledger (key text PRIMARY KEY, run_id text NOT NULL, output text NOT NULL)`); err != nil {
		t.Fatal(err)
	}

	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		switch calls.Add(1) {
		case 1:
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{"request_id":"task-id","status":"pending"}`)
		case 2:
			w.WriteHeader(http.StatusServiceUnavailable)
		default:
			w.WriteHeader(http.StatusTooManyRequests)
		}
	}))
	defer provider.Close()
	submit := enrichmentSubmitter(pool, tool.Searcher{TavilyURL: provider.URL, TavilyKey: "test"})
	for _, test := range []struct{ key, want string }{
		{"run/enrich/1", "task-id"}, {"run/enrich/2", ""},
		{"run/enrich/3", executor.EnrichmentRejectedReceipt},
	} {
		for range 2 {
			got, err := submit(ctx, executor.EnrichmentStart{RunID: "run", Key: test.key})
			if err != nil || got != test.want {
				t.Fatalf("row %s: got %q, want %q; error %v", test.key, got, test.want, err)
			}
		}
	}
	if calls.Load() != 3 {
		t.Fatalf("expected one provider submission per row, got %d", calls.Load())
	}
}
