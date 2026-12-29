// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0 OR LicenseRef-PolyForm-Internal-Use-1.0.0

package engine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"path"
	"time"

	"github.com/fqazzazee/shuttle/internal/fsys"
	"github.com/fqazzazee/shuttle/internal/state"
)

// Records are committed in batches (see package state for why that is safe):
// whichever comes first of this many changes or this much time. A variable so
// the crash tests can also commit after every change.
var flushEvery = 1000

const flushInterval = time.Second

type executor struct {
	ctx       context.Context
	o         *Options
	res       *Result
	now       func() time.Time
	pending   []func(*state.Tx) error
	unsynced  map[folder]bool // to flush before pending is committed
	lastFlush time.Time
	own       Limits // this shuttle's bandwidth limits
}

// folder is a directory on one side.
type folder struct {
	fs   fsys.DirSyncer
	name string
}

func (e *executor) run(actions []Action) error {
	e.lastFlush = e.now()
	for i := range actions {
		if err := e.ctx.Err(); err != nil {
			// Keep the records of everything already done.
			return errors.Join(err, e.flush())
		}
		a := &actions[i]
		if a.skip {
			continue
		}
		if e.o.Stop != nil && e.o.Stop() {
			return errors.Join(ErrStopped, e.flush())
		}
		track := counts(a)
		if track {
			e.o.Tracker.update(func(p *Progress) { p.Path = a.Path })
		}
		err := e.do(a)
		if err == nil && a.was != "" {
			// The record now stands under the new spelling: the old one goes.
			was := a.was
			e.pending = append(e.pending, func(tx *state.Tx) error { return tx.Delete(was) })
		}
		if track {
			e.o.Tracker.update(func(p *Progress) { p.Done, p.Path = p.Done+1, "" })
		}
		e.report(a, err)
		if len(e.pending) >= flushEvery || e.now().Sub(e.lastFlush) >= flushInterval {
			if err := e.flush(); err != nil {
				return err
			}
		}
	}
	return e.flush()
}

func (e *executor) report(a *Action, err error) {
	switch {
	case err == nil:
	case errors.Is(err, ErrChanged):
		e.res.Skipped = append(e.res.Skipped, Issue{Path: a.Path, Op: a.Op, Reason: err.Error()})
	default:
		e.res.Errors = append(e.res.Errors, Issue{Path: a.Path, Op: a.Op, Reason: err.Error()})
	}
	if e.o.OnAction != nil {
		e.o.OnAction(a, err)
	}
}

func (e *executor) do(a *Action) error {
	switch a.Op {
	case OpMkdirLocal, OpMkdirRemote:
		return e.mkdir(a, a.Op == OpMkdirRemote)
	case OpCopyToLocal, OpCopyToRemote:
		return e.copy(a, a.Op == OpCopyToRemote)
	case OpDeleteLocal, OpDeleteRemote:
		return e.delete(a, a.Op == OpDeleteRemote)
	case OpAdopt:
		e.record(a.Path, a.Local, a.Remote, a.hash)
		e.res.Adopted++
		return nil
	case OpForget:
		e.pending = append(e.pending, func(tx *state.Tx) error { return tx.Delete(a.Path) })
		return nil
	case OpConflict:
		return e.conflict(a)
	}
	return fmt.Errorf("unknown op %v", a.Op)
}

// sides returns the destination FS and the scanned source and destination
// entries, for an action that writes to the remote side when toRemote is set.
func (e *executor) sides(a *Action, toRemote bool) (dst fsys.FS, srcInfo, dstInfo *fsys.FileInfo) {
	if toRemote {
		return e.o.Remote, a.Local, a.Remote
	}
	return e.o.Local, a.Remote, a.Local
}

