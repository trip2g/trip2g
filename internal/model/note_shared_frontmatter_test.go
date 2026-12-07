package model

import (
	"math"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMatchesKeyGlob(t *testing.T) {
	tests := []struct {
		glob string
		key  string
		want bool
	}{
		{glob: "status", key: "status", want: true},
		{glob: "status", key: "statuses", want: false},
		{glob: "status", key: "Status", want: false},
		{glob: "*", key: "anything", want: true},
		{glob: "*", key: "with/slash", want: true},
		{glob: "*", key: "", want: true},
		{glob: "task_*", key: "task_owner", want: true},
		{glob: "task_*", key: "task_", want: true},
		{glob: "task_*", key: "owner", want: false},
		{glob: "*_at", key: "created_at", want: true},
		{glob: "d?e", key: "due", want: true},
		{glob: "d?e", key: "de", want: false},
		{glob: "a.b", key: "a.b", want: true},
		{glob: "a.b", key: "axb", want: false},
		{glob: "[ab]", key: "a", want: false},
		{glob: "[ab]", key: "[ab]", want: true},
		{glob: "", key: "", want: true},
		{glob: "", key: "x", want: false},
		{glob: "срок", key: "срок", want: true},
		{glob: "с?ок", key: "срок", want: true},
		{glob: "*ок", key: "срок", want: true},
		{glob: "a*b*c", key: "aXbYc", want: true},
		{glob: "a*b*c", key: "aXcYb", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.glob+" "+tt.key, func(t *testing.T) {
			require.Equal(t, tt.want, matchesKeyGlob(tt.glob, tt.key))
		})
	}
}

func TestSharedFrontmatter(t *testing.T) {
	tests := []struct {
		name string
		meta map[string]interface{}
		want map[string]any
	}{
		{
			name: "no rule shares nothing",
			meta: map[string]interface{}{"status": "open", "owner": "kim"},
			want: nil,
		},
		{
			name: "only the listed keys",
			meta: map[string]interface{}{
				"share_frontmatter": []interface{}{"status", "due"},
				"status":            "open",
				"due":               "2026-03-01",
				"budget":            1200,
			},
			want: map[string]any{"status": "open", "due": "2026-03-01"},
		},
		{
			name: "a listed key the note lacks is skipped",
			meta: map[string]interface{}{
				"share_frontmatter": []interface{}{"status", "owner"},
				"status":            "open",
			},
			want: map[string]any{"status": "open"},
		},
		{
			name: "globs",
			meta: map[string]interface{}{
				"share_frontmatter": []interface{}{"task_*"},
				"task_owner":        "kim",
				"task_points":       3,
				"owner":             "lee",
			},
			want: map[string]any{"task_owner": "kim", "task_points": 3},
		},
		{
			name: "star shares every key, the rule included",
			meta: map[string]interface{}{
				"share_frontmatter": []interface{}{"*"},
				"status":            "open",
			},
			want: map[string]any{"share_frontmatter": []interface{}{"*"}, "status": "open"},
		},
		{
			name: "the rule itself is not shared unless a glob matches it",
			meta: map[string]interface{}{
				"share_frontmatter": []interface{}{"s*s"},
				"status":            "open",
			},
			want: map[string]any{"status": "open"},
		},
		{
			name: "rule matching nothing shares nothing",
			meta: map[string]interface{}{
				"share_frontmatter": []interface{}{"nope"},
				"status":            "open",
			},
			want: nil,
		},
		{
			name: "a string is not a list",
			meta: map[string]interface{}{
				"share_frontmatter": "*",
				"status":            "open",
			},
			want: nil,
		},
		{
			name: "non-string items are ignored",
			meta: map[string]interface{}{
				"share_frontmatter": []interface{}{7, "status", nil},
				"status":            "open",
			},
			want: map[string]any{"status": "open"},
		},
		{
			name: "a []string rule from a patch works too",
			meta: map[string]interface{}{
				"share_frontmatter": []string{"status"},
				"status":            "open",
			},
			want: map[string]any{"status": "open"},
		},
		{
			name: "nested values are normalised and non-finite numbers become null",
			meta: map[string]interface{}{
				"share_frontmatter": []interface{}{"links", "score"},
				"links":             map[interface{}]interface{}{"spec": "a.md", 2: []interface{}{"x"}},
				"score":             math.NaN(),
			},
			want: map[string]any{
				"links": map[string]any{"spec": "a.md", "2": []any{"x"}},
				"score": nil,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			note := &NoteView{RawMeta: tt.meta}
			require.Equal(t, tt.want, note.SharedFrontmatter())
		})
	}
}

func TestSharedFrontmatterDoesNotChangeRawMeta(t *testing.T) {
	links := map[string]interface{}{"spec": math.Inf(1)}
	note := &NoteView{RawMeta: map[string]interface{}{
		"share_frontmatter": []interface{}{"links"},
		"links":             links,
	}}

	_ = note.SharedFrontmatter()

	require.True(t, math.IsInf(links["spec"].(float64), 1))
}
