// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0 OR LicenseRef-PolyForm-Internal-Use-1.0.0

package fsys

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path"
	"runtime"
	"slices"
	"strings"
	"time"
)

// Local is an FS backed by a directory on local disk. All access goes through
// an os.Root, so neither ".." nor a symlink inside the tree can reach a file
// outside it.
type Local struct {
	root  *os.Root
	names Names
}

var _ FS = (*Local)(nil)

// Names are the naming rules of the file system a local folder is on, where
// they are stricter than Linux's. Nothing on the folder says so: Android's
// shared storage is a FUSE mount like any other.
type Names struct {
	// Fold is how the file system compares names (see FullFold), or nil if
	// it keeps names differing only in case apart.
	Fold func(name string) string
	// Refuse says why one element of a path cannot be a name here, wrapping
	// ErrRefusedName, or nil if it can. A nil Refuse refuses nothing.
	Refuse func(elem string) error
}

// AndroidSharedStorage is the phone's shared storage (/storage/emulated/0)
// as measured on Android 17. It folds case fully ("straße" is "STRASSE") and
// takes the NFC and NFD spellings of a name as one, and it refuses the
// characters FAT does.
var AndroidSharedStorage = Names{Fold: FullFold, Refuse: refuseFAT}

func refuseFAT(elem string) error {
	for _, r := range elem {
		if r < 0x20 || r == 0x7f || strings.ContainsRune(`"*:<>?\|`, r) {
			return fmt.Errorf("%w: it contains %q", ErrRefusedName, r)
		}
	}
	return nil
}

// OpenLocal opens dir as an FS, with this OS's rules (OSNames). dir must
// exist and be a directory.
func OpenLocal(dir string) (*Local, error) {
	return OpenLocalWith(dir, OSNames)
}

// OpenLocalWith opens dir as an FS on a file system with the rules n. Local
// takes n at its word: it refuses the names n refuses, but it cannot make a
// case-sensitive folder fold case.
func OpenLocalWith(dir string, n Names) (*Local, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	return &Local{root: root, names: n}, nil
}

// FoldsCase is what the folder's Names say.
func (l *Local) FoldsCase() bool { return l.names.Fold != nil }

// FoldKey is name under the folder's Names.
func (l *Local) FoldKey(name string) string {
	if l.names.Fold == nil {
		return name
	}
	return l.names.Fold(name)
}

// RefuseName refuses name if its Names refuse any element of it.
func (l *Local) RefuseName(name string) error {
	if l.names.Refuse == nil {
		return nil
	}
	for elem := range strings.SplitSeq(name, "/") {
		if err := l.names.Refuse(elem); err != nil {
			return err
		}
	}
	return nil
}

// Space is what the OS says of the folder's file system (LocalSpace).
func (l *Local) Space(ctx context.Context) (Space, error) {
	if err := ctx.Err(); err != nil {
		return Space{}, err
	}
	return LocalSpace(l.root.Name())
}

// clampInt64 is blocks of size bytes, at most math.MaxInt64.
func clampInt64(blocks uint64, size int64) int64 {
	if size <= 0 || blocks > uint64(math.MaxInt64/size) { //nolint:gosec // size > 0, so the quotient is positive
		return math.MaxInt64
	}
	return int64(blocks) * size //nolint:gosec // checked above that it fits
}

func (l *Local) Stat(ctx context.Context, name string) (FileInfo, error) {
	if err := begin(ctx, "stat", name); err != nil {
		return FileInfo{}, err
	}
	fi, err := l.root.Lstat(name)
	if err != nil {
		return FileInfo{}, err
	}
	return localInfo(name, fi), nil
}

