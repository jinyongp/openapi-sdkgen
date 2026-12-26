package sdkgen

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"openapi-sdkgen/internal/compiler/ir"
)

const referenceAliasTestLimit = 20 * time.Second

func writeReferenceAliasFiles(t *testing.T, files map[string]string) string {
	t.Helper()
	directory := t.TempDir()
	for name, data := range files {
		path := filepath.Join(directory, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return filepath.Join(directory, "openapi.yaml")
}

// compileReferenceAliasFiles fails instead of waiting when files that refer to
// each other block compilation.
func compileReferenceAliasFiles(t *testing.T, path string, options CompileOptions) (*ir.Document, error) {
	t.Helper()
	type outcome struct {
		document *ir.Document
		err      error
	}
	finished := make(chan outcome, 1)
	go func() {
		document, err := CompileFileWithOptions(path, options)
		finished <- outcome{document: document, err: err}
	}()
	select {
	case result := <-finished:
		return result.document, result.err
	case <-time.After(referenceAliasTestLimit):
		t.Fatalf("compilation did not finish within %s", referenceAliasTestLimit)
		return nil, nil
	}
}

func referenceAliasJSON(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func referenceAliasRoot(schema, components string) string {
	return `openapi: 3.1.2
info: {title: Aliases, version: "1"}
paths:
  /things:
    get:
      operationId: getThing
      responses:
        "200":
          description: OK
          content:
            application/json:
              schema: ` + schema + "\n" + components
}

func TestCompileFileKeepsAliasesBetweenFiles(t *testing.T) {
	const user = "type: object\nproperties: {id: {type: string}, orders: {type: array, items: {$ref: 'index.yaml#/Order'}}}\n"
	const order = "type: object\nproperties: {id: {type: string}, owner: {$ref: 'index.yaml#/User'}}\n"
	const index = "User: {$ref: user.yaml}\nOrder: {$ref: order.yaml}\n"
	const userSchema = `{"properties":{"id":{"type":"string"},"orders":{"items":{"$ref":"#/components/schemas/Order"},"type":"array"}},"type":"object"}`
	const orderSchema = `{"properties":{"id":{"type":"string"},"owner":{"$ref":"#/components/schemas/User"}},"type":"object"}`
	for _, test := range []struct {
		name     string
		files    map[string]string
		response string
		schemas  string
	}{
		{
			name: "alias names stay public",
			files: map[string]string{
				"openapi.yaml": referenceAliasRoot("{$ref: 's.yaml#/X'}", ""),
				"s.yaml":       "X: {$ref: 't.yaml#/Y'}\n",
				"t.yaml":       "Y: {type: string}\n",
			},
			response: "#/components/schemas/X",
			schemas:  `{"X":{"$ref":"#/components/schemas/Y"},"Y":{"type":"string"}}`,
		},
		{
			name: "target refers back through its alias",
			files: map[string]string{
				"openapi.yaml": referenceAliasRoot("{$ref: 's.yaml#/X'}", ""),
				"s.yaml":       "X: {$ref: 't.yaml#/Y'}\n",
				"t.yaml":       "Y: {type: object, properties: {next: {$ref: 's.yaml#/X'}}}\n",
			},
			response: "#/components/schemas/X",
			schemas:  `{"X":{"$ref":"#/components/schemas/Y"},"Y":{"properties":{"next":{"$ref":"#/components/schemas/X"}},"type":"object"}}`,
		},
		{
			name: "index file",
			files: map[string]string{
				"openapi.yaml": referenceAliasRoot("{$ref: 'index.yaml#/User'}", ""),
				"index.yaml":   index, "user.yaml": user, "order.yaml": order,
			},
			response: "#/components/schemas/User",
			schemas: `{"Order":{"$ref":"#/components/schemas/order"},"User":{"$ref":"#/components/schemas/user"},` +
				`"order":` + orderSchema + `,"user":` + userSchema + `}`,
		},
		{
			name: "files refer to each other through the root document",
			files: map[string]string{
				"openapi.yaml": referenceAliasRoot("{$ref: '#/components/schemas/User'}", "components:\n  schemas: {User: {$ref: user.yaml}, Order: {$ref: order.yaml}}\n"),
				"user.yaml":    strings.ReplaceAll(user, "index.yaml#/", "openapi.yaml#/components/schemas/"),
				"order.yaml":   strings.ReplaceAll(order, "index.yaml#/", "openapi.yaml#/components/schemas/"),
			},
			response: "#/components/schemas/User",
			schemas: `{"Order":{"$ref":"#/components/schemas/order"},"User":{"$ref":"#/components/schemas/user"},` +
				`"order":` + orderSchema + `,"user":` + userSchema + `}`,
		},
		{
			name: "taken names and nested folders",
			files: map[string]string{
				"openapi.yaml":      referenceAliasRoot("{$ref: 'models/index.yaml#/Thing'}", "components:\n  schemas: {Thing: {type: integer}}\n"),
				"models/index.yaml": "Thing: {$ref: 'parts/thing.yaml'}\n",
				"models/parts/thing.yaml": "type: object\n" +
					"properties: {self: {$ref: '../index.yaml#/Thing'}}\n",
			},
			response: "#/components/schemas/Thing__index",
			schemas: `{"Thing":{"type":"integer"},"Thing__index":{"$ref":"#/components/schemas/thing"},` +
				`"thing":{"properties":{"self":{"$ref":"#/components/schemas/Thing__index"}},"type":"object"}}`,
		},
		{
			name: "sibling keywords and discriminator mappings",
			files: map[string]string{
				"openapi.yaml": referenceAliasRoot("{oneOf: [{$ref: 's.yaml#/Cat'}], discriminator: {propertyName: kind, mapping: {cat: 's.yaml#/Cat'}}}", ""),
				"s.yaml":       "Cat: {$ref: '#/Animal', description: A cat}\nAnimal: {type: object, properties: {kind: {type: string}}}\n",
			},
			schemas: `{"Animal":{"properties":{"kind":{"type":"string"}},"type":"object"},"Cat":{"$ref":"#/components/schemas/Animal","description":"A cat"}}`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := writeReferenceAliasFiles(t, test.files)
			// Files are indexed concurrently, so one passing run proves little.
			for range 10 {
				document, err := compileReferenceAliasFiles(t, root, CompileOptions{})
				if err != nil {
					t.Fatal(err)
				}
				components, _ := document.Raw["components"].(map[string]any)
				if got := referenceAliasJSON(t, components["schemas"]); got != test.schemas {
					t.Fatalf("schemas =\n%s\nwant\n%s", got, test.schemas)
				}
				schema, _ := resolveLocalReference(document.Raw, "#/paths/~1things/get/responses/200/content/application~1json/schema")
				if test.response != "" && referenceAliasJSON(t, schema) != `{"$ref":"`+test.response+`"}` {
					t.Fatalf("response schema = %s", referenceAliasJSON(t, schema))
				}
				if test.response == "" && !strings.Contains(referenceAliasJSON(t, schema), `"mapping":{"cat":"#/components/schemas/Cat"}`) {
					t.Fatalf("response schema = %s", referenceAliasJSON(t, schema))
				}
			}
		})
	}
}

func TestCompileFileKeepsAliasesOfEveryComponentKind(t *testing.T) {
	root := writeReferenceAliasFiles(t, map[string]string{
		"openapi.yaml": `openapi: 3.1.2
info: {title: Aliases, version: "1"}
security: [{key: []}]
paths:
  /things:
    post:
      operationId: postThing
      parameters: [{$ref: 's.yaml#/Page'}]
      requestBody: {$ref: 's.yaml#/Input'}
      responses:
        "200": {$ref: 's.yaml#/Ok'}
components:
  securitySchemes: {key: {$ref: 's.yaml#/Key'}}
`,
		"s.yaml": `Page: {$ref: '#/Limit'}
Limit: {name: limit, in: query, schema: {type: integer}}
Input: {$ref: '#/Body'}
Body: {content: {application/json: {schema: {type: string}}}}
Ok: {$ref: '#/Done'}
Done: {description: Done, headers: {X-Trace: {$ref: '#/Trace'}}}
Trace: {$ref: '#/Id'}
Id: {schema: {type: string}}
Key: {$ref: '#/Header'}
Header: {type: apiKey, in: header, name: X-Key}
`,
	})
	document, err := compileReferenceAliasFiles(t, root, CompileOptions{})
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"headers":{"Id":{"schema":{"type":"string"}},"Trace":{"$ref":"#/components/headers/Id"}},` +
		`"parameters":{"Limit":{"in":"query","name":"limit","schema":{"type":"integer"}},"Page":{"$ref":"#/components/parameters/Limit"}},` +
		`"requestBodies":{"Body":{"content":{"application/json":{"schema":{"type":"string"}}}},"Input":{"$ref":"#/components/requestBodies/Body"}},` +
		`"responses":{"Done":{"description":"Done","headers":{"X-Trace":{"$ref":"#/components/headers/Trace"}}},"Ok":{"$ref":"#/components/responses/Done"}},` +
		`"securitySchemes":{"Header":{"in":"header","name":"X-Key","type":"apiKey"},"key":{"$ref":"#/components/securitySchemes/Header"}}}`
	if got := referenceAliasJSON(t, document.Raw["components"]); got != want {
		t.Fatalf("components =\n%s\nwant\n%s", got, want)
	}
}

func TestCompileFileRejectsReferencesWithoutContent(t *testing.T) {
	for _, test := range []struct {
		name  string
		files map[string]string
		want  string
	}{
		{
			name: "between files",
			files: map[string]string{
				"openapi.yaml": referenceAliasRoot("{$ref: 'a.yaml'}", ""),
				"a.yaml":       "$ref: b.yaml\n",
				"b.yaml":       "$ref: a.yaml\n",
			},
			want: "infinite circular reference detected: a.yaml -> b.yaml -> a.yaml",
		},
		{
			name: "through the root document",
			files: map[string]string{
				"openapi.yaml": referenceAliasRoot("{$ref: '#/components/schemas/A'}", "components:\n  schemas: {A: {$ref: 's.yaml#/A'}}\n"),
				"s.yaml":       "A: {$ref: 'openapi.yaml#/components/schemas/A'}\n",
			},
			want: "infinite circular reference detected: s.yaml#/A -> #/components/schemas/A -> s.yaml#/A",
		},
		{
			name: "missing target",
			files: map[string]string{
				"openapi.yaml": referenceAliasRoot("{$ref: 's.yaml#/A'}", ""),
				"s.yaml":       "A: {$ref: 't.yaml#/Missing'}\n",
				"t.yaml":       "Other: {type: string}\n",
			},
			want: `cannot resolve reference "t.yaml#/Missing" at s.yaml#/A`,
		},
		{
			name: "missing property target",
			files: map[string]string{
				"openapi.yaml": referenceAliasRoot("{$ref: 's.yaml#/A'}", ""),
				"s.yaml":       "A: {type: object, properties: {value: {$ref: '#/Missing'}}}\n",
			},
			want: `cannot resolve reference "#/Missing" at s.yaml#/A/properties/value`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := compileReferenceAliasFiles(t, writeReferenceAliasFiles(t, test.files), CompileOptions{})
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("error = %v, want %q", err, test.want)
			}
		})
	}
}

