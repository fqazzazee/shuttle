// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0 OR LicenseRef-PolyForm-Internal-Use-1.0.0

package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/fqazzazee/shuttle/internal/config"
	"github.com/fqazzazee/shuttle/internal/fsys"
)

// versionedAt is when the tests' versions are made, in local time like real
// version names.
var versionedAt = time.Date(2026, 10, 11, 15, 30, 0, 0, time.Local)

// versionsListing renders the versions folder under dir like listing does.
func versionsListing(t *testing.T, dir string) string {
	t.Helper()
	root := filepath.Join(dir, VersionsDir)
	if _, err := os.Stat(root); errors.Is(err, os.ErrNotExist) {
		return ""
	}
	return listing(t, root)
}

func TestVersionNames(t *testing.T) {
	for in, want := range map[string]string{
		"a.txt":          ".shuttle-versions/a~20261011-153000.txt",
		"dir/report.pdf": ".shuttle-versions/dir/report~20261011-153000.pdf",
		".bashrc":        ".shuttle-versions/.bashrc~20261011-153000",
		"Makefile":       ".shuttle-versions/Makefile~20261011-153000",
	} {
		got := versionPath(in, versionedAt)
		if got != want {
			t.Errorf("versionPath(%q) = %q, want %q", in, got, want)
		}
		v, ok := parseVersion(got, 1)
		if !ok || v.original != in || !v.at.Equal(versionedAt) {
			t.Errorf("parseVersion(%q) = %+v, %v; want original %q", got, v, ok, in)
		}
	}
	if v, ok := parseVersion(".shuttle-versions/a~20261011-153000-3.txt", 1); !ok || v.original != "a.txt" {
		t.Errorf("a same-second version parsed as %+v, %v", v, ok)
	}
	// Anything shuttle did not write is not a version, and is never pruned.
	for _, p := range []string{
		".shuttle-versions/notes.txt",
		".shuttle-versions/a~2026-10-11.txt",
		".shuttle-versions/~20261011-153000.txt",
		"a~20261011-153000.txt",
	} {
		if v, ok := parseVersion(p, 1); ok {
			t.Errorf("parseVersion(%q) = %+v, want not a version", p, v)
		}
	}
}

// versions makes one version of original per age, newest first or not.
func versions(original string, now time.Time, ages ...time.Duration) []version {
	var out []version
	for _, age := range ages {
		at := now.Add(-age)
		out = append(out, version{path: versionPath(original, at), original: original, at: at, size: 10})
	}
	return out
}

func ages(now time.Time, vs []version) []time.Duration {
	var out []time.Duration
	for _, v := range vs {
		out = append(out, now.Sub(v.at))
	}
	slices.Sort(out)
	return out
}

