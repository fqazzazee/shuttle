// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0 OR LicenseRef-PolyForm-Internal-Use-1.0.0

package config

import (
	"slices"
	"strings"
	"testing"
)

// WriteRows writes each set row as its type has it, groups as one inline
// table, and removes rows not set or off.
func TestWriteRows(t *testing.T) {
	doc, err := ParseDoc([]byte(`[profiles.p]
mode = "push" # kept
interval = "6h"
`))
	if err != nil {
		t.Fatal(err)
	}
	values := map[string]string{
		"mode": "sync", "triggers": "realtime, schedule", "deletion_guard": "20", "metered": "run",
		"interval":        "6h", // off below: not written
		"ignore":          "none",
		"versioning.kind": "simple", "versioning.count": "3",
		"notify.completed": "off",
	}
	off := func(key string) string {
		if key == "interval" {
			return "only with the schedule trigger, say"
		}
		return ""
	}
	if err := WriteRows(doc, []string{"profiles", "p"}, func(k string) string { return values[k] }, off); err != nil {
		t.Fatal(err)
	}
	got := string(doc.Bytes())
	for _, want := range []string{
		`mode = "sync" # kept`, `triggers = ["realtime", "schedule"]`, "deletion_guard = 20", `metered = "run"`,
		"ignore = []", `versioning = { kind = "simple", count = 3 }`, "notify = { completed = false }",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("no %s in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "interval") {
		t.Errorf("an off row was written:\n%s", got)
	}
	values["deletion_guard"] = "lots"
	if err := WriteRows(doc, []string{"profiles", "p"}, func(k string) string { return values[k] }, off); err == nil ||
		!strings.Contains(err.Error(), "guard must be a number") {
		t.Errorf("a number that is not: %v", err)
	}
}

func TestRawText(t *testing.T) {
	raw := map[string]any{
		"triggers": []any{"realtime", "schedule"}, "ignore": []any{}, "deletion_guard": int64(20),
		"notify": map[string]any{"completed": false},
	}
	for key, want := range map[string]string{
		"triggers": "realtime, schedule", "ignore": "none", "deletion_guard": "20", "notify.completed": "off", "mode": "",
	} {
		if got := RawText(Lookup(raw, key)); got != want {
			t.Errorf("RawText(%s) = %q, want %q", key, got, want)
		}
	}
	if got := ListItems(" realtime ,, schedule, none "); strings.Join(got, "|") != "realtime|schedule" {
		t.Errorf("ListItems = %q", got)
	}
	if RowOf("metered") == nil || RowOf("nothing") != nil {
		t.Error("RowOf")
	}
}

// A list comes back from its text as it was, whatever its items hold;
// ordinary items are typed plain.
func TestListText(t *testing.T) {
	r := RowOf("ignore")
	for _, tc := range []struct {
		list []any
		text string
	}{
		{[]any{}, "none"},
		{[]any{"*.tmp", "node_modules/"}, "*.tmp, node_modules/"},
		{[]any{"Report, final.pdf", "*.tmp"}, `"Report, final.pdf", *.tmp`},
		{[]any{"none"}, `"none"`},
		{[]any{"*.tmp", "none", "x, *"}, `*.tmp, "none", "x, *"`},
		{[]any{" lead", "trail ", "\tboth\t"}, "\" lead\", \"trail \", \"\tboth\t\""},
		{[]any{""}, `""`},
		{[]any{",", ",,"}, `",", ",,"`},
		{[]any{`"quoted"`, `5" disk`, `5", 3"`}, `"""quoted""", 5" disk, "5"", 3"""`},
		{[]any{`\#hash`, `a\, b\`}, `\#hash, "a\, b\"`},
	} {
		text := RawText(tc.list)
		if text != tc.text {
			t.Errorf("RawText(%q) = %s, want %s", tc.list, text, tc.text)
		}
		want := make([]string, 0, len(tc.list))
		for _, x := range tc.list {
			want = append(want, x.(string))
		}
		if got, err := typed(r, text); err != nil || !slices.Equal(got.([]string), want) {
			t.Errorf("typed(%s) = %q, %v; want %q", text, got, err, want)
		}
	}

	for text, want := range map[string][]string{
		" *.tmp ,, build/, ":     {"*.tmp", "build/"},
		` "a, b" , c`:            {"a, b", "c"},
		`"a, b",`:                {"a, b"},
		`say "hi", bye`:          {`say "hi"`, "bye"},
		`"plain", node_modules/`: {"plain", "node_modules/"},
	} {
		if got, err := typed(r, text); err != nil || !slices.Equal(got.([]string), want) {
			t.Errorf("typed(%s) = %q, %v; want %q", text, got, err, want)
		}
	}
	// Half a quote is refused, not guessed at: a guess could ignore
	// everything.
	for text, want := range map[string]string{
		`"x, *`:      `ignore has a quote that is not closed: "x, *`,
		`a, "b" c`:   `ignore needs a comma after "b"`,
		`a, "x, *"b`: `ignore needs a comma after "x, *"`,
	} {
		if got, err := typed(r, text); err == nil || err.Error() != want {
			t.Errorf("typed(%s) = %q, %v; want the error %s", text, got, err, want)
		}
	}
}

// A row whose text is as the file has it is left as written there: a list
// over several lines with its comments, a group in a section of its own.
func TestWriteRowsLeavesUnchanged(t *testing.T) {
	const in = `[profiles.p]
mode = "push"
ignore = [ # by hand
    'Report, final.pdf', # share only
    "x, *",
]

[profiles.p.versioning]
kind = "trash" # for now
`
	doc, err := ParseDoc([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := RawTable([]byte(in), "profiles", "p")
	if err != nil {
		t.Fatal(err)
	}
	value := func(key string) string {
		if key == "mode" {
			return "pull"
		}
		return RawText(Lookup(raw, key))
	}
	if err := WriteRows(doc, []string{"profiles", "p"}, value, func(string) string { return "" }); err != nil {
		t.Fatal(err)
	}
	if got, want := string(doc.Bytes()), strings.Replace(in, `"push"`, `"pull"`, 1); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}