func (e *executor) mkdir(a *Action, toRemote bool) error {
	dst, srcInfo, dstInfo := e.sides(a, toRemote)
	if _, err := e.unchanged(dst, a.Path, dstInfo); err != nil {
		return err
	}
	if err := e.mkdirAll(dst, a.Path); err != nil {
		return err
	}
	made, err := dst.Stat(e.ctx, a.Path)
	if err != nil {
		return err
	}
	if toRemote {
		e.record(a.Path, srcInfo, &made, nil)
	} else {
		e.record(a.Path, &made, srcInfo, nil)
	}
	e.res.Created++
	return nil
}

func (e *executor) copy(a *Action, toRemote bool) error {
	_, srcInfo, dstInfo := e.sides(a, toRemote)
	return e.copyFile(a.Path, toRemote, srcInfo, dstInfo, true)
}

// copyFile copies p from one side to the other. srcInfo and dstInfo are what
// the two sides are expected to hold (dstInfo nil: nothing); if either side
// no longer matches, nothing is written. The destination is checked again once
// the new copy is ready to take its name, since a transfer can take minutes. A
// planned copy counts towards the run's progress; a conflict's copies do not.
func (e *executor) copyFile(p string, toRemote bool, srcInfo, dstInfo *fsys.FileInfo, planned bool) error {
	src, dst := e.o.Remote, e.o.Local
	if toRemote {
		src, dst = e.o.Local, e.o.Remote
	}
	if _, err := e.unchanged(src, p, srcInfo); err != nil {
		return err
	}
	if _, err := e.unchanged(dst, p, dstInfo); err != nil {
		return err
	}
	if dir := path.Dir(p); dir != "." {
		if err := e.mkdirAll(dst, dir); err != nil {
			return err
		}
	}

	r, err := src.Open(e.ctx, p)
	if err != nil {
		return err
	}
	// The file about to be replaced goes to the versions folder only once the
	// new copy is ready: another device syncing the same share would read a
	// name missing for the whole transfer as a deletion.
	var kept string
	ready := func() error {
		if _, err := e.unchanged(dst, p, dstInfo); err != nil {
			return err
		}
		if dstInfo == nil || dstInfo.Kind != fsys.KindFile {
			return nil
		}
		var err error
		kept, err = e.keepVersion(dst, p)
		return err
	}
	h := sha256.New()
	n, err := fsys.WriteFileChecked(e.ctx, dst, p, io.TeeReader(e.limit(upTo(r, p, min(srcInfo.Size, math.MaxInt64-growthAllowance)+growthAllowance), toRemote, planned), h), srcInfo.ModTime, ready)
	r.Close()
	if err != nil {
		if kept != "" && !e.putBack(dst, kept, p) {
			return fmt.Errorf("%w; the replaced file is kept at %s", err, kept)
		}
		return err
	}
	e.touched(dst, path.Dir(p))
	if toRemote {
		e.res.BytesToRemote += n
	} else {
		e.res.BytesToLocal += n
	}
	e.res.Copied++

	written, err := dst.Stat(e.ctx, p)
	if err != nil {
		return err
	}
	// If the source changed while it was being read, the copy may mix old and
	// new content. Record it against the source as scanned: the next run sees
	// only the source changed, and copies it again. Unrecorded, the copy left
	// here would look like an edit of its own, and a sync would call it a
	// conflict.
	after, changed := e.unchanged(src, p, srcInfo)
	if changed != nil {
		after = *srcInfo
	}
	if toRemote {
		e.record(p, &after, &written, h.Sum(nil))
	} else {
		e.record(p, &written, &after, h.Sum(nil))
	}
	if changed != nil {
		return fmt.Errorf("source %w", changed)
	}
	return nil
}

func (e *executor) delete(a *Action, onRemote bool) error {
	target, info := e.o.Local, a.Local
	if onRemote {
		target, info = e.o.Remote, a.Remote
	}
	if _, err := e.unchanged(target, a.Path, info); err != nil {
		return err
	}
	kept := ""
	if info.Kind == fsys.KindFile {
		var err error
		if kept, err = e.keepVersion(target, a.Path); err != nil {
			return err
		}
	}
	if kept == "" {
		if err := target.Remove(e.ctx, a.Path); err != nil {
			return err
		}
	}
	e.pending = append(e.pending, func(tx *state.Tx) error { return tx.DeleteTree(a.Path) })
	e.res.Deleted++
	return nil
}

