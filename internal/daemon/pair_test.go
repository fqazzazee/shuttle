// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0 OR LicenseRef-PolyForm-Internal-Use-1.0.0

package daemon

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/fqazzazee/shuttle/internal/config"
)

// Pointing a shuttle at other folders must not read the old folders'
// history into them: the files the new local folder lacks were never
// deleted there, so they must not be deleted from the share.
func TestNewFoldersStartAfresh(t *testing.T) {
	f := newFixture(t, "sync", "")
	for i := range 5 {
		write(t, f.local, fmt.Sprintf("f%d", i), "x")
	}
	f.start()
	f.syncNow()
	f.stop()

	// The user edits the config: same shuttle, a new, empty local folder.
	other := t.TempDir()
	g := &fixture{t: t, paths: f.paths, local: other, mount: f.mount}
	g.writeConfig(fmt.Sprintf("[shares.mnt]\ntype = \"path\"\npath = %q\n[shuttles.s]\nmode = \"sync\"\nlocal = %q\nremote = \"mnt:\"\n", f.mount, other))
	g.start()
	g.syncNow()
	for i := range 5 {
		name := fmt.Sprintf("f%d", i)
		if !exists(f.mount, name) {
			t.Errorf("%s was deleted from the share", name)
		}
		if !exists(other, name) {
			t.Errorf("%s was not copied into the new local folder", name)
		}
	}
}

// Restarting with the same folders keeps the history: a file deleted
// locally while the daemon was down is deleted from the share too.
func TestSameFoldersKeepTheirHistory(t *testing.T) {
	f := newFixture(t, "sync", "")
	write(t, f.local, "a", "x")
	write(t, f.local, "b", "x")
	f.start()
	f.syncNow()
	f.stop()
	os.Remove(filepath.Join(f.local, "a"))

	g := &fixture{t: t, paths: f.paths, local: f.local, mount: f.mount}
	g.start()
	g.syncNow()
	if exists(f.mount, "a") || !exists(f.mount, "b") {
		t.Error("the deletion was not synced: the history was lost on restart")
	}
}

func TestPairOf(t *testing.T) {
	base := func() (*config.Config, *config.Shuttle) {
		cfg := &config.Config{Shares: map[string]config.Share{
			"nas": {Name: "nas", Type: config.ShareSMB, Host: "NAS.example", Share: "Home", User: "user"},
		}}
		s := &config.Shuttle{Name: "docs", Local: "/home/u/Documents", Share: "nas", Remote: "docs",
			Settings: config.Settings{Mode: config.ModeSync}}
		return cfg, s
	}
	share := func(f func(*config.Share)) func(*config.Config, *config.Shuttle) {
		return func(c *config.Config, _ *config.Shuttle) {
			sh := c.Shares["nas"]
			f(&sh)
			c.Shares["nas"] = sh
		}
	}
	cfg, s := base()
	want := pairOf(cfg, s)
	for _, tc := range []struct {
		name   string
		change func(*config.Config, *config.Shuttle)
		same   bool
	}{
		{"the host's case", share(func(sh *config.Share) { sh.Host = "nas.EXAMPLE" }), true},
		{"the user's case", share(func(sh *config.Share) { sh.User = "USER" }), true},
		{"the default port spelled out", share(func(sh *config.Share) { sh.Port = 445 }), true},
		{"the share renamed in the config", func(c *config.Config, s *config.Shuttle) {
			sh := c.Shares["nas"]
			sh.Name = "home"
			c.Shares["home"] = sh
			s.Share = "home"
		}, true},
		{"another mode", func(_ *config.Config, s *config.Shuttle) { s.Settings.Mode = config.ModePush }, true},
		{"another local folder", func(_ *config.Config, s *config.Shuttle) { s.Local = "/home/u/Docs" }, false},
		{"another remote folder", func(_ *config.Config, s *config.Shuttle) { s.Remote = "documents" }, false},
		{"another server", share(func(sh *config.Share) { sh.Host = "nas2.example" }), false},
		{"another share on the server", share(func(sh *config.Share) { sh.Share = "backup" }), false},
		{"another port", share(func(sh *config.Share) { sh.Port = 1445 }), false},
		// Another user may not see the same files: files it cannot see would
		// read as deleted against the old history.
		{"another user", share(func(sh *config.Share) { sh.User = "guest" }), false},
		{"another domain", share(func(sh *config.Share) { sh.Domain = "CORP" }), false},
	} {
		cfg, s := base()
		tc.change(cfg, s)
		if got := pairOf(cfg, s) == want; got != tc.same {
			t.Errorf("%s: same pair = %v, want %v", tc.name, got, tc.same)
		}
		was, old := base()
		if got := SamePair(was, old, cfg, s); got != tc.same {
			t.Errorf("%s: SamePair = %v, want %v", tc.name, got, tc.same)
		}
	}
}

