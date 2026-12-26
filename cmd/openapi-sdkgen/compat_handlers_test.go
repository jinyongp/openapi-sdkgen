package main

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// compatHandlerFixture declares a webhook, a callback and a reusable callback.
// The operation reads the same schema as the webhook.
const compatHandlerFixture = `{"openapi":"3.1.1","info":{"title":"Handlers","version":"1"},"paths":{
"/jobs":{"post":{"operationId":"createJob","requestBody":{"content":{"application/json":{"schema":{"$ref":"#/components/schemas/Shared"}}}},"responses":{"204":{"description":"ok"}},
"callbacks":{"done":{"{$request.query.url}":{"post":{
"requestBody":{"required":true,"content":{"application/json":{"schema":{"type":"object","properties":{"result":{"type":"object","properties":{"state":{"type":"string"}}}}}}}},
"responses":{"200":{"description":"ok","content":{"application/json":{"schema":{"$ref":"#/components/schemas/Ack"}}}}}}}}}}}},
"webhooks":{
"itemCreated":{"post":{"operationId":"receiveItem","summary":"Receives an item.",
"parameters":[{"name":"X-Event","in":"header","required":true,"schema":{"type":"string"}},{"name":"page","in":"query","schema":{"type":"integer"}}],
"requestBody":{"required":true,"content":{"application/json":{"schema":{"$ref":"#/components/schemas/Item"}}}},
"responses":{"200":{"description":"ok","content":{"application/json":{"schema":{"$ref":"#/components/schemas/Reply"}}}},"404":{"description":"unknown"}}}},
"ping":{"post":{"responses":{"204":{"description":"ok"}}}}},
"components":{"securitySchemes":{"key":{"type":"apiKey","in":"header","name":"X-Key"}},
"callbacks":{"Progress":{"{$request.query.progress}":{"post":{"requestBody":{"required":true,"content":{"application/json":{"schema":{"type":"integer"}}}},"responses":{"204":{"description":"ok"}}}}}},
"schemas":{
"Shared":{"type":"object","properties":{"note":{"type":"string"}}},
"Item":{"type":"object","required":["itemId"],"properties":{"itemId":{"type":"string"},"kind":{"type":"string","enum":["a","b"]},"shared":{"$ref":"#/components/schemas/Shared"}}},
"Reply":{"type":"object","required":["ok"],"properties":{"ok":{"type":"boolean"},"shared":{"$ref":"#/components/schemas/Shared"}}},
"Ack":{"type":"object","properties":{"seen":{"type":"boolean"}}}}}}`

const (
	itemCreatedRoute = "#/webhooks/itemCreated/post"
	jobDoneRoute     = "#/paths/~1jobs/post/callbacks/done/{$request.query.url}/post"
)

