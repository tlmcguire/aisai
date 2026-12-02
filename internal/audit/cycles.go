package audit

import "github.com/tlmcguire/aisai/internal/model"

// dependencyCycles records a representative closed path for each DFS back edge.
// Keep the graph intact because a dependency cycle can be meaningful.
func dependencyCycles(nodes []model.GraphNode, edges []model.GraphEdge) [][]model.PURL {
	adjacent := make(map[model.PURL][]model.PURL, len(nodes))
	for _, edge := range edges {
		adjacent[edge.Source] = append(adjacent[edge.Source], edge.Target)
	}
	visited := make(map[model.PURL]bool, len(nodes))
	onPath := make(map[model.PURL]int, len(nodes))
	var path []model.PURL
	var cycles [][]model.PURL
	var visit func(model.PURL)
	visit = func(id model.PURL) {
		visited[id] = true
		onPath[id] = len(path)
		path = append(path, id)
		for _, target := range adjacent[id] {
			if index, active := onPath[target]; active {
				const maxReportedCycles = 32
				if len(cycles) < maxReportedCycles {
					cycle := append([]model.PURL(nil), path[index:]...)
					cycles = append(cycles, append(cycle, target))
				}
			} else if !visited[target] {
				visit(target)
			}
		}
		path = path[:len(path)-1]
		delete(onPath, id)
	}
	for _, node := range nodes {
		if !visited[node.ID] {
			visit(node.ID)
		}
	}
	return cycles
}
