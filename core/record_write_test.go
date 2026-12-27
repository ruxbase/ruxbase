package core

import (
	"slices"
	"testing"
)

func TestKeyColumns(t *testing.T) {
	collection := NewBaseCollection("demo")
	collection.AddIndex("a", true, "tenant_id, a", "")
	collection.AddIndex("b", true, "b COLLATE NOCASE", "")
	collection.AddIndex("c", true, "c", "c != ''")
	collection.AddIndex("d", true, "lower(d), e", "")
	collection.AddIndex("f", false, "f", "")
	collection.AddIndex("g", true, "g DESC", "")
	collection.AddIndex("h", true, "h", "")

	data := map[string]any{}
	for _, name := range []string{"id", "tenant_id", "a", "b", "c", "d", "e", "f", "g"} {
		data[name] = ""
	}

	// h isn't written
	expected := []string{"a", "g", "id", "tenant_id"}

	if result := keyColumns(collection, data); !slices.Equal(result, expected) {
		t.Fatalf("expected %v, got %v", expected, result)
	}
}