func TestCompatComparesHandlers(t *testing.T) {
	const itemBody = `"requestBody":{"required":true,"content":{"application/json":{"schema":{"$ref":"#/components/schemas/Item"}}}},`
	for _, test := range []struct {
		name               string
		edit               []string
		golang, typescript []string
	}{
		{name: "same document"},
		{
			name:       "input field renamed",
			edit:       []string{`"required":["itemId"],"properties":{"itemId"`, `"required":["recordId"],"properties":{"recordId"`},
			golang:     []string{`breaking field-removed:models.ItemInput.ItemID`, `compatible field-added:models.ItemInput.RecordID`},
			typescript: []string{`breaking field-removed:ComponentInput<"Item">.itemId`, `compatible field-added:ComponentInput<"Item">.recordId`},
		},
		{
			name:       "input field became optional",
			edit:       []string{`"required":["itemId"],`, ``},
			golang:     []string{`breaking field-became-optional:models.ItemInput.ItemID`},
			typescript: []string{`breaking field-became-optional:ComponentInput<"Item">.itemId`},
		},
		{
			// Go switches do not have to cover every value.
			name:       "input value added",
			edit:       []string{`["a","b"]`, `["a","b","c"]`},
			golang:     []string{`compatible value-added:models.ItemInputKindStringC`},
			typescript: []string{`breaking value-added:ComponentInput<"Item">.kind("c")`},
		},
		{
			name:       "required response field added",
			edit:       []string{`"required":["ok"],"properties":{`, `"required":["ok","count"],"properties":{"count":{"type":"integer"},`},
			golang:     []string{`breaking field-added:models.ReplyOutput.Count`},
			typescript: []string{`breaking field-added:ComponentOutput<"Reply">.count`},
		},
		{
			name:       "optional response field added",
			edit:       []string{`"required":["ok"],"properties":{`, `"required":["ok"],"properties":{"count":{"type":"integer"},`},
			golang:     []string{`compatible field-added:models.ReplyOutput.Count`},
			typescript: []string{`compatible field-added:ComponentOutput<"Reply">.count`},
		},
		{
			// The operation sends this schema, while the webhook receives it and
			// also returns it.
			name:       "field of a shared schema became required",
			edit:       []string{`"Shared":{"type":"object",`, `"Shared":{"type":"object","required":["note"],`},
			golang:     []string{`breaking field-became-required:models.SharedInput.Note`, `breaking field-became-required:models.SharedOutput.Note`},
			typescript: []string{`breaking field-became-required:ComponentInput<"Shared">.note`, `breaking field-became-required:ComponentOutput<"Shared">.note`},
		},
		{
			name:       "parameters changed",
			edit:       []string{`"in":"header","required":true`, `"in":"header"`, `"in":"query","schema":{"type":"integer"}`, `"in":"query","schema":{"type":"string"}`},
			golang:     []string{`breaking field-became-optional:models.WebhookItemCreatedPostHeader.XEvent`, `breaking type-changed:models.WebhookItemCreatedPostQuery.Page`, `breaking field-became-optional:webhooks.ItemCreatedPostInput.Header`},
			typescript: []string{`breaking field-became-optional:` + itemCreatedRoute + ` context.params.headerParams["X-Event"]`, `breaking type-changed:` + itemCreatedRoute + ` context.params.query.page`},
		},
		{
			name:       "body became optional",
			edit:       []string{itemBody, `"requestBody":{"content":{"application/json":{"schema":{"$ref":"#/components/schemas/Item"}}}},`},
			golang:     []string{`breaking field-became-optional:webhooks.ItemCreatedPostInput.Body`},
			typescript: []string{`breaking field-became-optional:` + itemCreatedRoute + ` context.body`},
		},
		{
			name:       "body added",
			edit:       []string{`"ping":{"post":{`, `"ping":{"post":{"requestBody":{"required":true,"content":{"application/json":{"schema":{"type":"string"}}}},`},
			golang:     []string{`compatible field-added:webhooks.PingPostInput.Body`},
			typescript: []string{`compatible field-added:#/webhooks/ping/post context.body`},
		},
		{
			name:       "response replaced",
			edit:       []string{`"404":{"description":"unknown"}`, `"409":{"description":"conflict"}`},
			golang:     []string{`breaking response-removed:webhooks.NewItemCreatedPost404NoContentResponse`, `compatible response-added:webhooks.NewItemCreatedPost409NoContentResponse`},
			typescript: []string{`breaking response-removed:` + itemCreatedRoute + ` response(404)`, `compatible response-added:` + itemCreatedRoute + ` response(409)`},
		},
		{
			// TypeScript handlers can still return the status, while Go code calls
			// a constructor that no longer exists.
			name:       "response covered by the default response",
			edit:       []string{`"404":{"description":"unknown"}`, `"default":{"description":"unknown"}`},
			golang:     []string{`breaking response-removed:webhooks.NewItemCreatedPost404NoContentResponse`, `compatible response-added:webhooks.NewItemCreatedPostDefaultNoContentResponse`},
			typescript: []string{`compatible response-removed:` + itemCreatedRoute + ` response(404)`, `compatible response-added:` + itemCreatedRoute + ` response(default)`},
		},
		{
			// Without declared responses, a TypeScript handler can return any one.
			name:       "responses no longer declared",
			edit:       []string{`"ping":{"post":{"responses":{"204":{"description":"ok"}}}}`, `"ping":{"post":{}}`},
			golang:     []string{`breaking response-removed:webhooks.NewPingPost204NoContentResponse`},
			typescript: []string{`compatible type-changed:#/webhooks/ping/post response`},
		},
		{
			name:       "credential required",
			edit:       []string{`"operationId":"receiveItem",`, `"operationId":"receiveItem","security":[{"key":[]}],`},
			golang:     []string{`breaking security-changed:` + itemCreatedRoute},
			typescript: []string{`breaking security-changed:` + itemCreatedRoute},
		},
		{
			name: "optional credential added",
			edit: []string{`"operationId":"receiveItem",`, `"operationId":"receiveItem","security":[{"key":[]},{}],`},
		},
		{
			// TypeScript declarations carry no text for a handler.
			name:   "handler deprecated",
			edit:   []string{`"operationId":"receiveItem",`, `"operationId":"receiveItem","deprecated":true,`},
			golang: []string{`warning documentation-changed:webhooks.NewItemCreatedPostHandler`},
		},
		{
			name:       "webhook removed",
			edit:       []string{`},` + "\n" + `"ping":{"post":{"responses":{"204":{"description":"ok"}}}}}`, `}}`},
			golang:     []string{`breaking operation-removed:#/webhooks/ping/post`},
			typescript: []string{`breaking operation-removed:#/webhooks/ping/post`},
		},
		{
			// The operation ID identifies the renamed webhook, and its new name
			// does not hide the other change.
			name:       "webhook renamed with another change",
			edit:       []string{`"itemCreated"`, `"itemMade"`, `"in":"query","schema":{"type":"integer"}`, `"in":"query","schema":{"type":"string"}`},
			golang:     []string{`breaking type-changed:models.WebhookItemCreatedPostQuery.Page`, `breaking call-removed:webhooks.NewItemCreatedPostHandler`},
			typescript: []string{`breaking type-changed:` + itemCreatedRoute + ` context.params.query.page`, `breaking call-removed:Webhooks["itemCreated"]["POST"]`},
		},
		{
			name:       "callback changed",
			edit:       []string{`"state":{"type":"string"}`, `"state":{"type":"boolean"}`, `"seen":{"type":"boolean"}`, `"seen":{"type":"string"}`},
			golang:     []string{`breaking type-changed:models.AckOutput.Seen`, `breaking type-changed:models.CallbackCreateJobDonePostBodyResult.State`},
			typescript: []string{`breaking type-changed:` + jobDoneRoute + ` context.body.result.state`, `breaking type-changed:ComponentOutput<"Ack">.seen`},
		},
		{
			// Go names a callback without its URL expression.
			name:       "callback expression changed",
			edit:       []string{`{$request.query.url}`, `{$request.query.callback}`},
			typescript: []string{`breaking operation-removed:` + jobDoneRoute, `compatible operation-added:#/paths/~1jobs/post/callbacks/done/{$request.query.callback}/post`},
		},
		{
			name:       "reusable callback changed",
			edit:       []string{`"schema":{"type":"integer"}}}},"responses":{"204"`, `"schema":{"type":"string"}}}},"responses":{"204"`},
			golang:     []string{`breaking type-changed:models.CallbackComponentProgressPostBody`},
			typescript: []string{`breaking type-changed:#/components/callbacks/Progress/{$request.query.progress}/post context.body`},
		},
		{
			// The callbacks stay with their operation.
			name:   "operation of a callback moved",
			edit:   []string{`"/jobs"`, `"/tasks"`, `"state":{"type":"string"}`, `"state":{"type":"boolean"}`},
			golang: []string{`breaking call-removed:api.Jobs.Create()`, `breaking call-removed:api.Routes.PostJobs()`, `breaking type-changed:models.CallbackCreateJobDonePostBodyResult.State`},
			typescript: []string{
				`breaking type-changed:` + jobDoneRoute + ` context.body.result.state`, `breaking call-removed:RouteCallbacks["POST /jobs"]["done"]["{$request.query.url}"]["POST"]`,
				`breaking call-removed:api.$routes["POST /jobs"]()`, `breaking call-removed:api.jobs.create()`,
			},
		},
		{
			name: "operation of a callback renamed",
			edit: []string{`"createJob"`, `"startJob"`, `"state":{"type":"string"}`, `"state":{"type":"boolean"}`},
			golang: []string{
				`breaking signature-changed:Routes.PostJobs`, `breaking call-removed:api.Jobs.Create()`, `breaking call-removed:api.Operations.CreateJob()`,
				`breaking call-removed:callbacks.NewCreateJobDonePostHandler`, `breaking type-changed:models.CallbackCreateJobDonePostBodyResult.State`,
			},
			typescript: []string{
				`breaking type-changed:` + jobDoneRoute + ` context.body.result.state`, `breaking call-removed:Callbacks["createJob"]["done"]["{$request.query.url}"]["POST"]`,
				`breaking call-removed:api.$operations.createJob()`, `breaking call-removed:api.jobs.create()`,
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			baseline, candidate := writeEditedDocuments(t, compatHandlerFixture, test.edit...)
			for target, expected := range map[string][]string{"golang": test.golang, "typescript": test.typescript} {
				checkCompatChanges(t, expected, "--baseline", baseline, "--input", candidate, "--target", target, "--with", "server")
			}
		})
	}
}

