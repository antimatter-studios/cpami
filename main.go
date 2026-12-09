// Command cpami is the CLIProxyAPI Management Interface: one account list, typed
// quota, and a stateless recommendation of which account to use, all read
// through the gateway.
//
//	cpami [serve] [--addr :8099] [--gateway URL]   run the dashboard and HTTP API
//	cpami account list|quota, next, health   the same, as a CLI
//	cpami config path|list|get|set|unset   the local config file
//	cpami --version                        print the version
//
// With no subcommand it serves, so `cpami -addr :8099` and the container's CMD
// keep working. See `cpami help`.
//
// It records nothing: next reads the accounts and says which to use. The dashboard
// and HTTP API change a credential only when asked: enable or disable it, ask the
// gateway to refresh it, delete it, and sign in. CPAMI never writes gateway
// config, a provider key or a token, and holds one secret: the gateway's
// management key, which is also the bearer its own HTTP API asks for. It calls no
// provider directly.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"syscall"
	"time"

	"cpami/internal/accounts"
	"cpami/internal/cli"
	"cpami/internal/config"
	"cpami/internal/web"
)

// Set at build time by -ldflags "-X main.version=... -X main.commit=... -X main.date=...".
var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

func versionLine() string {
	return fmt.Sprintf("cpami %s (commit %s, built %s)", version, commit, date)
}

func env(getenv func(string) string, key, fallback string) string {
	if v := getenv(key); v != "" {
		return v
	}
	return fallback
}

// listenAddr is the address serve listens on: the -addr flag, then CPAMI_ADDR,
// then the config file's addr (conf answers both), then :8099.
func listenAddr(flagAddr string, conf func(string) string) string {
	if flagAddr != "" {
		return flagAddr
	}
	return env(conf, "CPAMI_ADDR", ":8099")
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, os.Getenv))
}

// run dispatches one command line and returns the exit code.
func run(args []string, stdout, stderr io.Writer, getenv func(string) string) int {
	switch {
	case len(args) > 0 && args[0] == "version":
		if len(args) > 1 {
			fmt.Fprintf(stderr, "cpami version: unexpected argument %q\n", args[1])
			return cli.ExitUsage
		}
		fmt.Fprintln(stdout, versionLine())
		return cli.ExitOK
	case len(args) > 0 && args[0] == "serve":
		return serve(args[1:], stdout, stderr, getenv)
	case len(args) > 0 && !strings.HasPrefix(args[0], "-"):
		return cli.Run(args, stdout, stderr, getenv)
	}
	return serve(args, stdout, stderr, getenv) // no subcommand: today's behaviour
}

// serve runs the dashboard and returns the exit code.
func serve(args []string, stdout, stderr io.Writer, getenv func(string) string) int {
	fs := flag.NewFlagSet("cpami serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, cli.Usage) }
	addr := fs.String("addr", "", "listen address (default $CPAMI_ADDR, then the config file's addr, else :8099)")
	fs.StringVar(addr, "a", "", "the same as --addr")
	gateway := fs.String("gateway", "", "gateway URL (default $CPAMI_GATEWAY_URL)")
	fs.StringVar(gateway, "g", "", "the same as --gateway")
	configPath := fs.String("config", "", "config file (default $CPAMI_CONFIG, else the user's cpami/config.json)")
	fs.StringVar(configPath, "c", "", "the same as --config")
	// One flag: the flag package takes -version and --version alike. Only
	// --version is documented, and -V is the short form.
	showVersion := fs.Bool("version", false, "print the version and exit (cpami --version)")
	fs.BoolVar(showVersion, "V", false, "the same as --version")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return cli.ExitOK
		}
		return cli.ExitUsage
	}
	if *showVersion {
		fmt.Fprintln(stdout, versionLine())
		return cli.ExitOK
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "cpami serve: unexpected argument %q\n", fs.Arg(0))
		return cli.ExitUsage
	}

	// flag > environment > config file > default; the file never beats the
	// environment, so an environment-only deployment is unchanged.
	conf, err := config.Layered(*configPath, getenv, runtime.GOOS)
	if err != nil {
		fmt.Fprintf(stderr, "cpami: %v\n", err)
		return cli.ExitFail
	}
	reg := accounts.NewRegistry()
	reg.ConfigureFromEnv(conf)
	if *gateway != "" {
		reg.GatewayURL = *gateway
	}
	listen := listenAddr(*addr, conf)
	if reg.GatewayKey == "" {
		// Without the management key no caller can be verified, so the server
		// would refuse everything but /healthz. Say so rather than look broken.
		log.Print("CPAMI_MANAGEMENT_KEY is not set: every request except /healthz will be refused")
	}

	srv := &http.Server{
		Addr:              listen,
		Handler:           web.New(reg),
		ReadHeaderTimeout: 5 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown)
	}()

	log.Printf("cpami listening on %s (gateway=%s)", listen, reg.GatewayURL)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Print(err)
		return cli.ExitFail
	}
	return cli.ExitOK
}
