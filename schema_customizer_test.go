package fiberoapi

import (
	"reflect"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// scToken ties two fields together: scope "workspaces" needs at least one
// workspace, scope "all" takes none. Its tags cannot say it; OpenAPISchema does.
type scToken struct {
	Scope      string   `json:"scope,omitempty" validate:"omitempty,oneof=all workspaces"`
	AccessList []string `json:"access_list"`
}

func (scToken) OpenAPISchema(schema map[string]interface{}) map[string]interface{} {
	schema["oneOf"] = []interface{}{
		map[string]interface{}{"properties": map[string]interface{}{
			"scope":       map[string]interface{}{"enum": []interface{}{"workspaces"}},
			"access_list": map[string]interface{}{"minItems": 1},
		}, "required": []interface{}{"scope", "access_list"}},
		map[string]interface{}{"properties": map[string]interface{}{
			"scope":       map[string]interface{}{"enum": []interface{}{"all"}},
			"access_list": map[string]interface{}{"maxItems": 0},
		}, "required": []interface{}{"scope"}},
	}
	return schema
}

// scReplaced has a pointer receiver and replaces the schema altogether.
type scReplaced struct {
	Name string `json:"name"`
}

func (*scReplaced) OpenAPISchema(map[string]interface{}) map[string]interface{} {
	return map[string]interface{}{"type": "object", "description": "replaced"}
}

// scKept returns nil: the generated schema is kept.
type scKept struct {
	Name string `json:"name" validate:"required"`
}

func (scKept) OpenAPISchema(map[string]interface{}) map[string]interface{} { return nil }

type scOut struct {
	Inline map[string]string `json:"inline"`
}

func scSpec(t *testing.T) map[string]interface{} {
	t.Helper()
	oapi := New(fiber.New())
	Post(oapi, "/tokens", func(fiber.Ctx, scToken) (scOut, struct{}) { return scOut{}, struct{}{} }, OpenAPIOptions{})
	Post(oapi, "/replaced", func(fiber.Ctx, scReplaced) (scOut, struct{}) { return scOut{}, struct{}{} }, OpenAPIOptions{})
	Post(oapi, "/kept", func(fiber.Ctx, *scKept) (scOut, struct{}) { return scOut{}, struct{}{} }, OpenAPIOptions{})
	return oapi.GenerateOpenAPISpec()
}

func scComponent(t *testing.T, spec map[string]interface{}, name string) map[string]interface{} {
	t.Helper()
	schemas := spec["components"].(map[string]interface{})["schemas"].(map[string]interface{})
	schema, ok := schemas[name].(map[string]interface{})
	require.True(t, ok, "components.schemas.%s", name)
	return schema
}

func TestSchemaCustomizer_addsToTheGeneratedSchema(t *testing.T) {
	schema := scComponent(t, scSpec(t), "scToken")

	assert.Len(t, schema["oneOf"], 2)
	props := schema["properties"].(map[string]interface{})
	assert.Equal(t, []interface{}{"all", "workspaces", ""}, props["scope"].(map[string]interface{})["enum"], "the generated part stays")
	assert.Equal(t, "array", props["access_list"].(map[string]interface{})["type"])
}

func TestSchemaCustomizer_pointerReceiverReplacesTheSchema(t *testing.T) {
	schema := scComponent(t, scSpec(t), "scReplaced")

	assert.Equal(t, map[string]interface{}{"type": "object", "description": "replaced"}, schema)
}

func TestSchemaCustomizer_nilKeepsTheGeneratedSchema(t *testing.T) {
	schema := scComponent(t, scSpec(t), "scKept")

	assert.Equal(t, []string{"name"}, schema["required"])
	assert.Nil(t, schema["oneOf"])
}

// A type without the method, a time or an interface is left as generated.
func TestSchemaCustomizer_otherTypesUnchanged(t *testing.T) {
	assert.Equal(t, "object", generateSchema(reflect.TypeOf(scOut{}))["type"])
	assert.Equal(t, "date-time", generateSchema(reflect.TypeOf(time.Time{}))["format"])
	assert.NotPanics(t, func() { generateSchema(reflect.TypeOf((*interface{ M() })(nil)).Elem()) })
}
