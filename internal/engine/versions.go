// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0 OR LicenseRef-PolyForm-Internal-Use-1.0.0

package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/fqazzazee/shuttle/internal/config"
	"github.com/fqazzazee/shuttle/internal/fsys"
)

// versionTimeLayout stamps a version with when it was replaced, in local time.
const versionTimeLayout = "20060102-150405"

// Staggered versioning keeps every version for the first hour, then one per
// hour for a day, one per day for 30 days, and one per week after that.
//
// bucket names the hour, day or week a version was made in. It comes from the
// version's own time and not its age, or a version would move from bucket to
// bucket as it ages and push out the one already there. It is the local time in
// the version's name, so a day is the user's day, and a computer that changes
// timezone still puts every version in the bucket it had. Weeks start on Monday.
var staggeredSteps = []struct {
	until  time.Duration
	bucket func(time.Time) string // nil keeps every version
}{
	{time.Hour, nil},
	{24 * time.Hour, func(t time.Time) string { return t.Format("2006010215") }},
	{30 * 24 * time.Hour, func(t time.Time) string { return t.Format("20060102") }},
	{1<<63 - 1, func(t time.Time) string {
		year, week := t.ISOWeek()
		return fmt.Sprintf("%d-W%d", year, week)
	}},
}

// versionPath is where the version of p replaced at t is kept:
// ".shuttle-versions/dir/report~20261011-153000.pdf".
func versionPath(p string, t time.Time) string {
	return path.Join(VersionsDir, withSuffix(p, "~"+t.Format(versionTimeLayout)))
}

// keepVersion moves the file at p on f into the versions folder, if the
// shuttle keeps versions. It returns where the file went, or "" when
// versioning is off and the caller should delete or overwrite as usual.
func (e *executor) keepVersion(f fsys.FS, p string) (string, error) {
	if e.o.Settings.Versioning.Kind == config.VersioningNone {
		return "", nil
	}
	base := versionPath(p, e.now())
	name := base
	for n := 2; ; n++ {
		_, err := f.Stat(e.ctx, name)
		if errors.Is(err, fs.ErrNotExist) {
			break
		}
		if err != nil {
			return "", err
		}
		if n > 100 {
			return "", fmt.Errorf("no free version name for %s", p)
		}
		name = withSuffix(base, "-"+strconv.Itoa(n))
	}
	if err := e.mkdirAll(f, path.Dir(name)); err != nil {
		return "", err
	}
	if err := e.rename(e.ctx, f, p, name); err != nil {
		return "", err
	}
	e.res.Versioned++
	return name, nil
}

// putBack returns the version at kept to p, after the copy that was to replace
// it failed, and reports whether it did. A file that has taken the name since
// is newer than the version, so then the version stays where it is.
func (e *executor) putBack(f fsys.FS, kept, p string) bool {
	ctx := context.WithoutCancel(e.ctx)
	if _, err := f.Stat(ctx, p); !errors.Is(err, fs.ErrNotExist) {
		return false
	}
	if err := e.rename(ctx, f, kept, p); err != nil {
		return false
	}
	e.res.Versioned--
	return true
}

// version is one kept version found in a versions folder.
type version struct {
	path     string    // where it is, under VersionsDir
	original string    // the path it was a version of
	at       time.Time // when it was replaced
	size     int64
}

// versionName matches a version's base name: the original's stem, "~", the
// time it was replaced, an optional "-N" to tell apart versions from the
// same second, then the original's extension.
var versionName = regexp.MustCompile(`^(.*)~(\d{8}-\d{6})(?:-\d+)?((?:\.[^.]*)?)$`)

// parseVersion reads a path under VersionsDir. ok is false for anything that
// is not a version shuttle wrote; those are never pruned.
func parseVersion(p string, size int64) (version, bool) {
	rel, ok := strings.CutPrefix(p, VersionsDir+"/")
	if !ok {
		return version{}, false
	}
	dir, base := path.Split(rel)
	m := versionName.FindStringSubmatch(base)
	if len(m) != 4 || m[1] == "" {
		return version{}, false
	}
	at, err := time.ParseInLocation(versionTimeLayout, m[2], time.Local)
	if err != nil {
		return version{}, false
	}
	return version{path: p, original: dir + m[1] + m[3], at: at, size: size}, true
}

