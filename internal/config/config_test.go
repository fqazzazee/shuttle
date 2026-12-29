// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0 OR LicenseRef-PolyForm-Internal-Use-1.0.0

package config

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

const home = "/home/user"

// unixPaths skips a test whose configs use Unix paths ("/data", the home
// above), which are not absolute on Windows. Windows paths are tested in
// config_windows_test.go; the rest of what these tests check is the same on
// every OS.
func unixPaths(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Unix paths: Windows paths are tested in config_windows_test.go")
	}
}

const day = 24 * time.Hour

func parse(t *testing.T, doc string) *Config {
	t.Helper()
	cfg, err := Parse([]byte(doc), home)
	if err != nil {
		t.Fatalf("Parse failed:\n%v", err)
	}
	return cfg
}

func mustShuttle(t *testing.T, cfg *Config, name string) Shuttle {
	t.Helper()
	s, ok := cfg.Shuttle(name)
	if !ok {
		t.Fatalf("no shuttle %q", name)
	}
	return s
}

func TestExampleConfig(t *testing.T) {
	unixPaths(t)
	data, err := os.ReadFile("testdata/example.toml")
	if err != nil {
		t.Fatal(err)
	}
	cfg := parse(t, string(data))

	if cfg.Bandwidth != (Bandwidth{Up: 50e6}) {
		t.Errorf("global bandwidth = %+v", cfg.Bandwidth)
	}
	if got := cfg.Shares["mounted"]; got.Type != SharePath || got.Path != "/mnt/nas" {
		t.Errorf("mounted share = %+v", got)
	}
	if !slices.Equal(cfg.Profiles, []string{"backup", "live", "manual"}) {
		t.Errorf("profiles = %v", cfg.Profiles)
	}
	var names []string
	for _, s := range cfg.Shuttles {
		names = append(names, s.Name)
	}
	if !slices.Equal(names, []string{"archive", "documents", "photos", "projects"}) {
		t.Errorf("shuttles = %v, want sorted names", names)
	}

	t.Run("documents inherits its profile", func(t *testing.T) {
		s := mustShuttle(t, cfg, "documents")
		if s.Local != "/home/user/Documents" || s.Share != "nas" || s.Remote != "docs" || !s.Enabled {
			t.Errorf("folders = %q %q:%q enabled=%v", s.Local, s.Share, s.Remote, s.Enabled)
		}
		st := s.Settings
		if st.Mode != ModeSync || !slices.Equal(st.Triggers, []Trigger{TriggerRealtime, TriggerShareAvailable}) {
			t.Errorf("mode/triggers = %v %v", st.Mode, st.Triggers)
		}
		want := Versioning{Kind: VersioningStaggered, Keep: 365 * day, SizeCap: 20e9}
		if st.Versioning != want {
			t.Errorf("versioning = %+v, want %+v", st.Versioning, want)
		}
		if st.Notify.Completed {
			t.Error("completion notices should default off for a real-time shuttle")
		}
		for key, src := range map[string]Source{
			"mode": SourceProfile, "versioning": SourceProfile, "deletions": SourceDefault,
			"notify.completed": SourceDefault,
		} {
			if s.Sources[key] != src {
				t.Errorf("Sources[%q] = %v, want %v", key, s.Sources[key], src)
			}
		}
	})

	t.Run("projects adds ignores and overrides one notify switch", func(t *testing.T) {
		s := mustShuttle(t, cfg, "projects")
		want := []string{"*.tmp", "~$*", ".DS_Store", "node_modules/", "bin/"}
		if !slices.Equal(s.Settings.Ignore, want) {
			t.Errorf("ignore = %v, want %v", s.Settings.Ignore, want)
		}
		if !s.Settings.Notify.Completed || s.Sources["notify.completed"] != SourceShuttle {
			t.Errorf("notify.completed = %v from %v, want true from shuttle", s.Settings.Notify.Completed, s.Sources["notify.completed"])
		}
		if !s.Settings.Notify.Errors || s.Sources["notify.errors"] != SourceDefault {
			t.Error("the other notify switches should keep their defaults")
		}
		// The profile's list must not have been modified in place.
		doc := mustShuttle(t, cfg, "documents")
		if len(doc.Settings.Ignore) != 3 {
			t.Errorf("documents ignore = %v: ignore_add leaked into another shuttle", doc.Settings.Ignore)
		}
	})

	t.Run("photos merges bandwidth per direction", func(t *testing.T) {
		s := mustShuttle(t, cfg, "photos")
		if s.Settings.Bandwidth != (Bandwidth{Up: 20e6, Down: 5e6}) {
			t.Errorf("bandwidth = %+v", s.Settings.Bandwidth)
		}
		if s.Sources["bandwidth.up"] != SourceProfile || s.Sources["bandwidth.down"] != SourceShuttle {
			t.Errorf("bandwidth sources = %v / %v", s.Sources["bandwidth.up"], s.Sources["bandwidth.down"])
		}
		if !slices.Equal(s.Settings.At, []TimeOfDay{{2, 0}}) {
			t.Errorf("at = %v", s.Settings.At)
		}
		if !s.Settings.Notify.Completed {
			t.Error("completion notices should default on for a scheduled shuttle")
		}
		if !slices.Equal(s.Settings.Exclude, []string{"raw", "screenshots"}) || s.Settings.Include != nil {
			t.Errorf("include = %q, exclude = %q", s.Settings.Include, s.Settings.Exclude)
		}
	})

	t.Run("archive replaces versioning as a unit", func(t *testing.T) {
		s := mustShuttle(t, cfg, "archive")
		if s.Enabled {
			t.Error("archive should be disabled")
		}
		if s.Settings.Versioning != (Versioning{Kind: VersioningSimple, Count: 3}) {
			t.Errorf("versioning = %+v", s.Settings.Versioning)
		}
		if len(s.Settings.Triggers) != 0 {
			t.Errorf("triggers = %v, want manual only", s.Settings.Triggers)
		}
		if s.Share != "mounted" || s.Remote != "old" {
			t.Errorf("remote = %s:%s", s.Share, s.Remote)
		}
	})
}