func TestCompileFileIgnoresUnusedInvalidReferences(t *testing.T) {
	_, err := compileReferenceAliasFiles(t, writeReferenceAliasFiles(t, map[string]string{
		"openapi.yaml": referenceAliasRoot("{$ref: 's.yaml#/Used'}", ""),
		"s.yaml": "Used: {type: object, properties: {id: {type: string}}}\n" +
			"Missing: {$ref: '#/Nowhere'}\nFirst: {$ref: '#/Second'}\nSecond: {$ref: '#/First'}\n",
	}), CompileOptions{})
	if err != nil {
		t.Fatal(err)
	}
}

func TestCompileFileFollowsRemoteAliases(t *testing.T) {
	remote := httptest.NewTLSServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/index.yaml":
			_, _ = response.Write([]byte("User: {$ref: user.yaml}\nOrder: {$ref: order.yaml}\n"))
		case "/user.yaml":
			_, _ = response.Write([]byte("type: object\nproperties: {order: {$ref: 'index.yaml#/Order'}}\n"))
		case "/order.yaml":
			_, _ = response.Write([]byte("type: object\nproperties: {owner: {$ref: 'index.yaml#/User'}}\n"))
		default:
			http.NotFound(response, request)
		}
	}))
	defer remote.Close()
	root := writeReferenceAliasFiles(t, map[string]string{
		"openapi.yaml": referenceAliasRoot("{$ref: '"+remote.URL+"/index.yaml#/User'}", ""),
	})
	document, err := compileReferenceAliasFiles(t, root, CompileOptions{
		RemoteRefAllowlist:    []string{remote.URL},
		UpdateRefLock:         true,
		remoteReferenceClient: remote.Client(),
		remoteReferenceLookup: func(context.Context, string) ([]net.IPAddr, error) {
			return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"schemas":{"User":{"$ref":"#/components/schemas/user"},` +
		`"order":{"properties":{"owner":{"$ref":"#/components/schemas/user"}},"type":"object"},` +
		`"user":{"properties":{"order":{"$ref":"#/components/schemas/order"}},"type":"object"}}}`
	if got := referenceAliasJSON(t, document.Raw["components"]); got != want {
		t.Fatalf("components =\n%s\nwant\n%s", got, want)
	}
}

func TestCompileFileHidesRemoteCredentialsInReferenceErrors(t *testing.T) {
	remote := httptest.NewTLSServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/a.yaml":
			_, _ = response.Write([]byte("Missing: {$ref: 'b.yaml?token=secret-b#/Nowhere'}\nCycle: {$ref: 'b.yaml?token=secret-b#/Cycle'}\n"))
		case "/b.yaml":
			_, _ = response.Write([]byte("Cycle: {$ref: 'a.yaml?token=secret-a#/Cycle'}\n"))
		default:
			http.NotFound(response, request)
		}
	}))
	defer remote.Close()
	for name, want := range map[string]string{
		"Missing": `cannot resolve reference "b.yaml#/Nowhere" at ` + remote.URL + `/a.yaml#/Missing`,
		"Cycle":   `infinite circular reference detected: ` + remote.URL + `/a.yaml#/Cycle -> ` + remote.URL + `/b.yaml#/Cycle -> `,
	} {
		t.Run(name, func(t *testing.T) {
			root := writeReferenceAliasFiles(t, map[string]string{
				"openapi.yaml": referenceAliasRoot("{$ref: '"+remote.URL+"/a.yaml?token=secret-a#/"+name+"'}", ""),
			})
			_, err := compileReferenceAliasFiles(t, root, CompileOptions{
				RemoteRefAllowlist:    []string{remote.URL},
				UpdateRefLock:         true,
				remoteReferenceClient: remote.Client(),
				remoteReferenceLookup: func(context.Context, string) ([]net.IPAddr, error) {
					return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
				},
			})
			if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "secret") {
				t.Fatalf("error = %v, want %q without tokens", err, want)
			}
		})
	}
}

