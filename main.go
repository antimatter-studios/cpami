// Command cpami is the CLIProxyAPI Management Interface: one account list, typed
// quota, and a stateless recommendation of which account to use, all read
// through the gateway.
//
//	cpami [serve] [--dashboard-url URL] [--gateway-url URL]   run the dashboard and HTTP API
//	cpami account list|quota, next, health   the same, as a CLI
//	cpami config path|list|get|set|unset   the local config file
//	cpami --version                        print the version
//
// The server starts only when asked: `cpami serve`. Run with nothing, cpami lists
// its commands; it never starts a server by surprise. See `cpami help`.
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
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"runtime"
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

// defaultDashboardURL is where serve runs when nothing says otherwise: this
// machine only. A server that must be reached from elsewhere says so with
// dashboard-url (http://0.0.0.0:8099 listens on every interface).
const defaultDashboardURL = "http://127.0.0.1:8099"

// listenAddr is the host:port serve listens on, taken from the dashboard URL: the
// --dashboard-url flag, then CPAMI_DASHBOARD_URL, then the config file's
// dashboard-url (conf answers both), then defaultDashboardURL. A URL with no port
// listens on 80 (http) or 443 (https).
func listenAddr(flagURL string, conf func(string) string) (string, error) {
	raw := flagURL
	if raw == "" {
		raw = env(conf, "CPAMI_DASHBOARD_URL", defaultDashboardURL)
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("dashboard-url %q must be an http:// or https:// URL, like %s", raw, defaultDashboardURL)
	}
	port := u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[u.Scheme]
	}
	return net.JoinHostPort(u.Hostname(), port), nil
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, os.Getenv))
}

// run dispatches one command line and returns the exit code.
func run(args []string, stdout, stderr io.Writer, getenv func(string) string) int {
	switch {
	// The bare command is the landing screen, not a server: typing "cpami" to
	// see what it does must not start a listener.
	case len(args) == 0:
		return info(stdout, stderr, getenv)
	case len(args) > 0 && args[0] == "serve":
		return serve(args[1:], stdout, stderr, getenv)
	case len(args) > 0 && (args[0] == "--version" || args[0] == "-version" || args[0] == "-V"):
		if len(args) > 1 {
			fmt.Fprintf(stderr, "cpami %s: unexpected argument %q\n", args[0], args[1])
			return cli.ExitUsage
		}
		fmt.Fprintln(stdout, versionLine())
		return cli.ExitOK
	}
	// Everything else is a CLI command; a leading flag that is not --version or
	// --help is not one, and cli.Run lists the commands there are.
	return cli.Run(args, stdout, stderr, getenv)
}

// info is the screen the bare command prints: what CPAMI is, what a person does
// with it, and where its settings come from. It never prints a secret, and it
// never starts a listener.
func info(stdout, stderr io.Writer, getenv func(string) string) int {
	path := config.ResolvePath("", getenv, runtime.GOOS)
	conf, err := config.Layered("", getenv, runtime.GOOS)
	if err != nil {
		fmt.Fprintf(stderr, "cpami: %v\n", err)
		return cli.ExitFail
	}

	fmt.Fprintln(stdout, versionLine())
	fmt.Fprintln(stdout)
	fmt.Fprintln(stdout, "One list of every agent account beside the CLIProxyAPI gateway, with a")
	fmt.Fprintln(stdout, "typed quota and a recommendation of which account to use now.")
	fmt.Fprintln(stdout)
	fmt.Fprintln(stdout, "usage: cpami <command> [options]")
	fmt.Fprintln(stdout)
	fmt.Fprintln(stdout, "  cpami serve               the dashboard and the HTTP API")
	fmt.Fprintln(stdout, "  cpami account list        every account, as JSON")
	fmt.Fprintln(stdout, "  cpami next                the account to use now")
	fmt.Fprintln(stdout, "  cpami config get          every setting, the key masked")
	fmt.Fprintln(stdout, "  cpami help                every command and every option")
	fmt.Fprintln(stdout)
	fmt.Fprintf(stdout, "settings: %s\n", path)
	for _, key := range []struct{ name, shown string }{
		{"gateway-url", firstNonEmpty(conf("CPAMI_GATEWAY_URL"), "not set")},
		{"management-key", func() string {
			if conf("CPAMI_MANAGEMENT_KEY") == "" {
				return "not set"
			}
			// The same mask config get uses, so both screens agree.
			return config.Mask(conf("CPAMI_MANAGEMENT_KEY"))
		}()},
		{"dashboard-url", firstNonEmpty(conf("CPAMI_DASHBOARD_URL"), "not set")},
	} {
		fmt.Fprintf(stdout, "  %-16s %s\n", key.name, key.shown)
	}
	return cli.ExitOK
}

