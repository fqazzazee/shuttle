// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0 OR LicenseRef-PolyForm-Internal-Use-1.0.0

// Package ignore matches paths against .gitignore-style patterns:
//
//   - "*.tmp" matches at any depth; a pattern with a "/" in it ("/build",
//     "docs/drafts") is anchored to the root of the shuttle.
//   - A trailing "/" matches folders only ("node_modules/").
//   - "*" and "?" never match "/"; "[a-z]" and "[!0-9]" are character classes.
//   - "**/" matches any number of folders, "/**" everything inside a folder.
//   - "!" re-includes what an earlier pattern ignored; the last match wins.
//   - "#" starts a comment; "\" escapes the next character ("\#", "\!").
//
// As with git, nothing inside an ignored folder can be re-included: the
// scanner never descends into it.
//
// A Matcher can also leave out what a shuttle does not select: see Select.
// Between folders that spell one path in two ways, it matches both: see Fold.
//
// This package must stay free of desktop-specific imports; see the
// portability rule in SPEC.md.
package ignore

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

type rule struct {
	re      *regexp.Regexp
	negate  bool
	dirOnly bool
}

// Matcher decides which paths are ignored. The zero value ignores nothing.
type Matcher struct {
	patterns []string
	rules    []rule
	include  []string
	exclude  []string

	key    func(string) string // nil: names differing in case are different names
	folded []rule              // rules, to match a path's key
}

// Compile builds a Matcher from patterns, in order.
func Compile(patterns []string) (*Matcher, error) {
	rules, err := compileAll(patterns)
	if err != nil {
		return nil, err
	}
	return &Matcher{patterns: patterns, rules: rules}, nil
}

func compileAll(patterns []string) ([]rule, error) {
	var rules []rule
	for _, p := range patterns {
		r, ok, err := compile(p)
		if err != nil {
			return nil, fmt.Errorf("ignore pattern %q: %w", p, err)
		}
		if ok {
			rules = append(rules, r)
		}
	}
	return rules, nil
}

// Fold makes the Matcher ignore case, for folders where names with the same
// key are one file. What it selects is then a matter of a path's key alone,
// and a pattern matches a path by its key as well as by its own spelling:
// "!keep.txt" and "[!a-z]*" can let go of a key while they ignore one of its
// spellings. Call it after Select.
func (m *Matcher) Fold(key func(string) string) error {
	globs := make([]string, len(m.patterns))
	for i, p := range m.patterns {
		globs[i] = foldGlob(p, key)
	}
	folded, err := compileAll(globs)
	if err != nil {
		return err
	}
	for i := range folded {
		// For the character classes, which foldGlob leaves as they are.
		if folded[i].re, err = regexp.Compile("(?i)" + folded[i].re.String()); err != nil {
			return err
		}
	}
	foldAll := func(paths []string) []string {
		out := make([]string, len(paths))
		for i, p := range paths {
			out[i] = key(p)
		}
		return out
	}
	m.key, m.folded = key, folded
	m.include, m.exclude = foldAll(m.include), foldAll(m.exclude)
	return nil
}

// foldGlob applies key to all of the pattern p but its character classes:
// the ends of a range folded one by one may not make a range.
func foldGlob(p string, key func(string) string) string {
	var b strings.Builder
	from := 0
	for i := 0; i < len(p); i++ {
		switch p[i] {
		case '\\':
			i++
		case '[':
			end := classEnd(p, i)
			if end < 0 {
				continue // in a comment: compile refuses it anywhere else
			}
			b.WriteString(key(p[from:i]) + p[i:end+1])
			i, from = end, end+1
		}
	}
	b.WriteString(key(p[from:]))
	return b.String()
}

// Match reports whether the slash-separated path p is ignored. isDir says
// whether p is a folder.
func (m *Matcher) Match(p string, isDir bool) bool {
	if m.key == nil {
		return m.unselected(p, isDir) || matchRules(m.rules, p, isDir)
	}
	k := m.key(p)
	return m.unselected(k, isDir) || matchRules(m.folded, k, isDir) || matchRules(m.rules, p, isDir)
}

func matchRules(rules []rule, p string, isDir bool) bool {
	ignored := false
	for _, r := range rules {
		if r.dirOnly && !isDir {
			continue
		}
		if r.re.MatchString(p) {
			ignored = !r.negate
		}
	}
	return ignored
}

