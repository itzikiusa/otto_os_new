package windows

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync"
	"sync/atomic"
	"time"
)

type Window struct {
	Frame
	Focused bool
}

// Native is implemented by owned AppKit objects; Create must finish actual
// window/view registration before returning success. Labels are not objects.
type Native interface {
	Windows(context.Context) ([]Window, error)
	Monitors(context.Context) ([]Monitor, error)
	Create(context.Context, Frame) error
	Apply(context.Context, Frame) error
	Close(context.Context, string) error
	Quit(context.Context) error
}
type Controller struct {
	mu           sync.Mutex
	path         string
	store        Persistence
	native       Native
	registry     Registry
	original     func(string) (Frame, bool)
	markQuitting func()
	quitting     atomic.Bool
	generation   atomic.Uint64
	stopped      atomic.Bool
	lifetime     context.Context
	cancel       context.CancelFunc
}

func New(path string, native Native, original func(string) (Frame, bool), markQuitting func()) *Controller {
	return NewWithPersistence(path, nil, native, original, markQuitting)
}

func NewWithPersistence(path string, store Persistence, native Native, original func(string) (Frame, bool), markQuitting func()) *Controller {
	lifetime, cancel := context.WithCancel(context.Background())
	registry := Registry{}
	if store != nil {
		registry = store.Load()
	} else {
		registry = Load(path)
	}
	return &Controller{path: path, store: store, native: native, registry: registry, original: original, markQuitting: markQuitting, lifetime: lifetime, cancel: cancel}
}
func (c *Controller) Quitting() bool { return c.quitting.Load() }
func (c *Controller) WindowsRegistry(ctx context.Context) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.native == nil {
		return nil, errors.New("native window factory unavailable")
	}
	labels := make([]string, 0, len(c.registry.Windows))
	for _, f := range c.registry.Windows {
		labels = append(labels, f.Label)
	}
	return labels, nil
}
func (c *Controller) frame(window Window) Frame {
	if c.original != nil {
		if original, ok := c.original(window.Label); ok {
			original.Label = window.Label
			return original
		}
	}
	return window.Frame
}

// LiveFrame mirrors the source windows::live_frame for auxiliary consumers:
// an active pane detach supplies saved host geometry, otherwise the actual frame.
// Focus and window identity stay owned by the native snapshot's caller.
func (c *Controller) LiveFrame(window Window) Frame { return c.frame(window) }

