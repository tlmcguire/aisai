import { describe, expect, it } from 'vitest';
import type { GraphEdge, GraphNode } from '../src/api/types';
import { graphStats } from '../src/lib/graphStats';

function node(id: string, extra: Partial<GraphNode> = {}): GraphNode {
  return {
    id: id as GraphNode['id'],
    label: id,
    name: id,
    version: '1.0.0',
    direct: false,
    vulnCount: 0,
    ...extra,
  } as GraphNode;
}

function edge(source: string, target: string): GraphEdge {
  return { source: source as GraphEdge['source'], target: target as GraphEdge['target'], kind: 'registry' } as GraphEdge;
}

describe('graphStats', () => {
  it('counts direct, transitive, vulnerable packages and the depth from the root', () => {
    const nodes = [
      node('app', { root: true, direct: true }),
      node('a', { direct: true, vulnCount: 2 }),
      node('b'),
      node('c', { vulnCount: 1 }),
    ];
    const edges = [edge('app', 'a'), edge('a', 'b'), edge('b', 'c')];
    expect(graphStats(nodes, edges)).toEqual({
      packages: 3,
      direct: 1,
      transitive: 2,
      vulnerable: 2,
      depth: 3,
      edges: 3,
    });
  });

  it('terminates on a cycle and counts the longest shortest path', () => {
    const nodes = [node('app', { root: true }), node('a'), node('b')];
    const edges = [edge('app', 'a'), edge('a', 'b'), edge('b', 'a')];
    const stats = graphStats(nodes, edges);
    expect(stats.depth).toBe(2);
    expect(stats.packages).toBe(2);
  });

  it('reports zeros for an empty graph', () => {
    expect(graphStats([], [])).toEqual({ packages: 0, direct: 0, transitive: 0, vulnerable: 0, depth: 0, edges: 0 });
  });
});
