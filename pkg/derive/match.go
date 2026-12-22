package derive

import (
	"math"
	"path"
	"slices"
	"strings"

	"github.com/chalkos-dev/chalkos/pkg/outputs/render"
	"github.com/chalkos-dev/chalkos/pkg/refusals"
)

// This file reads the Name= of a Network's [Match] sections like networkd does, and compares globs.
// The globs are fnmatch globs of Name= and the router kinds' interfaces, a name or a prefix
// followed by *. Both are converted to the syntax of path.Match.

// matchLinks returns the interface names in Name= of the [Match] sections of a Network document's
// spec: the words that are neither globs nor negated. If parseNameMatch refuses a word, only the
// words before it count.
func matchLinks(spec map[string]any) []string {
	m, _ := parseNameMatch("", spec)
	var links []string
	for _, w := range m.Words {
		if !w.Negated && isLiteral(w.Glob) && InterfaceName.MatchString(w.Glob) {
			links = append(links, w.Glob)
		}
	}
	return links
}

// NameMatch is the Name= of a Network document's [Match] sections as systemd-networkd reads it. A
// link matches if no negated word matches it and at least one other word does. If there are no
// other words, every link that is not negated matches.
type NameMatch struct {
	Words []NameWord
}

// NameWord is a word of Name=. Glob is the word in the syntax of path.Match, and Text is the
// original. Path is the field of the Network document that contains it, such as spec.match.name or
// spec.match[1].name[0], for use in refusals.
type NameWord struct {
	Glob, Text, Path string
	Negated          bool
}

