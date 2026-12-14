// ABOUTME: budget-hop entry point: the hop between an agent and Bedrock that bounds every model call under
// ABOUTME: a spend cap. `count-latency` measures CountTokens from this process. A bad start exits non-zero.
// SPDX-License-Identifier: Apache-2.0
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"

	"github.com/peopleforrester/guard-proxy-agenticburn/internal/budget"
	"github.com/peopleforrester/guard-proxy-agenticburn/internal/hop"
	"github.com/peopleforrester/guard-proxy-agenticburn/internal/logging"
)

// shutdownGrace bounds how long in-flight calls may finish after SIGTERM. It matches the Kubernetes
// default terminationGracePeriodSeconds; a call still open after it is counted in full at the next start.
const shutdownGrace = 30 * time.Second

// credentialsWait bounds the first read of the AWS credentials, made before the port is bound.
const credentialsWait = 10 * time.Second

func main() {
	run := serve
	if len(os.Args) > 1 && os.Args[1] == "count-latency" {
		run = countLatency
	}
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "budget-hop:", err)
		os.Exit(1)
	}
}

// credentials is the AWS SDK's own credential chain (the environment, EKS Pod Identity, IRSA), read once
// so that a process with none stops here rather than refusing every request.
func credentials(ctx context.Context, region string) (aws.CredentialsProvider, error) {
	cfg, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion(region))
	if err != nil {
		return nil, fmt.Errorf("loading the AWS configuration: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, credentialsWait)
	defer cancel()
	if _, err := cfg.Credentials.Retrieve(ctx); err != nil {
		return nil, fmt.Errorf("no AWS credentials to call Bedrock with: %w", err)
	}
	return cfg.Credentials, nil
}

func serve() error {
	configPath := flag.String("config", "", "path to the YAML config file (required)")
	listen := flag.String("listen", "", "address to listen on, overriding the config's listen")
	flag.Parse()
	if flag.NArg() > 0 {
		return fmt.Errorf("unexpected arguments: %v", flag.Args())
	}
	cfg, err := hop.LoadConfig(*configPath)
	if err != nil {
		return err
	}
	if *listen != "" {
		cfg.Listen = *listen
	}
	creds, err := credentials(context.Background(), cfg.Bedrock.Region)
	if err != nil {
		return err
	}
	limit, err := budget.FromUSD(cfg.CapUSD)
	if err != nil {
		return err
	}
	// The ledger closes last, after every in-flight call has settled.
	ledger, err := budget.Open(cfg.StorePath, limit)
	if err != nil {
		return err
	}
	defer ledger.Close()

	log := logging.Named(os.Stdout, "budget-hop")
	if lost := ledger.Recovered(); lost > 0 {
		log.Warn(fmt.Sprintf("the last process stopped with model calls in flight: their reservations, $%.6f, count as spent", lost.USD()),
			"event", "budget_recovered", "recovered_usd", lost.USD())
	}
	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: hop.New(cfg, log, ledger, creds), ReadHeaderTimeout: 10 * time.Second}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()
	state := ledger.State()
	log.Info(fmt.Sprintf("listening on %s, Bedrock %s, cap $%.2f, spent $%.6f", ln.Addr(), cfg.Bedrock.Endpoint, state.Cap.USD(), state.Spent.USD()))

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownGrace)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// countLatency measures CountTokens from this process, with the config, credentials, signing and model
// lookup a request goes through, and prints each call and a one-line summary. It opens no ledger and
// calls no model, so it runs beside a serving hop.
func countLatency() error {
	flags := flag.NewFlagSet("count-latency", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	configPath := flags.String("config", "", "path to the YAML config file (required)")
	model := flags.String("model", "", "the model id or inference profile a request would name (required)")
	calls := flags.Int("calls", 20, "how many CountTokens calls to make; the first is the cold one")
	requestPath := flags.String("request", "", "a file holding the Converse request to count; a one-line question when unset")
	if err := flags.Parse(os.Args[2:]); err != nil {
		return fmt.Errorf("count-latency: %w", err)
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("count-latency: unexpected arguments: %v", flags.Args())
	}
	if *model == "" {
		return errors.New("count-latency: --model is required")
	}
	cfg, err := hop.LoadConfig(*configPath)
	if err != nil {
		return err
	}
	var request []byte
	if *requestPath != "" {
		if request, err = os.ReadFile(*requestPath); err != nil {
			return fmt.Errorf("count-latency: %w", err)
		}
	}
	creds, err := credentials(context.Background(), cfg.Bedrock.Region)
	if err != nil {
		return err
	}
	got, err := hop.MeasureCount(context.Background(), cfg, creds, *model, request, *calls, os.Stdout)
	if err != nil {
		return fmt.Errorf("count-latency: %w", err)
	}
	fmt.Println(got.Summary(*model))
	return nil
}
