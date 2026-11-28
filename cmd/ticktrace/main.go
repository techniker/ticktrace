// Command ticktrace is the TickTrace CLI entrypoint.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"sixtopia.net/ticktrace/internal/admin"
	"sixtopia.net/ticktrace/internal/adminsvc"
	"sixtopia.net/ticktrace/internal/api"
	"sixtopia.net/ticktrace/internal/auth"
	"sixtopia.net/ticktrace/internal/cli"
	"sixtopia.net/ticktrace/internal/collector"
	"sixtopia.net/ticktrace/internal/comparer"
	"sixtopia.net/ticktrace/internal/config"
	"sixtopia.net/ticktrace/internal/deviceapi"
	"sixtopia.net/ticktrace/internal/gnssenv"
	"sixtopia.net/ticktrace/internal/graphsvc"
	"sixtopia.net/ticktrace/internal/httpsec"
	"sixtopia.net/ticktrace/internal/netmode"
	"sixtopia.net/ticktrace/internal/ntp"
	"sixtopia.net/ticktrace/internal/secret"
	"sixtopia.net/ticktrace/internal/snmppoll"
	"sixtopia.net/ticktrace/internal/statsapi"
	"sixtopia.net/ticktrace/internal/status"
	"sixtopia.net/ticktrace/internal/store"
	"sixtopia.net/ticktrace/internal/web"
)

var version = "dev"

const (
	shutdownTimeout   = 10 * time.Second
	readHeaderTimeout = 10 * time.Second
	// serverWriteTimeout must exceed the graph request budget.
	serverWriteTimeout = 30 * time.Second
	isolatedMsg        = "ticktrace requires network_mode: host for kernel timestamps (set TICKTRACE_ALLOW_BRIDGE=1 to override with reduced accuracy)"
)

// writeVersion prints the build version (set with -ldflags "-X main.version=...").
func writeVersion(w io.Writer) {
	fmt.Fprintln(w, version)
}

// healthURL maps a listen address to the loopback URL of the health route.
func healthURL(listen string) string {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return "http://127.0.0.1:8080/healthz"
	}
	if ip := net.ParseIP(host); host == "" || (ip != nil && ip.IsUnspecified()) {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port) + "/healthz"
}

// healthcheck probes /healthz of the local instance for container health
// checks (the image has no shell or curl). Exit 0 when healthy. It reads
// only TICKTRACE_LISTEN (default config.DefaultListen), not the rest of the
// configuration, so it also works without the database URL and the secret
// key in the environment.
func healthcheck(getenv func(string) string, stderr io.Writer) int {
	listen := getenv("TICKTRACE_LISTEN")
	if listen == "" {
		listen = config.DefaultListen
	}
	client := &http.Client{Timeout: 4 * time.Second}
	resp, err := client.Get(healthURL(listen))
	if err != nil {
		fmt.Fprintln(stderr, "ticktrace: healthcheck:", err)
		return 1
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		fmt.Fprintln(stderr, "ticktrace: healthcheck: status", resp.Status)
		return 1
	}
	return 0
}

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "usage: ticktrace <serve|server|snmp|api|setting|link|text|graph|retention|admin|healthcheck|version>")
		return 2
	}
	switch args[0] {
	case "serve":
		return serve()
	case "server":
		return serverCmd(args[1:])
	case "snmp":
		return snmpCmd(args[1:])
	case "api":
		return apiCmd(args[1:])
	case "setting":
		return withStore(func(ctx context.Context, st *store.Store) error {
			return cli.RunSetting(ctx, st, cliAudit(st), args[1:], os.Stdout)
		})
	case "link":
		return withStore(func(ctx context.Context, st *store.Store) error {
			return cli.RunLink(ctx, st, cliAudit(st), args[1:], os.Stdout)
		})
	case "text":
		return withStore(func(ctx context.Context, st *store.Store) error {
			return cli.RunText(ctx, st, cliAudit(st), args[1:], os.Stdin, os.Stdout)
		})
	case "graph":
		return withStore(func(ctx context.Context, st *store.Store) error {
			return cli.RunGraph(ctx, st, cliAudit(st), args[1:], os.Stdout)
		})
	case "retention":
		return withStore(func(ctx context.Context, st *store.Store) error {
			return cli.RunRetention(ctx, st, cliAudit(st), args[1:], os.Stdout)
		})
	case "admin":
		return withStore(func(ctx context.Context, st *store.Store) error {
			return cli.RunAdmin(ctx, cli.AdminDeps{
				Store:  st,
				Hasher: auth.NewHasher(auth.DefaultParams, 1),
				Now:    time.Now,
				Log:    slog.New(slog.NewJSONHandler(os.Stderr, nil)),
			}, args[1:], os.Stdin, os.Stdout)
		})
	case "healthcheck":
		return healthcheck(os.Getenv, os.Stderr)
	case "version":
		writeVersion(os.Stdout)
		return 0
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n", args[0])
		return 2
	}
}