func TestExpired(t *testing.T) {
	now := versionedAt
	h, d := time.Hour, 24*time.Hour
	tests := []struct {
		name     string
		v        config.Versioning
		versions []version
		want     []time.Duration // ages of the versions that go
	}{
		{"trash keeps what is young enough",
			config.Versioning{Kind: config.VersioningTrash, Keep: 30 * d},
			versions("a", now, h, 29*d, 31*d, 400*d), []time.Duration{31 * d, 400 * d}},
		{"simple keeps the newest N per file",
			config.Versioning{Kind: config.VersioningSimple, Count: 2},
			append(versions("a", now, h, 2*h, 3*h), versions("b", now, 5*h)...), []time.Duration{3 * h}},
		{"staggered: all in the first hour, one per hour, per day, per week",
			config.Versioning{Kind: config.VersioningStaggered, Keep: 365 * d},
			versions("a", now,
				time.Minute, 2*time.Minute, // first hour: both kept
				90*time.Minute, 100*time.Minute, // same hour bucket: the newer stays
				50*h, 60*h, // same day bucket (day 2): the newer stays
				40*d, 41*d, // same week bucket: the newer stays
				400*d, // past the maximum age
			),
			[]time.Duration{100 * time.Minute, 60 * h, 41 * d, 400 * d}},
		{"staggered with no maximum age keeps old versions",
			config.Versioning{Kind: config.VersioningStaggered},
			versions("a", now, 1000*d), nil},
		{"size cap drops oldest first across files",
			config.Versioning{Kind: config.VersioningTrash, Keep: 30 * d, SizeCap: 25},
			append(versions("a", now, h, 3*h), versions("b", now, 2*h, 4*h)...), // 40 bytes
			[]time.Duration{3 * h, 4 * h}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ages(now, expired(tt.v, tt.versions, now))
			if !slices.Equal(got, tt.want) {
				t.Errorf("expired ages = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestPushKeepsTheReplacedVersion(t *testing.T) {
	h := newHarness(t, config.ModePush, config.DeletionsMirror)
	h.opts.Now = func() time.Time { return versionedAt }
	write(t, h.localDir, "a.txt", "v1", t0)
	h.run()
	write(t, h.localDir, "a.txt", "v2", t1)
	write(t, h.remoteDir, "theirs.txt", "only on the share", t0)

	res := h.run()
	if got, _ := read(t, h.remoteDir, "a.txt"); got != "v2" {
		t.Errorf("remote a.txt = %q", got)
	}
	want := "a~20261011-153000.txt=v1 theirs~20261011-153000.txt=only on the share"
	if got := versionsListing(t, h.remoteDir); got != want {
		t.Errorf("remote versions = %s\nwant              %s", got, want)
	}
	if res.Versioned != 2 {
		t.Errorf("Versioned = %d, want 2", res.Versioned)
	}
	if got := versionsListing(t, h.localDir); got != "" {
		t.Errorf("local versions = %s, want none: nothing was replaced locally", got)
	}
}

func TestSyncDeletionIsVersionedOnTheSideItLeaves(t *testing.T) {
	h := newHarness(t, config.ModeSync, config.DeletionsAdditive)
	h.opts.Now = func() time.Time { return versionedAt }
	write(t, h.localDir, "dir/doomed.txt", "keep me somewhere", t0)
	h.run()
	os.Remove(filepath.Join(h.localDir, "dir", "doomed.txt"))

	h.run()
	if _, ok := read(t, h.remoteDir, "dir/doomed.txt"); ok {
		t.Error("the deletion did not reach the remote side")
	}
	if got, _ := read(t, h.remoteDir, ".shuttle-versions/dir/doomed~20261011-153000.txt"); got != "keep me somewhere" {
		t.Errorf("remote version = %q", got)
	}
}

func TestVersioningNone(t *testing.T) {
	h := newHarness(t, config.ModePull, config.DeletionsMirror)
	h.settings.Versioning = config.Versioning{Kind: config.VersioningNone}
	write(t, h.remoteDir, "a.txt", "v1", t0)
	write(t, h.localDir, "mine.txt", "m", t0)
	h.run()
	write(t, h.remoteDir, "a.txt", "v2", t1)

	if res := h.run(); res.Versioned != 0 {
		t.Errorf("Versioned = %d", res.Versioned)
	}
	if _, err := os.Stat(filepath.Join(h.localDir, VersionsDir)); !errors.Is(err, os.ErrNotExist) {
		t.Error("a versions folder was created with versioning off")
	}
}

// The old file's permissions have to reach the one that replaces it, whether
// or not versioning moves the old one away.
func TestPullKeepsAPrivateFilePrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no permission bits to keep")
	}
	for name, v := range map[string]config.Versioning{
		"versioned":     {Kind: config.VersioningTrash, Keep: time.Hour},
		"not versioned": {Kind: config.VersioningNone},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, config.ModePull, config.DeletionsMirror)
			h.settings.Versioning = v
			write(t, h.remoteDir, "a.txt", "v1", t0)
			h.run()
			p := filepath.Join(h.localDir, "a.txt")
			if err := os.Chmod(p, 0o600); err != nil {
				t.Fatal(err)
			}
			write(t, h.remoteDir, "a.txt", "v2", t1)

			h.run()
			if got, _ := read(t, h.localDir, "a.txt"); got != "v2" {
				t.Fatalf("local a.txt = %q", got)
			}
			fi, err := os.Stat(p)
			if err != nil {
				t.Fatal(err)
			}
			if fi.Mode().Perm() != 0o600 {
				t.Errorf("mode = %o, want 600", fi.Mode().Perm())
			}
		})
	}
}