// Following every path between these files would take longer than the limit.
func TestCompileFileVisitsSharedFilesOnce(t *testing.T) {
	t.Run("every file refers to every other", func(t *testing.T) {
		const count = 12
		files := map[string]string{"openapi.yaml": referenceAliasRoot("{$ref: f0.yaml}", "")}
		for file := range count {
			var properties strings.Builder
			for target := range count {
				fmt.Fprintf(&properties, "  p%d: {$ref: f%d.yaml}\n", target, target)
			}
			files[fmt.Sprintf("f%d.yaml", file)] = "type: object\nproperties:\n" + properties.String()
		}
		document, err := compileReferenceAliasFiles(t, writeReferenceAliasFiles(t, files), CompileOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if schemas := document.Raw["components"].(map[string]any)["schemas"].(map[string]any); len(schemas) != count {
			t.Fatalf("schemas = %d, want %d", len(schemas), count)
		}
	})
	t.Run("two references to each following file", func(t *testing.T) {
		const count = 40
		files := map[string]string{
			"openapi.yaml":                   referenceAliasRoot("{$ref: f0.yaml}", ""),
			fmt.Sprintf("f%d.yaml", count-1): "type: string\n",
		}
		for file := range count - 1 {
			files[fmt.Sprintf("f%d.yaml", file)] = fmt.Sprintf("type: object\nproperties: {a: {$ref: f%d.yaml}, b: {$ref: f%d.yaml}}\n", file+1, file+1)
		}
		document, err := compileReferenceAliasFiles(t, writeReferenceAliasFiles(t, files), CompileOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if schemas := document.Raw["components"].(map[string]any)["schemas"].(map[string]any); len(schemas) != count {
			t.Fatalf("schemas = %d, want %d", len(schemas), count)
		}
	})
}
