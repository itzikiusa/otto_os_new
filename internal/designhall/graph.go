package designhall

type Adjacency map[string][]string

func Reaches(adj Adjacency, from, to string, maxNodes uint64) bool {
	if from == to {
		return true
	}
	seen := map[string]bool{from: true}
	queue := []string{from}
	for len(queue) > 0 {
		n := queue[0]
		queue = queue[1:]
		if uint64(len(seen)) > maxNodes {
			return false
		}
		for _, next := range adj[n] {
			if next == to {
				return true
			}
			if !seen[next] {
				seen[next] = true
				queue = append(queue, next)
			}
		}
	}
	return false
}
func DepthBelow(adj Adjacency, node string, cap uint64) uint64 {
	memo := map[string]uint64{}
	path := []string{}
	limit := cap + 1
	var longest func(string) uint64
	longest = func(n string) uint64 {
		if d, ok := memo[n]; ok {
			return d
		}
		if uint64(len(path)) >= limit {
			return 0
		}
		for _, p := range path {
			if p == n {
				return 0
			}
		}
		path = append(path, n)
		var best uint64
		for _, next := range adj[n] {
			d := 1 + longest(next)
			if d > limit {
				d = limit
			}
			if d > best {
				best = d
			}
			if best >= limit {
				break
			}
		}
		path = path[:len(path)-1]
		memo[n] = best
		return best
	}
	return longest(node)
}
