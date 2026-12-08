package state

import (
	"context"
	"database/sql/driver"
	"errors"
	"otto/internal/core"
	"time"
)

const (
	IncrementalVacuumPages  int64 = 4000
	AutoCompactMinFreeBytes int64 = 64 * 1024 * 1024
	AutoCompactMinFreePct   int64 = 20
	BootCompactMaxLiveBytes int64 = 128 * 1024 * 1024
)

type DBStats struct {
	PageSize      int64 `json:"page_size"`
	PageCount     int64 `json:"page_count"`
	FreelistCount int64 `json:"freelist_count"`
	AutoVacuum    int64 `json:"auto_vacuum"`
}

func (s DBStats) SizeBytes() int64   { return s.PageSize * s.PageCount }
func (s DBStats) FreeBytes() int64   { return s.PageSize * s.FreelistCount }
func NeedsCompaction(s DBStats) bool { return needsCompactionOver(s, AutoCompactMinFreeBytes) }
func needsCompactionOver(s DBStats, minFree int64) bool {
	return s.AutoVacuum != 2 && s.PageCount > 0 && s.FreeBytes() > minFree && s.FreelistCount*100 > s.PageCount*AutoCompactMinFreePct
}

type MaintenanceReport struct {
	CheckpointFellBack bool
	VacuumedPages      int64
}
type CompactReport struct {
	BeforeBytes int64  `json:"before_bytes"`
	AfterBytes  int64  `json:"after_bytes"`
	FreedBytes  int64  `json:"freed_bytes"`
	DurationMS  uint64 `json:"duration_ms"`
	AutoVacuum  int64  `json:"auto_vacuum"`
}
type BootMaintenanceReport struct {
	Stats              DBStats
	Compacted          *CompactReport
	DeferredCompaction bool
}

