package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"slices"
	"strings"

	compiler "openapi-sdkgen/internal/compiler"
	"openapi-sdkgen/internal/compiler/ir"
	"openapi-sdkgen/internal/diagnostic"
	"openapi-sdkgen/internal/generator"
)

// errReportedChanges ends the command after the report lists breaking changes.
var errReportedChanges = errors.New("breaking SDK changes were reported")

type compatOptions struct {
	baseline, format *string
	acknowledged     rawStrings
}

type compatChange struct {
	ID string `json:"id"`
	generator.Change
	Acknowledged bool `json:"acknowledged"`
}

type compatSummary struct {
	Breaking     int `json:"breaking"`
	Acknowledged int `json:"acknowledged"`
	Warning      int `json:"warning"`
	Compatible   int `json:"compatible"`
}

type compatReport struct {
	SchemaVersion int             `json:"schemaVersion"`
	Target        string          `json:"target"`
	Baseline      inspectDocument `json:"baseline"`
	Candidate     inspectDocument `json:"candidate"`
	Summary       compatSummary   `json:"summary"`
	Changes       []compatChange  `json:"changes"`
	// NotCompared names the server contracts that the report leaves out.
	NotCompared []string `json:"notCompared"`
	// UnusedAcknowledgements lists accepted IDs that no longer match a change.
	UnusedAcknowledgements []string `json:"unusedAcknowledgements"`
}

// Reuse the generate settings that decide which declarations exist and whether
// a document can be generated: webhooks and callbacks need the server add-on.
// Output location and package names do not affect the comparison.
func newCompatFlagSet(registries cliRegistries) (*commandFlagSet, *generateFlagValues, *compatOptions) {
	original, values := newGenerateFlagSet(registries)
	flags := newCommandFlagSet("compat", "Configuration", "Required", "Comparison", "Input", "Remote references", "Schema extensions", "Options")
	options := &compatOptions{}
	options.baseline = flags.String(1, helpOption{Name: "baseline", Metavariable: "source", Summary: "OpenAPI document of the SDK in use: file, URL, or -"}, "")
	groups := map[string]int{
		"config": 0, "input": 1, "target": 1, "operation": 2, "route": 2, "with": 2,
		"input-base": 3, "http-header-env": 3, "tls-client-cert": 3, "tls-client-key": 3, "tls-ca-file": 3,
		"allow-remote-ref": 4, "ref-lock": 4, "offline": 4, "schema-extension": 5,
		"diagnostics-format": 6, "diagnostic-mode": 6, "help": 6,
	}
	for _, group := range original.Groups {
		for _, option := range group.Options {
			index, ok := groups[option.Name]
			if !ok {
				continue
			}
			switch option.Name {
			case "config":
				option.Summary = "Reuse input, selection, target, and add-on settings from an explicit TOML file"
			case "input":
				option.Summary = "OpenAPI document to compare: file, URL, or -"
			case "operation":
				option.Summary = "Compare an exact OpenAPI operationId; combine with --route"
			case "route":
				option.Summary = "Compare an exact HTTP method and OpenAPI path template"
			case "with":
				option.Summary = "Use the add-ons of your SDK; documents with webhooks or callbacks need server"
			}
			flags.addOption(index, option)
			flag := original.Flags.Lookup(option.Name)
			flags.Flags.Var(flag.Value, option.Name, option.Summary)
			if option.Short != "" {
				flags.Flags.Var(flag.Value, option.Short, option.Summary)
			}
		}
	}
	flags.Var(2, helpOption{Name: "acknowledge", Metavariable: "id", Summary: "Accept one reported breaking change by its ID", Repeatable: true}, &options.acknowledged)
	options.format = flags.String(6, helpOption{Name: "format", Metavariable: "format", Summary: "Report format", Available: func() []string { return []string{"text", "json"} }}, "text")
	return flags, values, options
}

func writeCompatHelp(flags *commandFlagSet) error {
	return renderHelp(standardOutput, helpDocument{
		Description: "Report changes between two OpenAPI documents that affect code using the generated SDK.", Usage: "openapi-sdkgen compat [options]", Groups: flags.Groups,
		Examples: []string{
			`openapi-sdkgen compat --baseline ./openapi-old.yaml --input ./openapi.yaml --target typescript`,
			`openapi-sdkgen compat --baseline ./openapi-old.yaml --config ./sdkgen.toml --format json`,
		},
		Footer: "Changes are breaking, warning, or compatible for the selected target. The command\nfails when it reports a breaking change that is not acknowledged. It does not generate or\nupdate an SDK. Named clients in a configuration are compared as one combined selection.\nThe report covers client code and names the server contracts that it leaves out.",
	})
}