const minimalShare = `
[shares.nas]
type = "smb"
host = "nas.example"
share = "home"
`

// The README's config, put together from its parts, loads.
func TestReadmeConfig(t *testing.T) {
	unixPaths(t)
	data, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	var doc strings.Builder
	for _, part := range strings.Split(string(data), "```toml\n")[1:] {
		block, _, _ := strings.Cut(part, "```")
		doc.WriteString(block)
	}
	if cfg := parse(t, doc.String()); len(cfg.Shuttles) == 0 {
		t.Error("no shuttles in the README's config")
	}
}

func TestDefaults(t *testing.T) {
	unixPaths(t)
	cfg := parse(t, minimalShare+`
[shuttles.s]
mode = "push"
local = "/data"
remote = "nas:"
`)
	s := mustShuttle(t, cfg, "s")
	want := Defaults()
	want.Mode = ModePush
	if !settingsEqual(&s.Settings, &want) {
		t.Errorf("settings = %+v\nwant       %+v", s.Settings, want)
	}
	if s.Settings.Deletions != DeletionsAdditive || s.Settings.Versioning.Kind != VersioningTrash {
		t.Error("defaults must never delete: additive push/pull and versioning on")
	}
	if s.Remote != "." {
		t.Errorf("remote %q, want the share root \".\"", s.Remote)
	}
	if s.Settings.Metered != MeteredPause {
		t.Errorf("metered %q: a metered connection pauses unless asked otherwise", s.Settings.Metered)
	}
}

