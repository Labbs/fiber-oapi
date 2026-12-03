package fiberoapi

import (
	"encoding/json"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type nullFilters struct {
	IDs []string `json:"ids" validate:"max=5,dive,min=2"`
}

type nullStrict struct {
	Name string `json:"name" validate:"required"`
}

type nullShared struct {
	Values []string `json:"values"`
}

type nullInput struct {
	Filters  *nullFilters      `json:"filters"`
	Inline   nullFilters       `json:"inline"`
	Strict   nullStrict        `json:"strict" validate:"omitempty"`
	List     []string          `json:"list"`
	Labels   map[string]string `json:"labels"`
	Limit    int               `json:"limit" validate:"min=0"`
	Page     int               `json:"page" validate:"min=1"`
	Short    []string          `json:"short" validate:"min=1"`
	Pointer  *string           `json:"pointer" validate:"min=1"`
	Optional *string           `json:"optional" validate:"omitempty,min=1"`
	Needed   *string           `json:"needed" validate:"required"`
	Other    *string           `json:"other" validate:"required_without=List"`
	Shared   *nullShared       `json:"shared"`
}

type nullOutput struct {
	Shared nullShared `json:"shared"`
}

func nullApp() (*fiber.App, *OApiApp) {
	app := fiber.New()
	oapi := New(app)
	Post(oapi, "/null", func(fiber.Ctx, nullInput) (nullOutput, struct{}) {
		return nullOutput{}, struct{}{}
	}, OpenAPIOptions{})
	Post(oapi, "/filters", func(fiber.Ctx, nullFilters) (nullOutput, struct{}) {
		return nullOutput{}, struct{}{}
	}, OpenAPIOptions{})
	return app, oapi
}

func postNull(t *testing.T, app *fiber.App, path, body string) (int, string) {
	t.Helper()
	req := httptest.NewRequest("POST", path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req)
	require.NoError(t, err)
	raw, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, string(raw)
}

func TestNullBodyIsRefused(t *testing.T) {
	app, _ := nullApp()

	for _, body := range []string{"null", " null\n"} {
		status, raw := postNull(t, app, "/filters", body)
		assert.Equal(t, 400, status, body)
		assert.Contains(t, raw, "but got null")
	}
	for _, body := range []string{"{}", "", `{"ids":null}`} {
		status, raw := postNull(t, app, "/filters", body)
		assert.Equal(t, 200, status, "%q: %s", body, raw)
	}
}

// The spec says a field is nullable exactly when the runtime accepts null.
func TestNullableFieldsMatchRuntime(t *testing.T) {
	app, oapi := nullApp()
	schemas := oapi.GenerateOpenAPISpec()["components"].(map[string]any)["schemas"].(map[string]any)
	properties := schemas["nullInput"].(map[string]any)["properties"].(map[string]any)

	valid := map[string]any{
		"strict": map[string]any{"name": "n"}, "page": 1, "short": []string{"a"},
		"pointer": "p", "needed": "n", "other": "o", "list": []string{"a"},
	}
	for name, schema := range properties {
		body := map[string]any{}
		for k, v := range valid {
			body[k] = v
		}
		body[name] = nil
		raw, err := json.Marshal(body)
		require.NoError(t, err)
		status, resp := postNull(t, app, "/null", string(raw))
		assert.Equal(t, status == 200, schema.(map[string]any)["nullable"] == true, "%s: %d %s", name, status, resp)
	}

	assert.Equal(t, map[string]any{
		"allOf":    []any{map[string]any{"$ref": "#/components/schemas/nullFilters"}},
		"nullable": true,
	}, properties["filters"])
}

// A type that responses use too keeps its lists non-nullable.
func TestNullableSharedType(t *testing.T) {
	_, oapi := nullApp()
	schemas := oapi.GenerateOpenAPISpec()["components"].(map[string]any)["schemas"].(map[string]any)
	values := schemas["nullShared"].(map[string]any)["properties"].(map[string]any)["values"].(map[string]any)
	assert.NotContains(t, values, "nullable")
}
