package kube

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"regexp"
	"strconv"
	"strings"
	"time"

	"k8s.io/client-go/kubernetes"
)

// The kubelet's own API, through the API server's node proxy. It needs the
// permission to get nodes/proxy, which is a strong one: the kubelet also runs
// commands in containers. Theseus only asks for the fixed paths below.

func kubeletGet(ctx context.Context, kc kubernetes.Interface, node string, params, headers map[string]string, path ...string) ([]byte, error) {
	req := kc.CoreV1().RESTClient().Get().AbsPath(append([]string{"api", "v1", "nodes", node, "proxy"}, path...)...)
	for k, v := range headers {
		req = req.SetHeader(k, v)
	}
	for k, v := range params {
		req = req.Param(k, v)
	}
	return req.Do(ctx).Raw()
}

// NodeSummary is the part of the kubelet's stats/summary Theseus reads.
// Pointers are nil for what the node does not report.
type NodeSummary struct {
	Node struct {
		NodeName  string       `json:"nodeName"`
		StartTime time.Time    `json:"startTime"`
		CPU       *CPUStats    `json:"cpu"`
		Memory    *MemoryStats `json:"memory"`
		IO        *struct {
			PSI *PSI `json:"psi"`
		} `json:"io"`
		Swap *struct {
			UsageBytes     *uint64 `json:"swapUsageBytes"`
			AvailableBytes *uint64 `json:"swapAvailableBytes"`
		} `json:"swap"`
		Network *NetworkStats `json:"network"`
		FS      *FSStats      `json:"fs"`
		Runtime *struct {
			ImageFS     *FSStats `json:"imageFs"`
			ContainerFS *FSStats `json:"containerFs"`
		} `json:"runtime"`
		Rlimit *struct {
			MaxPID  *int64 `json:"maxpid"`
			Running *int64 `json:"curproc"`
		} `json:"rlimit"`
	} `json:"node"`
	Pods []struct {
		PodRef struct {
			Name      string `json:"name"`
			Namespace string `json:"namespace"`
		} `json:"podRef"`
		CPU              *CPUStats    `json:"cpu"`
		Memory           *MemoryStats `json:"memory"`
		EphemeralStorage *FSStats     `json:"ephemeral-storage"`
		Volumes          []struct {
			FSStats
			Name string `json:"name"`
			PVC  *struct {
				Name string `json:"name"`
			} `json:"pvcRef"`
		} `json:"volume"`
	} `json:"pods"`
}

// CPUStats is CPU usage.
type CPUStats struct {
	UsageNanoCores *uint64 `json:"usageNanoCores"`
	PSI            *PSI    `json:"psi"`
}

// MemoryStats is memory usage.
type MemoryStats struct {
	AvailableBytes  *uint64 `json:"availableBytes"`
	WorkingSetBytes *uint64 `json:"workingSetBytes"`
	PSI             *PSI    `json:"psi"`
}

// NetworkStats counts since the node started.
type NetworkStats struct {
	RxErrors *uint64 `json:"rxErrors"`
	TxErrors *uint64 `json:"txErrors"`
}

// FSStats is the usage of a file system.
type FSStats struct {
	AvailableBytes *uint64 `json:"availableBytes"`
	CapacityBytes  *uint64 `json:"capacityBytes"`
	UsedBytes      *uint64 `json:"usedBytes"`
	InodesFree     *uint64 `json:"inodesFree"`
	Inodes         *uint64 `json:"inodes"`
}

// PSI is pressure stall information: the share of time in percent in which
// some or all tasks waited for the resource.
type PSI struct {
	Some PSIData `json:"some"`
	Full PSIData `json:"full"`
}

// PSIData is averages over 10, 60 and 300 seconds.
type PSIData struct {
	Avg10  float64 `json:"avg10"`
	Avg60  float64 `json:"avg60"`
	Avg300 float64 `json:"avg300"`
}

// NodeStats returns the kubelet's stats summary of a node.
func NodeStats(ctx context.Context, kc kubernetes.Interface, node string) (NodeSummary, error) {
	var s NodeSummary
	raw, err := kubeletGet(ctx, kc, node, nil, nil, "stats", "summary")
	if err != nil {
		return s, err
	}
	return s, json.Unmarshal(raw, &s)
}

// ErrNodeLogQuery is returned when the kubelet does not answer log queries.
var ErrNodeLogQuery = errors.New("the kubelet of this node does not answer log queries: they need enableSystemLogHandler and enableSystemLogQuery in its configuration, and before Kubernetes 1.36 also the NodeLogQuery feature gate")

// maxLogFile is how much of the end of a log file is read.
const maxLogFile = 1 << 20

var listingLink = regexp.MustCompile(`<a href="[^"]*">([^<]*)</a>`)

// listing returns the entries when a kubelet answer is the HTML page of a
// directory.
func listing(raw []byte) ([]string, bool) {
	s := strings.TrimSpace(string(raw))
	if !strings.HasPrefix(s, "<pre>") && !strings.HasPrefix(strings.ToLower(s), "<!doctype html>") {
		return nil, false
	}
	names := []string{}
	for _, m := range listingLink.FindAllStringSubmatch(s, -1) {
		names = append(names, html.UnescapeString(m[1]))
	}
	return names, true
}

// NodeLog returns the last lines of the log of a service of a node, such as
// kubelet, or with a path the file or the directory listing under /var/log.
func NodeLog(ctx context.Context, kc kubernetes.Interface, node, what string, tail int, since time.Duration) (string, error) {
	if path, ok := strings.CutPrefix(what, "/"); ok {
		path = strings.TrimPrefix(path, "var/log")
		segs := []string{"logs"}
		for seg := range strings.SplitSeq(path, "/") {
			if seg == ".." {
				return "", errors.New("the path must stay under /var/log")
			}
			if seg != "" && seg != "." {
				segs = append(segs, seg)
			}
		}
		raw, err := kubeletGet(ctx, kc, node, nil, map[string]string{"Range": fmt.Sprintf("bytes=-%d", maxLogFile)}, segs...)
		if err != nil {
			return "", err
		}
		if names, ok := listing(raw); ok {
			return "Directory /var/log/" + strings.Join(segs[1:], "/") + ":\n" + strings.Join(names, "\n") + "\n", nil
		}
		if len(raw) == maxLogFile { // starts within a line
			raw = raw[bytes.IndexByte(raw, '\n')+1:]
		}
		return lastLines(string(raw), tail), nil
	}
	params := map[string]string{"query": what, "tailLines": strconv.Itoa(tail)}
	if since > 0 {
		params["sinceTime"] = time.Now().Add(-since).UTC().Format(time.RFC3339)
	}
	raw, err := kubeletGet(ctx, kc, node, params, nil, "logs")
	if err != nil {
		return "", err
	}
	// without log queries the kubelet ignores the parameters and lists /var/log
	if names, ok := listing(raw); ok {
		return "", fmt.Errorf("%w. Files under /var/log can be read by path: %s", ErrNodeLogQuery, strings.Join(names, ", "))
	}
	return string(raw), nil
}

func lastLines(s string, n int) string {
	lines := strings.SplitAfter(s, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return strings.Join(lines[max(0, len(lines)-n):], "")
}
