package runtime

import "otto/internal/product"

// ProductTaskSeeder borrows the one canonical planner/persistence adapter built
// with this actual Swarm host. Product's bridge never creates another runner.
func (h *Host) ProductTaskSeeder() *product.TaskSeeder {
	if h == nil {
		return nil
	}
	return h.seeder
}
