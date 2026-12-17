package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"k8s.io/client-go/kubernetes"

	"github.com/fqix/kbx/internal/model"
	"github.com/fqix/kbx/internal/prom"
)

// Metrics history as the GUI asks for it; see package prom.
type (
	MetricsRequest = prom.Request
	MetricSeries   = prom.Series
	MetricsResult  = prom.Result
)

// promCache remembers a connection's Prometheus for a while, so each chart does not search again.
type promCache struct {
	mu      sync.Mutex
	targets map[string]promCacheEntry
}

type promCacheEntry struct {
	target prom.Target
	key    string // the connection's settings it was found with
	at     time.Time
}

var promTargets = promCache{targets: map[string]promCacheEntry{}}

// promTarget is where a connection's Prometheus is: as set on the
// connection, else found (and cached for 5 minutes).
func promTarget(ctx context.Context, c *model.Connection, kc kubernetes.Interface) (prom.Target, error) {
	pc := c.Prometheus
	if pc != nil && pc.Disabled {
		return prom.Target{}, errors.New("metrics history is turned off for this connection")
	}
	if pc != nil && pc.Service != "" {
		return prom.Parse(pc.Service, pc.PathPrefix)
	}
	key := hashOfConnection(c) // a connection pointed at another cluster searches again
	promTargets.mu.Lock()
	e, ok := promTargets.targets[c.ID]
	promTargets.mu.Unlock()
	if ok && e.key == key && time.Since(e.at) < 5*time.Minute {
		return e.target, nil
	}
	t, err := prom.Find(ctx, kc)
	if err != nil {
		return prom.Target{}, err
	}
	if pc != nil && pc.PathPrefix != "" {
		t.Prefix = "/" + strings.Trim(pc.PathPrefix, "/")
	}
	promTargets.mu.Lock()
	promTargets.targets[c.ID] = promCacheEntry{target: t, key: key, at: time.Now()}
	promTargets.mu.Unlock()
	return t, nil
}

// Metrics returns the CPU, memory and network history of a pod, a
// workload's pods, a node, a namespace or the cluster from Prometheus.
func (s *BrowseService) Metrics(ctx context.Context, r MetricsRequest) (MetricsResult, error) {
	cfg, err := s.core.load()
	if err != nil {
		return MetricsResult{}, err
	}
	c, ok := cfg.Connection(r.ConnID)
	if !ok {
		return MetricsResult{}, fmt.Errorf("connection %s not found", r.ConnID)
	}
	cl, err := s.clients(ctx, r.ConnID)
	if err != nil {
		return MetricsResult{}, err
	}
	if _, err := prom.Queries(r); err != nil {
		return MetricsResult{}, err
	}
	t, err := promTarget(ctx, c, cl.Kube)
	if err != nil {
		return MetricsResult{Error: err.Error(), Series: []MetricSeries{}}, nil
	}
	return prom.Query(ctx, cl.Kube, t, r)
}

// hashOfConnection fingerprints a connection's settings.
func hashOfConnection(c *model.Connection) string {
	b, _ := json.Marshal(c)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8])
}
