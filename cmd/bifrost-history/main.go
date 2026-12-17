// bifrost-history converts and reconciles saved workspace history without
// starting the server, collection scheduler, or exchange clients.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"bifrost/internal/applog"
	"bifrost/internal/current"
	"bifrost/internal/historymigration"

	"github.com/jackc/pgx/v5/pgxpool"
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	os.Exit(run(ctx, os.Args[1:], os.Stdout, os.Stderr))
}

func run(ctx context.Context, args []string, output, diagnostics io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(diagnostics, "usage: bifrost-history migrate|verify -through RFC3339 [-limit N] | legacy-read -batch UUID")
		return 2
	}
	command := args[0]
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.SetOutput(diagnostics)
	var cutoff, batchID string
	var limit int
	switch command {
	case "migrate", "verify":
		flags.StringVar(&cutoff, "through", "", "inclusive legacy requested_at cutoff (RFC3339)")
		if command == "migrate" {
			flags.IntVar(&limit, "limit", 0, "maximum number of new batches to commit per run (0 for all)")
		}
	case "legacy-read":
		flags.StringVar(&batchID, "batch", "", "UUID of the original workspace batch")
	default:
		fmt.Fprintln(diagnostics, "unknown command")
		return 2
	}
	if err := flags.Parse(args[1:]); err != nil {
		return 2
	}
	var through time.Time
	var err error
	if command != "legacy-read" {
		through, err = time.Parse(time.RFC3339Nano, cutoff)
	}
	if flags.NArg() != 0 || err != nil || limit < 0 || (command == "legacy-read" && batchID == "") {
		flags.Usage()
		return 2
	}

	dbURL := os.Getenv("BIFROST_HISTORY_DATABASE_URL")
	if dbURL == "" {
		fmt.Fprintln(diagnostics, "set BIFROST_HISTORY_DATABASE_URL to the explicit target database")
		return 2
	}
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		fmt.Fprintln(diagnostics, "invalid BIFROST_HISTORY_DATABASE_URL")
		return 2
	}
	defer pool.Close()
	encode := json.NewEncoder(output)
	store := historymigration.New(pool)
	switch command {
	case "migrate":
		var count int
		count, err = store.Migrate(ctx, through, limit, func(ref historymigration.BatchRef) error {
			return encode.Encode(ref)
		})
		if err == nil {
			err = encode.Encode(map[string]int{"convertedBatches": count})
		}
	case "verify":
		var summary historymigration.Summary
		summary, err = store.Verify(ctx, through, func(finding historymigration.Finding) error {
			return encode.Encode(finding)
		})
		if err == nil {
			err = encode.Encode(summary)
			if err == nil && (summary.Differences != 0 || summary.Pending != 0) {
				return 3
			}
		}
	case "legacy-read":
		var batch current.Batch
		batch, err = current.NewService(ctx, pool, nil).Load(ctx, batchID, nil)
		if err == nil {
			items := 0
			for _, wallet := range batch.Runs {
				items += len(wallet.Result.Items)
			}
			err = encode.Encode(struct {
				historymigration.BatchRef
				Wallets int `json:"wallets"`
				Items   int `json:"items"`
			}{historymigration.BatchRef{ID: batch.ID, TargetAt: batch.At}, len(batch.Runs), items})
		}
	}
	if err != nil {
		var batchErr *historymigration.BatchError
		if errors.As(err, &batchErr) && batchErr.ID != "" {
			fmt.Fprintf(diagnostics, "%s failed for batch %s (%s)\n", command, batchErr.ID, applog.FailureReason(err))
		} else {
			fmt.Fprintf(diagnostics, "%s failed (%s)\n", command, applog.FailureReason(err))
		}
		return 1
	}
	return 0
}