// firstNonEmpty is the info screen's small defaulting helper.
func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}

// webHandler builds the dashboard, with the cookie marked Secure when the
// deployment says a TLS proxy is in front of it.
func webHandler(reg *accounts.Registry, secure bool, base string) http.Handler {
	w := web.New(reg)
	w.SecureCookies(secure)
	w.BasePath(base)
	return w
}

// serve runs the dashboard and returns the exit code.
func serve(args []string, stdout, stderr io.Writer, getenv func(string) string) int {
	fs := flag.NewFlagSet("cpami serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, cli.Usage) }
	dashboardURL := fs.String("dashboard-url", "", "where the dashboard runs; serve listens on its host and port (default $CPAMI_DASHBOARD_URL, then the config file, else "+defaultDashboardURL+")")
	fs.StringVar(dashboardURL, "d", "", "the same as --dashboard-url")
	gateway := fs.String("gateway-url", "", "gateway URL (default $CPAMI_GATEWAY_URL, then the config file)")
	fs.StringVar(gateway, "g", "", "the same as --gateway-url")
	configPath := fs.String("config-file", "", "config file (default $CPAMI_CONFIG_FILE, else the user's cpami/config.json)")
	fs.StringVar(configPath, "c", "", "the same as --config-file")
	// One flag: the flag package takes -version and --version alike. Only
	// --version is documented, and -V is the short form.
	secureCookies := fs.Bool("secure-cookies", false, "mark the session cookie Secure, for a deployment behind a TLS proxy (default $CPAMI_SECURE_COOKIES)")
	basePath := fs.String("base-path", "", "the path the dashboard is mounted under, such as /dashboard (default $CPAMI_BASE_PATH); empty at the root")
	fs.StringVar(basePath, "b", "", "the same as --base-path")
	tlsCert := fs.String("tls-cert", "", "serve HTTPS with this certificate (default $CPAMI_TLS_CERT)")
	tlsKey := fs.String("tls-key", "", "the certificate's key (default $CPAMI_TLS_KEY)")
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
	// The provider's own usage endpoint answers through the gateway, so a
	// credential with no rate-limit headers still shows its quota.
	reg.AskProviders = true
	webSecure := *secureCookies || conf("CPAMI_SECURE_COOKIES") != ""
	if *gateway != "" {
		reg.GatewayURL = *gateway
	}
	listen, err := listenAddr(*dashboardURL, conf)
	if err != nil {
		fmt.Fprintf(stderr, "cpami: %v\n", err)
		return cli.ExitUsage
	}
	if reg.GatewayURL == "" {
		fmt.Fprintf(stderr, "cpami: %v\n", accounts.ErrNoGateway)
		return cli.ExitFail
	}
	if reg.GatewayKey == "" {
		// Without the management key no caller can be verified, so the server
		// would refuse everything but /healthz. Say so rather than look broken.
		log.Printf("%v; every request except /healthz will be refused", accounts.ErrNoKey)
	}

	// A certificate and its key make CPAMI terminate TLS itself, so a deployment
	// can be reached at https:// directly, and the cookie is Secure because
	// r.TLS is set; a TLS proxy in front instead sets --secure-cookies.
	certFile, keyFile := *tlsCert, *tlsKey
	if certFile == "" {
		certFile = conf("CPAMI_TLS_CERT")
	}
	if keyFile == "" {
		keyFile = conf("CPAMI_TLS_KEY")
	}
	if (certFile == "") != (keyFile == "") {
		fmt.Fprintln(stderr, "cpami: --tls-cert and --tls-key go together")
		return cli.ExitUsage
	}

	// A proxy that mounts the dashboard at /dashboard sends /dashboard/... to
	// this process. The flag wins, then the environment and the config file;
	// an empty value is the root, which is what a bare deployment is.
	mount := *basePath
	if mount == "" {
		mount = conf("CPAMI_BASE_PATH")
	}

	srv := &http.Server{
		Addr:              listen,
		Handler:           webHandler(reg, webSecure, mount),
		ReadHeaderTimeout: 5 * time.Second,
		TLSConfig:         &tls.Config{MinVersion: tls.VersionTLS12},
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown)
	}()

	scheme := "http"
	if certFile != "" {
		scheme = "https"
	}
	log.Printf("cpami listening on %s://%s%s (gateway=%s)", scheme, listen, firstNonEmpty(mount, ""), reg.GatewayURL)
	var serveErr error
	if certFile != "" {
		serveErr = srv.ListenAndServeTLS(certFile, keyFile)
	} else {
		serveErr = srv.ListenAndServe()
	}
	if err := serveErr; err != nil && err != http.ErrServerClosed {
		log.Print(err)
		return cli.ExitFail
	}
	return cli.ExitOK
}
