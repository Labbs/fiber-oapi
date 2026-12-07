package fiberoapi

import "reflect"

// SchemaCustomizer lets a type complete the schema generated for it, with what
// its validate tags cannot say: a rule that ties several fields together
// (oneOf, anyOf, if a field is "x" another needs at least one item...).
//
// OpenAPISchema receives the generated schema, which it may change, and
// returns the schema to use, in components.schemas or inline. The method may
// have a value or a pointer receiver; it is called on the zero value of the
// type, so it must not depend on the value.
//
// The library never checks a request against the spec: the rule must also be
// checked at runtime (validator, handler), or the spec says more than the API
// enforces.
type SchemaCustomizer interface {
	OpenAPISchema(schema map[string]interface{}) map[string]interface{}
}

var schemaCustomizerType = reflect.TypeOf((*SchemaCustomizer)(nil)).Elem()

// customizeSchema returns schema as the SchemaCustomizer of t changes it, or
// schema itself when t (or *t) does not implement it, or returns nil.
func customizeSchema(t reflect.Type, schema map[string]interface{}) map[string]interface{} {
	if t == nil || t.Kind() == reflect.Interface || !reflect.PointerTo(t).Implements(schemaCustomizerType) {
		return schema
	}
	customizer, ok := reflect.New(t).Interface().(SchemaCustomizer)
	if !ok {
		return schema
	}
	if custom := customizer.OpenAPISchema(schema); custom != nil {
		return custom
	}
	return schema
}
