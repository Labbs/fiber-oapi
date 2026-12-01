package fiberoapi

import (
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v3"
)

func statusOf(t *testing.T, app *fiber.App, path string) int {
	t.Helper()
	resp, err := app.Test(httptest.NewRequest("GET", path, nil))
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	defer resp.Body.Close()
	return resp.StatusCode
}

func TestSpecAndDocsToggles(t *testing.T) {
	cases := []struct {
		name     string
		cfg      []Config
		wantSpec bool
		wantDocs bool
	}{
		{name: "defaults serve spec and docs", cfg: nil, wantSpec: true, wantDocs: true},
		{
			name:     "spec only",
			cfg:      []Config{{EnableValidation: true, EnableOpenAPISpec: true, EnableOpenAPIDocs: false}},
			wantSpec: true,
		},
		{
			name:     "docs imply the spec the UI loads",
			cfg:      []Config{{EnableValidation: true, EnableOpenAPIDocs: true}},
			wantSpec: true,
			wantDocs: true,
		},
		{
			name: "both disabled",
			cfg:  []Config{{EnableValidation: true, EnableAuthorization: true}},
		},
		{
			name:     "metadata only keeps both enabled",
			cfg:      []Config{{OpenAPITitle: "X"}},
			wantSpec: true,
			wantDocs: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app := fiber.New()
			oapi := New(app, tc.cfg...)

			cfg := oapi.Config()
			if cfg.EnableOpenAPISpec != tc.wantSpec {
				t.Errorf("EnableOpenAPISpec = %v, want %v", cfg.EnableOpenAPISpec, tc.wantSpec)
			}
			if cfg.EnableOpenAPIDocs != tc.wantDocs {
				t.Errorf("EnableOpenAPIDocs = %v, want %v", cfg.EnableOpenAPIDocs, tc.wantDocs)
			}

			want := func(on bool) int {
				if on {
					return 200
				}
				return 404
			}
			for _, p := range []string{"/openapi.json", "/openapi.yaml"} {
				if got := statusOf(t, app, p); got != want(tc.wantSpec) {
					t.Errorf("GET %s = %d, want %d", p, got, want(tc.wantSpec))
				}
			}
			if got := statusOf(t, app, "/docs"); got != want(tc.wantDocs) {
				t.Errorf("GET /docs = %d, want %d", got, want(tc.wantDocs))
			}
		})
	}
}
