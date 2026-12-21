package service

import (
	"context"

	"github.com/fqix/theseus/internal/kube"
)

// The GPUs of a cluster; see kube.GPUView.
type (
	GPUView         = kube.GPUView
	GPUTotal        = kube.GPUTotal
	GPUNode         = kube.GPUNode
	GPUNodeResource = kube.GPUNodeResource
	GPUPod          = kube.GPUPod
	GPUAmount       = kube.GPUAmount
)

// GPUs returns the GPUs of the cluster and the pods that hold or wait for them.
func (s *BrowseService) GPUs(ctx context.Context, connID string) (GPUView, error) {
	cl, err := s.clients(ctx, connID)
	if err != nil {
		return GPUView{}, err
	}
	return kube.GPUs(ctx, cl.Kube, maxOverviewItems, true)
}

// NodeGPUs returns the nodes with GPUs, for the list of nodes. Without any it
// does not list the pods.
func (s *BrowseService) NodeGPUs(ctx context.Context, connID string) ([]GPUNode, error) {
	cl, err := s.clients(ctx, connID)
	if err != nil {
		return nil, err
	}
	return kube.NodeGPUs(ctx, cl.Kube, maxOverviewItems)
}
