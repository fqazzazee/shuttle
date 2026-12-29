// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0 OR LicenseRef-PolyForm-Internal-Use-1.0.0

package tui

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/fqazzazee/shuttle/internal/daemon"
	"github.com/fqazzazee/shuttle/internal/engine"
	"github.com/fqazzazee/shuttle/internal/fsys"
)

var (
	older = now.Add(-26 * time.Hour)
	newer = now.Add(-2 * time.Hour)
)

func file(size int64, at time.Time) *fsys.FileInfo {
	return &fsys.FileInfo{Kind: fsys.KindFile, Size: size, ModTime: at}
}

// conflicted is a daemon with something of every kind waiting for the user.
func conflicted() *fake {
	f := newFake()
	f.shuttles = []daemon.Status{
		{Name: "docs", State: daemon.StateHeld, HeldDeletions: 12},
		{Name: "photos", State: daemon.StateHeld, Conflicts: []engine.Issue{
			{Path: "a.jpg", Reason: "changed on both sides", Outcome: "held", Local: file(5, older), Remote: file(15, newer)},
			{Path: "x", Reason: "a file here, a folder on the share", Outcome: "held", Local: file(3, older),
				Remote: &fsys.FileInfo{Kind: fsys.KindDir, ModTime: older}},
			{Path: "Readme.md", Reason: "differs only in case from README.md", Outcome: "held", Local: file(9, older)},
			{Path: "z.jpg", Reason: "changed on both sides", Outcome: "kept both: ...", Local: file(1, older), Remote: file(1, newer)},
		}},
	}
	return f
}

func (f *fake) set(mutate func(*fake)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	mutate(f)
}

func TestConflictsTab(t *testing.T) {
	m := start(t, conflicted(), 160, 16)
	press(t, m, "2")
	s := screen(m)
	for _, want := range []string{
		"2 Conflicts (3)",
		"SHUTTLE  PATH       THIS COMPUTER               THE SHARE                   WHY",
		"docs                                                                        12 deletions held back",
		"photos   a.jpg      " + pad("5 B, "+when(older, now), copyWidth) + pad("15 B, "+when(newer, now)+", newer", copyWidth) + "changed on both sides",
		"photos   x          " + pad("3 B, "+when(older, now), copyWidth) + "folder, " + when(older, now),
		"photos   Readme.md  " + pad("9 B, "+when(older, now), copyWidth) + "none",
		"a lets the next run make these deletions.",
		"a allow the deletions",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("screen lacks %q:\n%s", want, s)
		}
	}
	if strings.Contains(s, "z.jpg") {
		t.Errorf("a conflict already settled is listed:\n%s", s)
	}
	// The keys and the explanation follow the selection.
	for _, tc := range []struct{ keys, explain string }{
		{"l keep this computer's  r keep the share's  b keep both", "l keeps this computer's copy, r the share's"},
		{"b keep both  P", "A file against a folder: b keeps both"},
		{"P pause all", "rename one of them on this computer"},
	} {
		press(t, m, "down")
		s := screen(m)
		if !strings.Contains(s, tc.keys) || !strings.Contains(s, tc.explain) {
			t.Errorf("want %q and %q:\n%s", tc.keys, tc.explain, s)
		}
	}
}

// A conflict's name shows without its escapes, in the table, the question
// and the message, and the daemon is still told the real one.
func TestConflictHoldsNoEscapes(t *testing.T) {
	const name = "a\x1b]52;c;eA==\x07.txt"
	f := newFake()
	f.shuttles = []daemon.Status{{Name: "photos", State: daemon.StateHeld, Conflicts: []engine.Issue{
		{Path: name, Reason: "changed \x1b[2J", Outcome: "held", Local: file(5, older), Remote: file(15, newer)},
	}}}
	m := start(t, f, 160, 16)
	press(t, m, "2")
	if s := strings.Join(m.conflictsTable(10), "\n"); strings.Contains(s, "\x1b]52") || strings.Contains(s, "\x1b[2J") {
		t.Errorf("the escapes reached the table: %q", s)
	}
	press(t, m, "l")
	if strings.ContainsAny(m.question, "\x1b\x07") {
		t.Errorf("the question = %q", m.question)
	}
	press(t, m, "y")
	if strings.ContainsAny(m.message, "\x1b\x07") {
		t.Errorf("the message = %q", m.message)
	}
	if got := f.took(); len(got) != 1 || got[0] != "resolve photos "+name+" keep-local" {
		t.Errorf("calls = %q", got)
	}
}

