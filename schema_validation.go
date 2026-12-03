package fiberoapi

import (
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/go-playground/validator/v10"
)

// This file turns the validate tag of a field into the matching OpenAPI
// constraints, so that the spec accepts what the validator accepts and
// rejects what it rejects. A rule with no OpenAPI equivalent is left out: the
// spec then stays more permissive than the runtime, never stricter.

// splitRules returns the rules of a validate tag, in order, blanks dropped.
func splitRules(tag string) []string {
	parts := strings.Split(tag, ",")
	rules := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			rules = append(rules, p)
		}
	}
	return rules
}

// topLevelRules returns the rules that apply to the field itself: those before
// the first dive, which apply to the elements.
func topLevelRules(tag string) []string {
	rules := splitRules(tag)
	for i, r := range rules {
		if r == "dive" {
			return rules[:i]
		}
	}
	return rules
}

// hasTopLevelRule reports whether the validate tag carries the rule name on the
// field itself. "required" after a dive, or "required_if", do not count.
func hasTopLevelRule(tag, name string) bool {
	for _, r := range topLevelRules(tag) {
		if r == name {
			return true
		}
	}
	return false
}

// applyValidateTag adds to schema the constraints of the validate tag of a
// field of type t. The rules after a dive go to the items of an array, or to
// the values of a map (its keys...endkeys rules are skipped: OpenAPI 3.0 has
// no schema for map keys).
func applyValidateTag(schema map[string]interface{}, tag string, t reflect.Type) {
	if tag == "" || schema == nil || t == nil {
		return
	}
	applyRules(schema, splitRules(tag), t)
}

func applyRules(schema map[string]interface{}, rules []string, t reflect.Type) {
	level, rest, dive := rules, []string(nil), false
	for i, r := range rules {
		if r == "dive" {
			level, rest, dive = rules[:i], rules[i+1:], true
			break
		}
	}
	applyLevel(schema, level, t)
	if !dive {
		return
	}

	elem := dereferenceType(t)
	var target map[string]interface{}
	switch elem.Kind() {
	case reflect.Slice, reflect.Array:
		target, _ = schema["items"].(map[string]interface{})
	case reflect.Map:
		if len(rest) > 0 && rest[0] == "keys" {
			end := -1
			for i, r := range rest {
				if r == "endkeys" {
					end = i
					break
				}
			}
			if end < 0 {
				return
			}
			rest = rest[end+1:]
		}
		target, _ = schema["additionalProperties"].(map[string]interface{})
	default:
		return
	}
	// A $ref takes no sibling keyword in OpenAPI 3.0: the element constraints
	// of a struct are its own fields' tags.
	if target == nil || target["$ref"] != nil {
		return
	}
	applyRules(target, rest, elem.Elem())
}

// applyLevel adds the constraints of the rules of one level (the field, or
// the elements after a dive) to schema.
func applyLevel(schema map[string]interface{}, rules []string, t reflect.Type) {
	isPtr := t.Kind() == reflect.Ptr
	typ, _ := schema["type"].(string)
	if typ == "" && schema["additionalProperties"] != nil {
		typ = "object"
	}

	c := map[string]interface{}{}
	var patterns []string
	var anyOfs [][]interface{}
	omitEmpty, required := false, false

	for _, r := range rules {
		switch r {
		case "omitempty", "omitzero":
			omitEmpty = true
			continue
		case "required":
			required = true
			continue
		}
		if strings.Contains(r, "|") {
			// An alternative is translated only when every branch is: a branch
			// left out would make the spec reject values the runtime accepts.
			var branches []interface{}
			for _, alt := range strings.Split(r, "|") {
				sub := map[string]interface{}{}
				var subPatterns []string
				ruleConstraints(alt, typ, sub, &subPatterns)
				addPatterns(sub, subPatterns)
				if len(sub) == 0 {
					branches = nil
					break
				}
				branches = append(branches, sub)
			}
			if branches != nil {
				anyOfs = append(anyOfs, branches)
			}
			continue
		}
		ruleConstraints(r, typ, c, &patterns)
	}

	// required on a value (not a pointer, a slice or a map, where it only
	// rejects nil) rejects the zero value.
	if required && !isPtr {
		switch typ {
		case "string":
			if n, _ := c["minLength"].(int); n < 1 {
				c["minLength"] = 1
			}
		case "integer", "number":
			c["not"] = map[string]interface{}{"enum": []interface{}{0}}
		case "boolean":
			c["enum"] = []interface{}{true}
		}
	}

	addPatterns(c, patterns)
	for i, branches := range anyOfs {
		if i == 0 && c["anyOf"] == nil {
			c["anyOf"] = branches
			continue
		}
		appendAllOf(c, map[string]interface{}{"anyOf": branches})
	}
	if len(c) == 0 {
		return
	}

	// omitempty on a value skips every rule for the zero value. A pointer is
	// skipped only when nil, and a slice or a map only when nil too, which
	// "nullable" or an absent key already covers.
	if omitEmpty && !isPtr && !zeroSatisfies(c, typ) {
		if zero, ok := zeroValue(typ); ok {
			if enum, only := c["enum"].([]interface{}); only && len(c) == 1 {
				schema["enum"] = append(enum, zero)
				return
			}
			zeroSchema := map[string]interface{}{"enum": []interface{}{zero}}
			if typ == "string" {
				zeroSchema = map[string]interface{}{"maxLength": 0}
			}
			appendAllOf(schema, map[string]interface{}{"anyOf": []interface{}{zeroSchema, c}})
			return
		}
	}
	for k, v := range c {
		schema[k] = v
	}
}