// parseNameMatch reads the Name= of the Network's [Match] sections like systemd does:
//
//   - Words are split at whitespace.
//   - A value of only whitespace discards the words before it.
//   - A ! before the first word of a value negates all its words. Before a later word, it only
//     negates that word.
//   - Words that are not interface names are dropped.
//
// It refuses a backslash, which systemd reads as an escape, and words that path.Match reads
// differently from fnmatch. networkd also matches alternative names, but the documents do not
// contain them.
func parseNameMatch(network string, spec map[string]any) (NameMatch, error) {
	var m NameMatch
	for si, s := range render.OneOrMany(spec["match"]) {
		section, _ := s.(map[string]any)
		names := render.ItemPath("spec.match", spec["match"], si) + ".name"
		for vi, v := range render.OneOrMany(section["name"]) {
			at := render.ItemPath(names, section["name"], vi)
			value, err := render.UnitValue(v)
			if err != nil {
				continue
			}
			words := strings.FieldsFunc(value, func(r rune) bool { return strings.ContainsRune(unitWhitespace, r) })
			if len(words) == 0 {
				m.Words = nil
				continue
			}
			inverted := strings.HasPrefix(words[0], "!")
			if inverted {
				words[0] = words[0][1:]
			}
			for _, w := range words {
				if strings.Contains(w, `\`) {
					return m, refusals.Errorf("Network", network, at, "Name= holds %q, whose backslash networkd reads as an escape; name the links without one", w)
				}
				if !systemdIfname(w) {
					continue
				}
				word := NameWord{Text: w, Path: at, Negated: inverted}
				if !inverted {
					w, word.Negated = strings.CutPrefix(w, "!")
				}
				word.Glob = goGlob(w)
				if _, err := path.Match(word.Glob, ""); err != nil || bracketHolds(w, '[') {
					return m, refusals.Errorf("Network", network, at, "Name= holds %q, which is no glob the router can match as networkd does", word.Text)
				}
				m.Words = append(m.Words, word)
			}
		}
	}
	return m, nil
}

// systemdIfname reports whether systemd accepts a word of Name= as an interface name or glob. It
// drops others with a warning.
func systemdIfname(word string) bool {
	if word == "" || ifindex(word) || len(word) >= 128 || word == "." || word == ".." || word == "all" || word == "default" {
		return false
	}
	numeric := true
	for i := range len(word) {
		c := word[i]
		if c <= ' ' || c >= 127 || c == ':' || c == '/' || c == '%' {
			return false
		}
		numeric = numeric && c >= '0' && c <= '9'
	}
	return !numeric
}

// ifindex reports whether systemd reads a word as an interface index: an integer of at least 1 that
// fits an int. It uses strtol with base 0 and also accepts the prefixes 0b and 0o for base 2 and 8.
func ifindex(word string) bool {
	base := uint64(0)
	if len(word) > 2 && word[0] == '0' {
		switch word[1] {
		case 'b', 'B':
			base, word = 2, word[2:]
		case 'o', 'O':
			base, word = 8, word[2:]
		}
	}
	negative := false
	if word != "" && (word[0] == '+' || word[0] == '-') {
		negative, word = word[0] == '-', word[1:]
	}
	digit := func(c byte) uint64 {
		switch {
		case c >= '0' && c <= '9':
			return uint64(c - '0')
		case c >= 'a' && c <= 'z':
			return uint64(c-'a') + 10
		case c >= 'A' && c <= 'Z':
			return uint64(c-'A') + 10
		}
		return 36
	}
	prefixed := func(lower byte, b uint64) bool {
		return (base == 0 || base == b) && len(word) > 2 && word[0] == '0' && word[1]|0x20 == lower && digit(word[2]) < b
	}
	switch {
	case prefixed('x', 16):
		base, word = 16, word[2:]
	case prefixed('b', 2):
		base, word = 2, word[2:]
	case base == 0 && strings.HasPrefix(word, "0"):
		base = 8
	case base == 0:
		base = 10
	}
	if word == "" {
		return false
	}
	n := uint64(0)
	for i := range len(word) {
		d := digit(word[i])
		if d >= base {
			return false
		}
		if n = n*base + d; n > math.MaxInt32 {
			return false
		}
	}
	return !negative && n > 0
}

// goGlob converts an fnmatch glob to the syntax of path.Match, which negates a bracket expression
// with ^ and not with !.
func goGlob(glob string) string {
	return strings.ReplaceAll(glob, "[!", "[^")
}

// bracketHolds reports whether a bracket expression of the glob contains c. In fnmatch, [ inside
// brackets starts a class such as [:digit:]; path.Match reads it as plain characters.
func bracketHolds(glob string, c byte) bool {
	in := false
	for i := 0; i < len(glob); i++ {
		switch {
		case !in && glob[i] == '[':
			in = true
			if i+1 < len(glob) && (glob[i+1] == '!' || glob[i+1] == '^') {
				i++
			}
			if i+1 < len(glob) && glob[i+1] == ']' {
				i++
			}
		case in && glob[i] == ']':
			in = false
		case in && glob[i] == c:
			return true
		}
	}
	return false
}

// Matches reports whether networkd matches the link by this Name=.
func (m NameMatch) Matches(link string) bool {
	positive, matched := false, false
	for _, w := range m.Words {
		ok, _ := path.Match(w.Glob, link)
		if w.Negated {
			if ok {
				return false
			}
			continue
		}
		positive = true
		matched = matched || ok
	}
	return !positive || matched
}

// Positives returns the words that are not negated. If there are none, it returns the word *,
// because Name= then matches every link that is not negated.
func (m NameMatch) Positives() []NameWord {
	var p []NameWord
	for _, w := range m.Words {
		if !w.Negated {
			p = append(p, w)
		}
	}
	if len(p) == 0 {
		return []NameWord{{Glob: "*"}}
	}
	return p
}

// MayMatch reports whether Name= may match a link that the glob matches. It only considers negated
// words if the glob is a literal name, so it can return true although the negated words exclude all
// the glob's links.
func (m NameMatch) MayMatch(glob string) bool {
	if isLiteral(glob) {
		return m.Matches(glob)
	}
	return slices.ContainsFunc(m.Positives(), func(w NameWord) bool { return globsOverlap(w.Glob, glob) })
}

// Covers reports whether Name= matches every link that the glob matches, as far as globContains can
// tell.
func (m NameMatch) Covers(glob string) bool {
	if isLiteral(glob) {
		return m.Matches(glob)
	}
	for _, w := range m.Words {
		if w.Negated && globsOverlap(w.Glob, glob) {
			return false
		}
	}
	return slices.ContainsFunc(m.Positives(), func(w NameWord) bool { return globContains(w.Glob, glob) })
}

// globPrefix returns the part of a path.Match glob before its first special character.
func globPrefix(glob string) string {
	if i := strings.IndexAny(glob, `*?[\`); i >= 0 {
		return glob[:i]
	}
	return glob
}

// isLiteral reports whether a glob matches only itself.
func isLiteral(glob string) bool {
	return globPrefix(glob) == glob
}

// globsOverlap reports whether two globs may match the same name. Two literals overlap if they are
// equal, and a literal overlaps with a glob that matches it. Two globs overlap unless their literal
// prefixes differ.
func globsOverlap(a, b string) bool {
	switch {
	case isLiteral(a):
		ok, _ := path.Match(b, a)
		return ok
	case isLiteral(b):
		ok, _ := path.Match(a, b)
		return ok
	}
	pa, pb := globPrefix(a), globPrefix(b)
	return strings.HasPrefix(pa, pb) || strings.HasPrefix(pb, pa)
}

// globContains reports whether outer matches every name that inner matches. It recognises three
// cases: inner is a literal that outer matches, both are equal, or outer is a literal prefix
// followed by * and inner starts with that prefix. For other globs it returns false.
func globContains(outer, inner string) bool {
	if isLiteral(inner) {
		ok, _ := path.Match(outer, inner)
		return ok
	}
	prefix := globPrefix(outer)
	return outer == inner || outer == prefix+"*" && strings.HasPrefix(globPrefix(inner), prefix)
}

// MatchesGlob reports whether an interface name or glob of the router kinds matches the link. Such
// a glob is a prefix followed by *.
func MatchesGlob(glob, link string) bool {
	if prefix, ok := strings.CutSuffix(glob, "*"); ok {
		return strings.HasPrefix(link, prefix)
	}
	return glob == link
}

// deviceMatch returns the first of devices, the VRFs' devices, that the interface or glob matches.
func deviceMatch(glob string, devices []string) (string, bool) {
	for _, dev := range devices {
		if MatchesGlob(glob, dev) {
			return dev, true
		}
	}
	return "", false
}
