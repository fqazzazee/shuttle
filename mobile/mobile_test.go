// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0 OR LicenseRef-PolyForm-Internal-Use-1.0.0

package mobile

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fqazzazee/shuttle/internal/activity"
	"github.com/fqazzazee/shuttle/internal/config"
	"github.com/fqazzazee/shuttle/internal/daemon"
	"github.com/fqazzazee/shuttle/internal/engine"
	"github.com/fqazzazee/shuttle/internal/fsys"
	"github.com/fqazzazee/shuttle/internal/secrets"
)

// passwords is the app's store, in memory.
type passwords struct {
	mu sync.Mutex
	m  map[string]string
}

func (p *passwords) Get(account string) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.m[account], nil
}

func (p *passwords) Set(account, password string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.m[account] = password
	return nil
}

func (p *passwords) Delete(account string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.m, account)
	return nil
}

// listener records what the daemon tells the app.
type listener struct {
	mu       sync.Mutex
	statuses []string
	events   []string
	reloads  []string
}

func (l *listener) OnStatus(s string) { l.mu.Lock(); l.statuses = append(l.statuses, s); l.mu.Unlock() }
func (l *listener) OnNotice(n string) { l.mu.Lock(); l.events = append(l.events, n); l.mu.Unlock() }
func (l *listener) OnReload(r string) { l.mu.Lock(); l.reloads = append(l.reloads, r); l.mu.Unlock() }

func (l *listener) heard() (statuses, events []string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.statuses), slices.Clone(l.events)
}

type fixture struct {
	local, share string
	opts         Options
	listener     *listener
}

// newFixture writes a config with one shuttle, s, from a local folder to a
// "path" share, both temp folders.
func newFixture(t *testing.T) *fixture {
	t.Helper()
	dir := t.TempDir()
	f := &fixture{local: t.TempDir(), share: t.TempDir(), listener: &listener{}}
	f.opts = Options{
		ConfigPath: filepath.Join(dir, "config.toml"),
		StateDir:   filepath.Join(dir, "state"),
		DeviceName: "Test Phone",
		Passwords:  &passwords{m: map[string]string{}},
		Listener:   f.listener,
		// A "path" share in a temp folder needs neither permission; given
		// anyway, as the app does once the user has.
		FilesAccess:  true,
		LocalNetwork: true,
	}
	doc := fmt.Sprintf("[shares.mnt]\ntype = \"path\"\npath = %q\n\n[shuttles.s]\nmode = \"push\"\nlocal = %q\nremote = \"mnt:\"\n",
		f.share, f.local)
	if err := os.WriteFile(f.opts.ConfigPath, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fixture) start(t *testing.T) *Daemon {
	t.Helper()
	m, err := Start(&f.opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if Running() == m {
			m.Stop()
		}
	})
	return m
}

func TestSyncAndWait(t *testing.T) {
	f := newFixture(t)
	if err := os.WriteFile(filepath.Join(f.local, "a.txt"), []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}
	m := f.start(t)

	out, err := m.SyncAndWait("s", 10_000)
	if err != nil {
		t.Fatal(err)
	}
	var st daemon.Status
	if err := json.Unmarshal([]byte(out), &st); err != nil {
		t.Fatal(err)
	}
	if st.Name != "s" || st.State != daemon.StateIdle || st.Copied != 1 {
		t.Errorf("status = %+v", st)
	}
	if b, err := os.ReadFile(filepath.Join(f.share, "a.txt")); err != nil || string(b) != "a" {
		t.Errorf("share's a.txt = %q, %v", b, err)
	}

	// What the app heard, and can read back.
	statuses, events := f.listener.heard()
	if len(statuses) == 0 || !strings.Contains(statuses[len(statuses)-1], `"Name":"s"`) {
		t.Errorf("statuses heard: %q", statuses)
	}
	// Worded as the desktop words it.
	if !slices.ContainsFunc(events, func(e string) bool {
		return strings.Contains(e, `"Kind":"completed"`) && strings.Contains(e, `"Summary":"s: synced"`) &&
			strings.Contains(e, `"Body":"Copied 1 file."`) && strings.Contains(e, `"Key":"completed/s"`)
	}) {
		t.Errorf("notices heard: %q, want the run's completion", events)
	}
	var all []daemon.Status
	if err := json.Unmarshal([]byte(m.StatusesJSON()), &all); err != nil || len(all) != 1 || all[0].Copied != 1 {
		t.Errorf("StatusesJSON = %s, %v", m.StatusesJSON(), err)
	}
	if m.RealTime() {
		t.Error("RealTime for a shuttle with no triggers")
	}
	if m.State() != "idle" || m.ConfigError() != "" {
		t.Errorf("State = %q, ConfigError = %q", m.State(), m.ConfigError())
	}
	act, err := m.ActivityJSON("s", 0)
	if err != nil {
		t.Fatal(err)
	}
	var es []activity.Entry
	if err := json.Unmarshal([]byte(act), &es); err != nil || len(es) == 0 || es[0].Kind != activity.KindRun {
		t.Errorf("ActivityJSON = %s, %v", act, err)
	}
	// Every shuttle's together: each line says whose it is.
	every, err := m.ActivityJSON("", 0)
	if err != nil || !strings.Contains(every, `"shuttle":"s"`) {
		t.Errorf("ActivityJSON of every shuttle = %s, %v", every, err)
	}
}

func TestSyncAndWaitGivesUp(t *testing.T) {
	m := newFixture(t).start(t)
	if err := m.SetPaused("s", true); err != nil {
		t.Fatal(err)
	}
	// A paused shuttle runs when resumed: the wait ends first.
	if _, err := m.SyncAndWait("s", 200); err == nil || !strings.Contains(err.Error(), "did not end in time") {
		t.Errorf("err = %v", err)
	}
	if _, err := m.SyncAndWait("nope", 200); !errors.Is(err, daemon.ErrUnknownShuttle) {
		t.Errorf("unknown shuttle: err = %v", err)
	}
}

