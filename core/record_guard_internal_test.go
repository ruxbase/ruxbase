package core

import (
	"slices"
	"testing"
)

// A clone made while its record is settled can have some values restored already.
func TestUndoDerivedTwice(t *testing.T) {
	field := &FileField{MaxSelect: 5}
	previous := []string{"a", "b", "c"}
	derived := []string{"a", "c", "d"} // b removed and d added by the write

	for _, current := range [][]string{derived, {"a", "c", "d", "e"}, {"c", "d"}, {"a", "c", "d", "b"}} {
		once := field.undoDerived(current, derived, previous)
		twice := field.undoDerived(once, derived, previous)
		if !slices.Equal(field.toSliceValue(once), field.toSliceValue(twice)) {
			t.Errorf("%v: restored once %v, twice %v", current, once, twice)
		}
	}
}

// A copy keeps the modifiers of the fields, also of those that differ from the
// loaded value.
func TestCopiesKeepModifiers(t *testing.T) {
	collection := NewBaseCollection("copies")
	collection.Fields.Add(&NumberField{Name: "n"})
	record := NewRecord(collection)
	record.originalData["n"] = 5.0
	record.SetRaw("n", 6.0)
	record.modifiers = map[string]fieldModifier{"n": {ops: []RecordPatchOp{{"n+", 1}}, base: 5.0}}

	for name, copied := range map[string]*Record{"clone": record.Clone(), "fresh": record.Fresh()} {
		if _, ok := copied.modifiers["n"]; !ok || copied.GetInt("n") != 6 {
			t.Errorf("%s: n=%d, modifiers %v", name, copied.GetInt("n"), copied.modifiers)
		}
	}
}
