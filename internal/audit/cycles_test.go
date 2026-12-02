package audit

import (
	"reflect"
	"testing"

	"github.com/tlmcguire/aisai/internal/model"
)

func TestDependencyCyclesDistinguishesSharedNodesFromCycles(t *testing.T) {
	nodes := []model.GraphNode{{ID: "a"}, {ID: "b"}, {ID: "c"}, {ID: "d"}}
	edges := []model.GraphEdge{
		{Source: "a", Target: "b"}, {Source: "a", Target: "c"},
		{Source: "b", Target: "d"}, {Source: "c", Target: "d"},
	}
	if cycles := dependencyCycles(nodes, edges); len(cycles) != 0 {
		t.Fatalf("diamond graph has no cycles: %v", cycles)
	}
	edges = append(edges, model.GraphEdge{Source: "d", Target: "b"})
	if cycles := dependencyCycles(nodes, edges); !reflect.DeepEqual(cycles, [][]model.PURL{{"b", "d", "b"}}) {
		t.Fatalf("cycle path = %v", cycles)
	}
}
