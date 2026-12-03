package fiberoapi

import (
	"encoding/json"
	"net/http/httptest"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// These tests pin the spec to the validator: a value the spec accepts must not
// be rejected by the validate tag, and the reverse. Fuzzers such as Schemathesis
// report every gap as a "schema-valid request rejected" failure.

type svOutput struct {
	OK bool `json:"ok"`
}

type svFilters struct {
	IDs      []string `json:"ids,omitempty" validate:"dive,min=11,max=11,startswith=ws-"`
	TokenIDs []string `json:"token_ids,omitempty" validate:"omitempty,dive,required,uuid"`
	Tags     []string `json:"tags,omitempty" validate:"omitempty,min=1,max=5"`
	IPs      []string `json:"ips,omitempty" validate:"dive,ipv4|ipv6"`
	CIDRs    []string `json:"cidrs,omitempty" validate:"dive,cidrv4|ip4_addr"`
}

type svBody struct {
	WorkspaceID string    `uri:"workspaceId" validate:"required,min=11,max=11,startswith=ws-"`
	TokenID     string    `uri:"tokenId" validate:"required,uuid"`
	DryRun      bool      `query:"dry_run"`
	Name        string    `json:"name" validate:"required"`
	Description string    `json:"description" validate:"omitempty,min=3"`
	Scope       string    `json:"scope,omitempty" validate:"omitempty,oneof=all workspaces"`
	TTL         *int      `json:"ttl,omitempty" validate:"omitempty,gte=0,max=100"`
	Count       int       `json:"count" validate:"gt=0,lt=10"`
	Limit       *int64    `json:"limit"`
	Filters     svFilters `json:"filters"`
}

type svOptional struct {
	DryRun bool   `query:"dry_run"`
	Name   string `json:"name,omitempty" validate:"omitempty,max=10"`
}

type svNested struct {
	Inner struct {
		ID string `json:"id" validate:"required"`
	} `json:"inner"`
}

type svDelete struct {
	ID     string `uri:"id" validate:"required"`
	DryRun bool   `query:"dry_run"`
}

func svSpec(t *testing.T) map[string]any {
	t.Helper()
	app := fiber.New()
	oapi := New(app)
	Post(oapi, "/ws/:workspaceId/tokens/:tokenId", func(c fiber.Ctx, _ svBody) (svOutput, struct{}) {
		return svOutput{OK: true}, struct{}{}
	}, OpenAPIOptions{OperationID: "create"})
	Post(oapi, "/search", func(c fiber.Ctx, _ svOptional) (svOutput, struct{}) {
		return svOutput{OK: true}, struct{}{}
	}, OpenAPIOptions{OperationID: "search"})
	Delete(oapi, "/items/:id", func(c fiber.Ctx, _ svDelete) (svOutput, struct{}) {
		return svOutput{OK: true}, struct{}{}
	}, OpenAPIOptions{OperationID: "remove"})
	Post(oapi, "/nested", func(c fiber.Ctx, _ svNested) (svOutput, struct{}) {
		return svOutput{OK: true}, struct{}{}
	}, OpenAPIOptions{OperationID: "nested"})

	raw, err := json.Marshal(oapi.GenerateOpenAPISpec())
	require.NoError(t, err)
	var spec map[string]any
	require.NoError(t, json.Unmarshal(raw, &spec))
	return spec
}

func svPath(t *testing.T, v any, keys ...string) any {
	t.Helper()
	for _, k := range keys {
		m, ok := v.(map[string]any)
		require.Truef(t, ok, "%s: not an object", k)
		v = m[k]
	}
	return v
}

func svParam(t *testing.T, spec map[string]any, path, method, name string) map[string]any {
	t.Helper()
	params := svPath(t, spec, "paths", path, method, "parameters").([]any)
	for _, p := range params {
		if p.(map[string]any)["name"] == name {
			return p.(map[string]any)["schema"].(map[string]any)
		}
	}
	t.Fatalf("parameter %s not found", name)
	return nil
}

func TestSpecValidation_PathParameters(t *testing.T) {
	spec := svSpec(t)
	ws := svParam(t, spec, "/ws/{workspaceId}/tokens/{tokenId}", "post", "workspaceId")
	assert.EqualValues(t, 11, ws["minLength"])
	assert.EqualValues(t, 11, ws["maxLength"])
	assert.Equal(t, "^ws-", ws["pattern"])

	tok := svParam(t, spec, "/ws/{workspaceId}/tokens/{tokenId}", "post", "tokenId")
	assert.Equal(t, "uuid", tok["format"])
	assert.EqualValues(t, 1, tok["minLength"], "required rejects the empty string")
}

func TestSpecValidation_BodyFields(t *testing.T) {
	spec := svSpec(t)
	body := svPath(t, spec, "components", "schemas", "svBody").(map[string]any)
	props := body["properties"].(map[string]any)

	assert.ElementsMatch(t, []any{"name"}, body["required"])
	assert.EqualValues(t, 1, svPath(t, props, "name", "minLength"))

	// omitempty: the empty string skips min=3.
	desc := props["description"].(map[string]any)
	assert.Nil(t, desc["minLength"])
	anyOf := svPath(t, desc, "allOf").([]any)[0].(map[string]any)["anyOf"].([]any)
	assert.Equal(t, map[string]any{"maxLength": float64(0)}, anyOf[0])
	assert.Equal(t, map[string]any{"minLength": float64(3)}, anyOf[1])

	// omitempty on an enum: the empty string joins the values.
	assert.Equal(t, []any{"all", "workspaces", ""}, svPath(t, props, "scope", "enum"))

	// A pointer skips its rules only when nil: 0 is checked by gte=0.
	ttl := props["ttl"].(map[string]any)
	assert.Equal(t, true, ttl["nullable"])
	assert.EqualValues(t, 0, ttl["minimum"])
	assert.EqualValues(t, 100, ttl["maximum"])
	assert.Nil(t, ttl["allOf"])

	count := props["count"].(map[string]any)
	assert.EqualValues(t, 0, count["minimum"])
	assert.Equal(t, true, count["exclusiveMinimum"])
	assert.EqualValues(t, 10, count["maximum"])
	assert.Equal(t, true, count["exclusiveMaximum"])

	assert.Equal(t, true, svPath(t, props, "limit", "nullable"), "a pointer decodes null")
	assert.Equal(t, true, svPath(t, props, "filters", "nullable"), "a pointer to a struct too")
	assert.NotContains(t, props["filters"], "$ref", "a $ref takes no sibling")
}

func TestSpecValidation_Dive(t *testing.T) {
	spec := svSpec(t)
	f := svPath(t, spec, "components", "schemas", "svFilters").(map[string]any)
	props := f["properties"].(map[string]any)

	assert.Nil(t, f["required"], "required after dive applies to the elements, not the field")

	ids := svPath(t, props, "ids", "items").(map[string]any)
	assert.EqualValues(t, 11, ids["minLength"])
	assert.Equal(t, "^ws-", ids["pattern"])

	tok := svPath(t, props, "token_ids", "items").(map[string]any)
	assert.Equal(t, "uuid", tok["format"])
	assert.EqualValues(t, 1, tok["minLength"])

	// min/max on a slice count its items; omitempty only skips nil.
	tags := props["tags"].(map[string]any)
	assert.EqualValues(t, 1, tags["minItems"])
	assert.EqualValues(t, 5, tags["maxItems"])
	assert.Nil(t, tags["allOf"])

	ips := svPath(t, props, "ips", "items").(map[string]any)
	assert.Equal(t, []any{
		map[string]any{"format": "ipv4"},
		map[string]any{"format": "ipv6"},
	}, ips["anyOf"])

	cidrs := svPath(t, props, "cidrs", "items", "anyOf").([]any)
	require.Len(t, cidrs, 2)
	assert.Equal(t, map[string]any{"format": "ipv4"}, cidrs[1])
	// The pattern never rejects what the validator accepts.
	cidr := regexp.MustCompile(cidrs[0].(map[string]any)["pattern"].(string))
	for _, v := range []string{"0.0.0.0/0", "10.0.0.0/8", "192.168.1.0/24", "255.255.255.255/32", "10.0.0.0/08"} {
		require.NoError(t, validate.Var(v, "cidrv4"), v)
		assert.True(t, cidr.MatchString(v), v)
	}
	for _, v := range []string{"", "10.0.0.0", "10.0.0.0/33", "256.0.0.0/8", "::/0"} {
		require.Error(t, validate.Var(v, "cidrv4"), v)
		assert.False(t, cidr.MatchString(v), v)
	}

	// An alternative with an untranslatable branch is left out rather than
	// half-translated into a spec stricter than the validator.
	mixed := map[string]interface{}{"type": "string"}
	applyValidateTag(mixed, "mac|ip4_addr", reflect.TypeOf(""))
	assert.Equal(t, map[string]interface{}{"type": "string"}, mixed)
}

func TestSpecValidation_RequestBodyRequired(t *testing.T) {
	spec := svSpec(t)
	assert.Equal(t, true, svPath(t, spec, "paths", "/ws/{workspaceId}/tokens/{tokenId}", "post", "requestBody", "required"))
	assert.Equal(t, false, svPath(t, spec, "paths", "/search", "post", "requestBody", "required"),
		"no body field is required: an absent body is accepted")
	assert.Equal(t, true, svPath(t, spec, "paths", "/nested", "post", "requestBody", "required"),
		"a struct value is validated even when the body is absent")
}

func TestSpecValidation_TypedParameterDocuments400(t *testing.T) {
	spec := svSpec(t)
	responses := svPath(t, spec, "paths", "/items/{id}", "delete", "responses").(map[string]any)
	assert.Contains(t, responses, "400", "a bool query parameter fails to bind on dry_run=abc")
}

// The runtime side of the cases above: what the spec now allows passes.
func TestSpecValidation_RuntimeAgrees(t *testing.T) {
	app := fiber.New()
	oapi := New(app)
	Post(oapi, "/search", func(c fiber.Ctx, _ svOptional) (svOutput, struct{}) {
		return svOutput{OK: true}, struct{}{}
	}, OpenAPIOptions{OperationID: "search"})
	Delete(oapi, "/items/:id", func(c fiber.Ctx, _ svDelete) (svOutput, struct{}) {
		return svOutput{OK: true}, struct{}{}
	}, OpenAPIOptions{OperationID: "remove"})

	resp, err := app.Test(httptest.NewRequest("POST", "/search", nil))
	require.NoError(t, err)
	assert.Equal(t, 200, resp.StatusCode, "absent body")

	resp, err = app.Test(httptest.NewRequest("DELETE", "/items/x?dry_run=abc", nil))
	require.NoError(t, err)
	assert.Equal(t, 400, resp.StatusCode, "wrong-typed query parameter")
}

type svPattern struct {
	ID      string `uri:"id" validate:"required,sv_workspace_id"`
	Enabled *bool  `json:"enabled" validate:"required"`
}

func TestSpecValidation_RegisterPatternAndRequiredPointer(t *testing.T) {
	const expr = "^ws-[0-9a-f]{8}$"
	require.NoError(t, RegisterPattern("sv_workspace_id", expr))
	t.Cleanup(func() { delete(validatorPatterns, "sv_workspace_id") })
	require.Error(t, RegisterPattern("sv_broken", "("))
	require.Error(t, RegisterPattern("", expr))

	app := fiber.New()
	oapi := New(app)
	Patch(oapi, "/ws/:id", func(c fiber.Ctx, _ svPattern) (svOutput, struct{}) {
		return svOutput{OK: true}, struct{}{}
	}, OpenAPIOptions{OperationID: "enable"})

	raw, err := json.Marshal(oapi.GenerateOpenAPISpec())
	require.NoError(t, err)
	var spec map[string]any
	require.NoError(t, json.Unmarshal(raw, &spec))
	assert.Equal(t, expr, svParam(t, spec, "/ws/{id}", "patch", "id")["pattern"])
	enabled := svPath(t, spec, "components", "schemas", "svPattern", "properties", "enabled")
	assert.NotContains(t, enabled, "nullable", "required rejects null")

	for _, tc := range []struct {
		id, body string
		ok       bool
	}{
		{"ws-0123abcd", `{"enabled":false}`, true},
		{"ws-0123abcd", `{"enabled":null}`, false},
		{"ws-0123abc%3A", `{"enabled":true}`, false},
		{"ws-0123ABCD", `{"enabled":true}`, false},
	} {
		req := httptest.NewRequest("PATCH", "/ws/"+tc.id, strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		resp, err := app.Test(req)
		require.NoError(t, err)
		assert.Equal(t, tc.ok, resp.StatusCode == 200, "%s %s: %d", tc.id, tc.body, resp.StatusCode)
	}
}