// What a shuttle does on a metered connection comes from its profile, unless
// it says otherwise itself.
func TestMetered(t *testing.T) {
	unixPaths(t)
	cfg := parse(t, minimalShare+`
[profiles.roam]
mode = "sync"
metered = "run"

[shuttles.inherits]
profile = "roam"
local = "/a"
remote = "nas:a"

[shuttles.overrides]
profile = "roam"
metered = "pause"
local = "/b"
remote = "nas:b"
`)
	for _, tc := range []struct {
		name string
		want MeteredMode
		src  Source
	}{
		{"inherits", MeteredRun, SourceProfile},
		{"overrides", MeteredPause, SourceShuttle},
	} {
		s := mustShuttle(t, cfg, tc.name)
		if s.Settings.Metered != tc.want || s.Sources["metered"] != tc.src {
			t.Errorf("%s: metered %q from %v, want %q from %v", tc.name, s.Settings.Metered, s.Sources["metered"], tc.want, tc.src)
		}
	}
}

func settingsEqual(a, b *Settings) bool {
	return a.Mode == b.Mode && slices.Equal(a.Triggers, b.Triggers) && a.PollInterval == b.PollInterval &&
		a.Interval == b.Interval && slices.Equal(a.At, b.At) && a.Conflicts == b.Conflicts &&
		a.ConflictHold == b.ConflictHold && a.Deletions == b.Deletions && a.DeletionGuard == b.DeletionGuard &&
		a.Metered == b.Metered &&
		a.Versioning == b.Versioning && slices.Equal(a.Ignore, b.Ignore) && slices.Equal(a.Include, b.Include) &&
		slices.Equal(a.Exclude, b.Exclude) && a.Bandwidth == b.Bandwidth &&
		a.Notify == b.Notify
}

func TestShuttleOverridesProfile(t *testing.T) {
	unixPaths(t)
	cfg := parse(t, minimalShare+`
[profiles.p]
mode = "sync"
conflicts = "ask"
deletion_guard = 20
ignore = ["a", "b"]

[shuttles.s]
profile = "p"
local = "/data"
remote = "nas:/x"
conflicts = "newest-wins"
ignore = ["c"]
deletion_guard = 0
`)
	s := mustShuttle(t, cfg, "s")
	if s.Settings.Conflicts != ConflictNewestWins || s.Sources["conflicts"] != SourceShuttle {
		t.Errorf("conflicts = %v from %v", s.Settings.Conflicts, s.Sources["conflicts"])
	}
	if !slices.Equal(s.Settings.Ignore, []string{"c"}) {
		t.Errorf("ignore = %v: a shuttle's ignore replaces the profile's", s.Settings.Ignore)
	}
	if s.Settings.DeletionGuard != 0 || s.Sources["deletion_guard"] != SourceShuttle {
		t.Error("an explicit 0 must override the profile, not read as unset")
	}
	if s.Settings.Mode != ModeSync || s.Sources["mode"] != SourceProfile {
		t.Errorf("mode = %v from %v", s.Settings.Mode, s.Sources["mode"])
	}
}

func TestHomeExpansion(t *testing.T) {
	unixPaths(t)
	cfg := parse(t, minimalShare+`
[shuttles.a]
mode = "pull"
local = "~/docs/"
remote = "nas:/a"

[shares.m]
type = "path"
path = "~/mnt/"

[shuttles.b]
mode = "pull"
local = "/srv/b/"
remote = "m:/b/"
`)
	if a := mustShuttle(t, cfg, "a"); a.Local != home+"/docs" {
		t.Errorf("local = %q, want %q", a.Local, home+"/docs")
	}
	if got := (&parser{home: home}).expandHome("~"); got != home {
		t.Errorf(`expandHome("~") = %q, want %q`, got, home)
	}
	if got := cfg.Shares["m"].Path; got != home+"/mnt" {
		t.Errorf("share path = %q", got)
	}
	if b := mustShuttle(t, cfg, "b"); b.Local != "/srv/b" || b.Remote != "b" {
		t.Errorf("b = %q %q, want trailing slashes trimmed", b.Local, b.Remote)
	}
}

