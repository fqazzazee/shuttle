// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0 OR LicenseRef-PolyForm-Internal-Use-1.0.0

package engine

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/fqazzazee/shuttle/internal/config"
	"github.com/fqazzazee/shuttle/internal/fsys"
	"github.com/fqazzazee/shuttle/internal/state"
)

// dirSyncLog records the order in which a run changes names on a side and
// flushes the folders they are in, and what is on record at each flush.
type dirSyncLog struct {
	fsys.FS
	t       *testing.T
	db      *state.DB
	steps   []string         // "change" or "sync <dir>"
	records []string         // paths on record when a folder was flushed
	fail    map[string]error // by folder
}

func (l *dirSyncLog) Rename(ctx context.Context, oldname, newname string) error {
	l.steps = append(l.steps, "change")
	return l.FS.Rename(ctx, oldname, newname)
}

func (l *dirSyncLog) MkdirAll(ctx context.Context, name string) error {
	l.steps = append(l.steps, "change")
	return l.FS.MkdirAll(ctx, name)
}

func (l *dirSyncLog) SyncDir(ctx context.Context, name string) error {
	l.t.Helper()
	l.steps = append(l.steps, "sync "+name)
	records, err := l.db.All()
	if err != nil {
		l.t.Error(err)
	}
	for p := range records {
		l.records = append(l.records, p)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return l.fail[name]
}

// synced is the folders flushed, sorted. It fails the test if a name changed
// after the first flush.
func (l *dirSyncLog) synced() []string {
	l.t.Helper()
	var dirs []string
	for _, s := range l.steps {
		dir, ok := strings.CutPrefix(s, "sync ")
		if ok {
			dirs = append(dirs, dir)
		} else if len(dirs) > 0 {
			l.t.Errorf("a name changed after the folders were flushed: %v", l.steps)
		}
	}
	slices.Sort(dirs)
	return dirs
}

// logDirSyncs wraps h's local side. The clock stands still, so that a run
// commits its records once, at the end.
func logDirSyncs(h *harness) *dirSyncLog {
	log := &dirSyncLog{FS: h.opts.Local, t: h.t, db: h.opts.State}
	h.opts.Local = log
	h.opts.Now = func() time.Time { return versionedAt }
	return log
}

// A record that outlives the rename it describes would read as a deletion or
// an edit on this side, and the next run would carry that to the share. So
// each folder a name changed in reaches the disk before the records do.
func TestFoldersAreSyncedBeforeTheRecords(t *testing.T) {
	for _, tt := range []struct {
		name       string
		setup      func(h *harness)
		versioning config.VersioningKind
		want       []string // folders flushed, each once
		recorded   string   // a path on record after the run and not before
	}{
		{"new files in one folder", func(h *harness) {
			write(t, h.localDir, "docs/old", "old", t0)
			write(t, h.remoteDir, "docs/old", "old", t0)
			write(t, h.remoteDir, "docs/a", "a", t1)
			write(t, h.remoteDir, "docs/b", "b", t1)
		}, config.VersioningNone, []string{"docs"}, "docs/a"},
		{"new folders", func(h *harness) {
			write(t, h.remoteDir, "a/b/c.txt", "c", t1)
		}, config.VersioningNone, []string{".", "a", "a/b"}, "a/b/c.txt"},
		{"a replaced file kept as a version", func(h *harness) {
			write(t, h.localDir, "docs/a", "a", t0)
			write(t, h.remoteDir, "docs/a", "a, edited", t1)
		}, config.VersioningTrash, []string{".", VersionsDir, VersionsDir + "/docs", "docs"}, "docs/a"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t, config.ModePull, config.DeletionsAdditive)
			h.settings.Versioning.Kind = tt.versioning
			tt.setup(h)
			log := logDirSyncs(h)
			h.run()

			if got := log.synced(); !slices.Equal(got, tt.want) {
				t.Errorf("folders synced = %q, want %q", got, tt.want)
			}
			if len(log.records) > 0 {
				t.Errorf("already on record when the folders were synced: %q", log.records)
			}
			if _, ok, err := h.opts.State.Get(tt.recorded); err != nil || !ok {
				t.Errorf("%s on record = %v, %v; want it recorded", tt.recorded, ok, err)
			}
		})
	}
}

