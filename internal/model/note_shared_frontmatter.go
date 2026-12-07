package model

import "trip2g/internal/yamlutil"

// ShareFrontmatterKey names the frontmatter key that lists, as globs, which
// of a note's own frontmatter keys a reader of the note may receive.
const ShareFrontmatterKey = "share_frontmatter"

// SharedFrontmatter is the part of the note's frontmatter (after patches) that
// its share_frontmatter rule lets a reader see: every top-level key matched by
// one of the rule's globs, as JSON-ready values. Nil when the note has no rule
// or the rule matches nothing.
func (n *NoteView) SharedFrontmatter() map[string]any {
	globs := shareFrontmatterGlobs(n.RawMeta[ShareFrontmatterKey])
	if len(globs) == 0 {
		return nil
	}

	var shared map[string]any
	for key, value := range n.RawMeta {
		if !matchesAnyKeyGlob(globs, key) {
			continue
		}
		if shared == nil {
			shared = map[string]any{}
		}
		shared[key] = yamlutil.JSONValue(value)
	}

	return shared
}

func shareFrontmatterGlobs(rule interface{}) []string {
	switch items := rule.(type) {
	case []string:
		return items
	case []interface{}:
		globs := make([]string, 0, len(items))
		for _, item := range items {
			if glob, ok := item.(string); ok {
				globs = append(globs, glob)
			}
		}
		return globs
	}

	return nil
}

func matchesAnyKeyGlob(globs []string, key string) bool {
	for _, glob := range globs {
		if matchesKeyGlob(glob, key) {
			return true
		}
	}

	return false
}

// matchesKeyGlob matches a key name against a glob where `*` is any run of
// characters and `?` is exactly one; every other character matches itself.
func matchesKeyGlob(glob, key string) bool {
	return matchesKeyGlobRunes([]rune(glob), []rune(key))
}

func matchesKeyGlobRunes(glob, key []rune) bool {
	for len(glob) > 0 && glob[0] != '*' {
		if len(key) == 0 || (glob[0] != '?' && glob[0] != key[0]) {
			return false
		}
		glob, key = glob[1:], key[1:]
	}
	if len(glob) == 0 {
		return len(key) == 0
	}

	for i := range len(key) + 1 {
		if matchesKeyGlobRunes(glob[1:], key[i:]) {
			return true
		}
	}

	return false
}