// acceptsNull reports whether a request may set field to null. The JSON decoder
// leaves the field at its zero value, so null is accepted when the validate tag
// accepts that value. Rules that depend on other fields are ignored: they may
// accept it.
func acceptsNull(field reflect.StructField) bool {
	t := field.Type
	if t.Kind() != reflect.Ptr && !isTimeType(t) && reflect.PointerTo(t).Implements(jsonUnmarshalerType) {
		return false // the type decides what null means
	}

	var rules []string
	for _, r := range topLevelRules(field.Tag.Get("validate")) {
		name, _, _ := strings.Cut(r, "=")
		if strings.HasPrefix(name, "required_") || strings.HasPrefix(name, "excluded_") ||
			name == "skip_unless" || strings.HasSuffix(name, "field") {
			continue
		}
		rules = append(rules, r)
	}
	// omitempty skips the zero value, the fields of a struct included.
	if slices.Contains(rules, "omitempty") || slices.Contains(rules, "omitzero") {
		return true
	}
	zero := reflect.Zero(t).Interface()
	if len(rules) > 0 && validate.Var(zero, strings.Join(rules, ",")) != nil {
		return false
	}
	// null leaves a struct as {} does: its own fields are validated.
	return t.Kind() != reflect.Struct || isTimeType(t) || validate.Struct(zero) == nil
}

var jsonUnmarshalerType = reflect.TypeFor[json.Unmarshaler]()

// setNullable makes schema accept null, or not. A $ref takes no sibling keyword
// in OpenAPI 3.0, so it moves to an allOf. A schema without a type accepts any
// value, null included.
func setNullable(schema map[string]interface{}, nullable bool) {
	if !nullable {
		delete(schema, "nullable")
		return
	}
	if ref := schema["$ref"]; ref != nil {
		delete(schema, "$ref")
		appendAllOf(schema, map[string]interface{}{"$ref": ref})
	} else if schema["type"] == nil {
		return
	}
	schema["nullable"] = true
}

// zeroSatisfies reports whether the zero value of typ is known to meet the
// constraints c, so that omitempty needs no alternative: "" under a maxLength,
// 0 within its bounds. Any other keyword is assumed to reject it.
func zeroSatisfies(c map[string]interface{}, typ string) bool {
	for k, v := range c {
		switch {
		case typ == "string" && k == "maxLength":
		case typ == "string" && k == "minLength" && v == 0:
		case (typ == "integer" || typ == "number") && k == "minimum":
			if f := toFloat(v); f > 0 || (f == 0 && c["exclusiveMinimum"] == true) {
				return false
			}
		case (typ == "integer" || typ == "number") && k == "maximum":
			if f := toFloat(v); f < 0 || (f == 0 && c["exclusiveMaximum"] == true) {
				return false
			}
		case k == "exclusiveMinimum" || k == "exclusiveMaximum":
		default:
			return false
		}
	}
	return true
}

// zeroValue returns the zero value of an OpenAPI scalar type.
func zeroValue(typ string) (interface{}, bool) {
	switch typ {
	case "string":
		return "", true
	case "integer", "number":
		return 0, true
	case "boolean":
		return false, true
	}
	return nil, false
}

// addPatterns sets the pattern of schema, or an allOf of patterns when there is
// more than one: OpenAPI takes a single pattern per schema.
func addPatterns(schema map[string]interface{}, patterns []string) {
	for i, p := range patterns {
		if i == 0 && schema["pattern"] == nil {
			schema["pattern"] = p
			continue
		}
		appendAllOf(schema, map[string]interface{}{"pattern": p})
	}
}

