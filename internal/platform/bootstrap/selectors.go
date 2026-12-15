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
	for _, value := range values {
		switch strings.TrimSpace(value) {
		case workerRelay:
			w.Relay = true
		case workerProjector:
			w.Projector = true
		case workerPartitions:
			w.Partitions = true
		case workerProvisioner:
			w.Provisioner = true
		case workerHolds:
			w.Holds = true
		default:
			return Workers{}, fmt.Errorf("invalid KURA_WORKERS value %q, expected a list of relay, projector, partitions, provisioner and holds", value)
		}
	}
	if !w.Relay && !w.Projector && !w.Partitions && !w.Provisioner && !w.Holds {
		return Workers{}, fmt.Errorf("KURA_WORKERS names no worker")
	}
	return w, nil
}
