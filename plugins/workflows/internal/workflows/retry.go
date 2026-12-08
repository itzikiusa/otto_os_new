package workflows

type RetryPlan struct {
	Decision       string `json:"decision"`
	ReachableEdges []int  `json:"reachable_edges"`
}

// PlanRetry selects the scope of an admitted retry on a bounded, indexed
// graph. Each discovered node contributes its first incoming edge, which the
// host can use to verify membership before resetting persisted attempts.
func PlanRetry(edges [][2]int, blocked []bool, start int, downstream bool) RetryPlan {
	outgoing := make([][]int, len(blocked))
	for i, edge := range edges {
		outgoing[edge[0]] = append(outgoing[edge[0]], i)
	}
	plan := RetryPlan{Decision: "retry_one", ReachableEdges: make([]int, 0)}
	if downstream {
		plan.Decision = "retry_downstream"
	}
	seen := make([]bool, len(blocked))
	seen[start] = true
	queue := []int{start}
	for front := 0; front < len(queue); front++ {
		for _, edge := range outgoing[queue[front]] {
			target := edges[edge][1]
			if seen[target] {
				continue
			}
			seen[target] = true
			queue = append(queue, target)
			plan.ReachableEdges = append(plan.ReachableEdges, edge)
			if !downstream && blocked[target] {
				plan.Decision = "blocked"
			}
		}
	}
	return plan
}