func TestInvalidConfigs(t *testing.T) {
	unixPaths(t)
	tests := []struct {
		name, doc, want string
	}{
		{"password in file", `
[shares.nas]
type = "smb"
host = "h"
share = "s"
password = "hunter2"`, "keyring"},
		{"unknown key", minimalShare + `
[shuttles.s]
mode = "push"
local = "/d"
remote = "nas:"
deletes = "mirror"`, `line 11: unknown key "shuttles.s.deletes"`},
		{"no mode", minimalShare + `
[shuttles.s]
local = "/d"
remote = "nas:"`, "mode is not set"},
		{"bad mode", minimalShare + `
[shuttles.s]
mode = "both"
local = "/d"
remote = "nas:"`, `mode: "both" must be one of push, pull, sync`},
		{"bad metered", minimalShare + `
[shuttles.s]
mode = "push"
metered = "sometimes"
local = "/d"
remote = "nas:"`, `metered: "sometimes" must be pause or run`},
		{"bad trigger", minimalShare + `
[shuttles.s]
mode = "sync"
triggers = ["hourly"]
local = "/d"
remote = "nas:"`, `"hourly" must be one of`},
		{"schedule without time", minimalShare + `
[shuttles.s]
mode = "push"
triggers = ["schedule"]
local = "/d"
remote = "nas:"`, `"schedule" needs interval or at`},
		{"schedule too often", minimalShare + `
[shuttles.s]
mode = "push"
triggers = ["schedule"]
interval = "10s"
local = "/d"
remote = "nas:"`, "interval: must be at least 1m"},
		{"bad time", minimalShare + `
[shuttles.s]
mode = "push"
at = ["25:00"]
local = "/d"
remote = "nas:"`, "invalid time"},
		{"guard over 100", minimalShare + `
[shuttles.s]
mode = "push"
deletion_guard = 150
local = "/d"
remote = "nas:"`, "deletion_guard: 150"},
		{"key not for kind", minimalShare + `
[shuttles.s]
mode = "push"
versioning = { kind = "trash", count = 3 }
local = "/d"
remote = "nas:"`, `count: does not apply to kind "trash"`},
		{"bad versioning kind", minimalShare + `
[shuttles.s]
mode = "push"
versioning = { kind = "forever" }
local = "/d"
remote = "nas:"`, `kind: "forever" must be one of`},
		{"bad size", minimalShare + `
[shuttles.s]
mode = "push"
versioning = { kind = "trash", size_cap = "lots" }
local = "/d"
remote = "nas:"`, "invalid size"},
		{"bad ignore pattern", minimalShare + `
[shuttles.s]
mode = "push"
ignore = ["*.tmp", "file[0-9"]
local = "/d"
remote = "nas:"`, `ignore: ignore pattern "file[0-9": unclosed [`},
		{"relative local", minimalShare + `
[shuttles.s]
mode = "push"
local = "data"
remote = "nas:"`, "must be an absolute path"},
		{"remote escapes share", minimalShare + `
[shuttles.s]
mode = "push"
local = "/d"
remote = "nas:/a/../../etc"`, "not a clean path"},
		{"remote double slash", minimalShare + `
[shuttles.s]
mode = "push"
local = "/d"
remote = "nas:/a//b"`, "not a clean path"},
		{"remote without share", minimalShare + `
[shuttles.s]
mode = "push"
local = "/d"
remote = "/docs"`, "must be share:path"},
		{"unknown share", minimalShare + `
[shuttles.s]
mode = "push"
local = "/d"
remote = "nope:/docs"`, `no share named "nope"`},
		{"unknown profile", minimalShare + `
[shuttles.s]
profile = "nope"
mode = "push"
local = "/d"
remote = "nas:"`, `no profile named "nope"`},
		{"bad name", minimalShare + `
[shuttles."../evil"]
mode = "push"
local = "/d"
remote = "nas:"`, "name must start with"},
		{"smb without host", `
[shares.nas]
type = "smb"
share = "s"`, `host is required for type "smb"`},
		{"nfs without export", `
[shares.nas]
type = "nfs3"
host = "nas.example"`, `export is required for type "nfs3"`},
		{"bad mount port", `
[shares.nas]
type = "nfs3"
host = "nas.example"
export = "/e"
mount_port = 70000`, "shares.nas.mount_port: 70000 is not a valid port"},
		{"negative uid", `
[shares.nas]
type = "nfs3"
host = "nas.example"
export = "/e"
uid = -1`, "shares.nas.uid: -1 is not a valid ID"},
		{"gid too large", `
[shares.nas]
type = "nfs3"
host = "nas.example"
export = "/e"
gid = 4294967296`, "shares.nas.gid: 4294967296 is not a valid ID"},
		{"bad share type", `
[shares.nas]
type = "ftp"`, `type: "ftp" must be one of`},
		{"overlapping locals", minimalShare + `
[shuttles.a]
mode = "push"
local = "/data"
remote = "nas:/a"

[shuttles.b]
mode = "push"
local = "/data/sub"
remote = "nas:/b"`, "shuttles.a and shuttles.b: folders overlap"},
		{"overlapping remotes", minimalShare + `
[shuttles.a]
mode = "push"
local = "/a"
remote = "nas:/docs"

[shuttles.b]
mode = "push"
local = "/b"
remote = "nas:"`, "folders overlap"},
		{"include and exclude", minimalShare + `
[shuttles.s]
mode = "sync"
local = "/d"
remote = "nas:"
include = ["a"]
exclude = ["a/b"]`, "set include or exclude, not both"},
		{"include outside the folder", minimalShare + `
[shuttles.s]
mode = "sync"
local = "/d"
remote = "nas:"
include = ["../etc"]`, `include: "../etc" is not a clean path`},
		{"exclude the whole folder", minimalShare + `
[shuttles.s]
mode = "sync"
local = "/d"
remote = "nas:"
exclude = ["/"]`, `exclude: "/" is not a clean path`},
		{"include in a profile", minimalShare + `
[profiles.p]
mode = "sync"
include = ["a"]`, `unknown key "profiles.p.include"`},
		{"mounted share overlaps its own local", `
[shares.m]
type = "path"
path = "/mnt/nas"

[shuttles.s]
mode = "sync"
local = "/mnt/nas/docs/me"
remote = "m:/docs"`, "local and remote folders overlap"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Parse([]byte(tt.doc), home)
			if err == nil {
				t.Fatalf("Parse succeeded, want an error containing %q", tt.want)
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error:\n%v\nwant it to contain %q", err, tt.want)
			}
		})
	}
}