// A shuttle's state keeps its pair as this text: written any other way, every
// shuttle would start afresh after an upgrade.
func TestPairOfIsStored(t *testing.T) {
	uid, gid := uint32(1000), uint32(100)
	cfg := &config.Config{Shares: map[string]config.Share{
		"smb":     {Type: config.ShareSMB, Host: "NAS.example", Share: "Home", User: "User", Domain: "CORP"},
		"smbport": {Type: config.ShareSMB, Host: "nas.example", Port: 1445, Share: "home"},
		"nfs":     {Type: config.ShareNFS3, Host: "NAS.example", Export: "/Volume1", UID: &uid, GID: &gid},
		"nfsport": {Type: config.ShareNFS3, Host: "nas.example", Port: 3049, Export: "/e/", UID: &uid, GID: &gid},
		"path":    {Type: config.SharePath, Path: "/mnt/NAS"},
	}}
	for share, want := range map[string]string{
		"smb":     "/d\nsmb://corp;user@nas.example:445/home\nDocs",
		"smbport": "/d\nsmb://;@nas.example:1445/home\nDocs",
		"nfs":     "/d\nnfs://1000:100@nas.example:2049/Volume1\nDocs",
		"nfsport": "/d\nnfs://1000:100@nas.example:3049/e/\nDocs",
		"path":    "/d\npath:/mnt/NAS\nDocs",
	} {
		if got := pairOf(cfg, &config.Shuttle{Local: "/d", Share: share, Remote: "Docs"}); got != want {
			t.Errorf("%s: pairOf = %q, want %q", share, got, want)
		}
	}
}

func TestPairOfNFS(t *testing.T) {
	me, mine := uint32(os.Getuid()), uint32(os.Getgid()) //nolint:gosec // test IDs
	if runtime.GOOS == "windows" {
		me, mine = 1000, 1000 // no Unix IDs of one's own: the share names them
	}
	base := func() (*config.Config, *config.Shuttle) {
		nas := config.Share{Name: "nas", Type: config.ShareNFS3, Host: "nas.example", Export: "/volume1/home"}
		if runtime.GOOS == "windows" {
			nas.UID, nas.GID = &me, &mine
		}
		cfg := &config.Config{Shares: map[string]config.Share{"nas": nas}}
		return cfg, &config.Shuttle{Name: "docs", Local: "/home/u/Documents", Share: "nas", Remote: "docs"}
	}
	share := func(f func(*config.Share)) func(*config.Config) {
		return func(c *config.Config) {
			sh := c.Shares["nas"]
			f(&sh)
			c.Shares["nas"] = sh
		}
	}
	other, others := me+1, mine+1
	cfg, s := base()
	want := pairOf(cfg, s)
	for _, tc := range []struct {
		name   string
		change func(*config.Config)
		same   bool
	}{
		{"the user's own IDs spelled out", share(func(sh *config.Share) { sh.UID, sh.GID = &me, &mine }), true},
		{"the default port spelled out", share(func(sh *config.Share) { sh.Port = 2049 }), true},
		{"another mount port", share(func(sh *config.Share) { sh.MountPort = 892 }), true},
		{"another export", share(func(sh *config.Share) { sh.Export = "/volume1/backup" }), false},
		{"another user", share(func(sh *config.Share) { sh.UID = &other }), false},
		{"another group", share(func(sh *config.Share) { sh.GID = &others }), false},
	} {
		cfg, s := base()
		tc.change(cfg)
		if got := pairOf(cfg, s) == want; got != tc.same {
			t.Errorf("%s: same pair = %v, want %v", tc.name, got, tc.same)
		}
	}
}