func TestResolving(t *testing.T) {
	f := conflicted()
	m := start(t, f, 160, 16)
	press(t, m, "2", "down") // a.jpg

	// Replacing a copy asks first; n leaves it.
	press(t, m, "l")
	if s := screen(m); !strings.Contains(s, "│ Keep this computer's copy of a.jpg and replace the share's? │") ||
		!strings.Contains(s, "y yes  n no") {
		t.Errorf("no question:\n%s", s)
	}
	press(t, m, "1", "n") // other keys wait for the answer
	if len(f.took()) != 0 || m.tab != tabConflicts || !strings.Contains(screen(m), "left as it is") {
		t.Errorf("calls %q, tab %d after n:\n%s", f.took(), m.tab, screen(m))
	}

	press(t, m, "r", "y")
	if got := f.took(); len(got) != 1 || got[0] != "resolve photos a.jpg keep-remote" {
		t.Errorf("calls = %q", got)
	}
	s := screen(m)
	if !strings.Contains(s, "kept the share's copy of a.jpg") || !strings.Contains(s, "resolving…") {
		t.Errorf("after resolving:\n%s", s)
	}
	press(t, m, "b") // already resolving: nothing more
	if len(f.took()) != 1 {
		t.Errorf("calls = %q", f.took())
	}

	// Gone from the list after the run: the row in its place is selected.
	f.set(func(f *fake) { f.shuttles[1].Conflicts = f.shuttles[1].Conflicts[1:] })
	run(t, m, m.refresh())
	if m.conflictSel != "photos\x00x" || len(m.resolving) != 0 {
		t.Errorf("selected %q, resolving %v", m.conflictSel, m.resolving)
	}

	// Keeping both loses nothing: no question.
	press(t, m, "l", "r", "b") // a file against a folder: only b
	if got := f.took(); len(got) != 2 || got[1] != "resolve photos x keep-both" {
		t.Errorf("calls = %q", got)
	}

	// A case clash: nothing to choose.
	press(t, m, "down", "l", "r", "b")
	if len(f.took()) != 2 {
		t.Errorf("calls for a case clash: %q", f.took())
	}

	// Held deletions: allowed after a yes.
	press(t, m, "g", "a", "y")
	if got := f.took(); len(got) != 3 || got[2] != "allow docs 12" {
		t.Errorf("calls = %q", got)
	}
}

// Only y says yes. The wizard moves on with Enter at every step, so a held
// or doubled Enter must not answer the question at its end, or any other.
func TestEnterAnswersNothing(t *testing.T) {
	conflictsTab := func(t *testing.T, keys ...string) *model {
		m := start(t, conflicted(), 160, 16)
		press(t, m, append([]string{"2"}, keys...)...)
		return m
	}
	// A new shuttle, or docs without a name, with its folders typed in the
	// wizard, then Enter up to the question.
	wizard := func(t *testing.T, name, remote, local string) *model {
		m := newWizardSetup(t, nil).m
		if name == "" {
			press(t, m, "e")
		} else {
			press(t, m, "n")
			typeIn(t, m, name)
		}
		key(t, m, tea.KeyEnter)
		for _, path := range []string{remote, local} {
			press(t, m, "t")
			for range 300 { // the whole path, however long the temp folder's
				key(t, m, tea.KeyBackspace)
			}
			typeIn(t, m, path)
			key(t, m, tea.KeyEnter)
		}
		key(t, m, tea.KeyEnter) // the profile
		toRow(t, m, "mode")
		key(t, m, tea.KeyRight) // push
		for range len(m.wizard.settings.rows) {
			if m.question == "" {
				key(t, m, tea.KeyEnter)
			}
		}
		return m
	}

	for _, tt := range []struct {
		name string
		ask  func(*testing.T) *model
		asks []string // each after a yes to the one before
	}{
		{"delete a shuttle", func(t *testing.T) *model {
			m := newWizardSetup(t, nil).m
			press(t, m, "x")
			return m
		}, []string{"Delete the shuttle docs"}},
		{"delete a share", func(t *testing.T) *model {
			unixPaths(t)
			m, _, _ := sharesTab(t, sharesConfig)
			press(t, m, "down", "x")
			return m
		}, []string{"Delete the share usb"}},
		{"delete a profile", func(t *testing.T) *model {
			unixPaths(t)
			m := profilesTab(t, profilesConfig, 20)
			press(t, m, "down", "x")
			return m
		}, []string{"Delete the profile spare"}},
		{"allow held deletions", func(t *testing.T) *model { return conflictsTab(t, "a") },
			[]string{"Let docs delete the 12 files"}},
		{"replace the share's copy", func(t *testing.T) *model { return conflictsTab(t, "down", "l") },
			[]string{"replace the share's?"}},
		{"replace this computer's copy", func(t *testing.T) *model { return conflictsTab(t, "down", "r") },
			[]string{"replace this computer's?"}},
		{"create a folder", func(t *testing.T) *model { return wizard(t, "x", "/music", "~/Gone") },
			[]string{"Create it?"}},
		{"move a shuttle", func(t *testing.T) *model { return wizard(t, "", "/music", "~/Papers") },
			[]string{"docs now syncs other folders"}},
		{"create a folder and move a shuttle to it", func(t *testing.T) *model { return wizard(t, "", "/music", "~/Gone") },
			[]string{"Create it?", "docs now syncs other folders"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			m := tt.ask(t)
			// What a yes can change: the config file, the folders here and
			// what the daemon is told.
			state := func() string {
				doc, err := os.ReadFile(m.o.Config)
				if err != nil && !errors.Is(err, os.ErrNotExist) {
					t.Fatal(err)
				}
				home, err := os.ReadDir(m.o.Home)
				if err != nil {
					t.Fatal(err)
				}
				return fmt.Sprintf("%s\n%v\n%q", doc, home, m.c.(*fake).took())
			}
			for _, want := range tt.asks {
				asked, before := m.question, state()
				if !strings.Contains(asked, want) {
					t.Fatalf("asked %q, want %q", asked, want)
				}
				for i := range 3 {
					key(t, m, tea.KeyEnter)
					if m.question != asked {
						t.Fatalf("after Enter %d the question is %q, want %q still", i+1, m.question, asked)
					}
					if got := state(); got != before {
						t.Fatalf("Enter %d ran something:\n%s\nbefore:\n%s", i+1, got, before)
					}
				}
				press(t, m, "y")
				if state() == before {
					t.Fatalf("y did nothing after %q", asked)
				}
			}
			if m.question != "" {
				t.Errorf("still asks %q", m.question)
			}
		})
	}
}

