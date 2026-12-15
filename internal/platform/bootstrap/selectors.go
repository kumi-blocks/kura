package bootstrap

import (
	"fmt"
	"strings"
)

const (
	surfaceWrite      = "write"
	surfaceQuery      = "query"
	workerRelay       = "relay"
	workerProjector   = "projector"
	workerPartitions  = "partitions"
	workerProvisioner = "provisioner"
	workerHolds       = "holds"
	workerScheduler   = "scheduler"
	workerClosing     = "closing"
)

// Surfaces says which routes the API exposes (KURA_API_SURFACES, ADR-0004).
type Surfaces struct {
	Write bool
	Query bool
}

// Workers says which loops the worker runs (KURA_WORKERS, ADR-0004).
type Workers struct {
	Relay       bool
	Projector   bool
	Partitions  bool
	Provisioner bool
	Holds       bool
	Scheduler   bool
	Closing     bool
}

func ParseSurfaces(values []string) (Surfaces, error) {
	var s Surfaces
	for _, value := range values {
		switch strings.TrimSpace(value) {
		case surfaceWrite:
			s.Write = true
		case surfaceQuery:
			s.Query = true
		default:
			return Surfaces{}, fmt.Errorf("invalid KURA_API_SURFACES value %q, expected write, query or write,query", value)
		}
	}
	if !s.Write && !s.Query {
		return Surfaces{}, fmt.Errorf("KURA_API_SURFACES names no surface")
	}
	return s, nil
}

func ParseWorkers(values []string) (Workers, error) {
	var w Workers
	flags := map[string]*bool{
		workerRelay:       &w.Relay,
		workerProjector:   &w.Projector,
		workerPartitions:  &w.Partitions,
		workerProvisioner: &w.Provisioner,
		workerHolds:       &w.Holds,
		workerScheduler:   &w.Scheduler,
		workerClosing:     &w.Closing,
	}
	named := false
	for _, value := range values {
		flag, ok := flags[strings.TrimSpace(value)]
		if !ok {
			return Workers{}, fmt.Errorf("invalid KURA_WORKERS value %q, expected a list of relay, projector, partitions, provisioner, holds, scheduler and closing", value)
		}
		*flag = true
		named = true
	}
	if !named {
		return Workers{}, fmt.Errorf("KURA_WORKERS names no worker")
	}
	return w, nil
}
