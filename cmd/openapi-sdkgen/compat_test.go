package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	compiler "openapi-sdkgen/internal/compiler"
)

const compatFixture = `{"openapi":"3.1.1","info":{"title":"Store","version":"1"},"paths":{
"/orders":{
"get":{"operationId":"listOrders","summary":"List orders.","parameters":[
{"name":"limit","in":"query","schema":{"type":"integer","maximum":100}},
{"name":"size","in":"query","schema":{"type":"string","enum":["s","m"]}}],
"responses":{"200":{"description":"ok","content":{"application/json":{"schema":{"$ref":"#/components/schemas/Order"}}}}}},
"post":{"operationId":"createOrder","requestBody":{"required":true,"content":{"application/json":{"schema":{"$ref":"#/components/schemas/Draft"}}}},
"responses":{"200":{"description":"ok","content":{"application/json":{"schema":{"$ref":"#/components/schemas/Order"}},"text/plain":{"schema":{"type":"string"}}}}}}},
"/health":{"get":{"operationId":"health","responses":{"204":{"description":"ok"}}}}},
"components":{"schemas":{
"Order":{"type":"object","required":["id","placedAt","state"],"properties":{
"id":{"type":"string","description":"Order identifier."},
"placedAt":{"type":"string"},"paidAt":{"type":["string","null"]},
"state":{"type":"string","enum":["open","closed"]}}},
"Draft":{"type":"object","required":["note"],"properties":{"note":{"type":"string"},"gift":{"type":"boolean"}}}}}}`

// compatResponseFixture covers streams, envelopes and error helpers.
const compatResponseFixture = `{"openapi":"3.2.0","info":{"title":"Jobs","version":"1"},"paths":{
"/events":{"get":{"operationId":"watchEvents","responses":{"200":{"description":"ok","content":{"text/event-stream":{"itemSchema":{"$ref":"#/components/schemas/Event"}}}}}}},
"/jobs":{"put":{"operationId":"saveJob","x-envelope":"data","responses":{
"200":{"description":"ok","content":{"application/json":{"schema":{"$ref":"#/components/schemas/Saved"}}}},
"201":{"description":"ok","content":{"application/json":{"schema":{"$ref":"#/components/schemas/Saved"}}}},
"409":{"description":"conflict","content":{"application/json":{"schema":{"$ref":"#/components/schemas/Conflict"}}}}}}}},
"components":{"schemas":{
"Event":{"type":"object","required":["data"],"properties":{"data":{"type":"string"},"id":{"type":"string"}}},
"Saved":{"type":"object","required":["data"],"properties":{"data":{"type":"object","required":["id"],"properties":{"id":{"type":"string"}}}}},
"Conflict":{"type":"object","required":["error"],"x-error-category":"state","properties":{"error":{"type":"object","required":["code"],"properties":{"code":{"type":"string","enum":["taken","closed"]}}}}}}}}`

func writeCompatDocuments(t *testing.T, replacements ...string) (string, string) {
	t.Helper()
	return writeEditedDocuments(t, compatFixture, replacements...)
}