func compatUsageError(message string) error {
	return fmt.Errorf("%s\nTry \"openapi-sdkgen compat --help\" for usage", message)
}

func compatWithRegistries(args []string, runtime generationRuntime, registries cliRegistries) error {
	flags, values, options := newCompatFlagSet(registries)
	if err := flags.Flags.Parse(args); err != nil {
		return compatUsageError(err.Error())
	}
	if *values.help {
		return writeCompatHelp(flags)
	}
	if flags.Flags.NArg() != 0 {
		return compatUsageError("unexpected positional arguments")
	}
	visited := visitedGenerateFlags(flags.Flags)
	explicitSelection := visited["operation"] || visited["route"]
	if *values.config != "" {
		config, base, err := loadGenerateProjectConfig(*values.config)
		if err != nil {
			return compatUsageError(err.Error())
		}
		applyGenerateProjectConfig(config, base, values, visited)
	}
	if *options.baseline == "" || *values.input == "" || *values.targetName == "" {
		return compatUsageError("--baseline, --input and --target are required")
	}
	if *options.baseline == "-" && *values.input == "-" {
		return compatUsageError("only one of --baseline and --input can read standard input")
	}
	if *options.format != "text" && *options.format != "json" {
		return compatUsageError(fmt.Sprintf("unsupported --format %q (available: text, json)", *options.format))
	}
	format, err := resolveDiagnosticOutputFormat(*values.diagnosticsFormat)
	if err != nil {
		return compatUsageError(err.Error())
	}
	mode, err := resolveDiagnosticMode(*values.diagnosticMode)
	if err != nil {
		return compatUsageError(err.Error())
	}
	target, err := registries.targets.Lookup(*values.targetName)
	if err != nil {
		return err
	}
	comparer, ok := target.(generator.PlanComparer)
	if !ok {
		return fmt.Errorf("target %q does not support comparison", target.Name())
	}
	addons, err := registries.addons.Resolve(values.with)
	if err != nil {
		return compatUsageError(err.Error())
	}
	selection, err := compatSelection(values, explicitSelection)
	if err != nil {
		return compatUsageError(err.Error())
	}

	comparison := compatComparison{runtime: runtime, target: target, values: values, addons: addons, mode: mode, format: format}
	baselineOptions, inputOptions, err := comparison.compileOptions(*options.baseline, *values.input)
	if err != nil {
		return compatUsageError(err.Error())
	}
	before, err := comparison.compile("baseline", *options.baseline, baselineOptions)
	if err != nil {
		return err
	}
	after, err := comparison.compile("input", *values.input, inputOptions)
	if err != nil {
		return err
	}
	beforeRoutes, afterRoutes, err := comparedRoutes(selection, before.Document, after.Document)
	if err != nil {
		return compatUsageError(err.Error())
	}
	baseline, err := comparison.prepare("baseline", before, selection != nil, beforeRoutes)
	if err != nil {
		return err
	}
	candidate, err := comparison.prepare("input", after, selection != nil, afterRoutes)
	if err != nil {
		return err
	}
	result, err := comparer.ComparePlans(baseline, candidate)
	if err != nil {
		return internalFailure("internal "+target.Name()+" comparison failure", err)
	}
	report := newCompatReport(target.Name(), before.Document, after.Document, result, options.acknowledged)
	if err := writeCompatReport(standardOutput, report, *options.format); err != nil {
		return err
	}
	if report.Summary.Breaking > 0 {
		return errReportedChanges
	}
	return nil
}

// compatSelection joins the selections of every generated entry. A nil result
// compares the full SDK.
func compatSelection(values *generateFlagValues, explicit bool) (*generator.Selection, error) {
	if !explicit && !values.selectionExplicit && len(values.clients) == 0 {
		return nil, nil
	}
	selection := generator.Selection{Operations: values.operations, Routes: values.routes}
	if !explicit {
		clients, err := generator.CanonicalClients(values.clients)
		if err != nil {
			return nil, err
		}
		for _, client := range clients {
			selection.Operations = append(selection.Operations, client.Selection.Operations...)
			selection.Routes = append(selection.Routes, client.Selection.Routes...)
		}
	}
	return selection.Canonical()
}

