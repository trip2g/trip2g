// Package yamlutil contains helpers for values produced by YAML decoders.
package yamlutil

import (
	"fmt"
	"math"
)

// Normalize converts yaml.v2-style values into JSON-compatible values.
func Normalize(v interface{}) interface{} {
	switch val := v.(type) {
	case map[interface{}]interface{}:
		m := make(map[string]interface{}, len(val))
		for key, item := range val {
			m[fmt.Sprint(key)] = Normalize(item)
		}
		return m
	case map[string]interface{}:
		m := make(map[string]interface{}, len(val))
		for key, item := range val {
			m[key] = Normalize(item)
		}
		return m
	case []interface{}:
		items := make([]interface{}, len(val))
		for i, item := range val {
			items[i] = Normalize(item)
		}
		return items
	default:
		return v
	}
}

// JSONValue is Normalize with NaN and ±Inf, which YAML allows and JSON
// doesn't, replaced by nil, so one odd value can't break an encoder.
func JSONValue(v interface{}) interface{} {
	return finite(Normalize(v))
}

func finite(v any) any {
	switch t := v.(type) {
	case float64:
		if math.IsNaN(t) || math.IsInf(t, 0) {
			return nil
		}
	case map[string]any:
		for k, item := range t {
			t[k] = finite(item)
		}
	case []any:
		for i, item := range t {
			t[i] = finite(item)
		}
	}
	return v
}