func TestSiblingFoldersDoNotOverlap(t *testing.T) {
	unixPaths(t)
	parse(t, minimalShare+`
[shuttles.a]
mode = "push"
local = "/data/photos"
remote = "nas:/photos"

[shuttles.b]
mode = "push"
local = "/data/photos-old"
remote = "nas:/photos-old"
`)
}

// Two shuttles on one folder of a server are refused whatever the config
// calls the share and however the folder is written, as the server sees
// them: each would replace and delete the other's files.
func TestRemotesOverlapByServer(t *testing.T) {
	unixPaths(t)
	smb := func(name, host, share, more string) string {
		return fmt.Sprintf("[shares.%s]\ntype = \"smb\"\nhost = %q\nshare = %q\n%s\n", name, host, share, more)
	}
	nfs := func(name, host, export, more string) string {
		return fmt.Sprintf("[shares.%s]\ntype = \"nfs3\"\nhost = %q\nexport = %q\n%s\n", name, host, export, more)
	}
	nas := smb("nas", "nas.example", "home", "")
	vol := nfs("vol", "nas.example", "/volume1", "")
	for _, tt := range []struct {
		name, shares, a, b string
		refused            bool
	}{
		{"smb: folders apart in case", nas, "nas:/docs", "nas:/Docs", true},
		{"smb: a folder inside one apart in case", nas, "nas:/docs/me", "nas:/DOCS", true},
		{"smb: apart in case outside ASCII", nas, "nas:/Übung", "nas:/übung", true},
		{"smb: names the server keeps apart", nas, "nas:/straße", "nas:/STRASSE", false},
		{"smb: the share's top and a folder in it", nas + smb("too", "nas.example", "HOME", ""), "nas:/", "too:/docs", true},
		{"smb: siblings", nas, "nas:/docs", "nas:/Docs-old", false},
		{"smb: two names for one share", nas + smb("too", "nas.example", "home", ""), "nas:/docs", "too:/docs", true},
		{"smb: two names, other folders", nas + smb("too", "nas.example", "home", ""), "nas:/docs", "too:/photos", false},
		{"smb: the host's case", nas + smb("too", "NAS.Example", "home", ""), "nas:/docs", "too:/docs", true},
		{"smb: the share's case", nas + smb("too", "nas.example", "Home", ""), "nas:/docs", "too:/docs", true},
		{"smb: the default port spelled out", nas + smb("too", "nas.example", "home", "port = 445"), "nas:/docs", "too:/docs", true},
		{"smb: another port", nas + smb("too", "nas.example", "home", "port = 1445"), "nas:/docs", "too:/docs", false},
		{"smb: another user", nas + smb("too", "nas.example", "home", "user = \"guest\"\ndomain = \"CORP\""), "nas:/docs", "too:/docs", true},
		{"smb: another share", nas + smb("too", "nas.example", "backup", ""), "nas:/docs", "too:/docs", false},
		{"smb: another host", nas + smb("too", "nas2.example", "home", ""), "nas:/docs", "too:/docs", false},

		{"nfs: folders apart in case", vol, "vol:/docs", "vol:/Docs", false},
		{"nfs: exports apart in case", vol + nfs("too", "nas.example", "/Volume1", ""), "vol:/docs", "too:/docs", false},
		{"nfs: two names for one export", vol + nfs("too", "NAS.example", "/volume1/", "port = 2049"), "vol:/docs", "too:/docs", true},
		{"nfs: an export inside another", vol + nfs("home", "nas.example", "/volume1/home", ""), "vol:/home/docs", "home:/docs", true},
		{"nfs: an export inside another's folder", vol + nfs("home", "nas.example", "/volume1/home", ""), "vol:/home", "home:/docs", true},
		{"nfs: an export of the whole server", vol + nfs("all", "nas.example", "/", ""), "vol:/docs", "all:/", true},
		{"nfs: an export beside the other's folder", vol + nfs("home", "nas.example", "/volume1/home", ""), "vol:/docs", "home:/docs", false},
		{"nfs: another port", vol + nfs("too", "nas.example", "/volume1", "port = 3049"), "vol:/docs", "too:/docs", false},
		{"nfs: another user", vol + nfs("too", "nas.example", "/volume1", "uid = 0\ngid = 0"), "vol:/docs", "too:/docs", true},
		{"nfs: another mount port", vol + nfs("too", "nas.example", "/volume1", "mount_port = 892"), "vol:/docs", "too:/docs", true},

		{"smb and nfs", nas + vol, "nas:/docs", "vol:/docs", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			doc := fmt.Sprintf("%s[shuttles.a]\nmode = \"push\"\nlocal = \"/a\"\nremote = %q\n[shuttles.b]\nmode = \"push\"\nlocal = \"/b\"\nremote = %q\n", tt.shares, tt.a, tt.b)
			_, err := Parse([]byte(doc), home)
			if !tt.refused {
				if err != nil {
					t.Errorf("%s and %s: %v, want them accepted", tt.a, tt.b, err)
				}
				return
			}
			// The whole message: it is all the user has to find the two by.
			want := fmt.Sprintf("shuttles.a and shuttles.b: folders overlap (%s, %s, both on nas.example): "+
				"each can replace or delete the other's files; point one at another folder, or remove it", tt.a, tt.b)
			if err == nil || err.Error() != want {
				t.Errorf("error: %v\nwant:  %s", err, want)
			}
		})
	}
}