func maintenanceError(ctx context.Context, what string, e error) error {
	if e == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return core.Error{Kind: core.Internal, Detail: what + ": " + e.Error()}
}
func maintenanceReady(ctx context.Context, s *Store) error {
	if ctx == nil || s == nil || s.Writer == nil {
		return errors.New("SQLite maintenance requires explicit lifetime and actual state writer")
	}
	return ctx.Err()
}
func maintenancePragma(ctx context.Context, s *Store, name string) (int64, error) {
	var v int64
	e := s.Writer.QueryRowContext(ctx, "PRAGMA "+name).Scan(&v)
	return v, maintenanceError(ctx, "pragma read", e)
}
func MaintenanceStats(ctx context.Context, s *Store) (v DBStats, e error) {
	if e = maintenanceReady(ctx, s); e != nil {
		return
	}
	if v.PageSize, e = maintenancePragma(ctx, s, "page_size"); e != nil {
		return
	}
	if v.PageCount, e = maintenancePragma(ctx, s, "page_count"); e != nil {
		return
	}
	if v.FreelistCount, e = maintenancePragma(ctx, s, "freelist_count"); e != nil {
		return
	}
	v.AutoVacuum, e = maintenancePragma(ctx, s, "auto_vacuum")
	return
}
func MaintenanceHourly(ctx context.Context, s *Store) (v MaintenanceReport, e error) {
	if e = maintenanceReady(ctx, s); e != nil {
		return
	}
	if _, e = s.Writer.ExecContext(ctx, "PRAGMA optimize"); e != nil {
		return v, maintenanceError(ctx, "pragma optimize", e)
	}
	if e = maintenanceCheckpoint(ctx, s, &v); e != nil {
		return
	}
	mode, e := maintenancePragma(ctx, s, "auto_vacuum")
	if e != nil {
		return v, e
	}
	if mode == 2 {
		before, e := maintenancePragma(ctx, s, "freelist_count")
		if e != nil {
			return v, e
		}
		if before > 0 {
			rows, e := s.Writer.QueryContext(ctx, "PRAGMA incremental_vacuum(4000)")
			if e != nil {
				return v, maintenanceError(ctx, "incremental vacuum", e)
			}
			// SQLite yields a row per reclaimed step: draining is part of execution.
			for rows.Next() {
			}
			e = rows.Err()
			rows.Close()
			if e != nil {
				return v, maintenanceError(ctx, "incremental vacuum", e)
			}
			after, e := maintenancePragma(ctx, s, "freelist_count")
			if e != nil {
				return v, e
			}
			v.VacuumedPages = max(0, before-after)
		}
	}
	return v, ctx.Err()
}
func maintenanceCheckpoint(ctx context.Context, s *Store, v *MaintenanceReport) (e error) {
	conn, e := s.Writer.Conn(ctx)
	if e != nil {
		return maintenanceError(ctx, "checkpoint: acquire", e)
	}
	defer conn.Close()
	// Always restore on the SAME connection, even when the caller canceled. The
	// bounded local restore is joined; a failed restore discards the connection.
	defer func() {
		restore, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := conn.ExecContext(restore, "PRAGMA busy_timeout = 5000"); err != nil {
			e = errors.Join(e, maintenanceError(restore, "checkpoint: busy_timeout restore", err))
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		}
	}()
	if _, e = conn.ExecContext(ctx, "PRAGMA busy_timeout = 250"); e != nil {
		return maintenanceError(ctx, "checkpoint: busy_timeout", e)
	}
	var busy, log, checkpointed int64
	err := conn.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &log, &checkpointed)
	if err != nil || busy != 0 {
		v.CheckpointFellBack = true
		_, _ = conn.ExecContext(ctx, "PRAGMA wal_checkpoint(PASSIVE)")
	}
	return ctx.Err()
}
func MaintenanceCompact(ctx context.Context, s *Store) (v CompactReport, e error) {
	before, e := MaintenanceStats(ctx, s)
	if e != nil {
		return v, e
	}
	started := time.Now()
	conn, e := s.Writer.Conn(ctx)
	if e != nil {
		return v, maintenanceError(ctx, "compact: acquire", e)
	}
	defer conn.Close()
	if _, e = conn.ExecContext(ctx, "PRAGMA auto_vacuum = INCREMENTAL"); e != nil {
		return v, maintenanceError(ctx, "compact: auto_vacuum", e)
	}
	if _, e = conn.ExecContext(ctx, "VACUUM"); e != nil {
		return v, maintenanceError(ctx, "compact: vacuum", e)
	}
	_, _ = conn.ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)")
	conn.Close()
	after, e := MaintenanceStats(ctx, s)
	if e != nil {
		return v, e
	}
	return CompactReport{before.SizeBytes(), after.SizeBytes(), max(0, before.SizeBytes()-after.SizeBytes()), uint64(time.Since(started).Milliseconds()), after.AutoVacuum}, nil
}
func MaintenanceBoot(ctx context.Context, s *Store) (BootMaintenanceReport, error) {
	return maintenanceBootWith(ctx, s, AutoCompactMinFreeBytes)
}
func maintenanceBootWith(ctx context.Context, s *Store, minFree int64) (v BootMaintenanceReport, e error) {
	if e = maintenanceReady(ctx, s); e != nil {
		return
	}
	conn, e := s.Writer.Conn(ctx)
	if e != nil {
		return v, maintenanceError(ctx, "boot: acquire", e)
	}
	defer conn.Close()
	if _, e = conn.ExecContext(ctx, "PRAGMA analysis_limit = 1000"); e != nil {
		return v, maintenanceError(ctx, "boot: analysis_limit", e)
	}
	if _, e = conn.ExecContext(ctx, "PRAGMA optimize = 0x10002"); e != nil {
		return v, maintenanceError(ctx, "boot: optimize", e)
	}
	conn.Close()
	v.Stats, e = MaintenanceStats(ctx, s)
	if e != nil {
		return
	}
	if !needsCompactionOver(v.Stats, minFree) {
		return
	}
	if v.Stats.SizeBytes()-v.Stats.FreeBytes() <= BootCompactMaxLiveBytes {
		report, err := MaintenanceCompact(ctx, s)
		if err != nil {
			return v, err
		}
		v.Compacted = &report
		return
	}
	v.DeferredCompaction = true
	return
}