// securityHeaders builds the route-specific security headers. The CSP
// allows the inline scripts of the embedded index.html (the pre-paint theme
// script) by their SHA-256, computed here from the file actually served.
func securityHeaders(cfg config.Config, trust *auth.ProxyTrust, dist fs.FS) (*httpsec.Headers, error) {
	var hashes []string
	if b, err := fs.ReadFile(dist, "index.html"); err == nil {
		hashes = httpsec.InlineScriptHashes(b)
	}
	return httpsec.NewHeaders(httpsec.Options{
		ReportOnlyCSP:  cfg.CSPReportOnly,
		FrameAncestors: cfg.FrameAncestors,
		ScriptHashes:   hashes,
		PublicOrigin:   cfg.PublicOrigin,
		HSTS:           cfg.HSTS,
		IsHTTPS:        trust.IsHTTPS,
	})
}

// routes sends /api/admin/ to the admin API and everything else to the
// public API and dashboard.
func routes(adminAPI, public http.Handler) http.Handler {
	root := http.NewServeMux()
	root.Handle("/api/admin/", adminAPI)
	root.Handle("/", public)
	return root
}

// site is the whole HTTP handler: the routes behind the security headers of
// each path's class (httpsec.ClassOf): Admin for /admin and /api/admin,
// Image for /graph/, Public for the rest.
func site(headers *httpsec.Headers, adminAPI, public http.Handler) http.Handler {
	return headers.Handler(routes(adminAPI, public))
}

// newAdminAPI builds the admin API (/api/admin/): server-side sessions,
// the layered CSRF check trusting TICKTRACE_PUBLIC_ORIGIN, the client
// address from the trusted proxies, the audit log, and the management
// endpoints. "Test now" gets a transport and an SNMP poller of its own, so
// a test never touches the sockets or the state of the measuring loops.
func newAdminAPI(cfg config.Config, st *store.Store, box *secret.Box, hasher *auth.Hasher, trust *auth.ProxyTrust,
	networkMode, iface string, preview admin.GraphPreviewer, log *slog.Logger) (*admin.Handler, error) {
	var origins []string
	if cfg.PublicOrigin != "" {
		origins = append(origins, cfg.PublicOrigin)
	}
	csrf, err := httpsec.NewCSRF(origins...)
	if err != nil {
		return nil, err
	}
	return admin.New(admin.Deps{
		Store:        st,
		Sessions:     auth.NewSessions(st, time.Now),
		Hasher:       hasher,
		Box:          box,
		CSRF:         csrf,
		ClientIP:     trust.ClientIP,
		Now:          time.Now,
		Log:          log,
		PublicOrigin: cfg.PublicOrigin,
		Prober:       adminsvc.BurstProber{Transport: ntp.NewTransport()},
		Poller:       snmppoll.New(snmppoll.Deps{Store: st, Box: box, Log: log}),
		APIPoller:    deviceapi.New(deviceapi.Deps{Store: st, Box: box, Log: log}),
		NetworkMode:  networkMode,
		Interface:    iface,
		GraphPreview: preview,
	})
}

