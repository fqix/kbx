package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"k8s.io/client-go/kubernetes"

	"github.com/fqix/theseus/internal/model"
	"github.com/fqix/theseus/internal/prom"
)

// Metrics history as the GUI asks for it; see package prom.
type (
	MetricsRequest = prom.Request
	MetricSeries   = prom.Series
	MetricsResult  = prom.Result
	GPUUsage       = prom.GPUUsage
	GPUDevice      = prom.GPUDevice
	GPUPodUsage    = prom.GPUPodUsage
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

// promTarget finds a connection's Prometheus, and caches it for 5 minutes.
func promTarget(ctx context.Context, c *model.Connection, kc kubernetes.Interface) (prom.Target, error) {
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
	promTargets.mu.Lock()
	promTargets.targets[c.ID] = promCacheEntry{target: t, key: key, at: time.Now()}
	promTargets.mu.Unlock()
	return t, nil
}

// Metrics returns the CPU, memory, network and GPU history of a pod, a
// workload's pods, a node, a namespace or the cluster from Prometheus.
func (s *BrowseService) Metrics(ctx context.Context, r MetricsRequest) (MetricsResult, error) {
	if _, err := prom.Queries(r); err != nil {
		return MetricsResult{}, err
	}
	kc, t, missing, err := s.prometheus(ctx, r.ConnID)
	if err != nil {
		return MetricsResult{}, err
	}
	if missing != nil {
		return MetricsResult{Error: missing.Error(), Series: []MetricSeries{}}, nil
	}
	return prom.Query(ctx, kc, t, r)
}

// GPUUsage returns the current usage of the cluster's GPUs and of the pods
// that hold them, from the DCGM exporter's metrics in Prometheus.
func (s *BrowseService) GPUUsage(ctx context.Context, connID string) (GPUUsage, error) {
	kc, t, missing, err := s.prometheus(ctx, connID)
	if err != nil {
		return GPUUsage{}, err
	}
	if missing != nil {
		return GPUUsage{Error: missing.Error(), Devices: []GPUDevice{}, Pods: []GPUPodUsage{}}, nil
	}
	return prom.GPUs(ctx, kc, t)
}

// prometheus finds a connection's Prometheus; missing says why there is none.
func (s *BrowseService) prometheus(ctx context.Context, connID string) (kc kubernetes.Interface, t prom.Target, missing, err error) {
	cfg, err := s.core.load()
	if err != nil {
		return nil, t, nil, err
	}
	c, ok := cfg.Connection(connID)
	if !ok {
		return nil, t, nil, fmt.Errorf("connection %s not found", connID)
	}
	cl, err := s.clients(ctx, connID)
	if err != nil {
		return nil, t, nil, err
	}
	t, missing = promTarget(ctx, c, cl.Kube)
	return cl.Kube, t, missing, nil
}

// hashOfConnection fingerprints a connection's settings.
func hashOfConnection(c *model.Connection) string {
	b, _ := json.Marshal(c)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8])
}
