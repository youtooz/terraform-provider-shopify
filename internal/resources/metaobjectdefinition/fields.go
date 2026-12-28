package metaobjectdefinition

import (
	"encoding/json"
	"maps"
)

const selfRefToken = "self"

// field is a field definition as configured; the whole list is managed by Terraform.
type field struct {
	Key         string
	Type        string
	Name        string
	Description string
	Required    bool
	Validations map[string]string
}

// fieldOp is one entry of the update mutation's fieldDefinitions; exactly one member is set.
type fieldOp struct {
	Create *field
	Update *field
	Delete string
}

// diffFields turns old -> desired into update operations matched by key, plus the keys whose data gets deleted.
// Deletes come first so a type change can recreate the key; every kept field is sent in the new order,
// because resetFieldOrder puts submitted fields first.
func diffFields(old, desired []field) (ops []fieldOp, destructive []string) {
	oldByKey := make(map[string]field, len(old))
	for _, f := range old {
		oldByKey[f.Key] = f
	}
	newByKey := make(map[string]field, len(desired))
	for _, f := range desired {
		newByKey[f.Key] = f
	}

	for _, o := range old {
		n, kept := newByKey[o.Key]
		if !kept || n.Type != o.Type {
			ops = append(ops, fieldOp{Delete: o.Key})
			destructive = append(destructive, o.Key)
		}
	}
	for _, n := range desired {
		if o, ok := oldByKey[n.Key]; ok && o.Type == n.Type {
			ops = append(ops, fieldOp{Update: &n})
		} else {
			ops = append(ops, fieldOp{Create: &n})
		}
	}
	return ops, destructive
}

// duplicateKeys returns each key that appears more than once, in first-seen order.
func duplicateKeys(fields []field) []string {
	seen := map[string]int{}
	var dups []string
	for _, f := range fields {
		seen[f.Key]++
		if seen[f.Key] == 2 {
			dups = append(dups, f.Key)
		}
	}
	return dups
}

// hasSelfRef reports whether any validation on f uses the "self" placeholder to reference this definition's own GID.
func hasSelfRef(f field) bool {
	if f.Validations["metaobject_definition_id"] == selfRefToken {
		return true
	}
	if raw, ok := f.Validations["metaobject_definition_ids"]; ok {
		var ids []string
		if json.Unmarshal([]byte(raw), &ids) == nil {
			for _, id := range ids {
				if id == selfRefToken {
					return true
				}
			}
		}
	}
	return false
}

// replaceValidationID swaps from -> to in metaobject_definition_id and JSON-encoded metaobject_definition_ids.
func replaceValidationID(v map[string]string, from, to string) map[string]string {
	if len(v) == 0 || from == "" || to == "" || from == to {
		return v
	}
	out := maps.Clone(v)
	if out["metaobject_definition_id"] == from {
		out["metaobject_definition_id"] = to
	}
	if raw, ok := out["metaobject_definition_ids"]; ok {
		var ids []string
		if json.Unmarshal([]byte(raw), &ids) == nil {
			changed := false
			for i, id := range ids {
				if id == from {
					ids[i] = to
					changed = true
				}
			}
			if changed {
				if encoded, err := json.Marshal(ids); err == nil {
					out["metaobject_definition_ids"] = string(encoded)
				}
			}
		}
	}
	return out
}

func resolveSelfValidations(v map[string]string, defID string) map[string]string {
	return replaceValidationID(v, selfRefToken, defID)
}

func normalizeSelfValidations(v map[string]string, defID string) map[string]string {
	return replaceValidationID(v, defID, selfRefToken)
}

func resolveFields(fields []field, defID string) []field {
	out := make([]field, len(fields))
	for i, f := range fields {
		f.Validations = resolveSelfValidations(f.Validations, defID)
		out[i] = f
	}
	return out
}

// validationsEquivalent reports whether a configured validation value (which may use "self" or non-compact JSON)
// resolves to the same semantic value as the API's returned value (after normalizing defID -> "self").
func validationsEquivalent(key, configured, apiVal, defID string) bool {
	if configured == apiVal {
		return true
	}
	switch key {
	case "metaobject_definition_id":
		return resolveSelfValidations(map[string]string{key: configured}, defID)[key] ==
			resolveSelfValidations(map[string]string{key: apiVal}, defID)[key]
	case "metaobject_definition_ids":
		var a, b []string
		if json.Unmarshal([]byte(configured), &a) != nil || json.Unmarshal([]byte(apiVal), &b) != nil || len(a) != len(b) {
			return false
		}
		for i := range a {
			av := a[i]
			if av == selfRefToken {
				av = defID
			}
			bv := b[i]
			if bv == selfRefToken {
				bv = defID
			}
			if av != bv {
				return false
			}
		}
		return true
	default:
		return false
	}
}