func TestResolveFails(t *testing.T) {
	f := conflicted()
	m := start(t, f, 160, 16)
	press(t, m, "2", "down")
	f.set(func(f *fake) { f.resolve = errors.New("a.jpg changed: resolve it again") })
	press(t, m, "b")
	s := screen(m)
	if !strings.Contains(s, "a.jpg changed: resolve it again") || len(m.resolving) != 0 || strings.Contains(s, "resolving…") {
		t.Errorf("after a failed resolve, resolving %v:\n%s", m.resolving, s)
	}
	press(t, m, "b") // and it can be tried again
	if len(f.took()) != 2 {
		t.Errorf("calls = %q", f.took())
	}
}

// A run can find another edit while the question is open. The yes is about
// the copies it was asked about, so nothing is replaced on the strength of it.
func TestAnswerAboutCopiesThatChanged(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*engine.Issue)
		sent   int
	}{
		{"the same copies again", func(c *engine.Issue) { c.Local, c.Remote = file(5, older), file(15, newer) }, 1},
		{"edited here", func(c *engine.Issue) { c.Local = file(7, now) }, 0},
		{"edited on the share", func(c *engine.Issue) { c.Remote = file(15, now) }, 0},
		{"gone on the share", func(c *engine.Issue) { c.Remote = nil }, 0},
		{"settled", func(c *engine.Issue) { c.Outcome = "kept both: ..." }, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := conflicted()
			m := start(t, f, 160, 16)
			press(t, m, "2", "down", "r") // a.jpg
			st := f.shuttles[1]
			st.Conflicts = slices.Clone(st.Conflicts)
			tc.change(&st.Conflicts[0])
			f.set(func(f *fake) { f.shuttles[1] = st })
			run(t, m, m.refresh())
			press(t, m, "y")
			if got := f.took(); len(got) != tc.sent {
				t.Errorf("calls = %q, want %d", got, tc.sent)
			}
			if s := screen(m); tc.sent == 0 && (!strings.Contains(s, "a.jpg changed") || len(m.resolving) != 0) {
				t.Errorf("resolving %v, want it to say a.jpg changed:\n%s", m.resolving, s)
			}
		})
	}
}

func TestNothingToResolve(t *testing.T) {
	f := newFake()
	f.shuttles = f.shuttles[:1]
	m := start(t, f, 120, 12)
	press(t, m, "2", "l", "b", "a", "down")
	if s := screen(m); !strings.Contains(s, "Nothing waiting for you") || len(f.took()) != 0 {
		t.Errorf("calls %q:\n%s", f.took(), s)
	}
}

func TestCopyText(t *testing.T) {
	if got := copyText(nil, file(1, now), now); got != "none" {
		t.Errorf("no copy: %q", got)
	}
	if got := copyText(file(2000, newer), file(1, older), now); got != "2.0 kB, "+when(newer, now)+", newer" {
		t.Errorf("the newer: %q", got)
	}
	if got := copyText(file(1, older), file(1, newer), now); strings.Contains(got, "newer") {
		t.Errorf("the older: %q", got)
	}
	lastYear := now.AddDate(-1, 0, 0)
	if got := when(lastYear, now); got != lastYear.Local().Format("2006-01-02") {
		t.Errorf("last year: %q", got)
	}
}
