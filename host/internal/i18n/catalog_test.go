package i18n

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// A key with no message renders as "[cmd.thing]" in front of a user, and the
// only thing that catches it is running that exact command. These two tests
// walk the source instead.

var (
	// A key passed to T or N, with or without arguments after it. The earlier
	// form only matched T("key") with nothing following, which quietly excused
	// every message that takes a placeholder — most of them.
	literalKeyRe = regexp.MustCompile(`\.[TN]\("([^"]+)"[),]`)
	// A counted message is stored as a family: N("tui.more", n) emits
	// tui.more.one and tui.more.other, neither of which appears in the source.
	pluralKeyRe = regexp.MustCompile(`\.N\("([^"]+)"`)
	// A key built by concatenation: T("server.sentinel." + hint). The prefix is
	// all a static check can see, so it checks that the family exists.
	prefixKeyRe = regexp.MustCompile(`\.T\("([^"]+)"\s*\+`)
	// Keys named as data rather than called: a command's `summary` field.
	fieldKeyRe = regexp.MustCompile(`summary:\s*"([^"]+)"`)
)

// moduleRoot walks up to the directory holding go.mod.
func moduleRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("no go.mod above the test directory")
		}
		dir = parent
	}
}

// goSources returns every non-test .go file in the module.
func goSources(t *testing.T) map[string]string {
	t.Helper()
	root := moduleRoot(t)
	out := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		out[rel] = string(data)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(out) == 0 {
		t.Fatal("no sources found; the walk is looking in the wrong place")
	}
	return out
}

// pluralSuffixes are the CLDR categories a family may carry.
var pluralSuffixes = []string{".one", ".other", ".few", ".many"}

func TestEveryKeyInTheSourceHasAMessage(t *testing.T) {
	for file, src := range goSources(t) {
		// A counted key names a family, so the family is what must resolve.
		for _, m := range pluralKeyRe.FindAllStringSubmatch(src, -1) {
			key := m[1]
			if !Default.Has(key+".one") || !Default.Has(key+".other") {
				t.Errorf("%s: counted key %q has no one/other family", file, key)
			}
		}
		for _, re := range []*regexp.Regexp{literalKeyRe, fieldKeyRe} {
			for _, m := range re.FindAllStringSubmatch(src, -1) {
				key := m[1]
				if Default.Has(key + ".other") {
					continue // a family, checked above
				}
				// The field regexp also matches unrelated `summary:` fields;
				// only dotted identifiers are catalog keys.
				if re == fieldKeyRe && !strings.Contains(key, ".") {
					continue
				}
				if !Default.Has(key) {
					t.Errorf("%s: key %q has no message in the English catalog", file, key)
				}
			}
		}
		for _, m := range prefixKeyRe.FindAllStringSubmatch(src, -1) {
			prefix := m[1]
			found := false
			for key := range English {
				if strings.HasPrefix(key, prefix) {
					found = true
					break
				}
			}
			if !found {
				t.Errorf("%s: no message starts with %q, so the built key can never resolve", file, prefix)
			}
		}
	}
}

// The other direction: a key nobody emits is dead weight a translator still
// has to carry. Dynamic families are matched by their prefix.
func TestEveryMessageIsReachable(t *testing.T) {
	var all strings.Builder
	for file, src := range goSources(t) {
		// The catalog itself does not count as a use. Including it made every
		// key trivially reachable — the check passed on a dead key for as long
		// as the key existed.
		if strings.HasPrefix(filepath.Base(file), "messages_") {
			continue
		}
		all.WriteString(src)
	}
	src := all.String()
	counted := map[string]bool{}
	for _, m := range pluralKeyRe.FindAllStringSubmatch(src, -1) {
		counted[m[1]] = true
	}
	for key := range English {
		if strings.Contains(src, `"`+key+`"`) {
			continue
		}
		reachable := false
		for _, suffix := range pluralSuffixes {
			if strings.HasSuffix(key, suffix) && counted[strings.TrimSuffix(key, suffix)] {
				reachable = true
			}
		}
		for _, m := range prefixKeyRe.FindAllStringSubmatch(src, -1) {
			if strings.HasPrefix(key, m[1]) {
				reachable = true
				break
			}
		}
		if !reachable {
			t.Errorf("message %q is in the catalog but nothing emits it", key)
		}
	}
}