// Go exposes every schema of a document without operations. The webhook only
// reads Used, so a new required field does not affect it.
func TestCompatComparesGoModelsBesideHandlers(t *testing.T) {
	const fixture = `{"openapi":"3.1.1","info":{"title":"Events","version":"1"},
"webhooks":{"placed":{"post":{"requestBody":{"required":true,"content":{"application/json":{"schema":{"$ref":"#/components/schemas/Used"}}}},"responses":{"204":{"description":"ok"}}}}},
"components":{"schemas":{"Used":{"type":"object","required":["a"],"properties":{"a":{"type":"string"}}},"Free":{"type":"object","required":["b"],"properties":{"b":{"type":"boolean"}}}}}}`
	baseline, candidate := writeEditedDocuments(t, fixture, `"required":["a"],"properties":{`, `"required":["a","c"],"properties":{"c":{"type":"string"},`, `"required":["b"],"properties":{"b":{"type":"boolean"}`, `"properties":{`)
	report, err := runCompat(t, "--baseline", baseline, "--input", candidate, "--target", "golang", "--with", "server")
	operations := make(map[string]int, len(report.Changes))
	for _, change := range report.Changes {
		operations[string(change.Class)+" "+change.ID] = len(change.Operations)
	}
	expected := map[string]int{
		"breaking field-removed:models.FreeInput.B": 0, "breaking field-removed:models.FreeOutput.B": 0,
		"breaking type-removed:models.FreeInputB": 0, "breaking type-removed:models.FreeOutputB": 0,
		"compatible field-added:models.UsedInput.C": 1,
	}
	if !errors.Is(err, errReportedChanges) || !maps.Equal(operations, expected) {
		t.Fatalf("changes = %v, %v", operations, err)
	}
}