// comparedRoutes resolves one selection in both documents. An operation that
// only one document declares is a change, not an invalid selection.
func comparedRoutes(selection *generator.Selection, baseline, candidate *ir.Document) ([]string, []string, error) {
	if selection == nil {
		return nil, nil, nil
	}
	ids, routes := make(map[string]bool), make(map[string]bool)
	for _, document := range []*ir.Document{baseline, candidate} {
		for _, operation := range document.Operations {
			ids[operation.OperationID], routes[operation.RouteKey] = true, true
		}
	}
	for _, id := range selection.Operations {
		if !ids[id] {
			return nil, nil, fmt.Errorf("neither document declares operationId %q", id)
		}
	}
	for _, route := range selection.Routes {
		if !routes[route] {
			return nil, nil, fmt.Errorf("neither document declares route %q", route)
		}
	}
	before := resolvedGenerationRoutes(baseline, selection)
	// Follow a selected operation when its route or its operationId changed.
	followed := generator.Selection{Operations: slices.Clone(selection.Operations), Routes: append(slices.Clone(selection.Routes), before...)}
	declared := make(map[string]bool, len(candidate.Operations))
	for _, operation := range candidate.Operations {
		declared[operation.RouteKey] = true
	}
	for _, operation := range baseline.Operations {
		if operation.OperationID != "" && !declared[operation.RouteKey] && slices.Contains(before, operation.RouteKey) {
			followed.Operations = append(followed.Operations, operation.OperationID)
		}
	}
	return before, resolvedGenerationRoutes(candidate, &followed), nil
}

type compatComparison struct {
	runtime generationRuntime
	target  generator.Target
	values  *generateFlagValues
	addons  generator.Options
	mode    diagnostic.Mode
	format  diagnosticOutputFormat
}

// compileOptions gives each document the settings that apply to it. The base
// location belongs to standard input. Request headers and client certificates
// belong to HTTPS documents, and never reach a second origin.
func (comparison compatComparison) compileOptions(baseline, input string) (compiler.CompileOptions, compiler.CompileOptions, error) {
	values := comparison.values
	before := compiler.CompileOptions{
		DiagnosticMode: comparison.mode, InputReader: standardInput, RemoteRefAllowlist: values.remoteRefs, RefLockPath: *values.refLock,
		Offline: *values.offline, SchemaExtensionManifests: values.schemaExtensions,
	}
	after := before
	baselineOrigin, inputOrigin := httpOrigin(baseline), httpOrigin(input)
	if baseline == "-" {
		before.InputBase, baselineOrigin = *values.inputBase, httpOrigin(*values.inputBase)
	} else {
		after.InputBase = *values.inputBase
		if input == "-" {
			inputOrigin = httpOrigin(*values.inputBase)
		}
	}
	if len(values.httpHeaderEnv) == 0 && *values.tlsClientCert == "" && *values.tlsClientKey == "" && *values.tlsCAFile == "" {
		return before, after, nil
	}
	if baselineOrigin != "" && inputOrigin != "" && baselineOrigin != inputOrigin {
		return before, after, errors.New("--http-header-env and --tls-* need both documents on one origin; download the other document first")
	}
	apply := func(options *compiler.CompileOptions) {
		options.HTTPHeaderEnv = values.httpHeaderEnv
		options.TLSClientCert, options.TLSClientKey, options.TLSCAFile = *values.tlsClientCert, *values.tlsClientKey, *values.tlsCAFile
	}
	if baselineOrigin != "" {
		apply(&before)
	}
	// Without an HTTP document, the compiler explains what the settings need.
	if inputOrigin != "" || baselineOrigin == "" {
		apply(&after)
	}
	return before, after, nil
}

// httpOrigin returns an empty origin for files and standard input.
func httpOrigin(source string) string {
	location, err := url.Parse(source)
	if err != nil || location.Scheme != "http" && location.Scheme != "https" {
		return ""
	}
	return location.Scheme + "://" + strings.ToLower(location.Host)
}

func (comparison compatComparison) compile(name, source string, options compiler.CompileOptions) (compiler.Result, error) {
	result, err := comparison.runtime.compile(source, options)
	if err != nil {
		return result, internalFailure("internal compiler failure", err)
	}
	if diagnostic.HasErrors(result.Diagnostics) {
		return result, comparison.blocked(name, result.Diagnostics, result.SkippedPhases, result.Coverage)
	}
	return result, nil
}

func (comparison compatComparison) prepare(name string, compiled compiler.Result, selected bool, routes []string) (generator.Plan, error) {
	options := comparison.addons
	options.DiagnosticMode = comparison.mode
	if comparison.target.Name() == "golang" {
		canonical, err := generator.CanonicalGoOptions(&generator.GoOptions{Package: "api", ImportPath: "example.invalid/compat"})
		if err != nil {
			return generator.Plan{}, err
		}
		options.Golang = &canonical
	}
	if selected {
		if len(routes) == 0 {
			return generator.Plan{}, nil
		}
		options.Selection = &generator.Selection{Routes: routes}
	}
	prepared, err := comparison.runtime.prepare(comparison.target, compiled, options)
	if err != nil {
		return generator.Plan{}, internalFailure("internal "+comparison.target.Name()+" preparation failure", err)
	}
	if diagnostic.HasErrors(prepared.Diagnostics) {
		return generator.Plan{}, comparison.blocked(name, prepared.Diagnostics, prepared.SkippedPhases, prepared.Coverage)
	}
	// The baseline is already in use, so only the new document's warnings matter.
	if name == "input" {
		if err := writeDiagnostics(prepared.Diagnostics, prepared.SkippedPhases, prepared.Coverage, comparison.mode, comparison.format); err != nil {
			return generator.Plan{}, internalFailure("internal diagnostic rendering failure", err)
		}
	}
	return prepared.Plan, nil
}

