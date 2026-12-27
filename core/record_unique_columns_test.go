package core

import (
	"slices"
	"testing"
)

func TestUniqueColumns(t *testing.T) {
	collection := NewBaseCollection("demo")
	collection.AddIndex("a", true, "tenant_id, a", "")
	collection.AddIndex("b", true, "b COLLATE NOCASE", "")
	collection.AddIndex("c", true, "c", "c != ''")
	collection.AddIndex("d", true, "lower(d), e", "")
	collection.AddIndex("f", false, "f", "")
	collection.AddIndex("g", true, "g DESC", "")
	collection.AddIndex("h", true, "h", "")
	collection.AddIndex("i", true, "(i), j text_pattern_ops", "")

	data := map[string]any{}
	for _, name := range []string{"id", "tenant_id", "a", "b", "c", "d", "e", "f", "g", "i", "j"} {
		data[name] = ""
	}

	// h isn't written
	expected := []string{"a", "b", "e", "g", "i", "j", "tenant_id"}

	if result := uniqueColumns(collection, data); !slices.Equal(result, expected) {
		t.Fatalf("expected %v, got %v", expected, result)
	}
}
