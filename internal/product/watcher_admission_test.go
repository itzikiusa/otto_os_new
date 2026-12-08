package product

import (
	"context"
	"fmt"
	"otto/internal/productrepo"
	"sync"
	"testing"
	"time"
)

func TestSourceWatcherAdmissionIsBoundedAndDuplicateFree(t *testing.T) {
	p := newWatchPollTasks(context.Background())
	defer p.Close(context.Background())
	admitted := 0
	for i := 0; i < 1000; i++ {
		if p.TrySpawn(fmt.Sprintf("story-%d", i), func(ctx context.Context) { <-ctx.Done() }) {
			admitted++
		}
	}
	if admitted != watchMaxConcurrentPolls {
		t.Fatal(admitted)
	}
	if p.TrySpawn("story-0", func(ctx context.Context) { <-ctx.Done() }) {
		t.Fatal("duplicate admitted")
	}
	if p.Len() != watchMaxConcurrentPolls {
		t.Fatal(p.Len())
	}
}
func TestSourceWatcherAdmittedStoryCannotQueueSecondPoll(t *testing.T) {
	p := newWatchPollTasks(context.Background())
	defer p.Close(context.Background())
	if !p.TrySpawn("story", func(ctx context.Context) { <-ctx.Done() }) {
		t.Fatal("first refused")
	}
	if p.TrySpawn("story", func(ctx context.Context) { <-ctx.Done() }) {
		t.Fatal("second queued")
	}
}
func TestSourceWatcherSaturatedRoundsProgressThroughAllDueStories(t *testing.T) {
	p := newWatchPollTasks(context.Background())
	defer p.Close(context.Background())
	var stories []productrepo.ProductStory
	for i := 0; i < 12; i++ {
		stories = append(stories, productrepo.ProductStory{ID: fmt.Sprintf("story-%d", i)})
	}
	last := map[string]time.Time{}
	admitted := map[string]bool{}
	for round := 0; round < 3; round++ {
		prioritizeWatched(stories, last)
		release := make(chan struct{})
		var settled sync.WaitGroup
		count := 0
		for _, story := range stories {
			settled.Add(1)
			if p.TrySpawn(story.ID, func(context.Context) { defer settled.Done(); <-release }) {
				if admitted[story.ID] {
					t.Fatal("earlier story starved a later story", story.ID)
				}
				admitted[story.ID] = true
				last[story.ID] = time.Unix(int64(round+1), 0)
				count++
			} else {
				settled.Done()
			}
		}
		if count != watchMaxConcurrentPolls {
			t.Fatal(count)
		}
		close(release)
		settled.Wait()
		until := time.Now().Add(time.Second)
		for _, story := range stories {
			for p.IsLive(story.ID) && time.Now().Before(until) {
				time.Sleep(time.Millisecond)
			}
			if p.IsLive(story.ID) {
				t.Fatal("settled claim remained", story.ID)
			}
		}
	}
	if len(admitted) != len(stories) {
		t.Fatal(len(admitted), len(stories))
	}
}
func TestSourceWatcherDroppingSupervisorCancelsPollsAndReleasesClaims(t *testing.T) {
	p := newWatchPollTasks(context.Background())
	released := make(chan struct{})
	if !p.TrySpawn("story", func(ctx context.Context) { defer close(released); <-ctx.Done() }) {
		t.Fatal("admission refused")
	}
	if claim, available := p.claims.Claim("story"); available {
		claim.Close()
		t.Fatal("in-flight claim available")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if e := p.Close(ctx); e != nil {
		t.Fatal(e)
	}
	select {
	case <-released:
	default:
		t.Fatal("poll not joined")
	}
	if claim, available := p.claims.Claim("story"); !available {
		t.Fatal("claim not released")
	} else {
		claim.Close()
	}
}
func TestWatcherTimedCloseRetainsUncooperativeOwnedPoll(t *testing.T) {
	p := newWatchPollTasks(context.Background())
	release := make(chan struct{})
	defer func() {
		close(release)
		if e := p.Close(context.Background()); e != nil {
			t.Error(e)
		}
	}()
	if !p.TrySpawn("story", func(context.Context) { <-release }) {
		t.Fatal("admission refused")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if e := p.Close(ctx); e == nil {
		t.Fatal("unjoined owner reported success")
	}
	if !p.IsLive("story") {
		t.Fatal("unjoined ownership lost")
	}
	if p.TrySpawn("later", func(context.Context) {}) {
		t.Fatal("closed pool admitted work")
	}
}