func (comparison compatComparison) blocked(name string, values []diagnostic.Diagnostic, skipped []diagnostic.SkippedPhase, coverage []diagnostic.AnalysisCoverage) error {
	if err := writeDiagnostics(values, skipped, coverage, comparison.mode, comparison.format); err != nil {
		return internalFailure("internal diagnostic rendering failure", err)
	}
	if comparison.format == diagnosticOutputJSON {
		return errReportedDiagnostics
	}
	return fmt.Errorf("the --%s document cannot be generated", name)
}

func newCompatReport(target string, baseline, candidate *ir.Document, comparison generator.Comparison, acknowledged []string) compatReport {
	summary := func(document *ir.Document) inspectDocument {
		return inspectDocument{Title: document.Title, Version: document.ContractVersion, OpenAPIVersion: document.OpenAPIVersion}
	}
	report := compatReport{SchemaVersion: 1, Target: target, Baseline: summary(baseline), Candidate: summary(candidate), Changes: make([]compatChange, 0, len(comparison.Changes)), NotCompared: comparison.NotCompared, UnusedAcknowledgements: []string{}}
	used := make(map[string]bool)
	for _, change := range comparison.Changes {
		item := compatChange{ID: change.ID(), Change: change}
		switch change.Class {
		case generator.ChangeBreaking:
			if item.Acknowledged = slices.Contains(acknowledged, item.ID); item.Acknowledged {
				used[item.ID] = true
				report.Summary.Acknowledged++
			} else {
				report.Summary.Breaking++
			}
		case generator.ChangeWarning:
			report.Summary.Warning++
		case generator.ChangeCompatible:
			report.Summary.Compatible++
		}
		report.Changes = append(report.Changes, item)
	}
	for _, id := range acknowledged {
		if !used[id] {
			used[id] = true
			report.UnusedAcknowledgements = append(report.UnusedAcknowledgements, id)
		}
	}
	return report
}

func writeCompatReport(output io.Writer, report compatReport, format string) error {
	if format == "json" {
		encoder := json.NewEncoder(output)
		encoder.SetEscapeHTML(false)
		encoder.SetIndent("", "  ")
		return encoder.Encode(report)
	}
	var text strings.Builder
	for _, change := range report.Changes {
		label := strings.ToUpper(string(change.Class))
		if change.Acknowledged {
			label = "ACKNOWLEDGED"
		}
		fmt.Fprintf(&text, "%s %s\n", label, safeInspectCell(change.ID))
		operations := make([]string, 0, len(change.Operations))
		for _, operation := range change.Operations {
			name := operation.Route
			if operation.OperationID != "" {
				name += " (" + operation.OperationID + ")"
			}
			operations = append(operations, safeInspectCell(name))
		}
		// One shared model can reach most of an API.
		if len(operations) > 3 {
			operations = append(operations[:3], fmt.Sprintf("%d more", len(operations)-3))
		}
		if len(operations) > 0 {
			fmt.Fprintf(&text, "  %s\n", strings.Join(operations, ", "))
		}
		if change.Baseline != "" {
			fmt.Fprintf(&text, "  - %s\n", compatCell(change.Baseline))
		}
		if change.Candidate != "" {
			fmt.Fprintf(&text, "  + %s\n", compatCell(change.Candidate))
		}
		text.WriteByte('\n')
	}
	for _, id := range report.UnusedAcknowledgements {
		fmt.Fprintf(&text, "Unused acknowledgement: %s\n", safeInspectCell(id))
	}
	if len(report.NotCompared) > 0 {
		fmt.Fprintf(&text, "Not compared: %s of the server add-on\n", strings.Join(report.NotCompared, " and "))
	}
	fmt.Fprintf(&text, "%d breaking, %d acknowledged, %d warning, %d compatible\n", report.Summary.Breaking, report.Summary.Acknowledged, report.Summary.Warning, report.Summary.Compatible)
	_, err := io.WriteString(output, text.String())
	return err
}

// compatCell keeps one declaration on one line. JSON output has the full text.
func compatCell(value string) string {
	runes := []rune(strings.Join(strings.Fields(value), " "))
	if len(runes) > 160 {
		runes = append(runes[:159], '…')
	}
	return safeInspectCell(string(runes))
}