// compareAll settles every OpCompare before anything is written: identical
// contents become OpAdopt, anything else the action's OnDiffer. Doing this
// up front, read-only, means every conflict is known before the first write,
// which is what lets an "ask" conflict hold the whole shuttle.
func (e *executor) compareAll(actions []Action) error {
	for i := range actions {
		a := &actions[i]
		if a.Op != OpCompare {
			continue
		}
		if err := e.ctx.Err(); err != nil {
			return err
		}
		e.o.Tracker.update(func(p *Progress) { p.Path = a.Path })
		err := e.compare(a)
		e.o.Tracker.update(func(p *Progress) { p.Done, p.Path = p.Done+1, "" })
		if err != nil {
			// Unreadable or changed since the scan: leave it for the next run.
			e.report(a, err)
			a.Op, a.skip = OpForget, true
		}
	}
	return nil
}

func (e *executor) compare(a *Action) error {
	if _, err := e.unchanged(e.o.Local, a.Path, a.Local); err != nil {
		return err
	}
	if _, err := e.unchanged(e.o.Remote, a.Path, a.Remote); err != nil {
		return err
	}
	same, sum, err := e.sameContent(a)
	if err != nil {
		return err
	}
	if same {
		a.Op, a.hash = OpAdopt, sum
	} else {
		a.Op = a.OnDiffer
	}
	return nil
}

// sameContent decides whether both copies of a.Path hold the same bytes. A
// file with no history whose size matches and whose times are within
// ModTimeWindow is taken as the same without reading it, so a first sync of
// an existing copy does not read every file on both sides.
func (e *executor) sameContent(a *Action) (bool, []byte, error) {
	l, r := a.Local, a.Remote
	if l.Size != r.Size {
		return false, nil, nil
	}
	if a.NoHistory {
		d := l.ModTime.Sub(r.ModTime)
		if d.Abs() <= ModTimeWindow {
			return true, nil, nil
		}
	}
	lsum, err := e.hash(e.o.Local, a.Path, l.Size)
	if err != nil {
		return false, nil, err
	}
	rsum, err := e.hash(e.o.Remote, a.Path, r.Size)
	if err != nil {
		return false, nil, err
	}
	return bytes.Equal(lsum, rsum), lsum, nil
}

func (e *executor) hash(f fsys.FS, p string, size int64) ([]byte, error) {
	r, err := f.Open(e.ctx, p)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	h := sha256.New()
	src := upTo(r, p, size)
	if f == e.o.Remote {
		src = e.limit(src, false, false) // reading the share counts as download
	}
	if _, err := fsys.Copy(h, src); err != nil {
		return nil, err
	}
	return h.Sum(nil), nil
}

// growthAllowance is how far past its scanned size a copy may read. A file
// being appended to, such as a live log, has to keep landing, or it would be
// skipped on every run and never sync; a server that never ends a file can
// then cost this much disk beyond what the free-space check counted, and no
// more.
const growthAllowance = 64 << 20

// upTo reads r, the file p, and fails with ErrChanged rather than yield more
// than size. The free-space check counted the scanned size, and a server
// decides for itself when a file ends.
func upTo(r io.Reader, p string, size int64) io.Reader {
	return &boundedReader{r: r, path: p, left: max(size, 0)}
}

type boundedReader struct {
	r    io.Reader
	path string
	left int64
}

func (b *boundedReader) Read(p []byte) (int, error) {
	// One byte past the size is how a file that grew is told from one that
	// ended.
	if int64(len(p))-1 > b.left {
		p = p[:b.left+1]
	}
	n, err := b.r.Read(p)
	if int64(n) > b.left {
		n = int(b.left)
		b.left = 0
		return n, fmt.Errorf("%s grew while being read: %w", b.path, ErrChanged)
	}
	b.left -= int64(n)
	return n, err
}