// Shares with their server missing are not one server.
func TestInvalidSharesDoNotOverlap(t *testing.T) {
	unixPaths(t)
	_, err := Parse([]byte(`
[shares.x]
type = "smb"
share = "home"

[shares.y]
type = "smb"
share = "home"

[shuttles.a]
mode = "push"
local = "/a"
remote = "x:/docs"

[shuttles.b]
mode = "push"
local = "/b"
remote = "y:/docs"
`), home)
	if err == nil || strings.Contains(err.Error(), "overlap") {
		t.Errorf("error: %v, want the missing hosts alone", err)
	}
}

// Local folders nest by the OS's separator ("\" on Windows), a share's by "/".
func TestNested(t *testing.T) {
	root := filepath.VolumeName(t.TempDir()) + string(filepath.Separator)
	local := func(elem ...string) string { return filepath.Join(append([]string{root}, elem...)...) }
	sep := string(filepath.Separator)
	for _, tt := range []struct {
		a, b, sep string
		want      bool
	}{
		{local("data"), local("data", "photos"), sep, true},
		{local("data", "photos"), local("data"), sep, true},
		{local("data"), local("data"), sep, true},
		{root, local("data"), sep, true},
		{local("data", "photos"), local("data", "photos-old"), sep, false},
		{"/photos", "/photos/2026", "/", true},
		{"/", "/photos", "/", true},
		{"/photos", "/photos-old", "/", false},
	} {
		if got := nested(tt.a, tt.b, tt.sep); got != tt.want {
			t.Errorf("nested(%q, %q, %q) = %v, want %v", tt.a, tt.b, tt.sep, got, tt.want)
		}
	}
}