// listVersions returns every version kept on f.
func listVersions(ctx context.Context, f fsys.FS) ([]version, error) {
	var out []version
	err := fsys.Walk(ctx, f, VersionsDir, func(info fsys.FileInfo) error {
		if info.Kind == fsys.KindFile {
			if v, ok := parseVersion(info.Name, info.Size); ok {
				out = append(out, v)
			}
		}
		return nil
	})
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil // nothing has been versioned on this side yet
	}
	return out, err
}

// expired decides which versions the retention settings let go, as of now.
// It does no I/O.
func expired(v config.Versioning, versions []version, now time.Time) []version {
	byOriginal := map[string][]version{}
	for _, x := range versions {
		byOriginal[x.original] = append(byOriginal[x.original], x)
	}
	var drop, keep []version
	for _, group := range byOriginal {
		// Newest first.
		slices.SortFunc(group, func(a, b version) int { return b.at.Compare(a.at) })
		if v.Kind == config.VersioningStaggered {
			// Oldest first, so the first version in a bucket is the one that
			// stays: the file as it was when that hour, day or week began. It is
			// also the first to age into the bucket, so no later one replaces it,
			// and the first of a week is the first of its day and hour too, so
			// it is still there when the weeks are thinned.
			slices.Reverse(group)
		}
		seen := map[string]bool{} // each step's buckets are written differently
		for i, x := range group {
			age := now.Sub(x.at)
			gone := false
			switch v.Kind {
			case config.VersioningTrash:
				gone = age > v.Keep
			case config.VersioningSimple:
				gone = i >= v.Count
			case config.VersioningStaggered:
				if v.Keep > 0 && age > v.Keep {
					gone = true
					break
				}
				for _, s := range staggeredSteps {
					if age < s.until {
						if s.bucket != nil {
							bucket := s.bucket(x.at)
							gone = seen[bucket]
							seen[bucket] = true
						}
						break
					}
				}
			}
			if gone {
				drop = append(drop, x)
			} else {
				keep = append(keep, x)
			}
		}
	}

	if v.SizeCap > 0 {
		var total int64
		for _, x := range keep {
			total += x.size
		}
		// Oldest first, across all files, until under the cap.
		slices.SortFunc(keep, func(a, b version) int { return cmp.Or(a.at.Compare(b.at), cmp.Compare(a.path, b.path)) })
		for len(keep) > 0 && total > v.SizeCap {
			total -= keep[0].size
			drop = append(drop, keep[0])
			keep = keep[1:]
		}
	}
	return drop
}

// prune removes the versions on f that retention lets go, and any folders
// in the versions tree that leaves empty.
func (e *executor) prune(f fsys.FS, side string) {
	v := e.o.Settings.Versioning
	if v.Kind == config.VersioningNone {
		return
	}
	versions, err := listVersions(e.ctx, f)
	if err != nil {
		e.res.Errors = append(e.res.Errors, Issue{Path: VersionsDir, Op: OpPrune, Reason: side + ": " + err.Error()})
		return
	}
	for _, x := range expired(v, versions, e.now()) {
		if err := f.Remove(e.ctx, x.path); err != nil {
			e.res.Errors = append(e.res.Errors, Issue{Path: x.path, Op: OpPrune, Reason: side + ": " + err.Error()})
			continue
		}
		e.res.VersionsPruned++
		// Tidy up folders the removal emptied; Remove fails on a non-empty
		// one, which is where it stops.
		for dir := path.Dir(x.path); dir != VersionsDir && dir != "."; dir = path.Dir(dir) {
			if f.Remove(e.ctx, dir) != nil {
				break
			}
		}
	}
}