func appendAllOf(schema map[string]interface{}, sub map[string]interface{}) {
	all, _ := schema["allOf"].([]interface{})
	schema["allOf"] = append(all, sub)
}

// validatorPatterns are the regular expressions of the validator's string
// rules, as go-playground/validator defines them.
var validatorPatterns = map[string]string{
	"alpha":       "^[a-zA-Z]+$",
	"alphanum":    "^[a-zA-Z0-9]+$",
	"numeric":     "^[-+]?[0-9]+(?:\\.[0-9]+)?$",
	"number":      "^[0-9]+$",
	"hexadecimal": "^(0[xX])?[0-9a-fA-F]+$",
	// The validator also wants the host bits to be zero, which no reasonable
	// pattern expresses.
	"cidrv4": `^((25[0-5]|2[0-4][0-9]|1[0-9][0-9]|[1-9]?[0-9])\.){3}(25[0-5]|2[0-4][0-9]|1[0-9][0-9]|[1-9]?[0-9])/0*(3[0-2]|[12]?[0-9])$`,
}

// RegisterPattern adds a validate rule called name, which accepts the strings
// that match the regular expression expr, and documents it in the spec as the
// pattern of the field. Anchor expr with ^ and $ to match the whole string, and
// keep to the syntax Go and JavaScript share.
//
// Call it before registering the routes: it is not safe for concurrent use.
func RegisterPattern(name, expr string) error {
	re, err := regexp.Compile(expr)
	if err != nil {
		return fmt.Errorf("pattern of the rule %q: %w", name, err)
	}
	err = validate.RegisterValidation(name, func(fl validator.FieldLevel) bool {
		return fl.Field().Kind() == reflect.String && re.MatchString(fl.Field().String())
	})
	if err != nil {
		return fmt.Errorf("register the rule %q: %w", name, err)
	}
	validatorPatterns[name] = expr
	return nil
}

// validatorFormats are the validator rules that match an OpenAPI format.
var validatorFormats = map[string]string{
	"email":            "email",
	"url":              "uri",
	"uri":              "uri",
	"http_url":         "uri",
	"uuid":             "uuid",
	"uuid3":            "uuid",
	"uuid4":            "uuid",
	"uuid5":            "uuid",
	"uuid_rfc4122":     "uuid",
	"uuid3_rfc4122":    "uuid",
	"uuid4_rfc4122":    "uuid",
	"uuid5_rfc4122":    "uuid",
	"ipv4":             "ipv4",
	"ip4_addr":         "ipv4",
	"ipv6":             "ipv6",
	"ip6_addr":         "ipv6",
	"hostname":         "hostname",
	"hostname_rfc1123": "hostname",
	"base64":           "byte",
}

// ruleConstraints adds to c the constraints of one rule on a value of the
// OpenAPI type typ, and to patterns its regular expression.
func ruleConstraints(rule, typ string, c map[string]interface{}, patterns *[]string) {
	name, param, _ := strings.Cut(rule, "=")
	switch name {
	case "min", "gte":
		setBound(c, typ, param, true, false)
	case "max", "lte":
		setBound(c, typ, param, false, false)
	case "gt":
		setBound(c, typ, param, true, true)
	case "lt":
		setBound(c, typ, param, false, true)
	case "len":
		setBound(c, typ, param, true, false)
		setBound(c, typ, param, false, false)
	case "oneof":
		if enum := enumValues(param, typ); len(enum) > 0 {
			c["enum"] = enum
		}
	case "startswith", "endswith", "contains":
		if typ != "string" || param == "" {
			return
		}
		p := regexp.QuoteMeta(param)
		switch name {
		case "startswith":
			p = "^" + p
		case "endswith":
			p += "$"
		}
		*patterns = append(*patterns, p)
	default:
		if typ != "string" {
			return
		}
		if f, ok := validatorFormats[name]; ok {
			c["format"] = f
		} else if p, ok := validatorPatterns[name]; ok {
			*patterns = append(*patterns, p)
		}
	}
}