// Select also ignores what a shuttle does not select. include and exclude
// are slash paths, taken literally, not as patterns: with include set,
// only those paths are kept, with what is inside them and the folders that
// lead to them; exclude leaves out those paths and what is inside them.
// Empty lists select everything.
func (m *Matcher) Select(include, exclude []string) {
	m.include, m.exclude = include, exclude
}

func (m *Matcher) unselected(p string, isDir bool) bool {
	for _, x := range m.exclude {
		if within(p, x) {
			return true
		}
	}
	if len(m.include) == 0 {
		return false
	}
	for _, x := range m.include {
		// A folder on the way to an included path is kept, so the scanner
		// goes in; the rest of what is in it is not.
		if within(p, x) || isDir && within(x, p) {
			return false
		}
	}
	return true
}

// within reports whether p is the path top or inside it.
func within(p, top string) bool {
	rest, ok := strings.CutPrefix(p, top)
	return ok && (rest == "" || rest[0] == '/')
}

// compile turns one pattern into a rule; ok is false for blank lines and
// comments.
func compile(p string) (r rule, ok bool, err error) {
	p = strings.TrimSpace(p)
	if p == "" || strings.HasPrefix(p, "#") {
		return rule{}, false, nil
	}
	if rest, found := strings.CutPrefix(p, "!"); found {
		r.negate, p = true, rest
	}
	if rest, found := strings.CutSuffix(p, "/"); found {
		r.dirOnly, p = true, rest
	}
	anchored := strings.Contains(p, "/")
	p = strings.TrimPrefix(p, "/")
	if p == "" {
		return rule{}, false, fmt.Errorf("matches nothing")
	}

	body, err := translate(p)
	if err != nil {
		return rule{}, false, err
	}
	prefix := "^(?:.*/)?" // any depth
	if anchored {
		prefix = "^"
	}
	r.re, err = regexp.Compile(prefix + body + "$")
	if err != nil {
		return rule{}, false, err
	}
	return r, true, nil
}

// translate turns a glob into the body of a regular expression.
func translate(glob string) (string, error) {
	var b strings.Builder
	for i := 0; i < len(glob); i++ {
		c := glob[i]
		switch c {
		case '\\':
			if i+1 == len(glob) {
				return "", fmt.Errorf("ends with an unfinished escape")
			}
			i++
			_, size := utf8.DecodeRuneInString(glob[i:])
			b.WriteString(regexp.QuoteMeta(glob[i : i+size]))
			i += size - 1
		case '*':
			if i+1 < len(glob) && glob[i+1] == '*' {
				atStart := i == 0 || glob[i-1] == '/'
				switch {
				case atStart && i+2 < len(glob) && glob[i+2] == '/':
					b.WriteString("(?:.*/)?") // "**/": zero or more folders
					i += 2
					continue
				case atStart && i+2 == len(glob):
					b.WriteString(".*") // trailing "/**": everything inside
					i++
					continue
				}
			}
			b.WriteString("[^/]*")
		case '?':
			b.WriteString("[^/]")
		case '[':
			end := classEnd(glob, i)
			if end < 0 {
				return "", fmt.Errorf("unclosed [")
			}
			class := glob[i+1 : end]
			if strings.HasPrefix(class, "!") {
				class = "^" + class[1:]
			}
			b.WriteString("[" + strings.ReplaceAll(class, `\`, `\\`) + "]")
			i = end
		default:
			// A whole character, not its first byte: string(c) of one byte
			// of "é" is another letter, and the pattern would match nothing.
			_, size := utf8.DecodeRuneInString(glob[i:])
			b.WriteString(regexp.QuoteMeta(glob[i : i+size]))
			i += size - 1
		}
	}
	return b.String(), nil
}

// classEnd returns the index of the "]" closing the class opened at i, or -1.
// A "]" right after "[" or "[!" is part of the class, as in shell globs.
func classEnd(glob string, i int) int {
	j := i + 1
	if j < len(glob) && glob[j] == '!' {
		j++
	}
	if j < len(glob) && glob[j] == ']' {
		j++
	}
	for ; j < len(glob); j++ {
		if glob[j] == ']' {
			return j
		}
	}
	return -1
}
