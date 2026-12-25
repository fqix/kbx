package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"github.com/fqix/theseus/internal/relay"
)

type options struct {
	Ports      []string      `mapstructure:"ports"`
	TunnelPort int           `mapstructure:"tunnel-port"`
	HealthPort int           `mapstructure:"health-port"`
	Origin     string        `mapstructure:"origin"`
	Service    string        `mapstructure:"service"`
	Owner      string        `mapstructure:"owner"`
	Grace      time.Duration `mapstructure:"grace"`
	TokenHash  string        `mapstructure:"token-hash"`
}

// newRootCommand returns the command line. Viper takes each option from its
// flag or else from the environment, such as THESEUS_RELAY_GRACE.
func newRootCommand() *cobra.Command {
	v := viper.New()
	v.SetEnvPrefix("THESEUS_RELAY")
	v.SetEnvKeyReplacer(strings.NewReplacer("-", "_"))
	v.AutomaticEnv()
	cmd := &cobra.Command{
		Use:   "theseus-relay",
		Short: "Passes the requests to a Service on to computers with Theseus or to its pods",
		Long: `theseus-relay runs in a cluster in place of the pods of a Service. Theseus
creates it there; it is not meant to be run by hand.`,
		Args:              cobra.NoArgs,
		Version:           strconv.Itoa(relay.Version),
		CompletionOptions: cobra.CompletionOptions{DisableDefaultCmd: true},
		SilenceUsage:      true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := v.BindPFlags(cmd.Flags()); err != nil {
				return err
			}
			var o options
			if err := v.Unmarshal(&o); err != nil {
				return err
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), syscall.SIGTERM, syscall.SIGINT)
			defer stop()
			return run(ctx, o)
		},
	}
	f := cmd.Flags()
	f.StringSlice("ports", nil, "ports of the pods, such as 8080,53/udp (required)")
	f.Int("tunnel-port", 0, "port for Theseus, on localhost only as it comes by port forwarding (required)")
	f.Int("health-port", 0, "port that answers when the relay is ready (required)")
	f.String("origin", "", "host that leads to the pods; none if the Service has no others")
	f.String("service", "", "Service whose selector is put back in the end")
	f.String("owner", "", "ServiceAccount to delete in the end, which owns everything of the relay; without it nothing is put back")
	f.Duration("grace", 10*time.Minute, "how long to go on when nobody is connected")
	f.String("token-hash", "", "open connections in the cluster for whom knows the token with this SHA-256, instead of passing on those to --ports")
	return cmd
}

func run(ctx context.Context, o options) error {
	if (len(o.Ports) == 0) == (o.TokenHash == "") || o.TunnelPort == 0 || o.HealthPort == 0 {
		return errors.New("--tunnel-port, --health-port, and either --ports or --token-hash are required")
	}
	r, g := relay.NewRouter(o.Origin), relay.NewGateway(o.TokenHash)
	tunnels := r.ServeTunnels
	if o.TokenHash != "" {
		tunnels = g.ServeTunnels
	}
	failed := make(chan error, len(o.Ports)+2)
	serve := func(addr string, f func(net.Listener) error) error {
		l, err := net.Listen("tcp", addr)
		if err != nil {
			return err
		}
		go func() { failed <- fmt.Errorf("%s: %w", addr, f(l)) }()
		return nil
	}
	for _, s := range o.Ports {
		p, err := relay.ParsePort(s)
		if err != nil {
			return err
		}
		addr := ":" + strconv.Itoa(p.Number)
		if !p.UDP {
			if err := serve(addr, func(l net.Listener) error { return r.Serve(l, p.Number) }); err != nil {
				return err
			}
			continue
		}
		pc, err := net.ListenPacket("udp", addr)
		if err != nil {
			return err
		}
		go func() { failed <- fmt.Errorf("%s: %w", s, r.ServeUDP(pc, p.Number)) }()
	}
	if err := serve(net.JoinHostPort("127.0.0.1", strconv.Itoa(o.TunnelPort)), tunnels); err != nil {
		return err
	}
	// last, as it says that the others are ready
	if err := serve(":"+strconv.Itoa(o.HealthPort), func(l net.Listener) error {
		return (&http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})}).Serve(l)
	}); err != nil {
		return err
	}
	if o.TokenHash != "" {
		check := time.NewTicker(time.Second)
		defer check.Stop()
		for g.Idle() < o.Grace {
			select {
			case <-ctx.Done():
				return nil
			case err := <-failed:
				return err
			case <-check.C:
			}
		}
		return nil
	}
	var cl relay.Cluster
	if o.Owner != "" {
		a, err := relay.NewAPI(o.Service, o.Owner)
		if err != nil {
			return err
		}
		cl = a
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		relay.Keep(ctx, r, cl, o.Grace)
	}()
	select {
	case <-done:
		return nil
	case err := <-failed:
		return err
	}
}