// A project configuration and flags report the same change, which names the
// webhook and accepts the acknowledgement of its ID.
func TestCompatReportsHandlerChangesByLocation(t *testing.T) {
	baseline, candidate := writeEditedDocuments(t, compatHandlerFixture, `"required":["itemId"],"properties":{"itemId"`, `"required":["recordId"],"properties":{"recordId"`)
	config := filepath.Join(filepath.Dir(candidate), "sdkgen.toml")
	if err := os.WriteFile(config, []byte("source = 'new.json'\ntarget = 'golang'\noutput = './sdk'\naddons = ['server']\n[golang]\npackage = 'sdk'\nimport_path = 'example.com/demo/sdk'\n[selection]\nroutes = ['POST /jobs']\n"), 0600); err != nil {
		t.Fatal(err)
	}
	const id = "field-removed:models.ItemInput.ItemID"
	for name, args := range map[string][]string{
		"configuration": {"--config", config, "--baseline", baseline},
		"flags":         {"--baseline", baseline, "--input", candidate, "--target", "golang", "--with", "server"},
	} {
		report, err := runCompat(t, args...)
		if !errors.Is(err, errReportedChanges) || report.Summary.Breaking != 1 || report.Changes[0].ID != id || report.Changes[0].Baseline != "string" {
			t.Fatalf("%s: %v, %#v", name, err, report)
		}
		if operations := report.Changes[0].Operations; len(operations) != 1 || operations[0].Route != itemCreatedRoute || operations[0].OperationID != "receiveItem" {
			t.Errorf("%s: operations = %#v", name, operations)
		}
		report, err = runCompat(t, slices.Concat(args, []string{"--acknowledge", id})...)
		if err != nil || report.Summary.Acknowledged != 1 || report.Summary.Breaking != 0 || len(report.UnusedAcknowledgements) != 0 {
			t.Errorf("%s acknowledged: %v, %#v", name, err, report)
		}
	}
	// Tools that read the first report version still find the field.
	output, _ := captureCLIOutput(t)
	if err := run([]string{"compat", "--format", "json", "--baseline", baseline, "--input", baseline, "--target", "golang", "--with", "server"}); err != nil {
		t.Fatal(err)
	}
	var report map[string]json.RawMessage
	if err := json.Unmarshal([]byte(output.String()), &report); err != nil || string(report["notCompared"]) != "[]" {
		t.Errorf("notCompared = %s, %v", report["notCompared"], err)
	}
}