func (l *Local) ReadDir(ctx context.Context, name string) ([]FileInfo, error) {
	if err := begin(ctx, "readdir", name); err != nil {
		return nil, err
	}
	f, err := l.root.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	entries, err := f.ReadDir(-1)
	if err != nil {
		return nil, err
	}
	out := make([]FileInfo, 0, len(entries))
	for _, e := range entries {
		child := path.Join(name, e.Name())
		fi, err := entryInfo(l.root, child, e)
		if err != nil {
			return nil, err
		}
		out = append(out, localInfo(child, fi))
	}
	// File.ReadDir returns directory order, unlike os.ReadDir.
	slices.SortFunc(out, func(a, b FileInfo) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

func (l *Local) Open(ctx context.Context, name string) (io.ReadCloser, error) {
	if err := begin(ctx, "open", name); err != nil {
		return nil, err
	}
	return l.root.Open(name)
}

func (l *Local) Create(ctx context.Context, name string) (io.WriteCloser, error) {
	if err := l.beginNew(ctx, "create", name); err != nil {
		return nil, err
	}
	return l.root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o666)
}

// CreateLike never opens the file wider than like: a private file's data is
// not readable by others even while it is being written.
func (l *Local) CreateLike(ctx context.Context, name, like string) (io.WriteCloser, error) {
	if err := begin(ctx, "create", like); err != nil {
		return nil, err
	}
	fi, err := l.root.Lstat(like)
	if errors.Is(err, fs.ErrNotExist) || (err == nil && !fi.Mode().IsRegular()) || runtime.GOOS == "windows" {
		return l.Create(ctx, name)
	}
	if err != nil {
		return nil, err
	}
	if err := l.beginNew(ctx, "create", name); err != nil {
		return nil, err
	}
	perm := fi.Mode().Perm()
	// Owner-write so a read-only file can still be written on a mount that
	// checks the mode on each write; Close puts the exact bits back.
	f, err := l.root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm|0o200)
	if err != nil {
		return nil, err
	}
	return permFile{f, perm}, nil
}

// permFile is a new file that takes its final permissions on Close, which
// also undoes the umask's narrowing of a mode like 0664.
type permFile struct {
	*os.File
	perm fs.FileMode
}

func (f permFile) Close() error {
	// Best effort: FAT and Android's shared storage refuse chmod, and the
	// mode the file was opened with is already no wider than the old file's.
	_ = f.Chmod(f.perm)
	return f.File.Close()
}

func (l *Local) Rename(ctx context.Context, oldname, newname string) error {
	if err := begin(ctx, "rename", oldname); err != nil {
		return err
	}
	if err := l.beginNew(ctx, "rename", newname); err != nil {
		return err
	}
	return l.root.Rename(oldname, newname)
}

func (l *Local) Remove(ctx context.Context, name string) error {
	if err := begin(ctx, "remove", name); err != nil {
		return err
	}
	return l.root.Remove(name)
}

func (l *Local) MkdirAll(ctx context.Context, name string) error {
	if err := l.beginNew(ctx, "mkdir", name); err != nil {
		return err
	}
	return l.root.MkdirAll(name, 0o777)
}

// SyncDir does nothing where the OS or the file system cannot flush a folder.
func (l *Local) SyncDir(ctx context.Context, name string) error {
	if err := begin(ctx, "syncdir", name); err != nil {
		return err
	}
	return syncDir(l.root, name)
}

func (l *Local) Chtimes(ctx context.Context, name string, mtime time.Time) error {
	if err := begin(ctx, "chtimes", name); err != nil {
		return err
	}
	// A zero atime leaves the access time unchanged.
	return l.root.Chtimes(name, time.Time{}, mtime)
}

func (l *Local) Close() error {
	return l.root.Close()
}

// begin is the common preamble: give up early on a cancelled context, and
// reject paths that could leave the root before the OS ever sees them.
func begin(ctx context.Context, op, name string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return checkPath(op, name)
}

// beginNew is begin for an operation that makes name. It refuses a name the
// folder's Names refuse, with ErrRefusedName where Android would give EPERM.
func (l *Local) beginNew(ctx context.Context, op, name string) error {
	if err := begin(ctx, op, name); err != nil {
		return err
	}
	if err := l.RefuseName(name); err != nil {
		return &fs.PathError{Op: op, Path: name, Err: err}
	}
	return nil
}

func localInfo(name string, fi fs.FileInfo) FileInfo {
	info := FileInfo{Name: name, ModTime: fi.ModTime()}
	switch {
	case fi.Mode().IsRegular():
		info.Kind = KindFile
		info.Size = fi.Size()
	case fi.IsDir():
		info.Kind = KindDir
	default:
		info.Kind = KindOther
	}
	return info
}
