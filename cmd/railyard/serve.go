package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/betulaydurmuss/railyard/internal/config"
	"github.com/betulaydurmuss/railyard/internal/demo"
	"github.com/betulaydurmuss/railyard/internal/history"
	"github.com/betulaydurmuss/railyard/internal/logging"
	"github.com/betulaydurmuss/railyard/internal/runner"
	"github.com/betulaydurmuss/railyard/internal/sched"
	"github.com/betulaydurmuss/railyard/internal/server"
)

func init() {
	register(command{"serve", "run the schedule and host the panel", serve})
}

func serve(args []string, stdout, stderr io.Writer) error {
	fs := newFlags("serve", stderr, "[config]")
	addr := fs.String("addr", "127.0.0.1:8746", "panel listen address")
	listenAny := fs.Bool("listen-any", false, "permit a panel address other than loopback")
	token := fs.String("token", os.Getenv("RAILYARD_TOKEN"), "API token (default $RAILYARD_TOKEN)")
	readOnly := fs.Bool("read-only", false, "refuse dispatch, cancel, pause and resume from the panel")
	data := fs.String("data", "railyard-data", "directory for trip history (empty keeps it in memory)")
	keep := fs.Int("keep", history.DefaultKeep, "trips kept per line")
	demoMode := fs.Bool("demo", false, "run an invented network whose stations only pretend to work")
	speed := fs.Float64("demo-speed", 1, "how much faster than normal demo stations finish")
	logFormat := fs.String("log-format", "text", "log format: text or json")
	logLevel := fs.String("log-level", "info", "log level")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 1 {
		fs.Usage()
		return errUsage
	}
	if err := checkPanel(*addr, *listenAny); err != nil {
		return err
	}
	if *listenAny && *token == "" {
		return errors.New("-listen-any needs -token (or $RAILYARD_TOKEN): the panel can start commands")
	}
	log, err := logging.New(stderr, *logFormat, *logLevel)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	var (
		netw *config.Network
		run  runner.Runner = runner.Exec{}
		meta               = server.Meta{Version: version, Started: time.Now().UTC(), Mode: "live"}
		hist *history.Store
	)
	if *demoMode {
		netw = demo.Load()
		seed := uint64(time.Now().UnixNano()) //nolint:gosec // seed only
		run = demo.NewRunner(seed, *speed)
		meta.Mode, meta.Config = "demo", "demo://northgate"
		if hist, err = history.Open("", *keep); err != nil {
			return err
		}
		demo.Seed(hist, netw, time.Now(), 36*time.Hour, seed)
	} else {
		path := "railyard.json"
		if fs.NArg() == 1 {
			path = fs.Arg(0)
		}
		if netw, err = config.Load(path); err != nil {
			return err
		}
		meta.Config = path
		if hist, err = history.Open(*data, *keep); err != nil {
			return err
		}
	}
	defer hist.Close()
	meta.Name, meta.Timezone = netw.Name, netw.Location().String()

	sc := sched.New(sched.Options{Network: netw, Runner: run, History: hist, Log: log})
	done := make(chan struct{})
	go func() { sc.Run(ctx); close(done) }()

	srv := &http.Server{
		Addr:              *addr,
		Handler:           server.New(server.Options{Sched: sc, History: hist, Log: log, Token: *token, ReadOnly: *readOnly, Meta: meta}),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}
	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		return err
	}
	link := panelURL(ln.Addr().String(), *token)
	log.Info("panel", "url", link, "mode", meta.Mode, "lines", len(netw.Lines))
	fmt.Fprintf(stdout, "panel: %s\n", link)
	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()
	select {
	case err := <-errc:
		stop()
		<-done
		return err
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err = srv.Shutdown(shutdown)
	log.Info("stopping trips in service")
	<-done
	return err
}

// checkPanel refuses a panel address outside loopback unless allowed.
func checkPanel(addr string, any bool) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("listen address %q: %w", addr, err)
	}
	if any || strings.EqualFold(host, "localhost") {
		return nil
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return nil
	}
	return fmt.Errorf("refusing to serve the panel on %q: use a loopback address or pass -listen-any with -token", addr)
}

func panelURL(addr, token string) string {
	u := url.URL{Scheme: "http", Host: addr, Path: "/"}
	if token != "" {
		u.RawQuery = url.Values{"token": {token}}.Encode()
	}
	return u.String()
}
