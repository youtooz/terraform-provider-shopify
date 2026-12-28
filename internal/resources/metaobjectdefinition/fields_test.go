package metaobjectdefinition

import (
	"fmt"
	"strings"
	"testing"
)

func f(key, typ, name string) field {
	return field{Key: key, Type: typ, Name: name}
}

// render makes ops comparable: "-key", "+key", "~key".
func render(ops []fieldOp) string {
	out := make([]string, len(ops))
	for i, op := range ops {
		switch {
		case op.Delete != "":
			out[i] = "-" + op.Delete
		case op.Create != nil:
			out[i] = "+" + op.Create.Key
		case op.Update != nil:
			out[i] = "~" + op.Update.Key
		}
	}
	return strings.Join(out, " ")
}

func TestDiffFields(t *testing.T) {
	a, b, c := f("a", "single_line_text_field", "A"), f("b", "number_integer", "B"), f("c", "boolean", "C")
	cases := []struct {
		name        string
		old, new    []field
		ops         string
		destructive string
	}{
		{"unchanged keeps order", []field{a, b}, []field{a, b}, "~a ~b", ""},
		{"add appends", []field{a}, []field{a, b}, "~a +b", ""},
		{"add in the middle keeps position", []field{a, c}, []field{a, b, c}, "~a +b ~c", ""},
		{"rename is an update", []field{a}, []field{f("a", a.Type, "renamed")}, "~a", ""},
		{"remove deletes first", []field{a, b, c}, []field{a, c}, "-b ~a ~c", "b"},
		{"type change is delete + create", []field{a, b}, []field{a, f("b", "boolean", "B")}, "-b ~a +b", "b"},
		{"reorder updates all in new order", []field{a, b, c}, []field{c, a, b}, "~c ~a ~b", ""},
		{"from empty", nil, []field{a, b}, "+a +b", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ops, destructive := diffFields(tc.old, tc.new)
			if got := render(ops); got != tc.ops {
				t.Errorf("ops = %q, want %q", got, tc.ops)
			}
			if got := strings.Join(destructive, ","); got != tc.destructive {
				t.Errorf("destructive = %q, want %q", got, tc.destructive)
			}
		})
	}
}

func TestDuplicateKeys(t *testing.T) {
	if d := duplicateKeys([]field{f("a", "x", "A"), f("b", "x", "B")}); len(d) != 0 {
		t.Errorf("got %v", d)
	}
	d := duplicateKeys([]field{f("a", "x", "A"), f("b", "x", "B"), f("a", "y", "A2"), f("a", "z", "A3")})
	if fmt.Sprint(d) != "[a]" {
		t.Errorf("got %v, want [a]", d)
	}
}

func TestSelfRefHelpers(t *testing.T) {
	const gid = "gid://shopify/MetaobjectDefinition/42"
	const other = "gid://shopify/MetaobjectDefinition/99"

	single := field{Key: "related", Type: "list.metaobject_reference", Name: "Related", Validations: map[string]string{"metaobject_definition_id": "self"}}
	mixed := field{Key: "refs", Type: "list.mixed_reference", Name: "Refs", Validations: map[string]string{"metaobject_definition_ids": `["self","` + other + `"]`}}
	plain := field{Key: "title", Type: "single_line_text_field", Name: "Title"}

	if !hasSelfRef(single) {
		t.Fatalf("expected single self-ref to be detected")
	}
	if !hasSelfRef(mixed) {
		t.Fatalf("expected mixed self-ref to be detected")
	}
	if hasSelfRef(plain) {
		t.Fatalf("expected plain field not to be self-ref")
	}

	resolvedSingle := resolveSelfValidations(single.Validations, gid)
	if resolvedSingle["metaobject_definition_id"] != gid {
		t.Fatalf("resolve single = %q, want %q", resolvedSingle["metaobject_definition_id"], gid)
	}
	if single.Validations["metaobject_definition_id"] != "self" {
		t.Fatalf("resolve mutated input map")
	}
	if got := normalizeSelfValidations(resolvedSingle, gid)["metaobject_definition_id"]; got != "self" {
		t.Fatalf("normalize single = %q, want self", got)
	}

	resolvedMixed := resolveSelfValidations(mixed.Validations, gid)
	wantMixed := `["` + gid + `","` + other + `"]`
	if resolvedMixed["metaobject_definition_ids"] != wantMixed {
		t.Fatalf("resolve mixed = %q, want %q", resolvedMixed["metaobject_definition_ids"], wantMixed)
	}
	if got := normalizeSelfValidations(resolvedMixed, gid)["metaobject_definition_ids"]; got != `["self","`+other+`"]` {
		t.Fatalf("normalize mixed = %q", got)
	}
}
