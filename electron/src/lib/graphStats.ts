import type { GraphEdge, GraphNode } from '../api/types';

/** Counts about a dependency graph, shown above the canvas. */
export interface GraphStats {
  /** Packages in the graph, not counting the audited package itself. */
  packages: number;
  /** Packages the audited package requires directly. */
  direct: number;
  /** Packages reached only through another package. */
  transitive: number;
  /** Packages with at least one known vulnerability. */
  vulnerable: number;
  /** Longest chain of requirements from the audited package. */
  depth: number;
  /** Requirement links between packages. */
  edges: number;
}

/**
 * Counts a dependency graph. The audited package is the node flagged `root`;
 * if none is flagged, the graph has no root and depth is measured from every
 * node that no other node requires. Depth is the longest shortest path, so a
 * cycle cannot make it grow without bound.
 */
export function graphStats(nodes: readonly GraphNode[], edges: readonly GraphEdge[]): GraphStats {
  const root = nodes.find((n) => n.root);
  const others = nodes.filter((n) => !n.root);
  const direct = others.filter((n) => n.direct).length;
  const vulnerable = others.filter((n) => n.vulnCount > 0).length;

  const adjacency = new Map<string, string[]>();
  const required = new Set<string>();
  for (const e of edges) {
    const list = adjacency.get(e.source) ?? [];
    list.push(e.target);
    adjacency.set(e.source, list);
    required.add(e.target);
  }
  const starts = root ? [root.id] : nodes.filter((n) => !required.has(n.id)).map((n) => n.id);
  const dist = new Map<string, number>();
  const queue: string[] = [];
  for (const s of starts) {
    dist.set(s, 0);
    queue.push(s);
  }
  let depth = 0;
  for (let i = 0; i < queue.length; i += 1) {
    const cur = queue[i];
    const d = dist.get(cur) ?? 0;
    depth = Math.max(depth, d);
    for (const next of adjacency.get(cur) ?? []) {
      if (!dist.has(next)) {
        dist.set(next, d + 1);
        queue.push(next);
      }
    }
  }

  return {
    packages: others.length,
    direct,
    transitive: others.length - direct,
    vulnerable,
    depth,
    edges: edges.length,
  };
}