// unchanged re-stats p and checks it still looks as scanned (want nil means
// it was absent). It returns the fresh entry, or an error wrapping
// ErrChanged when it differs.
func (e *executor) unchanged(f fsys.FS, p string, want *fsys.FileInfo) (fsys.FileInfo, error) {
	got, err := f.Stat(e.ctx, p)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if want == nil {
			return fsys.FileInfo{}, nil
		}
		return fsys.FileInfo{}, fmt.Errorf("%s was deleted: %w", p, ErrChanged)
	case err != nil:
		return fsys.FileInfo{}, err
	case want == nil:
		return got, fmt.Errorf("%s appeared: %w", p, ErrChanged)
	case got.Kind != want.Kind,
		got.Kind == fsys.KindFile && (got.Size != want.Size || !got.ModTime.Equal(want.ModTime)):
		return got, fmt.Errorf("%s was modified: %w", p, ErrChanged)
	}
	return got, nil
}

// record queues the state record for a path both sides now agree on.
func (e *executor) record(p string, l, r *fsys.FileInfo, sum []byte) {
	rec := &state.Record{
		Path:   p,
		Kind:   l.Kind,
		Local:  state.Side{Size: l.Size, ModTime: l.ModTime},
		Remote: state.Side{Size: r.Size, ModTime: r.ModTime},
		Hash:   sum,
		Synced: e.now(),
	}
	e.pending = append(e.pending, func(tx *state.Tx) error { return tx.Put(rec) })
}

// touched notes that a name in dir on f changed, for syncFolders.
func (e *executor) touched(f fsys.FS, dir string) {
	s, ok := f.(fsys.DirSyncer)
	if !ok {
		return
	}
	if e.unsynced == nil {
		e.unsynced = map[folder]bool{}
	}
	e.unsynced[folder{s, dir}] = true
}

// mkdirAll makes dir and its missing parents on f.
func (e *executor) mkdirAll(f fsys.FS, dir string) error {
	var above []string // the folders that get a new one in them
	if _, ok := f.(fsys.DirSyncer); ok {
		for d := dir; d != "."; d = path.Dir(d) {
			if _, err := f.Stat(e.ctx, d); err == nil {
				break
			}
			above = append(above, path.Dir(d))
		}
	}
	if err := f.MkdirAll(e.ctx, dir); err != nil {
		return err
	}
	for _, d := range above {
		e.touched(f, d)
	}
	return nil
}

// rename renames on f a file that is already on disk there.
func (e *executor) rename(ctx context.Context, f fsys.FS, oldname, newname string) error {
	if err := f.Rename(ctx, oldname, newname); err != nil {
		return err
	}
	e.touched(f, path.Dir(oldname))
	e.touched(f, path.Dir(newname))
	return nil
}

// syncFolders flushes every folder a name changed in, each once however many
// files landed in it.
func (e *executor) syncFolders() error {
	// A cancelled run still records what it did.
	ctx := context.WithoutCancel(e.ctx)
	for d := range e.unsynced {
		// A folder deleted since has no names left to lose.
		if err := d.fs.SyncDir(ctx, d.name); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("flush folder %s to disk: %w", d.name, err)
		}
		delete(e.unsynced, d)
	}
	return nil
}

// flush commits the pending records. A record on disk whose rename is not
// would read as a deletion or an edit on that side after a power cut, and the
// next run would carry it to the other one, so the folders go first.
func (e *executor) flush() error {
	e.lastFlush = e.now()
	if len(e.pending) == 0 {
		return nil
	}
	pending := e.pending
	e.pending = nil
	if err := e.syncFolders(); err != nil {
		return err
	}
	return e.o.State.Update(func(tx *state.Tx) error {
		for _, f := range pending {
			if err := f(tx); err != nil {
				return err
			}
		}
		return nil
	})
}