func (c *Controller) persist() error {
	if c.store != nil {
		return c.store.Save(c.registry)
	}
	return Save(c.path, c.registry)
}
func (c *Controller) Restore(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.native == nil {
		return errors.New("native window factory unavailable")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	monitors, _ := c.native.Monitors(ctx)
	restored := make([]Frame, 0, len(c.registry.Windows))
	for _, entry := range c.registry.Windows {
		f := entry
		Clamp(&f, monitors)
		if f.Label == "main" {
			_ = c.native.Apply(ctx, f)
			restored = append(restored, entry)
			continue
		}
		if err := c.native.Create(ctx, f); err != nil {
			log.Printf("could not restore window %q: %v", f.Label, err)
			continue
		}
		restored = append(restored, entry)
	}
	c.registry.Windows = restored
	windows, err := c.native.Windows(ctx)
	if err != nil {
		return err
	}
	for _, window := range windows {
		if window.Label != "main" {
			continue
		}
		found := false
		for _, f := range c.registry.Windows {
			found = found || f.Label == "main"
		}
		if !found {
			c.registry.Windows = append(c.registry.Windows, c.frame(window))
		}
		c.registry.NextID = max(2, c.registry.NextID)
		break
	}
	return c.persist()
}
func (c *Controller) NewWindow(ctx context.Context) (Frame, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.native == nil {
		return Frame{}, errors.New("native window factory unavailable")
	}
	if err := ctx.Err(); err != nil {
		return Frame{}, err
	}
	if c.quitting.Load() || c.stopped.Load() {
		return Frame{}, errors.New("desktop window owner is closing")
	}
	windows, err := c.native.Windows(ctx)
	if err != nil {
		return Frame{}, err
	}
	frame := Frame{X: 120, Y: 120, W: 1280, H: 800}
	found := false
	for _, window := range windows {
		if window.Focused && IsRegistry(window.Label) {
			frame = c.frame(window)
			found = true
			break
		}
	}
	if !found {
		for _, window := range windows {
			if window.Label == "main" {
				frame = c.frame(window)
				break
			}
		}
	}
	next := max(2, c.registry.NextID)
	c.registry.NextID = next + 1
	frame.Label = fmt.Sprintf("w%d", next)
	frame.X += 24
	frame.Y += 24
	frame.Fullscreen = false
	monitors, _ := c.native.Monitors(ctx)
	Clamp(&frame, monitors)
	Fit(&frame, monitors)
	if err := c.native.Create(ctx, frame); err != nil {
		return Frame{}, err
	}
	c.registry.Windows = append(c.registry.Windows, frame)
	return frame, c.persist()
}
func (c *Controller) snapshot(ctx context.Context) error {
	windows, err := c.native.Windows(ctx)
	if err != nil {
		return err
	}
	for _, window := range windows {
		if !IsRegistry(window.Label) {
			continue
		}
		frame := c.frame(window)
		found := false
		for i := range c.registry.Windows {
			if c.registry.Windows[i].Label == frame.Label {
				c.registry.Windows[i] = frame
				found = true
				break
			}
		}
		if !found {
			c.registry.Windows = append(c.registry.Windows, frame)
		}
	}
	return c.persist()
}
func (c *Controller) Snapshot(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.native == nil {
		return errors.New("native window factory unavailable")
	}
	return c.snapshot(ctx)
}
func (c *Controller) prepareQuit(ctx context.Context) (error, bool) {
	if c.quitting.Swap(true) {
		return nil, false
	}
	c.generation.Add(1)
	if c.markQuitting != nil {
		c.markQuitting()
	}
	return c.snapshot(ctx), true
}

// PrepareQuit is also used for OS/Wails quit paths. It does not recursively
// request native exit, and repeated shutdown cannot overwrite saved live frames.
func (c *Controller) PrepareQuit(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.native == nil {
		return errors.New("native window factory unavailable")
	}
	err, _ := c.prepareQuit(ctx)
	return err
}
func (c *Controller) quit(ctx context.Context) error {
	snapshotErr, started := c.prepareQuit(ctx)
	if !started {
		return snapshotErr
	}
	return errors.Join(snapshotErr, c.native.Quit(ctx))
}
func (c *Controller) Quit(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.native == nil {
		return errors.New("native window factory unavailable")
	}
	return c.quit(ctx)
}
func (c *Controller) CloseRequested(ctx context.Context, label string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.native == nil {
		return errors.New("native window factory unavailable")
	}
	if c.quitting.Load() || !KeepsAlive(label) {
		return nil
	}
	windows, err := c.native.Windows(ctx)
	if err != nil {
		return err
	}
	count := 0
	present := false
	for _, window := range windows {
		if KeepsAlive(window.Label) {
			count++
		}
		present = present || window.Label == label
	}
	if !present {
		return nil
	}
	if count <= 1 {
		return c.quit(ctx)
	}
	kept := c.registry.Windows[:0]
	for _, frame := range c.registry.Windows {
		if frame.Label != label {
			kept = append(kept, frame)
		}
	}
	c.registry.Windows = kept
	saveErr := c.persist()
	return errors.Join(saveErr, c.native.Close(ctx, label))
}

// ScheduleSnapshot uses the source trailing 400ms debounce. AppKit callbacks
// enqueue work; they never wait on the controller lock or a native main task.
func (c *Controller) ScheduleSnapshot(ctx context.Context) {
	generation := c.generation.Add(1)
	taskCtx, cancel := context.WithCancel(c.lifetime)
	stop := context.AfterFunc(ctx, cancel)
	go func() {
		defer cancel()
		defer stop()
		timer := time.NewTimer(400 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-taskCtx.Done():
			return
		case <-timer.C:
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		if taskCtx.Err() != nil || c.stopped.Load() || c.quitting.Load() || c.generation.Load() != generation {
			return
		}
		if err := c.snapshot(taskCtx); err != nil {
			log.Printf("windows.json snapshot failed: %v", err)
		}
	}()
}
func (c *Controller) Stop() { c.stopped.Store(true); c.generation.Add(1); c.cancel() }