// setBound sets the lower (lower) or upper bound param on c, in the keyword of
// typ: length for a string, item count for an array, property count for an
// object, value for a number. exclusive is the strict form (gt, lt). The
// stricter bound wins when a rule repeats.
func setBound(c map[string]interface{}, typ, param string, lower, exclusive bool) {
	v, err := strconv.ParseFloat(param, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return
	}
	var key string
	switch typ {
	case "string":
		key = map[bool]string{true: "minLength", false: "maxLength"}[lower]
	case "array":
		key = map[bool]string{true: "minItems", false: "maxItems"}[lower]
	case "object":
		key = map[bool]string{true: "minProperties", false: "maxProperties"}[lower]
	case "integer", "number":
		key = map[bool]string{true: "minimum", false: "maximum"}[lower]
		if prev, ok := c[key]; ok {
			p := toFloat(prev)
			if (lower && p > v) || (!lower && p < v) {
				return
			}
		}
		c[key] = numberValue(v)
		if exclusive {
			c[map[bool]string{true: "exclusiveMinimum", false: "exclusiveMaximum"}[lower]] = true
		}
		return
	default:
		return
	}
	// A count: a strict bound moves by one.
	if v != math.Trunc(v) {
		return
	}
	n := int(v)
	if exclusive {
		if lower {
			n++
		} else {
			n--
		}
	}
	if n < 0 {
		n = 0
	}
	if prev, ok := c[key].(int); ok && ((lower && prev > n) || (!lower && prev < n)) {
		return
	}
	c[key] = n
}

func numberValue(v float64) interface{} {
	if v == math.Trunc(v) && math.Abs(v) < 1<<53 {
		return int(v)
	}
	return v
}

func toFloat(v interface{}) float64 {
	switch n := v.(type) {
	case int:
		return float64(n)
	case float64:
		return n
	}
	return 0
}

// oneofValue matches one value of a oneof rule: a quoted value, which may
// hold spaces, or a run of non-space characters.
var oneofValue = regexp.MustCompile(`'[^']*'|\S+`)

// enumValues returns the values of a oneof rule, typed as typ.
func enumValues(param, typ string) []interface{} {
	var values []interface{}
	for _, raw := range oneofValue.FindAllString(param, -1) {
		s := strings.Trim(raw, "'")
		switch typ {
		case "string":
			values = append(values, s)
		case "integer":
			n, err := strconv.ParseInt(s, 10, 64)
			if err != nil {
				return nil
			}
			values = append(values, n)
		case "number":
			n, err := strconv.ParseFloat(s, 64)
			if err != nil {
				return nil
			}
			values = append(values, numberValue(n))
		default:
			return nil
		}
	}
	return values
}

// bodyRequired reports whether the request body of an input of type t is
// required: when one of its body fields is required. Otherwise an absent body
// binds as an empty one, which the runtime accepts.
func bodyRequired(t reflect.Type) bool {
	if t == nil {
		return false
	}
	t = dereferenceType(t)
	if t.Kind() != reflect.Struct {
		return true
	}
	for i := 0; i < t.NumField(); i++ {
		field := t.Field(i)
		if !field.IsExported() || field.Tag.Get("openapi") == "-" {
			continue
		}
		if field.Tag.Get("body") == "raw" {
			return hasTopLevelRule(field.Tag.Get("validate"), "required")
		}
		if field.Tag.Get("path") != "" || field.Tag.Get("uri") != "" || field.Tag.Get("query") != "" || field.Tag.Get("header") != "" {
			continue
		}
		if field.Tag.Get("json") == "-" {
			continue
		}
		if hasTopLevelRule(field.Tag.Get("validate"), "required") {
			return true
		}
		// The validator always walks a struct value (a nil pointer is skipped):
		// a required field inside it rejects an absent body too.
		if ft := field.Type; ft.Kind() == reflect.Struct && !isTimeType(ft) && bodyRequired(ft) {
			return true
		}
	}
	return false
}

// hasTypedParams reports whether an input of type t has a path, query or header
// parameter whose binding can fail: one that is not a string or a list of
// strings. Such a parameter, given a value of the wrong type, gets a 400.
func hasTypedParams(t reflect.Type) bool {
	if t == nil {
		return false
	}
	t = dereferenceType(t)
	if t.Kind() != reflect.Struct {
		return false
	}
	for i := 0; i < t.NumField(); i++ {
		field := t.Field(i)
		if !field.IsExported() || field.Tag.Get("openapi") == "-" {
			continue
		}
		if field.Tag.Get("uri") == "" && field.Tag.Get("query") == "" && field.Tag.Get("header") == "" {
			continue
		}
		ft := dereferenceType(field.Type)
		if ft.Kind() == reflect.Slice {
			ft = dereferenceType(ft.Elem())
		}
		if ft.Kind() != reflect.String {
			return true
		}
	}
	return false
}
