package review

import (
	"context"
	"golang.org/x/sync/semaphore"
	"os"
	"sync"
)

// ReviewerPool is the source daemon-wide, fair reviewer admission semaphore.
// Acquire belongs inside the admitted worker; a review timeout starts after it.
type ReviewerPool struct{ slots *semaphore.Weighted }

func NewReviewerPool(limit uint64) *ReviewerPool {
	if limit > uint64(^uint64(0)>>3) {
		panic("reviewer permits exceed source Tokio semaphore maximum")
	}
	return &ReviewerPool{slots: semaphore.NewWeighted(int64(limit))}
}
func (p *ReviewerPool) Acquire(ctx context.Context) (func(), error) {
	if e := p.slots.Acquire(ctx, 1); e != nil {
		return nil, e
	}
	var once sync.Once
	return func() { once.Do(func() { p.slots.Release(1) }) }, nil
}

var processReviewerPool struct {
	once sync.Once
	pool *ReviewerPool
}

func ReviewerSlots() *ReviewerPool {
	processReviewerPool.once.Do(func() {
		var env *string
		if v, ok := os.LookupEnv("OTTO_REVIEWER_CONCURRENCY"); ok {
			env = &v
		}
		processReviewerPool.pool = NewReviewerPool(ReviewerConcurrency(env))
	})
	return processReviewerPool.pool
}