// warnCSPReportOnly warns at every start while the Content Security Policy
// is only reported (TICKTRACE_CSP_REPORT_ONLY=1): a debugging switch.
func warnCSPReportOnly(log *slog.Logger, cfg config.Config) {
	if cfg.CSPReportOnly {
		log.Warn("TICKTRACE_CSP_REPORT_ONLY=1: the Content Security Policy is reported but not enforced (frame-ancestors excepted). " +
			"This is a debugging switch: never leave it on in production")
	}
}

// logWSPerClient states at startup whether the per-client time WebSocket
// cap is active, and why.
func logWSPerClient(log *slog.Logger, cfg config.Config) {
	switch {
	case cfg.WSPerClientMax > 0:
		log.Info("time websocket per-client cap active", "max_per_client", cfg.WSPerClientMax, "explicit", cfg.WSPerClientExplicit)
	case cfg.WSPerClientExplicit:
		log.Info("time websocket per-client cap off (TICKTRACE_WS_PER_CLIENT_MAX=0); the global cap still applies")
	default:
		log.Info("time websocket per-client cap off: TICKTRACE_TRUSTED_PROXIES is not set, and behind a reverse proxy every client would share the proxy's address. " +
			"Set TICKTRACE_TRUSTED_PROXIES to the proxy addresses (default cap 8 per client) or TICKTRACE_WS_PER_CLIENT_MAX to enable it; the global cap still applies")
	}
}

// withStore opens the configured store, runs fn and maps an error to exit code 1.
func withStore(fn func(context.Context, *store.Store) error) int {
	cfg, err := config.FromEnv(os.Getenv)
	if err != nil {
		fmt.Fprintln(os.Stderr, "ticktrace:", err)
		return 1
	}
	ctx := context.Background()
	st, err := store.Open(ctx, cfg.DBURL, store.WithMaxConns(cfg.DBMaxConns))
	if err != nil {
		fmt.Fprintln(os.Stderr, "ticktrace: open store:", err)
		return 1
	}
	defer st.Close()
	if err := fn(ctx, st); err != nil {
		fmt.Fprintln(os.Stderr, "ticktrace:", err)
		return 1
	}
	return 0
}

// cliAudit records the changes of the management commands in audit_log
// (actor "cli"), with the audit events' JSON log lines on stderr.
func cliAudit(st *store.Store) cli.Audit {
	return cli.Audit{W: st, Log: slog.New(slog.NewJSONHandler(os.Stderr, nil)), Now: time.Now}
}

func serverCmd(args []string) int {
	cfg, err := config.FromEnv(os.Getenv)
	if err != nil {
		fmt.Fprintln(os.Stderr, "ticktrace:", err)
		return 1
	}
	ctx := context.Background()
	st, err := store.Open(ctx, cfg.DBURL, store.WithMaxConns(cfg.DBMaxConns))
	if err != nil {
		fmt.Fprintln(os.Stderr, "ticktrace: open store:", err)
		return 1
	}
	defer st.Close()
	if err := cli.RunServer(ctx, st, cliAudit(st), args, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "ticktrace:", err)
		return 1
	}
	return 0
}

func snmpCmd(args []string) int {
	cfg, err := config.FromEnv(os.Getenv)
	if err != nil {
		fmt.Fprintln(os.Stderr, "ticktrace:", err)
		return 1
	}
	box, err := secret.New(cfg.SecretKey)
	if err != nil {
		fmt.Fprintln(os.Stderr, "ticktrace:", err)
		return 1
	}
	ctx := context.Background()
	st, err := store.Open(ctx, cfg.DBURL, store.WithMaxConns(cfg.DBMaxConns))
	if err != nil {
		fmt.Fprintln(os.Stderr, "ticktrace: open store:", err)
		return 1
	}
	defer st.Close()
	d := cli.SNMPDeps{Store: st, Box: box, Poller: snmppoll.New(snmppoll.Deps{Store: st, Box: box}), Audit: cliAudit(st)}
	if err := cli.RunSNMP(ctx, d, args, os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "ticktrace:", err)
		return 1
	}
	return 0
}