// Keeping both renames the losing copy without writing it anew.
func TestConflictRenameIsSyncedBeforeTheRecords(t *testing.T) {
	h := newHarness(t, config.ModeSync, config.DeletionsAdditive)
	h.settings.Conflicts = config.ConflictKeepBoth
	write(t, h.localDir, "docs/a", "local", t0)
	write(t, h.remoteDir, "docs/a", "remote", t1)
	log := logDirSyncs(h)
	h.run()
	if got, want := log.synced(), []string{"docs"}; !slices.Equal(got, want) {
		t.Errorf("folders synced = %q, want %q", got, want)
	}
	if len(log.records) > 0 {
		t.Errorf("already on record when the folders were synced: %q", log.records)
	}
}

// Without its folder on the disk a copy is not done, so it is not recorded,
// and the next run finds two equal files.
func TestFailedFolderSyncRecordsNothing(t *testing.T) {
	h := newHarness(t, config.ModeSync, config.DeletionsMirror)
	write(t, h.remoteDir, "docs/a", "a", t0)
	log := logDirSyncs(h)
	log.fail = map[string]error{"docs": errInjected}

	if _, err := Run(context.Background(), &h.opts); !errors.Is(err, errInjected) {
		t.Fatalf("Run error = %v, want the failed sync", err)
	}
	if records, err := h.opts.State.All(); err != nil || len(records) > 0 {
		t.Errorf("records = %v, %v; want none", records, err)
	}

	log.fail = nil
	h.run()
	for side, dir := range map[string]string{"local": h.localDir, "remote": h.remoteDir} {
		if got := listing(t, dir); got != "docs/ docs/a=a" {
			t.Errorf("%s after the next run = %s", side, got)
		}
	}
	if _, ok, err := h.opts.State.Get("docs/a"); err != nil || !ok {
		t.Errorf("docs/a on record after the next run = %v, %v", ok, err)
	}
}

// Cancelling a run keeps the records of what it did, so their folders are
// still flushed.
func TestCancelledRunStillSyncsFolders(t *testing.T) {
	h := newHarness(t, config.ModePull, config.DeletionsAdditive)
	write(t, h.remoteDir, "a", "a", t0)
	write(t, h.remoteDir, "b", "b", t0)
	log := logDirSyncs(h)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h.opts.OnAction = func(*Action, error) { cancel() }

	if _, err := Run(ctx, &h.opts); !errors.Is(err, context.Canceled) {
		t.Fatalf("Run error = %v, want context.Canceled", err)
	}
	if got, want := log.synced(), []string{"."}; !slices.Equal(got, want) {
		t.Errorf("folders synced = %q, want %q", got, want)
	}
	if _, ok, err := h.opts.State.Get("a"); err != nil || !ok {
		t.Errorf("a on record = %v, %v; want it recorded", ok, err)
	}
}

// A folder the user deletes right after a file landed in it has nothing left
// to flush. That must not cost the run its records.
func TestFolderGoneBeforeItsSync(t *testing.T) {
	h := newHarness(t, config.ModePull, config.DeletionsAdditive)
	write(t, h.remoteDir, "docs/a", "a", t0)
	write(t, h.remoteDir, "z", "z", t0)
	log := logDirSyncs(h)
	log.fail = map[string]error{"docs": &fs.PathError{Op: "open", Path: "docs", Err: fs.ErrNotExist}}
	h.run()
	if _, ok, err := h.opts.State.Get("z"); err != nil || !ok {
		t.Errorf("z on record = %v, %v; want it recorded", ok, err)
	}
}

// The cost of flushing folders, on the file system of $TMPDIR: point it at a
// real disk, since a tmpfs flush costs nothing.
func BenchmarkPull(b *testing.B) {
	for _, folders := range []int{1, 100, 1000} {
		b.Run(fmt.Sprintf("1000 files in %d folders", folders), func(b *testing.B) {
			remote := b.TempDir()
			for i := range 1000 {
				p := filepath.Join(remote, strconv.Itoa(i%folders), strconv.Itoa(i))
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					b.Fatal(err)
				}
				if err := os.WriteFile(p, make([]byte, 4<<10), 0o600); err != nil {
					b.Fatal(err)
				}
			}
			for b.Loop() {
				res, err := runSync(b.TempDir(), remote, filepath.Join(b.TempDir(), "state.db"), nil, nil, nil)
				if err != nil || res.Copied != 1000 {
					b.Fatal(err, res)
				}
			}
		})
	}
}
