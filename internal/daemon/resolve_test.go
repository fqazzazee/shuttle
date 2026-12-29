// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0 OR LicenseRef-PolyForm-Internal-Use-1.0.0

package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/fqazzazee/shuttle/internal/engine"
	"github.com/fqazzazee/shuttle/internal/fsys"
)

// resolve calls Resolve and turns a panic into an error: over D-Bus nothing
// recovers it, and it ends the daemon.
func resolve(d *Daemon) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("panic: %v", p)
		}
	}()
	return d.Resolve(context.Background(), "s", "a.txt", engine.KeepLocal)
}

// A runner without its state (not opened yet, or it could not be) has
// nothing to record the choice in.
func TestResolveWithoutStateIsRefused(t *testing.T) {
	f := newFixture(t, "sync", "")
	write(t, f.local, "a.txt", "local")
	write(t, f.mount, "a.txt", "remote")
	f.build()
	if err := resolve(f.d); !errors.Is(err, ErrRestarting) {
		t.Errorf("Resolve = %v, want ErrRestarting", err)
	}
	if b, _ := os.ReadFile(filepath.Join(f.mount, "a.txt")); string(b) != "remote" {
		t.Errorf("share's a.txt = %q, want it untouched", b)
	}
}

// A Resolve waiting for a run can find its runner replaced by a reload once
// the run ends.
func TestResolveWaitingAcrossAReload(t *testing.T) {
	quickReloads(t)
	f := conflictFixture(t)
	old := f.runnerOf("s")
	old.runMu.Lock() // as a run in progress holds it
	done := make(chan error, 1)
	go func() { done <- resolve(f.d) }()
	time.Sleep(20 * time.Millisecond) // let it reach runMu

	f.writeConfig(f.shuttleDoc("sync", "conflicts = \"ask\"\ndeletion_guard = 40"))
	deadline := time.Now().Add(10 * time.Second)
	for {
		old.mu.Lock()
		stopping := old.stopping
		old.mu.Unlock()
		if stopping {
			break
		}
		if time.Now().After(deadline) {
			old.runMu.Unlock()
			t.Fatal("the reload did not stop the old runner")
		}
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(20 * time.Millisecond) // let it close what it can
	old.runMu.Unlock()

	select {
	case err := <-done:
		if err != nil && !errors.Is(err, ErrRestarting) {
			t.Errorf("Resolve = %v, want it done or ErrRestarting", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Resolve did not return")
	}
	f.waitFor("s", "the new runner", func(Status) bool { return f.runnerOf("s") != old })
}

// conflictFixture is a sync shuttle holding a.txt: "local" here, "remote" on
// the share, which is the newer.
func conflictFixture(t *testing.T) *fixture {
	t.Helper()
	f := newFixture(t, "sync", `conflicts = "ask"`)
	write(t, f.local, "a.txt", "local")
	write(t, f.mount, "a.txt", "remote")
	later := time.Now().Add(time.Minute)
	if err := os.Chtimes(filepath.Join(f.mount, "a.txt"), later, later); err != nil {
		t.Fatal(err)
	}
	f.start()
	f.d.SyncNow("s")
	f.waitFor("s", "the conflict held", func(st Status) bool { return st.State == StateHeld && len(st.Conflicts) == 1 })
	return f
}

// content is what the file holds, or "none" without one.
func content(t *testing.T, dir, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, name))
	if errors.Is(err, os.ErrNotExist) {
		return "none"
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

var choices = []engine.Choice{engine.KeepLocal, engine.KeepRemote, engine.KeepBoth}

// refusesToResolve checks that every choice for name is refused and leaves
// both sides as they are.
func refusesToResolve(t *testing.T, f *fixture, name string) {
	t.Helper()
	list := func(dir string) (names []string) {
		es, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range es {
			names = append(names, e.Name())
		}
		return names
	}
	state := func() string {
		return fmt.Sprintf("local %v, %s = %q; share %v, %s = %q", list(f.local), name, content(t, f.local, name),
			list(f.mount), name, content(t, f.mount, name))
	}
	want := state()
	for _, choice := range choices {
		if err := f.d.Resolve(context.Background(), "s", name, choice); !errors.Is(err, ErrConflictChanged) {
			t.Errorf("Resolve(%s, %s) = %v, want ErrConflictChanged", name, choice, err)
		}
		if got := state(); got != want {
			t.Fatalf("after a refused %s:\n%s\nwant\n%s", choice, got, want)
		}
	}
}

func TestResolveSettlesAHeldConflict(t *testing.T) {
	for _, tc := range []struct {
		choice engine.Choice
		want   string // on both sides
	}{{engine.KeepLocal, "local"}, {engine.KeepRemote, "remote"}, {engine.KeepBoth, "remote"}} {
		t.Run(string(tc.choice), func(t *testing.T) {
			f := conflictFixture(t)
			f.ranAfter(func() {
				if err := f.d.Resolve(context.Background(), "s", "a.txt", tc.choice); err != nil {
					t.Fatal(err)
				}
			})
			for side, dir := range map[string]string{"local": f.local, "share": f.mount} {
				if got := content(t, dir, "a.txt"); got != tc.want {
					t.Errorf("%s a.txt = %q, want %q", side, got, tc.want)
				}
				saved, _ := filepath.Glob(filepath.Join(dir, "a.sync-conflict-*.txt"))
				if (len(saved) == 1) != (tc.choice == engine.KeepBoth) {
					t.Errorf("%s copies saved beside it = %v", side, saved)
				}
			}
			if st := f.settled("s"); st.State != StateIdle || len(st.Conflicts) != 0 {
				t.Errorf("after resolving: state %s, conflicts %+v", st.State, st.Conflicts)
			}
		})
	}
}

// Any program on the session bus can name any path: only one the user was
// asked about can be resolved.
func TestResolveRefusesWhatIsNotHeld(t *testing.T) {
	t.Run("no run has seen it", func(t *testing.T) {
		f := conflictFixture(t)
		write(t, f.local, "b.txt", "b here")
		write(t, f.mount, "b.txt", "b on the share")
		refusesToResolve(t, f, "b.txt")
	})
	t.Run("settled by the policy", func(t *testing.T) {
		f := newFixture(t, "sync", `conflicts = "keep-both"`)
		write(t, f.local, "a.txt", "local")
		write(t, f.mount, "a.txt", "remote")
		earlier := time.Now().Add(-time.Minute)
		if err := os.Chtimes(filepath.Join(f.mount, "a.txt"), earlier, earlier); err != nil {
			t.Fatal(err)
		}
		f.start()
		f.d.SyncNow("s")
		if st := f.settled("s"); len(st.Conflicts) != 1 {
			t.Fatalf("conflicts = %+v, want a.txt settled", st.Conflicts)
		}
		// Put back by hand, both copies are those of the settled conflict.
		saved, _ := filepath.Glob(filepath.Join(f.mount, "a.sync-conflict-*.txt"))
		if len(saved) != 1 {
			t.Fatalf("saved copies = %v, want the share's", saved)
		}
		if err := os.Rename(saved[0], filepath.Join(f.mount, "a.txt")); err != nil {
			t.Fatal(err)
		}
		refusesToResolve(t, f, "a.txt")
	})
}

// The user chose between the copies on screen. An edit since then is one
// they have not seen, whichever side it is on, and must not be replaced.
func TestResolveRefusesCopiesNotShown(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*testing.T, *fixture)
	}{
		{"local edited", func(t *testing.T, f *fixture) { write(t, f.local, "a.txt", "local, edited again") }},
		{"share edited", func(t *testing.T, f *fixture) { write(t, f.mount, "a.txt", "remote, edited again") }},
		{"same size, another time", func(t *testing.T, f *fixture) {
			write(t, f.local, "a.txt", "LOCAL")
			later := time.Now().Add(time.Minute)
			if err := os.Chtimes(filepath.Join(f.local, "a.txt"), later, later); err != nil {
				t.Fatal(err)
			}
		}},
		{"share deleted", func(t *testing.T, f *fixture) {
			if err := os.Remove(filepath.Join(f.mount, "a.txt")); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := conflictFixture(t)
			tc.change(t, f)
			refusesToResolve(t, f, "a.txt")
		})
	}
}

// A run in progress can find a later edit and hold the conflict with it
// while Resolve waits: the user chose before that.
func TestResolveWaitingForARunThatFindsAnEdit(t *testing.T) {
	f := conflictFixture(t)
	r := f.runnerOf("s")
	r.runMu.Lock() // as a run in progress holds it
	done := make(chan error, 1)
	go func() { done <- f.d.Resolve(context.Background(), "s", "a.txt", engine.KeepRemote) }()
	time.Sleep(20 * time.Millisecond) // let it reach runMu

	write(t, f.local, "a.txt", "local, edited again")
	info, err := os.Stat(filepath.Join(f.local, "a.txt"))
	if err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	c := r.st.Conflicts[0]
	c.Local = &fsys.FileInfo{Name: "a.txt", Kind: fsys.KindFile, Size: info.Size(), ModTime: info.ModTime()}
	r.st.Conflicts = []engine.Issue{c}
	r.mu.Unlock()
	r.runMu.Unlock()

	if err := <-done; !errors.Is(err, ErrConflictChanged) {
		t.Errorf("Resolve = %v, want ErrConflictChanged", err)
	}
	if got := content(t, f.local, "a.txt"); got != "local, edited again" {
		t.Errorf("local a.txt = %q: the edit the user had not seen was replaced", got)
	}
}