func apiCmd(args []string) int {
	cfg, err := config.FromEnv(os.Getenv)
	if err != nil {
		fmt.Fprintln(os.Stderr, "ticktrace:", err)
		return 1
	}
	box, err := secret.New(cfg.SecretKey)
	if err != nil {
		fmt.Fprintln(os.Stderr, "ticktrace:", err)
		return 1
	}
	ctx := context.Background()
	st, err := store.Open(ctx, cfg.DBURL, store.WithMaxConns(cfg.DBMaxConns))
	if err != nil {
		fmt.Fprintln(os.Stderr, "ticktrace: open store:", err)
		return 1
	}
	defer st.Close()
	svc := adminsvc.NewDeviceAPI(st, box, deviceapi.New(deviceapi.Deps{Store: st, Box: box}))
	if err := cli.RunAPI(ctx, cli.APIDeps{Store: st, Service: svc, Audit: cliAudit(st)}, args, os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "ticktrace:", err)
		return 1
	}
	return 0
}

func serve() int {
	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	cfg, err := config.FromEnv(os.Getenv)
	if err != nil {
		fmt.Fprintln(os.Stderr, "ticktrace:", err)
		return 1
	}

	mode, iface, err := netmode.SystemEnv().Detect()
	if err != nil {
		log.Warn("network mode detection failed", "err", err)
	}
	switch mode {
	case netmode.Isolated:
		if !cfg.AllowBridge {
			fmt.Fprintln(os.Stderr, isolatedMsg)
			return 2
		}
		log.Warn("isolated network mode allowed by TICKTRACE_ALLOW_BRIDGE; timestamps have reduced accuracy", "interface", iface)
	case netmode.Unknown:
		log.Warn("network mode unknown; continuing", "interface", iface)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()

	st, err := store.Open(ctx, cfg.DBURL, store.WithMaxConns(cfg.DBMaxConns))
	if err != nil {
		log.Error("open store", "err", err)
		return 1
	}
	defer st.Close()

	st.SetLogger(log)

	box, err := secret.New(cfg.SecretKey)
	if err != nil {
		log.Error("secret key", "err", err)
		return 1
	}

	hasher := auth.NewHasher(auth.DefaultParams, auth.MaxConcurrentHashes)
	if err := bootstrapAdmin(ctx, log, st, hasher, os.Getenv, os.ReadFile, os.Stat, time.Now); err != nil {
		log.Error("admin bootstrap", "err", err)
		return 1
	}

	col := collector.New(collector.Deps{
		Store:              st,
		Transport:          ntp.NewTransport(),
		Log:                log,
		MaxProbesPerSecond: cfg.MaxProbesPerSecond,
	})
	// The SNMP poller shares only the store with the collector, so SNMP
	// never delays NTP probing.
	poller := snmppoll.New(snmppoll.Deps{Store: st, Box: box, Log: log})
	// The device API poller (meinbergOS REST) likewise shares only the
	// store; its errors never change a server's NTP status.
	apiPoller := deviceapi.New(deviceapi.Deps{Store: st, Box: box, Log: log})
	// The comparer likewise shares only the store: it recomputes the
	// comparisons of recent epochs from stored samples.
	cmp := comparer.New(comparer.Deps{Store: st, Log: log})
	// The signal environment analysis likewise shares only the store: it
	// indexes the satellites the device API poller stored.
	gnss := gnssenv.NewRunner(st, nil, log)
	// The status evaluator also shares only the store: once per epoch,
	// after the comparer, it records server status changes.
	statusEval := status.New(status.Deps{Store: st, Log: log})
	trust := auth.NewProxyTrust(cfg.TrustedProxies)
	headers, err := securityHeaders(cfg, trust, web.Dist())
	if err != nil {
		log.Error("security headers", "err", err)
		return 1
	}
	if cfg.HSTS && len(cfg.TrustedProxies) == 0 {
		log.Warn("TICKTRACE_HSTS is set but TICKTRACE_TRUSTED_PROXIES is empty: HSTS is only sent behind a trusted proxy reporting https")
	}
	// One statistics service for the JSON API and the stability graphs:
	// one result cache and one build limit.
	statsSvc := statsapi.New(st, statsapi.DefaultCacheEntries)
	// The image route takes its headers from the Image class of the same
	// security headers that wrap every route.
	graphs := graphsvc.New(graphsvc.Config{Graphs: st, Loader: graphsvc.NewLoader(st, statsSvc),
		Headers: graphsvc.ImageHeaders(headers), Log: log})
	apiOpts := []api.Option{
		api.WithStats(statsSvc),
		api.WithGraphs(graphs),
		api.WithOrigins(cfg.AllowedOrigins...),
		api.WithSPA(web.Dist()),
		api.WithClientIP(trust.ClientIP),
		api.WithTimePerClient(cfg.WSPerClientMax),
	}
	warnCSPReportOnly(log, cfg)
	logWSPerClient(log, cfg)
	if cfg.NoMonitor {
		apiOpts = append(apiOpts, api.WithMonitorDisabled())
	}
	// The admin preview of a graph comes from the same renderer and cache.
	adminAPI, err := newAdminAPI(cfg, st, box, hasher, trust, mode.String(), iface, graphs, log)
	if err != nil {
		log.Error("admin api", "err", err)
		return 1
	}
	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           site(headers, adminAPI, api.New(st, mode.String(), iface, apiOpts...)),
		ReadHeaderTimeout: readHeaderTimeout,
		WriteTimeout:      serverWriteTimeout,
		IdleTimeout:       60 * time.Second,
	}
	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		log.Error("listen", "addr", cfg.Listen, "err", err)
		return 1
	}

	// monitor runs one of the measuring loops (collector, SNMP poller,
	// comparer, status evaluator), or none with TICKTRACE_NO_MONITOR.
	monitor := func(run func()) chan struct{} {
		done := make(chan struct{})
		if cfg.NoMonitor {
			close(done)
			return done
		}
		go func() {
			defer close(done)
			run()
		}()
		return done
	}
	if cfg.NoMonitor {
		log.Warn("TICKTRACE_NO_MONITOR set: serving stored data only, no probing, polling or status evaluation")
	}
	collDone := monitor(func() {
		if err := col.Run(ctx); err != nil {
			log.Error("collector", "err", err)
		}
	})
	// Retention and compression are housekeeping: they run after the
	// collector has started, bounded in time, and a failure is only logged,
	// so they never delay or stop NTP measurement. The policies are applied
	// again the next time the service starts.
	policyDone := make(chan struct{})
	go func() {
		defer close(policyDone)
		pctx, cancel := context.WithTimeout(ctx, store.ApplyPoliciesTimeout)
		defer cancel()
		if err := st.ApplyPolicies(pctx); err != nil {
			log.Error("apply retention and compression policies", "err", err)
		}
	}()
	// Expired admin sessions are deleted periodically (expiry itself is
	// enforced on every request).
	sweepDone := make(chan struct{})
	go func() {
		defer close(sweepDone)
		adminAPI.RunSweeper(ctx, admin.SweepInterval)
	}()
	pollDone := monitor(func() { poller.Run(ctx) })
	apiDone := monitor(func() { apiPoller.Run(ctx) })
	cmpDone := monitor(func() { cmp.Run(ctx) })
	gnssDone := monitor(func() { gnss.Run(ctx) })
	evalDone := monitor(func() { statusEval.Run(ctx) })
	httpErr := make(chan error, 1)
	go func() { httpErr <- srv.Serve(ln) }()
	log.Info("serving", "addr", cfg.Listen, "network_mode", mode.String())

	code := 0
	select {
	case <-ctx.Done():
		stop() // restore default signal handling: a second signal terminates
		log.Info("shutting down")
	case err := <-httpErr:
		if !errors.Is(err, http.ErrServerClosed) {
			log.Error("http server", "err", err)
			code = 1
		}
		stop()
	}
	sctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(sctx); err != nil {
		log.Error("http shutdown", "err", err)
		_ = srv.Close()
	}
	<-collDone
	<-policyDone
	<-pollDone
	<-apiDone
	<-cmpDone
	<-gnssDone
	<-evalDone
	<-sweepDone
	return code
}
