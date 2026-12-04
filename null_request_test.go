package fiberoapi

import (
	"encoding/json"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type nullEmbedded struct {
	Embedded []string `json:"embedded"`
}

type nullTag struct {
	Key    string   `json:"key"`
	Values []string `json:"values"`
}

type nullShared struct {
	Omitted *string `json:"omitted,omitempty"`
	Sent    *string `json:"sent"`
}

type nullInput struct {
	nullEmbedded
	Name     string              `json:"name"`
	Pointer  *string             `json:"pointer,omitempty" validate:"omitempty,min=1"`
	Names    []string            `json:"names"`
	Pointers []*string           `json:"pointers"`
	Tags     []nullTag           `json:"tags"`
	Filters  *nullTag            `json:"filters"`
	Matrix   [][]int             `json:"matrix"`
	Labels   map[string]string   `json:"labels"`
	Groups   map[string][]string `json:"groups"`
	Date     time.Time           `json:"date"`
	Untagged string
	Shared   *nullShared     `json:"shared"`
	Free     any             `json:"free"`
	FreeList []any           `json:"free_list"`
	FreeMap  map[string]any  `json:"free_map"`
	Raw      json.RawMessage `json:"raw"`
	Hidden   string          `json:"-"`
	Page     int             `query:"page"`
}

type nullOutput struct {
	Shared  nullShared `json:"shared"`
	Pointer *string    `json:"pointer,omitempty"`
}

func nullApp() (*fiber.App, *OApiApp) {
	app := fiber.New()
	oapi := New(app)
	Post(oapi, "/null", func(fiber.Ctx, nullInput) (nullOutput, struct{}) {
		return nullOutput{}, struct{}{}
	}, OpenAPIOptions{})
	Post(oapi, "/list", func(fiber.Ctx, []string) (struct{}, struct{}) {
		return struct{}{}, struct{}{}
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

func TestNullIsRefused(t *testing.T) {
	app, _ := nullApp()

	for _, body := range []string{
		`null`, " null\n",
		`{"name":null}`, `{"NAME":null}`, `{"pointer":null}`, `{"date":null}`, `{"Untagged":null}`,
		`{"names":null}`, `{"names":["a",null]}`, `{"pointers":[null]}`, `{"embedded":[null]}`,
		`{"tags":[null]}`, `{"tags":[{"key":null}]}`,
		`{"filters":null}`, `{"filters":{"values":[null]}}`,
		`{"matrix":[null]}`, `{"matrix":[[1],[null]]}`,
		`{"labels":null}`, `{"labels":{"a":null}}`, `{"groups":{"a":[null]}}`,
	} {
		status, raw := postNull(t, app, "/null", body)
		assert.Equal(t, 400, status, "%s: %s", body, raw)
		assert.Contains(t, raw, "but got null", body)
	}
	status, _ := postNull(t, app, "/list", `[null]`)
	assert.Equal(t, 400, status)

	_, raw := postNull(t, app, "/null", `{"filters":{"values":[null]}}`)
	assert.Contains(t, raw, "invalid type for field 'values'")
}

func TestNullIsAllowedWhereNoTypeIsDeclared(t *testing.T) {
	app, _ := nullApp()

	for _, body := range []string{
		``, `{}`, `{"name":"null"}`,
		`{"free":null}`, `{"free":{"a":[null]}}`, `{"free_list":[null]}`, `{"free_map":{"a":null}}`,
		`{"raw":null}`, `{"raw":[null]}`,
		`{"unknown":null,"Hidden":null,"Page":null}`,
	} {
		status, raw := postNull(t, app, "/null", body)
		assert.Equal(t, 200, status, "%s: %s", body, raw)
	}
}

func TestNullableSpec(t *testing.T) {
	_, oapi := nullApp()
	schemas := oapi.GenerateOpenAPISpec()["components"].(map[string]any)["schemas"].(map[string]any)
	properties := func(name string) map[string]any {
		return schemas[name].(map[string]any)["properties"].(map[string]any)
	}

	for name, schema := range properties("nullInput") {
		assert.NotContains(t, schema, "nullable", name)
	}
	// A type that responses use too: a nil pointer is sent as null without omitempty.
	assert.NotContains(t, properties("nullShared")["omitted"], "nullable")
	assert.Contains(t, properties("nullShared")["sent"], "nullable")
	// A type of responses does not change.
	assert.Contains(t, properties("nullOutput")["pointer"], "nullable")
}