func writeEditedDocuments(t *testing.T, fixture string, replacements ...string) (string, string) {
	t.Helper()
	candidate := fixture
	for index := 0; index < len(replacements); index += 2 {
		if strings.Count(candidate, replacements[index]) != 1 {
			t.Fatalf("replacement %q must match once", replacements[index])
		}
		candidate = strings.Replace(candidate, replacements[index], replacements[index+1], 1)
	}
	directory := t.TempDir()
	paths := [2]string{filepath.Join(directory, "old.json"), filepath.Join(directory, "new.json")}
	for index, content := range []string{fixture, candidate} {
		if err := os.WriteFile(paths[index], []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return paths[0], paths[1]
}

func runCompat(t *testing.T, args ...string) (compatReport, error) {
	t.Helper()
	output, _ := captureCLIOutput(t)
	err := run(append([]string{"compat", "--format", "json"}, args...))
	var report compatReport
	if output.Len() != 0 {
		if decodeErr := json.Unmarshal([]byte(output.String()), &report); decodeErr != nil {
			t.Fatalf("invalid report: %v\n%s", decodeErr, output.String())
		}
	}
	return report, err
}

func TestCompatClassifiesGeneratedDeclarations(t *testing.T) {
	for _, test := range []struct {
		name               string
		fixture            string
		edit               []string
		golang, typescript []string
	}{
		{name: "same document"},
		{name: "same responses", fixture: compatResponseFixture},
		{
			name:       "stream item field removed",
			fixture:    compatResponseFixture,
			edit:       []string{`,"id":{"type":"string"}}},` + "\n" + `"Saved"`, `}},` + "\n" + `"Saved"`},
			golang:     []string{`breaking field-removed:models.EventOutput.ID`},
			typescript: []string{`breaking field-removed:ComponentOutput<"Event">.id`},
		},
		{
			name:    "envelope of two responses removed",
			fixture: compatResponseFixture,
			edit:    []string{`"x-envelope":"data",`, ``},
			golang:  []string{`breaking signature-changed:SaveJobOutput.As200JSON`, `breaking signature-changed:SaveJobOutput.As201JSON`},
			typescript: []string{
				`breaking field-removed:PUT /jobs output(200 application/json).id`, `breaking field-removed:PUT /jobs output(201 application/json).id`,
				`compatible field-added:PUT /jobs output(200 application/json).data`, `compatible field-added:PUT /jobs output(201 application/json).data`,
			},
		},
		{
			name:    "error category changed",
			fixture: compatResponseFixture,
			edit:    []string{`"x-error-category":"state"`, `"x-error-category":"conflict"`},
			golang:  []string{`breaking value-removed:ServerErrorCategoryState`, `compatible value-added:ServerErrorCategoryConflict`},
			typescript: []string{
				`breaking value-removed:ServerErrorCodesByCategory["state"]("closed")`, `breaking value-removed:ServerErrorCodesByCategory["state"]("taken")`,
				`compatible value-added:ServerErrorCodesByCategory["conflict"]("closed")`, `compatible value-added:ServerErrorCodesByCategory["conflict"]("taken")`,
			},
		},
		{
			name:       "error code removed",
			fixture:    compatResponseFixture,
			edit:       []string{`"enum":["taken","closed"]`, `"enum":["taken"]`},
			golang:     []string{`breaking value-removed:ServerErrorClosedCode`, `breaking value-removed:models.ConflictOutputErrorCodeStringClosed`},
			typescript: []string{`breaking value-removed:ComponentOutput<"Conflict">.error.code("closed")`, `breaking field-removed:PUT /jobs error.details.closed`},
		},
		{
			name: "first credential required",
			edit: []string{
				`"operationId":"listOrders",`, `"operationId":"listOrders","security":[{"key":[]}],`,
				`"components":{`, `"components":{"securitySchemes":{"key":{"type":"apiKey","in":"header","name":"X-Key"}},`,
			},
			golang:     []string{`breaking security-changed:GET /orders`, `compatible method-added:ListOrdersCall.WithSecurityRequirement`},
			typescript: []string{`breaking security-changed:GET /orders`},
		},
		{
			// A new operation name must not hide the changes of its declarations.
			name: "operation renamed with other changes",
			edit: []string{`"operationId":"createOrder"`, `"operationId":"placeOrder"`, `,"text/plain":{"schema":{"type":"string"}}`, ``, `"gift":{"type":"boolean"}`, `"gift":{"type":"string"}`},
			golang: []string{
				`breaking signature-changed:CreateOrderCall.Do`, `breaking response-removed:CreateOrderRawResponse.As200Text`, `breaking signature-changed:Routes.PostOrders`,
				`breaking call-removed:api.Operations.CreateOrder()`, `breaking call-removed:api.Orders.Create()`, `breaking type-changed:models.DraftInput.Gift`,
			},
			typescript: []string{
				`breaking type-changed:ComponentInput<"Draft">.gift`, `breaking field-removed:POST /orders options.accept`, `breaking response-removed:POST /orders response(200 text/plain)`,
				`breaking call-removed:api.$operations.createOrder()`, `breaking call-removed:api.orders.create()`,
			},
		},
		{
			// Neither must a list around a model.
			name: "response became a list with another item",
			edit: []string{
				`"responses":{"200":{"description":"ok","content":{"application/json":{"schema":{"$ref":"#/components/schemas/Order"}},"text/plain":{"schema":{"type":"string"}}}}}`,
				`"responses":{"200":{"description":"ok","content":{"application/json":{"schema":{"type":"array","items":{"$ref":"#/components/schemas/Order"}}},"text/plain":{"schema":{"type":"string"}}}}}`,
				`"responses":{"200":{"description":"ok","content":{"application/json":{"schema":{"$ref":"#/components/schemas/Order"}}}}}}`, `"responses":{"204":{"description":"ok"}}}`,
				`"placedAt":{"type":"string"},`, ``, `"id","placedAt","state"`, `"id","state"`,
			},
			golang: []string{
				`breaking signature-changed:CreateOrderRawResponse.As200JSON`, `breaking signature-changed:ListOrdersCall.Do`, `breaking response-removed:ListOrdersRawResponse.As200JSON`,
				`breaking field-removed:models.OrderOutput.PlacedAt`, `compatible response-added:ListOrdersRawResponse.As204NoContent`,
			},
			typescript: []string{
				`breaking field-removed:ComponentOutput<"Order">.placedAt`, `breaking type-changed:GET /orders output`, `breaking response-removed:GET /orders response(200 application/json)`,
				`breaking type-changed:POST /orders response(200 application/json).data`, `compatible response-added:GET /orders response(204)`,
			},
		},
		{
			name:       "operation removed",
			edit:       []string{`,` + "\n" + `"/health":{"get":{"operationId":"health","responses":{"204":{"description":"ok"}}}}`, ``},
			golang:     []string{`breaking operation-removed:GET /health`},
			typescript: []string{`breaking operation-removed:GET /health`},
		},
		{
			name:       "operation added",
			edit:       []string{`"/health":{`, `"/ready":{"get":{"operationId":"ready","responses":{"204":{"description":"ok"}}}},"/health":{`},
			golang:     []string{`compatible operation-added:GET /ready`},
			typescript: []string{`compatible operation-added:GET /ready`},
		},
		{
			name:       "operation renamed",
			edit:       []string{`"operationId":"health"`, `"operationId":"ping"`},
			golang:     []string{`breaking signature-changed:Routes.GetHealth`, `breaking call-removed:api.Operations.Health()`},
			typescript: []string{`breaking call-removed:api.$operations.health()`},
		},
		{
			name:       "response field removed",
			edit:       []string{`"placedAt":{"type":"string"},`, ``, `"id","placedAt","state"`, `"id","state"`},
			golang:     []string{`breaking field-removed:models.OrderOutput.PlacedAt`},
			typescript: []string{`breaking field-removed:ComponentOutput<"Order">.placedAt`},
		},
		{
			name:       "response field added",
			edit:       []string{`"placedAt":{"type":"string"},`, `"placedAt":{"type":"string"},"total":{"type":"number"},`, `"id","placedAt"`, `"id","total","placedAt"`},
			golang:     []string{`compatible field-added:models.OrderOutput.Total`},
			typescript: []string{`compatible field-added:ComponentOutput<"Order">.total`},
		},
		{
			name:       "response field became optional",
			edit:       []string{`"id","placedAt","state"`, `"id","state"`},
			golang:     []string{`breaking field-became-optional:models.OrderOutput.PlacedAt`},
			typescript: []string{`breaking field-became-optional:ComponentOutput<"Order">.placedAt`},
		},
		{
			// Two fields share one replaced type, and each must be reported.
			name: "inline type replaced by a nullable component",
			edit: []string{
				`"placedAt":{"type":"string"},"paidAt":{"type":["string","null"]}`, `"placedAt":{"$ref":"#/components/schemas/Time"},"paidAt":{"$ref":"#/components/schemas/Time"}`,
				`"id":{"type":"string","description":"Order identifier."}`, `"id":{"$ref":"#/components/schemas/Time"}`,
				`"schemas":{`, `"schemas":{"Time":{"type":["string","null"]},`,
			},
			golang: []string{
				`breaking type-changed:models.OrderOutput.ID`, `breaking type-changed:models.OrderOutput.PaidAt`, `breaking type-changed:models.OrderOutput.PlacedAt`,
				`warning documentation-changed:models.OrderOutput.ID`,
			},
			// paidAt keeps the same structure, so TypeScript callers see no change.
			typescript: []string{
				`breaking became-nullable:ComponentOutput<"Order">.id`, `breaking became-nullable:ComponentOutput<"Order">.placedAt`,
				`warning documentation-changed:ComponentOutput<"Order">.id`,
			},
		},
		{
			name:       "response enum value added",
			edit:       []string{`"enum":["open","closed"]`, `"enum":["open","closed","late"]`},
			golang:     []string{`compatible value-added:models.OrderOutputStateStringLate`},
			typescript: []string{`breaking value-added:ComponentOutput<"Order">.state("late")`},
		},
		{
			name:       "response media type removed",
			edit:       []string{`,"text/plain":{"schema":{"type":"string"}}`, ``},
			golang:     []string{`breaking signature-changed:CreateOrderCall.Do`, `breaking response-removed:CreateOrderRawResponse.As200Text`},
			typescript: []string{`breaking field-removed:POST /orders options.accept`, `breaking response-removed:POST /orders response(200 text/plain)`},
		},
		{
			name:       "parameter type changed",
			edit:       []string{`{"type":"integer","maximum":100}`, `{"type":"string"}`},
			golang:     []string{`breaking type-changed:models.ListOrdersQuery.Limit`, `warning documentation-changed:models.ListOrdersQuery.Limit`},
			typescript: []string{`breaking type-changed:GET /orders input.query.limit`, `warning documentation-changed:GET /orders input.query.limit`},
		},
		{
			name:       "parameter constraint changed",
			edit:       []string{`"maximum":100`, `"maximum":50`},
			golang:     []string{`warning documentation-changed:models.ListOrdersQuery.Limit`},
			typescript: []string{`warning documentation-changed:GET /orders input.query.limit`},
		},
		{
			name:       "parameter enum value removed",
			edit:       []string{`"enum":["s","m"]`, `"enum":["s"]`},
			golang:     []string{`breaking value-removed:models.ListOrdersQuerySizeStringM`},
			typescript: []string{`breaking value-removed:GET /orders input.query.size("m")`},
		},
		{
			name:       "parameter enum value added",
			edit:       []string{`"enum":["s","m"]`, `"enum":["s","m","l"]`},
			golang:     []string{`compatible value-added:models.ListOrdersQuerySizeStringL`},
			typescript: []string{`compatible value-added:GET /orders input.query.size("l")`},
		},
		{
			name:       "optional parameter added",
			edit:       []string{`{"name":"size"`, `{"name":"page","in":"query","schema":{"type":"string"}},{"name":"size"`},
			golang:     []string{`compatible field-added:models.ListOrdersQuery.Page`},
			typescript: []string{`compatible field-added:GET /orders input.query.page`},
		},
		{
			name: "required parameter added",
			edit: []string{`{"name":"size"`, `{"name":"page","in":"query","required":true,"schema":{"type":"string"}},{"name":"size"`},
			golang: []string{
				`breaking signature-changed:Operations.ListOrders`, `breaking field-became-required:models.ListOrdersInput.Query`, `breaking field-added:models.ListOrdersQuery.Page`,
			},
			typescript: []string{`breaking field-added:GET /orders input.query.page`},
		},
		{
			name:       "request field became required",
			edit:       []string{`"required":["note"]`, `"required":["note","gift"]`},
			golang:     []string{`breaking field-became-required:models.DraftInput.Gift`},
			typescript: []string{`breaking field-became-required:ComponentInput<"Draft">.gift`},
		},
		{
			name:       "optional request field added",
			edit:       []string{`"gift":{"type":"boolean"}`, `"gift":{"type":"boolean"},"coupon":{"type":"string"}`},
			golang:     []string{`compatible field-added:models.DraftInput.Coupon`},
			typescript: []string{`compatible field-added:ComponentInput<"Draft">.coupon`},
		},
		{
			name:       "descriptions removed",
			edit:       []string{`"summary":"List orders.",`, ``, `,"description":"Order identifier."`, ``},
			golang:     []string{`warning documentation-changed:Operations.ListOrders`, `warning documentation-changed:models.OrderOutput.ID`},
			typescript: []string{`warning documentation-changed:ComponentOutput<"Order">.id`, `warning documentation-changed:GET /orders`},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			baseline, candidate := writeEditedDocuments(t, cmp.Or(test.fixture, compatFixture), test.edit...)
			for target, expected := range map[string][]string{"golang": test.golang, "typescript": test.typescript} {
				report, err := runCompat(t, "--baseline", baseline, "--input", candidate, "--target", target)
				var changes []string
				breaking := false
				for _, change := range report.Changes {
					changes = append(changes, string(change.Class)+" "+change.ID)
					breaking = breaking || change.Class == "breaking"
					if len(change.Operations) == 0 {
						t.Errorf("%s: %s names no operation", target, change.ID)
					}
					if change.Baseline == change.Candidate {
						t.Errorf("%s: %s shows the same declaration twice: %q", target, change.ID, change.Baseline)
					}
				}
				if !slices.Equal(changes, expected) {
					t.Errorf("%s changes:\n%s\nwant:\n%s", target, strings.Join(changes, "\n"), strings.Join(expected, "\n"))
				}
				if errors.Is(err, errReportedChanges) != breaking || err != nil && !breaking {
					t.Errorf("%s: error = %v with breaking = %v", target, err, breaking)
				}
			}
		})
	}
}

func TestCompatFindsNoChangeInTheSameDocument(t *testing.T) {
	fixtures, err := filepath.Glob(filepath.Join("..", "..", "test", "typescript", "fixtures", "*.openapi.json"))
	if err != nil || len(fixtures) == 0 {
		t.Fatalf("fixtures = %v, %v", fixtures, err)
	}
	for _, fixture := range fixtures {
		name := strings.TrimSuffix(filepath.Base(fixture), ".openapi.json")
		if name == "diagnostics" {
			continue // This document checks that generation is refused.
		}
		for _, target := range []string{"golang", "typescript"} {
			report, err := runCompat(t, "--baseline", fixture, "--input", fixture, "--target", target, "--with", "server")
			if err != nil || len(report.Changes) != 0 || report.Target != target {
				t.Errorf("%s %s: %v, %#v", target, name, err, report.Changes)
			}
		}
	}
}

func TestCompatUsesTheAddonsOfGeneration(t *testing.T) {
	const inbound = `"webhooks":{"placed":{"post":{"requestBody":{"content":{"application/json":{"schema":{"type":"string"}}}},"responses":{"204":{"description":"ok"}}}}},"components":{`
	directory := t.TempDir()
	write := func(name, content string) string {
		path := filepath.Join(directory, name)
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	content := strings.Replace(compatFixture, `"components":{`, inbound, 1)
	document := write("api.json", content)
	callback := write("callback.json", strings.Replace(content, `"operationId":"health",`, `"operationId":"health","callbacks":{"done":{"{$request.query.url}":{"post":{"responses":{"204":{"description":"ok"}}}}}},`, 1))
	handlers := `{"openapi":"3.1.0","info":{"title":"t","version":"1"},"paths":{},` + inbound + `}}`
	onlyHandlers, changedHandlers := write("handlers.json", handlers), write("changed-handlers.json", strings.Replace(handlers, `"type":"string"`, `"type":"integer"`, 1))
	removed := write("removed.json", strings.Replace(content, `"/health":{"get":{"operationId":"health"`, `"/status":{"get":{"operationId":"status"`, 1))
	for _, target := range []string{"golang", "typescript"} {
		config := write(target+".toml", "source = 'api.json'\ntarget = '"+target+"'\naddons = ['server']\n[selection]\nroutes = ['GET /health']\n")
		report, err := runCompat(t, "--config", config, "--baseline", document)
		if err != nil || len(report.Changes) != 0 || !slices.Equal(report.NotCompared, []string{"webhooks"}) {
			t.Errorf("%s configuration: %v, %#v", target, err, report)
		}
		report, err = runCompat(t, "--baseline", document, "--input", callback, "--target", target, "--with", "server")
		if err != nil || len(report.Changes) != 0 || !slices.Equal(report.NotCompared, []string{"callbacks", "webhooks"}) {
			t.Errorf("%s flag: %v, %#v", target, err, report)
		}
		report, err = runCompat(t, "--baseline", onlyHandlers, "--input", changedHandlers, "--target", target, "--with", "server")
		if err != nil || len(report.Changes) != 0 || !slices.Equal(report.NotCompared, []string{"webhooks"}) {
			t.Errorf("%s without operations: %v, %#v", target, err, report)
		}
		report, err = runCompat(t, "--config", config, "--baseline", document, "--input", removed)
		if !errors.Is(err, errReportedChanges) || len(report.Changes) != 1 || report.Changes[0].ID != "operation-removed:GET /health" || !slices.Equal(report.NotCompared, []string{"webhooks"}) {
			t.Errorf("%s removed route: %v, %#v", target, err, report)
		}
		// Without the add-on, generation refuses these documents too.
		if _, err = runCompat(t, "--baseline", document, "--input", document, "--target", target); err == nil {
			t.Errorf("%s compared a document that cannot be generated", target)
		}
		output, _ := captureCLIOutput(t)
		if err := run([]string{"compat", "--config", config, "--baseline", document}); err != nil || output.String() != "Not compared: webhooks of the server add-on\n0 breaking, 0 acknowledged, 0 warning, 0 compatible\n" {
			t.Errorf("%s text = %q, %v", target, output, err)
		}
	}
	if _, err := runCompat(t, "--baseline", document, "--input", document, "--target", "golang", "--with", "worker"); err == nil || !strings.Contains(err.Error(), "unsupported SDK add-on") {
		t.Errorf("unknown add-on: %v", err)
	}
}

func TestCompatAcknowledgesSingleChanges(t *testing.T) {
	baseline, candidate := writeCompatDocuments(t, `"enum":["s","m"]`, `"enum":["s"]`, `{"type":"integer","maximum":100}`, `{"type":"string","maximum":100}`)
	args := []string{"--baseline", baseline, "--input", candidate, "--target", "golang", "--acknowledge", "type-changed:models.ListOrdersQuery.Limit", "--acknowledge", "field-removed:models.Gone"}
	report, err := runCompat(t, args...)
	if !errors.Is(err, errReportedChanges) || report.Summary != (compatSummary{Breaking: 1, Acknowledged: 1}) || !slices.Equal(report.UnusedAcknowledgements, []string{"field-removed:models.Gone"}) {
		t.Fatalf("report = %#v, %v", report, err)
	}
	report, err = runCompat(t, append(args, "--acknowledge", "value-removed:models.ListOrdersQuerySizeStringM")...)
	if err != nil || report.Summary != (compatSummary{Acknowledged: 2}) || len(report.Changes) != 2 {
		t.Fatalf("report = %#v, %v", report, err)
	}
}

func TestCompatTextReport(t *testing.T) {
	baseline, candidate := writeCompatDocuments(t, `"placedAt":{"type":"string"}`, `"placedAt":{"type":"number"}`)
	output, _ := captureCLIOutput(t)
	err := run([]string{"compat", "--baseline", baseline, "--input", candidate, "--target", "typescript"})
	expected := "BREAKING type-changed:ComponentOutput<\"Order\">.placedAt\n" +
		"  GET /orders (listOrders), POST /orders (createOrder)\n" +
		"  - string\n  + number\n\n" +
		"1 breaking, 0 acknowledged, 0 warning, 0 compatible\n"
	if !errors.Is(err, errReportedChanges) || output.String() != expected {
		t.Fatalf("output = %s, error = %v", output.String(), err)
	}
}

func TestCompatSelection(t *testing.T) {
	health := `"/health":{"get":{"operationId":"health"`
	moved := []string{health, `"/status":{"get":{"operationId":"health"`, `"placedAt":{"type":"string"}`, `"placedAt":{"type":"number"}`}
	for _, test := range []struct {
		name     string
		edit     []string
		flags    []string
		expected []string
	}{
		{"unselected changes are ignored", moved, []string{"--route", "POST /orders"}, []string{"type-changed:models.OrderOutput.PlacedAt"}},
		{"a moved operation is followed by its ID", moved, []string{"--route", "GET /health"}, []string{"call-removed:api.Health.Get()", "call-removed:api.Routes.GetHealth()"}},
		{"a renamed operation is followed by its route", []string{`"operationId":"health"`, `"operationId":"ping"`}, []string{"--operation", "health"}, []string{"signature-changed:Routes.GetHealth", "call-removed:api.Operations.Health()"}},
		{"a removed operation is a change", []string{`,` + "\n" + health + `,"responses":{"204":{"description":"ok"}}}}`, ``}, []string{"--operation", "health"}, []string{"operation-removed:GET /health"}},
		{"an added operation is a change", []string{health, `"/ready":{"get":{"operationId":"ready","responses":{"204":{"description":"ok"}}}},` + health}, []string{"--operation", "ready"}, []string{"operation-added:GET /ready"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			baseline, candidate := writeCompatDocuments(t, test.edit...)
			report, err := runCompat(t, append([]string{"--baseline", baseline, "--input", candidate, "--target", "golang"}, test.flags...)...)
			if err != nil && !errors.Is(err, errReportedChanges) {
				t.Fatal(err)
			}
			var changes []string
			for _, change := range report.Changes {
				changes = append(changes, change.ID)
			}
			if !slices.Equal(changes, test.expected) {
				t.Fatalf("changes = %q", changes)
			}
		})
	}

	baseline, candidate := writeCompatDocuments(t)
	if _, err := runCompat(t, "--baseline", baseline, "--input", candidate, "--target", "golang", "--operation", "absent"); err == nil || !strings.Contains(err.Error(), `neither document declares operationId "absent"`) {
		t.Fatalf("unknown selection error = %v", err)
	}
}

func TestCompatConfigurationSelectsNamedClients(t *testing.T) {
	baseline, candidate := writeCompatDocuments(t, `"note":{"type":"string"}`, `"note":{"type":"number"}`, `"placedAt":{"type":"string"}`, `"placedAt":{"type":"number"}`)
	config := filepath.Join(filepath.Dir(candidate), "sdkgen.toml")
	if err := os.WriteFile(config, []byte("source = \"new.json\"\ntarget = \"typescript\"\n[clients.probe.selection]\noperations = [\"health\"]\n"), 0600); err != nil {
		t.Fatal(err)
	}
	report, err := runCompat(t, "--baseline", baseline, "--config", config)
	if err != nil || len(report.Changes) != 0 || report.Target != "typescript" {
		t.Fatalf("report = %#v, %v", report, err)
	}
	report, err = runCompat(t, "--baseline", baseline, "--config", config, "--operation", "listOrders")
	if !errors.Is(err, errReportedChanges) || len(report.Changes) != 1 {
		t.Fatalf("report = %#v, %v", report, err)
	}
}

func TestCompatReadsOneDocumentFromStandardInput(t *testing.T) {
	baseline, candidate := writeCompatDocuments(t)
	for _, args := range [][]string{{"--baseline", "-", "--input", candidate}, {"--baseline", baseline, "--input", "-"}} {
		previous := standardInput
		standardInput = strings.NewReader(compatFixture)
		report, err := runCompat(t, append(args, "--target", "golang")...)
		standardInput = previous
		if err != nil || len(report.Changes) != 0 {
			t.Fatalf("%v: %#v, %v", args, report, err)
		}
	}
	if _, err := runCompat(t, "--baseline", "-", "--input", "-", "--target", "golang"); err == nil || !strings.Contains(err.Error(), "only one of --baseline and --input") {
		t.Fatalf("two standard inputs = %v", err)
	}
}

// Only the Go target generates an SDK from a document without operations.
func TestCompatComparesGoModelsWithoutOperations(t *testing.T) {
	directory := t.TempDir()
	paths := make([]string, 2)
	for index, components := range []string{
		// Name becomes another name of Label, and ParseMode shares the prefix of
		// the generated decoders. Only a request needs the new field of input.
		`"Gone":{"type":"boolean"},"Item":{"type":"object","properties":{"id":{"type":"string"}}},"Label":{"type":"object","required":["text"],"properties":{"text":{"type":"string"}}},` +
			`"Name":{"type":"object","required":["text"],"properties":{"text":{"type":"string"}}},"ParseMode":{"enum":["a",1,2]},` +
			`"Run":{"type":"object","properties":{"input":{"type":"object","readOnly":true,"required":["a"],"properties":{"a":{"type":"string"}}}}}`,
		`"Item":{"type":"object","properties":{"id":{"type":"number"}}},"Label":{"type":"object","required":["text"],"properties":{"text":{"type":"string"}}},` +
			`"Name":{"$ref":"#/components/schemas/Label"},"ParseMode":{"enum":["a",1]},` +
			`"Run":{"type":"object","properties":{"input":{"type":"object","readOnly":true,"required":["a","b"],"properties":{"a":{"type":"string"},"b":{"type":"string"}}}}}`,
	} {
		paths[index] = filepath.Join(directory, []string{"old.json", "new.json"}[index])
		document := `{"openapi":"3.1.1","info":{"title":"Models","version":"1"},"components":{"schemas":{` + components + `}}}`
		if err := os.WriteFile(paths[index], []byte(document), 0600); err != nil {
			t.Fatal(err)
		}
	}
	report, err := runCompat(t, "--baseline", paths[0], "--input", paths[1], "--target", "golang")
	var changes []string
	for _, change := range report.Changes {
		changes = append(changes, change.ID)
	}
	expected := []string{
		"type-removed:models.GoneInput", "type-removed:models.GoneOutput", "type-changed:models.ItemInput.ID", "type-changed:models.ItemInputID", "type-changed:models.ItemOutput.ID", "type-changed:models.ItemOutputID",
		"type-removed:models.NameInputText", "type-removed:models.NameOutputText", "value-removed:models.ParseModeInputNumber2", "value-removed:models.ParseModeOutputNumber2", "field-added:models.RunOutputInput.B",
	}
	if !errors.Is(err, errReportedChanges) || !slices.Equal(changes, expected) {
		t.Fatalf("changes = %q, %v", changes, err)
	}
}

func TestCompatSendsHTTPSettingsToOneOrigin(t *testing.T) {
	stop := errors.New("stop after compilation")
	for _, test := range []struct {
		name, baseline, input, base string
		expected                    []bool
		message                     string
	}{
		{name: "remote baseline", baseline: "https://api.example.com/openapi.json", input: "new.json", expected: []bool{true, false}},
		{name: "remote input", baseline: "old.json", input: "https://api.example.com/openapi.json", expected: []bool{false, true}},
		{name: "one origin", baseline: "https://api.example.com/v1.json", input: "https://API.example.com/v2.json", expected: []bool{true, true}},
		{name: "stdin with a remote base", baseline: "-", input: "new.json", base: "https://api.example.com/", expected: []bool{true, false}},
		{name: "two origins", baseline: "https://old.example.net/openapi.json", input: "https://api.example.com/openapi.json", message: "need both documents on one origin"},
		{name: "two origins through stdin", baseline: "-", input: "https://api.example.com/openapi.json", base: "https://old.example.net/", message: "need both documents on one origin"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var received []bool
			runtime := defaultGenerationRuntime
			runtime.compile = func(source string, options compiler.CompileOptions) (compiler.Result, error) {
				received = append(received, len(options.HTTPHeaderEnv) == 1 && options.TLSCAFile == "ca.pem")
				if len(received) == 2 {
					return compiler.Result{}, stop
				}
				return compiler.Result{}, nil
			}
			registries, err := newCLIRegistries()
			if err != nil {
				t.Fatal(err)
			}
			args := []string{"--baseline", test.baseline, "--input", test.input, "--target", "golang", "--http-header-env", "Authorization=TOKEN", "--tls-ca-file", "ca.pem"}
			if test.base != "" {
				args = append(args, "--input-base", test.base)
			}
			err = compatWithRegistries(args, runtime, registries)
			if test.message != "" {
				if err == nil || !strings.Contains(err.Error(), test.message) || len(received) != 0 {
					t.Fatalf("error = %v, compiled %d documents", err, len(received))
				}
				return
			}
			if !errors.Is(err, stop) || !slices.Equal(received, test.expected) {
				t.Fatalf("settings = %v, error = %v", received, err)
			}
		})
	}
}

func TestCompatUsageErrors(t *testing.T) {
	baseline, candidate := writeCompatDocuments(t)
	for _, test := range []struct {
		args    []string
		message string
	}{
		{[]string{"--input", candidate, "--target", "golang"}, "--baseline, --input and --target are required"},
		{[]string{"--baseline", baseline, "--input", candidate, "--target", "golang", "--format", "yaml"}, `unsupported --format "yaml"`},
		{[]string{"--baseline", baseline, "--input", candidate, "--target", "golang", "extra"}, "unexpected positional arguments"},
		{[]string{"--baseline", baseline, "--input", candidate, "--target", "golang", "--output", "generated"}, "output"},
	} {
		if _, err := runCompat(t, test.args...); err == nil || !strings.Contains(err.Error(), test.message) || !strings.Contains(err.Error(), "compat --help") {
			t.Errorf("%v: %v", test.args, err)
		}
	}
	output, _ := captureCLIOutput(t)
	if err := run([]string{"compat", "--help"}); err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{"--baseline <source>", "--acknowledge <id>", "--format <format>"} {
		if !strings.Contains(output.String(), expected) {
			t.Errorf("help misses %q:\n%s", expected, output.String())
		}
	}
}