func TestPruningRemovesExpiredVersions(t *testing.T) {
	h := newHarness(t, config.ModePush, config.DeletionsAdditive)
	h.settings.Versioning = config.Versioning{Kind: config.VersioningTrash, Keep: time.Hour}
	now := versionedAt
	h.opts.Now = func() time.Time { return now }
	write(t, h.localDir, "deep/dir/a.txt", "v1", t0)
	h.run()
	write(t, h.localDir, "deep/dir/a.txt", "v2", t1)
	h.run()
	write(t, h.remoteDir, VersionsDir+"/README", "not a version: never pruned", t0)
	if got := versionsListing(t, h.remoteDir); !strings.Contains(got, "a~20261011-153000.txt=v1") {
		t.Fatalf("remote versions = %s", got)
	}

	now = now.Add(2 * time.Hour)
	res := h.run()
	if res.VersionsPruned != 1 {
		t.Errorf("VersionsPruned = %d, want 1", res.VersionsPruned)
	}
	// The emptied deep/dir folders go too; the stranger stays.
	if got := versionsListing(t, h.remoteDir); got != "README=not a version: never pruned" {
		t.Errorf("remote versions = %s", got)
	}
}

var errInjected = errors.New("injected write failure")

// Another device syncing the same share would read a missing name as a
// deletion, so the old file stays at it until the new one is ready.
func TestReplacedFileStaysInPlaceDuringTheCopy(t *testing.T) {
	h := newHarness(t, config.ModePush, config.DeletionsAdditive)
	h.opts.Now = func() time.Time { return versionedAt }
	write(t, h.localDir, "a.txt", "v1", t0)
	h.run()
	write(t, h.localDir, "a.txt", "v2", t1)

	copying := false
	h.opts.Local = &duringRead{FS: h.opts.Local, path: "a.txt", do: func() error {
		copying = true
		if got, _ := read(t, h.remoteDir, "a.txt"); got != "v1" {
			t.Errorf("during the copy, remote a.txt = %q, want v1 still there", got)
		}
		if got := versionsListing(t, h.remoteDir); got != "" {
			t.Errorf("during the copy, remote versions = %s, want none yet", got)
		}
		return nil
	}}
	h.run()
	if !copying {
		t.Fatal("a.txt was not copied")
	}
	if got := listing(t, h.remoteDir); got != "a.txt=v2" {
		t.Errorf("remote = %s", got)
	}
	if got := versionsListing(t, h.remoteDir); got != "a~20261011-153000.txt=v1" {
		t.Errorf("remote versions = %s", got)
	}
}

func TestCopyFailingPartwayLeavesTheDestination(t *testing.T) {
	for _, tt := range []struct {
		name string
		save string // written over the destination before the copy fails
		want string
	}{
		{"untouched", "", "a.txt=v1"},
		{"saved meanwhile", "theirs", "a.txt=theirs"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t, config.ModePush, config.DeletionsAdditive)
			write(t, h.localDir, "a.txt", "v1", t0)
			h.run()
			write(t, h.localDir, "a.txt", "v2", t1)

			h.opts.Local = &duringRead{FS: h.opts.Local, path: "a.txt", do: func() error {
				if tt.save != "" {
					write(t, h.remoteDir, "a.txt", tt.save, t1.Add(time.Minute))
				}
				return errInjected
			}}
			h.opts.Remote = renameWatch{FS: h.opts.Remote, before: func() {
				t.Error("a copy that failed renamed something on the destination")
			}}
			res, err := Run(context.Background(), &h.opts)
			if err != nil {
				t.Fatal(err)
			}
			if len(res.Errors) != 1 || res.Versioned != 0 {
				t.Errorf("result = %+v, want one error and no version", res)
			}
			if got := listing(t, h.remoteDir); got != tt.want {
				t.Errorf("remote = %s, want %s", got, tt.want)
			}
			if got := versionsListing(t, h.remoteDir); got != "" {
				t.Errorf("remote versions = %s, want none", got)
			}
		})
	}
}

// failingFS fails to rename a finished copy into place, like a share that
// drops at that moment. onFail, when set, runs first.
type failingFS struct {
	fsys.FS
	onFail func()
}

func (f failingFS) Rename(ctx context.Context, oldname, newname string) error {
	if fsys.IsTemp(oldname) {
		if f.onFail != nil {
			f.onFail()
		}
		return errInjected
	}
	return f.FS.Rename(ctx, oldname, newname)
}

