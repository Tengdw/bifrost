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
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	os.Exit(run(ctx, os.Args[1:], os.Stdout, os.Stderr))
}

func run(ctx context.Context, args []string, output, diagnostics io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(diagnostics, "usage: bifrost-history migrate (-all | -through RFC3339) [-limit N] [-summary-only] | "+
			"verify (-all | -through RFC3339) [-summary-only] | legacy-read -batch UUID")
		return 2
	}
	command := args[0]
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	// flag.Parse 的诊断可能回显误传到命令行的连接配置。
	flags.SetOutput(io.Discard)
	var cutoff, batchID string
	var all, summaryOnly bool
	var limit int
	switch command {
	case "migrate", "verify":
		flags.StringVar(&cutoff, "through", "", "inclusive legacy requested_at cutoff (RFC3339)")
		flags.BoolVar(&all, "all", false, "include all legacy batches regardless of requested_at")
		flags.BoolVar(&summaryOnly, "summary-only", false, "emit only the final JSON summary")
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
		flags.SetOutput(diagnostics)
		if !errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(diagnostics, "invalid arguments")
		}
		flags.Usage()
		return 2
	}
	var hasCutoff, hasAll bool
	flags.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "through":
			hasCutoff = true
		case "all":
			hasAll = true
		}
	})
	var through time.Time
	var err error
	if hasCutoff {
		through, err = time.Parse(time.RFC3339Nano, cutoff)
	}
	if command != "legacy-read" && ((!all && !hasCutoff) || (hasAll && hasCutoff)) {
		fmt.Fprintln(diagnostics, "select exactly one of -all and -through")
		return 2
	}
	if flags.NArg() != 0 || err != nil || limit < 0 || (hasCutoff && through.IsZero()) || (command == "legacy-read" && batchID == "") {
		flags.SetOutput(diagnostics)
		flags.Usage()
		return 2
	}

	config, err := databaseConfig(os.Getenv)
	if err != nil {
		fmt.Fprintln(diagnostics, err)
		return 2
	}
	pool, err := openDatabase(ctx, config)
	if err != nil {
		fmt.Fprintln(diagnostics, err)
		return 1
	}
	defer pool.Close()
	encode := json.NewEncoder(output)
	store := historymigration.New(pool)
	switch command {
	case "migrate":
		var count int
		emit := func(ref historymigration.BatchRef) error {
			return encode.Encode(ref)
		}
		if summaryOnly {
			emit = nil
		}
		if all {
			count, err = store.MigrateAll(ctx, limit, emit)
		} else {
			count, err = store.Migrate(ctx, through, limit, emit)
		}
		if err == nil {
			err = encode.Encode(map[string]int{"convertedBatches": count})
		}
	case "verify":
		var summary historymigration.Summary
		emit := func(finding historymigration.Finding) error {
			return encode.Encode(finding)
		}
		var findings map[string]int
		if summaryOnly {
			findings = make(map[string]int)
			emit = func(finding historymigration.Finding) error {
				findings[finding.Code]++
				return nil
			}
		}
		if all {
			summary, err = store.VerifyAllWithFindings(ctx, emit)
		} else {
			summary, err = store.Verify(ctx, through, emit)
		}
		if err == nil {
			if summaryOnly {
				err = encode.Encode(struct {
					historymigration.Summary
					Findings map[string]int `json:"findings"`
				}{summary, findings})
			} else {
				err = encode.Encode(summary)
			}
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
		reason := applog.FailureReason(err)
		if errors.Is(err, historymigration.ErrWorkspaceLocked) {
			reason = historymigration.ErrWorkspaceLocked.Error()
		}
		fmt.Fprintf(diagnostics, "%s failed (%s)\n", command, reason)
		return 1
	}
	return 0
}