func TestOneDaemonPerProcess(t *testing.T) {
	f := newFixture(t)
	if Running() != nil {
		t.Fatal("a daemon runs before Start")
	}
	m := f.start(t)
	if Running() != m {
		t.Error("Running is not the started daemon")
	}
	if _, err := Start(&f.opts); !errors.Is(err, errRunning) {
		t.Errorf("second Start: err = %v, want errRunning", err)
	}
	if err := m.Stop(); err != nil {
		t.Fatal(err)
	}
	if Running() != nil {
		t.Error("Running after Stop")
	}
	f.start(t) // and again, as after the service restarts
}

func TestStartFails(t *testing.T) {
	f := newFixture(t)
	if err := os.WriteFile(f.opts.ConfigPath, []byte("[shuttles.s]\nmode = 3\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Start(&f.opts); !errors.Is(err, daemon.ErrConfig) {
		t.Errorf("err = %v, want daemon.ErrConfig", err)
	}
	if Running() != nil {
		t.Error("a failed Start left a running daemon")
	}
}

func TestDaemonOptions(t *testing.T) {
	f := newFixture(t)
	f.opts.PausedJSON, f.opts.PausedAll = `["s", "t"]`, true
	do, err := daemonOptions(&f.opts, &access{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(do.Paused, []string{"s", "t"}) || !do.PausedAll {
		t.Errorf("paused = %v, all %v", do.Paused, do.PausedAll)
	}
	f.opts.PausedJSON = "not json"
	if _, err := daemonOptions(&f.opts, &access{}, nil); err == nil {
		t.Error("bad PausedJSON taken")
	}
	f.opts.PausedJSON = ""
	if do.DeviceName != "Test Phone" || do.Paths.Config != f.opts.ConfigPath || do.Paths.StateDir != f.opts.StateDir {
		t.Errorf("options = %+v", do)
	}
	if do.LocalNames == nil || do.Waiting == nil || do.OnChange == nil || do.OnEvent == nil {
		t.Error("LocalNames, Waiting, OnChange or OnEvent not set")
	}
	f.opts.Listener = nil
	if do, _ := daemonOptions(&f.opts, &access{}, nil); do.OnChange != nil || do.OnEvent != nil {
		t.Error("callbacks set without a listener")
	}
}

func TestLocalNames(t *testing.T) {
	for dir, shared := range map[string]bool{
		"/storage/emulated/0/Music":           true,
		"/storage/emulated/0":                 true,
		"/storage/1A2B-3C4D/DCIM":             true, // an SD card
		"/sdcard/Documents":                   true,
		"/sdcard":                             true,
		"/storage/emulated/0/../0/x":          true,
		"/data/user/0/io.example.app/files/x": false,
		"/storagebox/x":                       false,
		"/data/../storage/emulated/0":         true,
	} {
		got := localNames(dir)
		if (got.Fold != nil) != shared || (got.Refuse != nil) != shared {
			t.Errorf("localNames(%q): shared storage %v, want %v", dir, got.Fold != nil, shared)
		}
	}
}

func TestPasswords(t *testing.T) {
	p := &passwords{m: map[string]string{}}
	s := store{p}
	ctx := context.Background()
	k := secrets.Key{Host: "nas.example", Share: "home", User: "user"}
	if _, err := s.Get(ctx, k); !errors.Is(err, secrets.ErrNotFound) {
		t.Errorf("Get of nothing: err = %v, want ErrNotFound", err)
	}
	if err := s.Set(ctx, k, "fake-pw"); err != nil {
		t.Fatal(err)
	}
	if p.m["smb://user@nas.example/home"] != "fake-pw" {
		t.Errorf("app's store = %v, want the password under the key's account", p.m)
	}
	if pw, err := s.Get(ctx, k); err != nil || pw != "fake-pw" {
		t.Errorf("Get = %q, %v", pw, err)
	}
	if err := s.Delete(ctx, k); err != nil || len(p.m) != 0 {
		t.Errorf("Delete: %v, store %v", err, p.m)
	}
	failing := store{failingPasswords{}}
	if _, err := failing.Get(ctx, k); err == nil || errors.Is(err, secrets.ErrNotFound) {
		t.Errorf("a failing store: err = %v, want its own error", err)
	}
}

type failingPasswords struct{}

func (failingPasswords) Get(string) (string, error) { return "", errors.New("keystore locked") }
func (failingPasswords) Set(string, string) error   { return errors.New("keystore locked") }
func (failingPasswords) Delete(string) error        { return errors.New("keystore locked") }

func TestLogIsSetAside(t *testing.T) {
	f := newFixture(t)
	if err := os.MkdirAll(f.opts.StateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(f.opts.StateDir, "daemon.log")
	if err := os.WriteFile(name, make([]byte, maxLog+1), 0o600); err != nil {
		t.Fatal(err)
	}
	f.start(t).Stop()
	if info, err := os.Stat(name + ".1"); err != nil || info.Size() != maxLog+1 {
		t.Errorf("daemon.log.1: %v, %v", info, err)
	}
	if info, err := os.Stat(name); err != nil || info.Size() == 0 || info.Size() > maxLog {
		t.Errorf("daemon.log: %v, %v; want a fresh log", info, err)
	}
}

// The JSON the app parses: every type crosses with its fields, including
// the nested ones, so a change to them shows up here.
func TestJSON(t *testing.T) {
	info := &fsys.FileInfo{Name: "a.txt", Kind: fsys.KindFile, Size: 1, ModTime: time.Unix(0, 0).UTC()}
	issue := engine.Issue{Path: "a.txt", Op: engine.OpConflict, Reason: "r", Outcome: "held", Local: info, Remote: info}
	for _, tt := range []struct {
		v    any
		keys []string
	}{
		{daemon.Status{Conflicts: []engine.Issue{issue}},
			[]string{`"Name"`, `"State"`, `"Paused"`, `"Metered"`, `"Waiting"`, `"LastRun"`, `"Copied"`, `"Conflicts":[{"Path":"a.txt","Op":9,`,
				`"Local":{"Name":"a.txt","Kind":0,"Size":1,"ModTime":"1970-01-01T00:00:00Z"}`, `"Refused"`, `"Progress"`}},
		{daemon.Event{Kind: daemon.EventCompleted, Shuttle: "s"}, []string{`"Kind":"completed"`, `"Shuttle":"s"`}},
		{[]activity.Entry{{Kind: activity.KindLeftOut, Path: "a:b", Text: "t"}}, []string{`"kind":"left-out"`, `"path":"a:b"`, `"time"`}},
	} {
		got := toJSON(tt.v)
		for _, k := range tt.keys {
			if !strings.Contains(got, k) {
				t.Errorf("%T as JSON lacks %s:\n%s", tt.v, k, got)
			}
		}
	}
}

func TestWaiting(t *testing.T) {
	cfg := &config.Config{Shares: map[string]config.Share{
		"nas":  {Type: config.ShareSMB, Host: "nas.example"},
		"nfs":  {Type: config.ShareNFS3, Host: "nas.example"},
		"card": {Type: config.SharePath, Path: "/storage/1A2B-3C4D"},
	}}
	tests := []struct {
		local, share   string
		files, network bool
		want           string
	}{
		{"/storage/emulated/0/Music", "nas", true, true, ""},
		{"/storage/emulated/0/Music", "nas", false, true, NeedsFilesAccess},
		{"/storage/emulated/0/Music", "nas", false, false, NeedsFilesAccess},
		{"/storage/emulated/0/Music", "nas", true, false, NeedsLocalNetwork},
		{"/storage/emulated/0/Music", "nfs", true, false, NeedsLocalNetwork},
		{"/storage/emulated/0/Music", "card", true, false, ""},      // a path share is not on the network
		{"/data/user/0/io.example/files/x", "nas", false, true, ""}, // private storage needs no permission
	}
	for _, tt := range tests {
		a := &access{}
		a.files.Store(tt.files)
		a.network.Store(tt.network)
		if got := a.waiting(cfg, &config.Shuttle{Local: tt.local, Share: tt.share}); got != tt.want {
			t.Errorf("%s on %s, files %v, network %v: %q, want %q", tt.local, tt.share, tt.files, tt.network, got, tt.want)
		}
	}
}

// Through the binding: a shuttle waits for a permission, says so, and runs
// what was asked once the app reports it given.
func TestSetPermissions(t *testing.T) {
	f := newFixture(t)
	if err := os.WriteFile(filepath.Join(f.local, "a.txt"), []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}
	// The fixture's share is a "path" one: make it one on the network, at a
	// name that never resolves (RFC 2606), so the run that follows reaches
	// no server.
	doc, err := os.ReadFile(f.opts.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	doc = []byte(strings.Replace(string(doc), `type = "path"`+"\npath = ", `type = "nfs3"`+"\nhost = \"nas.invalid\"\nexport = ", 1))
	if err := os.WriteFile(f.opts.ConfigPath, doc, 0o600); err != nil {
		t.Fatal(err)
	}
	f.opts.LocalNetwork = false
	m := f.start(t)
	if err := m.SyncNow("s"); err != nil {
		t.Fatal(err)
	}
	var all []daemon.Status
	if err := json.Unmarshal([]byte(m.StatusesJSON()), &all); err != nil || all[0].Waiting != NeedsLocalNetwork || all[0].State != daemon.StatePaused {
		t.Errorf("statuses = %s, want s waiting for local network access", m.StatusesJSON())
	}
	m.SetPermissions(true, true)
	if err := json.Unmarshal([]byte(m.StatusesJSON()), &all); err != nil || all[0].Waiting != "" {
		t.Errorf("after SetPermissions: %s", m.StatusesJSON())
	}
}

func TestWorkJSON(t *testing.T) {
	f := newFixture(t)
	// Folders of their own: shuttles may not share one.
	for _, d := range []string{"s", "w", "l", "m", "o"} {
		if err := os.Mkdir(filepath.Join(f.local, d), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(filepath.Join(f.share, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	doc := fmt.Sprintf(`[shares.mnt]
type = "path"
path = %[1]q

[shares.nas]
type = "smb"
host = "nas.invalid"
share = "x"

[shuttles.scheduled]
mode = "push"
local = "%[2]s/s"
remote = "mnt:s"
triggers = ["schedule"]
interval = "1h"
metered = "run"

[shuttles.when-there]
mode = "push"
local = "%[2]s/w"
remote = "nas:a"
triggers = ["share-available"]

[shuttles.live]
mode = "push"
local = "%[2]s/l"
remote = "mnt:l"
triggers = ["realtime", "schedule"]
interval = "1h"

[shuttles.manual]
mode = "push"
local = "%[2]s/m"
remote = "mnt:m"

[shuttles.off]
mode = "push"
local = "%[2]s/o"
remote = "mnt:o"
triggers = ["schedule"]
interval = "1h"
enabled = false
`, f.share, f.local)
	if err := os.WriteFile(f.opts.ConfigPath, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	m := f.start(t)
	if err := m.WaitQuiet(10_000); err != nil {
		t.Fatal(err)
	}
	var got []struct {
		Name                               string
		NextRun                            *time.Time
		ShareAvailable, Network, Unmetered bool
	}
	if err := json.Unmarshal([]byte(m.WorkJSON()), &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("work = %s, want the scheduled shuttle and the share-available one", m.WorkJSON())
	}
	s, w := got[0], got[1]
	if s.Name != "scheduled" || s.NextRun == nil || time.Until(*s.NextRun) < 59*time.Minute ||
		s.ShareAvailable || s.Network || s.Unmetered {
		t.Errorf("scheduled: %+v", s)
	}
	if w.Name != "when-there" || w.NextRun != nil || !w.ShareAvailable || !w.Network || !w.Unmetered {
		t.Errorf("when-there: %+v", w)
	}
}

// A worker's daemon runs what is due at start, and WaitQuiet sees it done.
func TestWaitQuiet(t *testing.T) {
	f := newFixture(t)
	if err := os.WriteFile(filepath.Join(f.local, "a.txt"), []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}
	doc, err := os.ReadFile(f.opts.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	// Never ran: due at once.
	doc = append(doc, "triggers = [\"schedule\"]\ninterval = \"1h\"\n"...)
	if err := os.WriteFile(f.opts.ConfigPath, doc, 0o600); err != nil {
		t.Fatal(err)
	}
	m := f.start(t)
	if err := m.WaitQuiet(10_000); err != nil {
		t.Fatal(err)
	}
	var all []daemon.Status
	if err := json.Unmarshal([]byte(m.StatusesJSON()), &all); err != nil || all[0].Copied != 1 {
		t.Errorf("after WaitQuiet: %s", m.StatusesJSON())
	}
}

func TestQuiet(t *testing.T) {
	sched := []config.Shuttle{{Name: "s", Settings: config.Settings{Triggers: []config.Trigger{config.TriggerSchedule}}}}
	next := time.Now().Add(time.Hour)
	for _, tt := range []struct {
		name string
		st   daemon.Status
		want bool
	}{
		{"idle, probed, scheduled", daemon.Status{Name: "s", State: daemon.StateIdle, Share: "online", NextRun: next}, true},
		{"running", daemon.Status{Name: "s", State: daemon.StateRunning, Share: "online", NextRun: next}, false},
		{"a run waiting", daemon.Status{Name: "s", State: daemon.StateIdle, Pending: true, Share: "online", NextRun: next}, false},
		{"a run held back", daemon.Status{Name: "s", State: daemon.StatePaused, Pending: true, Share: "online", NextRun: next}, true},
		{"not probed yet", daemon.Status{Name: "s", State: daemon.StateIdle, NextRun: next}, false},
		{"schedule not worked out", daemon.Status{Name: "s", State: daemon.StateIdle, Share: "online"}, false},
		{"offline", daemon.Status{Name: "s", State: daemon.StateOffline, Share: "offline", NextRun: next}, true},
		{"disabled", daemon.Status{Name: "s", State: daemon.StateDisabled}, true},
	} {
		if got := quiet([]daemon.Status{tt.st}, sched); got != tt.want {
			t.Errorf("%s: quiet = %v", tt.name, got)
		}
	}
}

// After a reload the app hears which shuttles went, so it can drop them,
// and plans again.
func TestReloadIsHeard(t *testing.T) {
	f := newFixture(t)
	m := f.start(t)
	if err := os.WriteFile(f.opts.ConfigPath, nil, 0o600); err != nil { // every shuttle gone
		t.Fatal(err)
	}
	if err := m.Reload(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		f.listener.mu.Lock()
		reloads := slices.Clone(f.listener.reloads)
		f.listener.mu.Unlock()
		if len(reloads) > 0 {
			var r daemon.Reloaded
			if err := json.Unmarshal([]byte(reloads[len(reloads)-1]), &r); err != nil || !slices.Equal(r.Removed, []string{"s"}) {
				t.Errorf("reload heard: %s, %v; want s removed", reloads[len(reloads)-1], err)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("no reload heard")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// A paused shuttle, or one waiting for a permission, gets no job: its due
// run cannot start, and a job would start a worker again and again.
func TestWorkJSONLeavesOutHeldShuttles(t *testing.T) {
	f := newFixture(t)
	doc, err := os.ReadFile(f.opts.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	doc = append(doc, "triggers = [\"schedule\"]\ninterval = \"1h\"\n"...)
	if err := os.WriteFile(f.opts.ConfigPath, doc, 0o600); err != nil {
		t.Fatal(err)
	}
	f.opts.PausedJSON = `["s"]`
	m := f.start(t)
	if got := m.WorkJSON(); got != "[]" {
		t.Errorf("paused: work = %s, want none", got)
	}
	if err := m.SetPaused("s", false); err != nil {
		t.Fatal(err)
	}
	m.SetPermissions(false, true) // the fixture's folders are not in shared storage: no wait
	if got := m.WorkJSON(); !strings.Contains(got, `"Name":"s"`) {
		t.Errorf("resumed: work = %s, want s's", got)
	}
}

// A phone's first share and shuttle, into a config that does not exist yet,
// and the daemon runs the shuttle once it has reloaded.
func TestAddShareAndShuttle(t *testing.T) {
	f := newFixture(t)
	if err := os.Remove(f.opts.ConfigPath); err != nil {
		t.Fatal(err)
	}
	m := f.start(t)
	pw := f.opts.Passwords.(*passwords)

	share := fmt.Sprintf(`{"Name": "card", "Type": "path", "Path": %q}`, f.share)
	if space, err := m.TestShare(share, ""); err != nil || !strings.Contains(space, `"Free"`) {
		t.Fatalf("TestShare = %s, %v", space, err)
	}
	if err := m.AddShare(share, ""); err != nil {
		t.Fatal(err)
	}
	if err := m.AddShare(share, ""); err == nil || !strings.Contains(err.Error(), "already") {
		t.Errorf("the same share twice: %v", err)
	}
	if err := m.AddShare(`{"Name": "nas", "Type": "smb", "Host": "nas.invalid", "Share": "home", "User": "user"}`, "fake-pw"); err != nil {
		t.Fatal(err)
	}
	if pw.m["smb://user@nas.invalid/home"] != "fake-pw" {
		t.Errorf("passwords = %v, want the share's stored", pw.m)
	}

	if err := os.WriteFile(filepath.Join(f.local, "a.txt"), []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Through the wizard's steps: a folder on the share that is not there
	// yet is made, then the shuttle on it is saved.
	if _, err := m.MakeShareFolder("card", "/", "new"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.MakeShareFolder("card", "/new", "photos"); err != nil {
		t.Fatal(err)
	}
	d := m.NewDraft()
	if err := d.SetName("photos"); err != nil {
		t.Fatal(err)
	}
	if err := d.SetFolders("card", "/new/photos", f.local, `{"Include":null,"Exclude":null}`); err != nil {
		t.Fatal(err)
	}
	for key, text := range map[string]string{"mode": "push", "triggers": "schedule"} {
		if err := d.Set(key, text); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.Set("interval", "1h"); err != nil {
		t.Fatal(err)
	}
	if err := d.Save(); err != nil {
		t.Fatal(err)
	}
	if err := d.Save(); err == nil || !strings.Contains(err.Error(), "already") {
		t.Errorf("the same shuttle twice: %v", err)
	}
	// One that would not load is refused, and the file left alone.
	before, _ := os.ReadFile(f.opts.ConfigPath)
	bad := m.NewDraft()
	if err := bad.SetName("bad"); err != nil {
		t.Fatal(err)
	}
	if err := bad.SetFolders("nowhere", "/", "/tmp/x", `{"Include":null,"Exclude":null}`); err == nil {
		t.Error("a shuttle on no share taken")
	}
	if err := bad.Save(); err == nil {
		t.Error("a shuttle on no share saved")
	}
	if after, _ := os.ReadFile(f.opts.ConfigPath); !bytes.Equal(before, after) {
		t.Errorf("config changed by a refused shuttle:\n%s", after)
	}
	for _, want := range []string{"[shares.card]", "[shares.nas]", "[shuttles.photos]", `remote = "card:/new/photos"`, `triggers = ["schedule"]`, `interval = "1h"`} {
		if !strings.Contains(string(before), want) {
			t.Errorf("config lacks %s:\n%s", want, before)
		}
	}
	if info, err := os.Stat(filepath.Join(f.share, "new", "photos")); err != nil || !info.IsDir() {
		t.Errorf("the folder on the share: %v, %v", info, err)
	}
	// A share that cannot be reached makes nothing.
	if _, err := m.MakeShareFolder("nas", "/", "x"); err == nil {
		t.Error("a folder made on an unreachable share")
	}

	// The daemon runs it: never ran, so its schedule is due. The file was
	// there first, whenever that run starts.
	deadline := time.Now().Add(10 * time.Second)
	for !strings.Contains(m.StatusesJSON(), `"Name":"photos"`) || !strings.Contains(m.StatusesJSON(), `"Copied":1`) {
		if time.Now().After(deadline) {
			t.Fatalf("the new shuttle did not run: %s", m.StatusesJSON())
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// The selected shuttle in full, in the TUI panel's words.
func TestDetailJSON(t *testing.T) {
	f := newFixture(t)
	if err := os.WriteFile(filepath.Join(f.local, "a.txt"), []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}
	doc, err := os.ReadFile(f.opts.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	doc = append(doc, "triggers = [\"realtime\"]\nexclude = [\"cache\"]\n"...)
	if err := os.WriteFile(f.opts.ConfigPath, doc, 0o600); err != nil {
		t.Fatal(err)
	}
	m := f.start(t)
	if _, err := m.SyncAndWait("s", 10_000); err != nil {
		t.Fatal(err)
	}
	out, err := m.DetailJSON("s")
	if err != nil {
		t.Fatal(err)
	}
	var d struct {
		Name, Arrow, Local, Remote, Syncs, Runs, LastRun, LocalRoom string
		Errors                                                      []engine.Issue
		Enabled                                                     bool
	}
	if err := json.Unmarshal([]byte(out), &d); err != nil {
		t.Fatal(err)
	}
	if !d.Enabled || d.Name != "s" || d.Arrow != "↑" || d.Local != f.local || d.Remote != "mnt:/" || d.Syncs != "all but cache" ||
		!strings.HasPrefix(d.Runs, "as files change") || d.LastRun != "just now: 1 copied" || !strings.Contains(d.LocalRoom, "free of") {
		t.Errorf("detail = %s", out)
	}
	if _, err := m.DetailJSON("nope"); !errors.Is(err, daemon.ErrUnknownShuttle) {
		t.Errorf("an unknown shuttle: %v", err)
	}
}

// A shuttle's settings as rows, set and reset, as the TUI's editor does.
func TestSettings(t *testing.T) {
	f := newFixture(t)
	m := f.start(t)
	out, err := m.SettingsJSON("s")
	if err != nil {
		t.Fatal(err)
	}
	var rows []struct {
		Key, Label, Value, Inherited, From, Off string
		Choices                                 []string
	}
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatal(err)
	}
	byKey := map[string]int{}
	for i, r := range rows {
		byKey[r.Key] = i
	}
	conflicts, ok := byKey["conflicts"]
	if !ok || rows[conflicts].Value != "" || rows[conflicts].From != "default" || len(rows[conflicts].Choices) == 0 {
		t.Fatalf("rows = %s", out)
	}
	if err := m.SetSetting("s", "conflicts", "ask"); err != nil {
		t.Fatal(err)
	}
	if doc, _ := os.ReadFile(f.opts.ConfigPath); !strings.Contains(string(doc), `conflicts = "ask"`) {
		t.Errorf("config:\n%s", doc)
	}
	if err := m.SetSetting("s", "conflicts", "maybe"); err == nil {
		t.Error("a choice not offered taken")
	}
	if err := m.SetSetting("s", "conflicts", ""); err != nil {
		t.Fatal(err)
	}
	if doc, _ := os.ReadFile(f.opts.ConfigPath); strings.Contains(string(doc), "conflicts") {
		t.Errorf("reset left the key:\n%s", doc)
	}
	if _, err := m.SettingsJSON("nope"); !errors.Is(err, daemon.ErrUnknownShuttle) {
		t.Errorf("an unknown shuttle: %v", err)
	}
}

// A conflict held for the user, settled from the app.
func TestResolve(t *testing.T) {
	f := newFixture(t)
	doc := strings.Replace(mustRead(t, f.opts.ConfigPath), `mode = "push"`, `mode = "sync"`+"\nconflicts = \"ask\"", 1)
	if err := os.WriteFile(f.opts.ConfigPath, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.local, "a.txt"), []byte("the phone's"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.share, "a.txt"), []byte("the share's, longer"), 0o600); err != nil {
		t.Fatal(err)
	}
	m := f.start(t)
	out, err := m.SyncAndWait("s", 10_000)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"Outcome":"held"`) {
		t.Fatalf("status = %s, want the conflict held", out)
	}
	if err := m.Resolve("s", "a.txt", "keep-whichever"); err == nil {
		t.Error("a choice that is none taken")
	}
	if err := m.Resolve("s", "b.txt", "keep-local"); !errors.Is(err, daemon.ErrConflictChanged) {
		t.Errorf("a path that is not held: %v", err)
	}
	if err := m.Resolve("s", "a.txt", "keep-local"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for mustRead(t, filepath.Join(f.share, "a.txt")) != "the phone's" {
		if time.Now().After(deadline) {
			t.Fatalf("share's a.txt = %q", mustRead(t, filepath.Join(f.share, "a.txt")))
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func mustRead(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Deletions the guard held back, allowed from the app: the next run makes them.
func TestAllowDeletions(t *testing.T) {
	f := newFixture(t)
	doc := strings.Replace(mustRead(t, f.opts.ConfigPath), `mode = "push"`, `mode = "sync"`, 1)
	if err := os.WriteFile(f.opts.ConfigPath, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	for i := range 20 {
		if err := os.WriteFile(filepath.Join(f.local, fmt.Sprintf("f%d", i)), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	m := f.start(t)
	if _, err := m.SyncAndWait("s", 10_000); err != nil {
		t.Fatal(err)
	}
	for i := range 15 { // 75%: the guard holds them
		if err := os.Remove(filepath.Join(f.local, fmt.Sprintf("f%d", i))); err != nil {
			t.Fatal(err)
		}
	}
	out, err := m.SyncAndWait("s", 10_000)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"HeldDeletions":15`) {
		t.Fatalf("status = %s, want 15 deletions held", out)
	}
	if err := m.AllowDeletions("s", 15); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	// Deleted files go to the versions folder: look for the files themselves.
	gone := func(name string) bool {
		_, err := os.Stat(filepath.Join(f.share, name))
		return errors.Is(err, fs.ErrNotExist)
	}
	for !gone("f0") || !gone("f14") {
		if time.Now().After(deadline) {
			t.Fatal("the allowed deletions did not happen")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if gone("f19") {
		t.Error("a file still on the phone was deleted from the share")
	}
}

// The Shares tab's rows: where each share is, who uses it, and its state.
func TestSharesJSON(t *testing.T) {
	f := newFixture(t)
	doc := mustRead(t, f.opts.ConfigPath) + "\n[shares.nas]\ntype = \"smb\"\nhost = \"nas.invalid\"\nport = 1445\nshare = \"home\"\nuser = \"user\"\n"
	if err := os.WriteFile(f.opts.ConfigPath, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	m := f.start(t)
	if _, err := m.SyncAndWait("s", 10_000); err != nil {
		t.Fatal(err)
	}
	var rows []struct {
		Name, Type, Where, State, Room string
		UsedBy                         []string
	}
	if err := json.Unmarshal([]byte(m.SharesJSON()), &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("rows = %s", m.SharesJSON())
	}
	mnt, nas := rows[0], rows[1]
	if mnt.Name != "mnt" || mnt.Type != "path" || mnt.Where != f.share || !slices.Equal(mnt.UsedBy, []string{"s"}) ||
		mnt.State != "online" || !strings.Contains(mnt.Room, "free of") {
		t.Errorf("mnt = %+v", mnt)
	}
	if nas.Name != "nas" || nas.Where != "smb://user@nas.invalid:1445/home" || len(nas.UsedBy) != 0 || nas.State != "" || nas.Room != "" {
		t.Errorf("nas = %+v", nas)
	}
}

// The share editor: a new share, its fields read back, an edit that moves
// it to another server taking its password along, and a delete refused
// while a shuttle uses it.
func TestShareEditor(t *testing.T) {
	f := newFixture(t)
	m := f.start(t)
	pw := f.opts.Passwords.(*passwords)

	share := `{"Name": "nas", "Type": "smb", "Host": "nas.invalid", "Share": "home", "User": "user"}`
	if none, err := m.SaveShare(share, "", true); err != nil || !none {
		t.Errorf("new with no password: none %v, %v", none, err)
	}
	if _, err := m.SaveShare(share, "fake-pw", true); err == nil {
		t.Error("the same name twice taken")
	}
	if none, err := m.SaveShare(share, "fake-pw", false); err != nil || none {
		t.Errorf("password typed: none %v, %v", none, err)
	}
	got, err := m.ShareJSON("nas")
	if err != nil || !strings.Contains(got, `"Host":"nas.invalid"`) {
		t.Errorf("ShareJSON = %s, %v", got, err)
	}
	moved := strings.Replace(share, "nas.invalid", "nas2.invalid", 1)
	if none, err := m.SaveShare(moved, "", false); err != nil || none {
		t.Errorf("moved: none %v, %v", none, err)
	}
	if pw.m["smb://user@nas2.invalid/home"] != "fake-pw" {
		t.Errorf("passwords = %v, want the password moved along", pw.m)
	}
	if _, err := m.SaveShare(`{"Name": "ghost", "Type": "path", "Path": "/tmp"}`, "", false); err == nil {
		t.Error("an edit of a share that is not there taken")
	}

	if err := m.DeleteShare("mnt"); err == nil || !strings.Contains(err.Error(), "used by s") {
		t.Errorf("deleting a share in use: %v", err)
	}
	if err := m.DeleteShare("nas"); err != nil {
		t.Fatal(err)
	}
	if doc := mustRead(t, f.opts.ConfigPath); strings.Contains(doc, "[shares.nas]") {
		t.Errorf("config still has the share:\n%s", doc)
	}
}

// The Profiles tab's rows, as the TUI lists them.
func TestProfilesJSON(t *testing.T) {
	f := newFixture(t)
	doc := strings.Replace(mustRead(t, f.opts.ConfigPath), `remote = "mnt:"`, "remote = \"mnt:\"\nprofile = \"phone\"", 1) +
		"\n[profiles.phone]\nmode = \"push\"\ntriggers = [\"realtime\"]\n\n[profiles.quiet]\nconflicts = \"ask\"\n"
	if err := os.WriteFile(f.opts.ConfigPath, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	m := f.start(t)
	out, err := m.ProfilesJSON()
	if err != nil {
		t.Fatal(err)
	}
	var rows []struct {
		Name, Mode, Triggers string
		UsedBy               []string
	}
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].Name != "phone" || rows[0].Mode != "push" || rows[0].Triggers != "realtime" ||
		!slices.Equal(rows[0].UsedBy, []string{"s"}) || rows[1].Name != "quiet" || rows[1].Mode != "" ||
		rows[1].Triggers != "manual only" || len(rows[1].UsedBy) != 0 {
		t.Errorf("profiles = %s", out)
	}
}

// The profile editor: a new profile with its mode, its rows set one by one,
// a copy, and a delete refused while a shuttle uses it.
func TestProfileEditor(t *testing.T) {
	f := newFixture(t)
	doc := strings.Replace(mustRead(t, f.opts.ConfigPath), `remote = "mnt:"`, "remote = \"mnt:\"\nprofile = \"phone\"", 1) +
		"\n[profiles.phone]\nmode = \"push\"\n"
	if err := os.WriteFile(f.opts.ConfigPath, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	m := f.start(t)

	if err := m.NewProfile("quiet", "pull"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, mode, want string }{
		{"quiet", "pull", "a profile named quiet already"},
		{"", "pull", "needs a name"},
		{"bad name", "pull", "name must start with"},
		{"other", "sideways", "mode"},
	} {
		if err := m.NewProfile(tc.name, tc.mode); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("NewProfile(%q, %q) = %v, want %q", tc.name, tc.mode, err, tc.want)
		}
	}
	if err := m.SetProfileSetting("quiet", "conflicts", "ask"); err != nil {
		t.Fatal(err)
	}
	out, err := m.ProfileSettingsJSON("quiet")
	if err != nil {
		t.Fatal(err)
	}
	var rows []struct{ Key, Value, Inherited, From, Off string }
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		switch r.Key {
		case "mode", "conflicts":
			if r.Value == "" {
				t.Errorf("%s: %+v; want the profile's own", r.Key, r)
			}
		case "metered":
			if r.Value != "" || r.From != "default" {
				t.Errorf("metered: %+v; want the default", r)
			}
		}
	}
	if _, err := m.ProfileSettingsJSON("nope"); !errors.Is(err, config.ErrNoProfile) {
		t.Errorf("an unknown profile: %v", err)
	}

	if err := m.DuplicateProfile("quiet", "quiet-copy"); err != nil {
		t.Fatal(err)
	}
	if doc := mustRead(t, f.opts.ConfigPath); !strings.Contains(doc, "[profiles.quiet-copy]\nmode = \"pull\"\nconflicts = \"ask\"\n") {
		t.Errorf("the copy:\n%s", doc)
	}
	if err := m.DuplicateProfile("quiet", "phone"); err == nil || !strings.Contains(err.Error(), "already") {
		t.Errorf("a copy over a profile: %v", err)
	}
	if err := m.DuplicateProfile("nope", "other"); err == nil || !strings.Contains(err.Error(), "no profile named nope") {
		t.Errorf("a copy of nothing: %v", err)
	}

	if err := m.DeleteProfile("phone"); err == nil || !strings.Contains(err.Error(), "used by s") {
		t.Errorf("deleting a profile in use: %v", err)
	}
	if err := m.DeleteProfile("quiet-copy"); err != nil {
		t.Fatal(err)
	}
	if doc := mustRead(t, f.opts.ConfigPath); strings.Contains(doc, "quiet-copy") || !strings.Contains(doc, "[profiles.quiet]") {
		t.Errorf("after the delete:\n%s", doc)
	}
	if err := m.DeleteProfile("quiet-copy"); err == nil {
		t.Error("deleting a profile that is not there taken")
	}
}

// A copied profile ignores what the one copied does, a pattern with a comma
// in it included, and the one copied stays as written.
func TestDuplicateProfileKeepsLists(t *testing.T) {
	f := newFixture(t)
	const list = `ignore = ["Report, final.pdf", "none", "x, *"]` + "\n"
	doc := mustRead(t, f.opts.ConfigPath) + "\n[profiles.phone]\nmode = \"push\"\n" + list
	if err := os.WriteFile(f.opts.ConfigPath, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	m := f.start(t)
	if err := m.SetProfileSetting("phone", "metered", "run"); err != nil {
		t.Fatal(err)
	}
	if err := m.DuplicateProfile("phone", "copy"); err != nil {
		t.Fatal(err)
	}
	got := mustRead(t, f.opts.ConfigPath)
	for _, name := range []string{"phone", "copy"} {
		if want := "[profiles." + name + "]\nmode = \"push\"\n" + list + "metered = \"run\"\n"; !strings.Contains(got, want) {
			t.Errorf("no\n%s\nin:\n%s", want, got)
		}
	}
}

// The wizard's listing of a share: folders first, into a folder, and again
// once the open share has stopped working.
func TestBrowse(t *testing.T) {
	f := newFixture(t)
	for _, d := range []string{"Photos/2024", "Music"} {
		if err := os.MkdirAll(filepath.Join(f.share, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(f.share, "a.txt"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	m := f.start(t)
	got, err := m.BrowseJSON("mnt", "/")
	if want := `[{"Name":"Music","Dir":true},{"Name":"Photos","Dir":true},{"Name":"a.txt","Dir":false}]`; err != nil || got != want {
		t.Errorf("the top: %s, %v; want %s", got, err, want)
	}
	if got, err := m.BrowseJSON("mnt", "/Photos"); err != nil || got != `[{"Name":"2024","Dir":true}]` {
		t.Errorf("Photos: %s, %v", got, err)
	}

	// The folder the open share is on is deleted, and another made in its
	// place: the open share fails, as a stale connection would, and is
	// opened again.
	if err := os.RemoveAll(f.share); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(f.share, "Photos", "2025"), 0o700); err != nil {
		t.Fatal(err)
	}
	if got, err := m.BrowseJSON("mnt", "/Photos"); err != nil || got != `[{"Name":"2025","Dir":true}]` {
		t.Errorf("Photos, replaced: %s, %v", got, err)
	}

	if _, err := m.BrowseJSON("mnt", "/nope"); err == nil {
		t.Error("a folder that is not there listed")
	}
	if _, err := m.BrowseJSON("ghost", "/"); err == nil || !strings.Contains(err.Error(), "no share named ghost") {
		t.Errorf("an unknown share: %v", err)
	}
	m.EndBrowse()
	m.EndBrowse() // nothing open: nothing to do
	if _, err := m.BrowseJSON("mnt", "/"); err != nil {
		t.Errorf("after EndBrowse: %v", err)
	}
}

// A folder made on the share from the wizard, which then opens it.
func TestMakeShareFolder(t *testing.T) {
	f := newFixture(t)
	m := f.start(t)
	made, err := m.MakeShareFolder("mnt", "/", " Backups ")
	if err != nil || made != "/Backups" {
		t.Fatalf("made %q, %v", made, err)
	}
	if made, err = m.MakeShareFolder("mnt", "/Backups", "2026"); err != nil || made != "/Backups/2026" {
		t.Fatalf("made %q, %v", made, err)
	}
	if info, err := os.Stat(filepath.Join(f.share, "Backups", "2026")); err != nil || !info.IsDir() {
		t.Errorf("on the share: %v", err)
	}
	if again, err := m.MakeShareFolder("mnt", "/Backups", "2026"); err != nil || again != made {
		t.Errorf("made again: %q, %v", again, err)
	}
	if got, err := m.BrowseJSON("mnt", "/Backups"); err != nil || got != `[{"Name":"2026","Dir":true}]` {
		t.Errorf("listed: %s, %v", got, err)
	}
	for _, name := range []string{"", "a/b", ".."} {
		if _, err := m.MakeShareFolder("mnt", "/", name); err == nil {
			t.Errorf("%q made", name)
		}
	}
	if _, err := m.MakeShareFolder("ghost", "/", "x"); err == nil || !strings.Contains(err.Error(), "no share named ghost") {
		t.Errorf("an unknown share: %v", err)
	}
}

// A shuttle turned off and on, and deleted, as the TUI does: its files stay.
func TestEnableAndDeleteShuttle(t *testing.T) {
	f := newFixture(t)
	if err := os.WriteFile(filepath.Join(f.local, "a.txt"), []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}
	m := f.start(t)
	if err := m.SetEnabled("s", false); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		out, _ := m.DetailJSON("s")
		if strings.Contains(out, `"Enabled":false`) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("not disabled: %s", out)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err := m.SetEnabled("s", true); err != nil {
		t.Fatal(err)
	}
	if err := m.DeleteShuttle("s"); err != nil {
		t.Fatal(err)
	}
	if doc, _ := os.ReadFile(f.opts.ConfigPath); strings.Contains(string(doc), "shuttles.s") || !strings.Contains(string(doc), "[shares.mnt]") {
		t.Errorf("config:\n%s", doc)
	}
	if err := m.DeleteShuttle("s"); err == nil || !strings.Contains(err.Error(), "no shuttle named s") {
		t.Errorf("deleted twice: %v", err)
	}
	if _, err := os.Stat(filepath.Join(f.local, "a.txt")); err != nil {
		t.Errorf("its file: %v", err)
	}
}