// By the time the last rename fails, the old file is in the versions folder.
// It goes back, unless something else has taken its name.
func TestFailedCopyPutsTheOldVersionBack(t *testing.T) {
	for _, tt := range []struct {
		name         string
		save         string // written at the destination before the rename fails
		want         string
		wantVersions string
	}{
		{"name still free", "", "a.txt=v1", ""},
		{"saved meanwhile", "theirs", "a.txt=theirs", "a~20261011-153000.txt=v1"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t, config.ModePush, config.DeletionsAdditive)
			h.opts.Now = func() time.Time { return versionedAt }
			write(t, h.localDir, "a.txt", "v1", t0)
			h.run()
			write(t, h.localDir, "a.txt", "v2", t1)

			remote := h.opts.Remote
			h.opts.Remote = failingFS{FS: remote, onFail: func() {
				if tt.save != "" {
					write(t, h.remoteDir, "a.txt", tt.save, t1.Add(time.Minute))
				}
			}}
			res, err := Run(context.Background(), &h.opts)
			if err != nil {
				t.Fatal(err)
			}
			kept := len(strings.Fields(tt.wantVersions))
			if len(res.Errors) != 1 || res.Versioned != kept {
				t.Errorf("result = %+v, want one error and %d versions", res, kept)
			}
			if kept > 0 && len(res.Errors) == 1 && !strings.Contains(res.Errors[0].Reason, VersionsDir) {
				t.Errorf("error %q does not say where the replaced file is", res.Errors[0].Reason)
			}
			if got := listing(t, h.remoteDir); got != tt.want {
				t.Errorf("remote = %s, want %s", got, tt.want)
			}
			if got := versionsListing(t, h.remoteDir); got != tt.wantVersions {
				t.Errorf("remote versions = %s, want %s", got, tt.wantVersions)
			}

			h.opts.Remote = remote
			h.run()
			if got, _ := read(t, h.remoteDir, "a.txt"); got != "v2" {
				t.Errorf("after recovery, remote a.txt = %q", got)
			}
		})
	}
}

// TestEveryVersioningKindEndToEnd overwrites a file three times, an hour
// apart, through real runs, then checks what each kind keeps four days on.
func TestEveryVersioningKindEndToEnd(t *testing.T) {
	tests := []struct {
		name string
		v    config.Versioning
		want int // versions left
	}{
		{"none", config.Versioning{Kind: config.VersioningNone}, 0},
		{"trash keeps what is young enough", config.Versioning{Kind: config.VersioningTrash, Keep: 5 * 24 * time.Hour}, 3},
		{"trash past its keep", config.Versioning{Kind: config.VersioningTrash, Keep: 3 * 24 * time.Hour}, 0},
		{"simple keeps the last 2", config.Versioning{Kind: config.VersioningSimple, Count: 2}, 2},
		// Aged 4 days and 0.5 to 2.5 hours, all three fall in one daily bucket:
		// the newest stays.
		{"staggered thins to one a day", config.Versioning{Kind: config.VersioningStaggered, Keep: 365 * 24 * time.Hour}, 1},
		// Each version is 2 bytes: a 4-byte cap fits the newest two.
		{"size cap keeps what fits", config.Versioning{Kind: config.VersioningTrash, Keep: 5 * 24 * time.Hour, SizeCap: 4}, 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t, config.ModePush, config.DeletionsAdditive)
			h.settings.Versioning = tt.v
			now := versionedAt
			h.opts.Now = func() time.Time { return now }
			write(t, h.localDir, "a.txt", "v0", t0)
			h.run()
			for i := 1; i <= 3; i++ { // each overwrite keeps a 2-byte version
				now = versionedAt.Add(time.Duration(i) * time.Hour)
				write(t, h.localDir, "a.txt", "v"+strconv.Itoa(i), t0.Add(time.Duration(i)*time.Hour))
				h.run()
			}
			now = versionedAt.Add(4*24*time.Hour + 3*time.Hour + 30*time.Minute)
			h.run() // nothing to sync; retention runs

			got := 0
			if l := versionsListing(t, h.remoteDir); l != "" {
				got = len(strings.Fields(l))
			}
			if got != tt.want {
				t.Errorf("%d versions left (%s), want %d", got, versionsListing(t, h.remoteDir), tt.want)
			}
			if c, _ := read(t, h.remoteDir, "a.txt"); c != "v3" {
				t.Errorf("remote a.txt = %q", c)
			}
		})
	}
}