// An NFS share's user and group default to the user running shuttle, so
// unset must stay apart from 0, which is root.
func TestNFSShare(t *testing.T) {
	cfg := parse(t, `
[shares.a]
type = "nfs3"
host = "nas.example"
export = "/volume1/home"
mount_port = 892
uid = 0
gid = 100

[shares.b]
type = "nfs3"
host = "nas.example"
export = "/volume1/home"
`)
	a, b := cfg.Shares["a"], cfg.Shares["b"]
	if a.MountPort != 892 || a.UID == nil || *a.UID != 0 || a.GID == nil || *a.GID != 100 {
		t.Errorf("a = %+v", a)
	}
	if b.MountPort != 0 || b.UID != nil || b.GID != nil {
		t.Errorf("b = %+v", b)
	}
}

func TestAllErrorsReportedOnce(t *testing.T) {
	_, err := Parse([]byte(minimalShare+`
[profiles.p]
mode = "sideways"

[shuttles.a]
profile = "p"
local = "/a"
remote = "nas:/a"

[shuttles.b]
profile = "p"
local = "relative"
remote = "nas:/b"
`), home)
	if err == nil {
		t.Fatal("Parse succeeded")
	}
	msg := err.Error()
	if n := strings.Count(msg, `"sideways"`); n != 1 {
		t.Errorf("the profile error appears %d times, want once:\n%s", n, msg)
	}
	if !strings.Contains(msg, "shuttles.b.local") {
		t.Errorf("errors from other tables are missing:\n%s", msg)
	}
}

func TestLoad(t *testing.T) {
	unixPaths(t)
	if _, err := Load("testdata/example.toml"); err != nil {
		t.Fatal(err)
	}
	if _, err := Load("testdata/missing.toml"); err == nil {
		t.Error("Load of a missing file succeeded")
	}
}

// The README's example config must load: documentation that cannot be
// copied and used is worse than none.
func TestReadmeExampleParses(t *testing.T) {
	unixPaths(t)
	readme, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	// Every block, each on its own; the first is the whole example.
	var blocks []string
	for rest := readme; ; {
		var body []byte
		var found bool
		if _, rest, found = bytes.Cut(rest, []byte("```toml\n")); !found {
			break
		}
		if body, rest, found = bytes.Cut(rest, []byte("```")); !found {
			t.Fatal("a ```toml block in README.md is not closed")
		}
		blocks = append(blocks, string(body))
	}
	if len(blocks) == 0 {
		t.Fatal("no ```toml block in README.md")
	}
	for _, b := range blocks {
		parse(t, b)
	}
	cfg := parse(t, blocks[0])
	if s, ok := cfg.Shuttle("documents"); !ok || s.Local != home+"/Documents" || s.Settings.Mode != ModeSync {
		t.Errorf("README example resolves to %+v", s)
	}
}
