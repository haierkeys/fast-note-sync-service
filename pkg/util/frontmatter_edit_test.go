package util

import (
	"strings"
	"testing"
)

func TestLocalizedFrontmatter(t *testing.T) {
	for _, nl := range []string{"\n", "\r\n"} {
		header := strings.Join([]string{
			"---", "# keep", "z: 1", "é: 'old'  # inline", "a: \"x\"",
			"tags: &tags [a,b]", "copy: *tags", "date: 2026-01-02", "---", "",
		}, nl)
		note := header + "body [[link]] ^id\r\n"
		got, err := EditFrontmatter(note, map[string]interface{}{"z": float64(1)}, []string{"missing"})
		if err != nil || got != note {
			t.Fatalf("no-op changed source: %q, %v", got, err)
		}
		got, err = EditFrontmatter(note, map[string]interface{}{"é": "it's"}, nil)
		if err != nil || got != strings.Replace(note, "'old'", "'it''s'", 1) {
			t.Fatalf("unexpected edit: %q, %v", got, err)
		}
		if got := PrependAfterFrontmatter(note, "new\n"); got != header+"new\nbody [[link]] ^id\r\n" {
			t.Fatalf("unexpected prepend: %q", got)
		}
	}
}

func TestFrontmatterBoundaries(t *testing.T) {
	if got := PrependAfterFrontmatter("---\r\n---", "body"); got != "---\r\n---\r\nbody" {
		t.Fatal(got)
	}
	got, err := EditFrontmatter("---\nz: 1\na: 2\n---\nbody", map[string]interface{}{"b": true}, []string{"a"})
	if err != nil || got != "---\nz: 1\nb: true\n---\nbody" {
		t.Fatalf("%q, %v", got, err)
	}
	for _, raw := range []string{"z: [", "z: &v old\nother: *v", "z: |\n  text"} {
		if _, err := EditFrontmatter("---\n"+raw+"\n---\nbody", map[string]interface{}{"z": "new"}, nil); err == nil {
			t.Fatalf("unsafe edit accepted: %q", raw)
		}
	}
}
