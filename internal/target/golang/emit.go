package golang

import (
	"bytes"
	"embed"
	"fmt"
	"go/format"
	"path"
	"strconv"
	"strings"
	"text/template"

	"openapi-sdkgen/internal/generator"
)

//go:embed templates/*.go.tmpl runtime/*.go.tmpl
var sources embed.FS

func (Generator) EmitTo(plan generator.Plan, sink generator.ArtifactSink) error {
	if sink == nil {
		return fmt.Errorf("Go artifact sink is required")
	}
	value, err := plan.Value("golang")
	if err != nil {
		return err
	}
	prepared, ok := value.(sourcePlan)
	if !ok {
		return fmt.Errorf("invalid Go source plan")
	}
	packer := newArtifactPacker(sink, packTargetBytes, packBufferBytes)
	// Final native facades are generated artifacts even when partitioning has
	// removed the original detached header comment. Existing user files never
	// enter this sink; the publisher enforces their ownership independently.
	packer.generatedArtifacts = true
	packer.unsafeDirectories = make(map[string]bool)
	packTemplates := make(map[string]string)
	for _, file := range prepared.Files {
		text := file.Prepared
		if file.Template != "" {
			templateText, found := packTemplates[file.Template]
			if !found {
				data, _ := sources.ReadFile(file.Template)
				templateText = string(data)
				packTemplates[file.Template] = templateText
			}
			text += templateText
		}
		if path.Ext(file.Path) != ".go" || strings.Contains(text, "//go:embed") || strings.Contains(text, "//go:linkname") || strings.Contains(text, "#cgo") {
			packer.unsafeDirectories[path.Dir(file.Path)] = true
		}
	}
	originalSink := generator.ArtifactSink(packer)
	formatter := partitionFormatter{}
	schemaBindings := make(map[string]partitionReference)
	modelBindings := make(map[string]partitionReference)
	packages := make(map[string][]partitionFile)
	shared := make(map[string]bool)
	for _, file := range prepared.Files {
		shared[file.Path] = file.Source != "" || strings.HasPrefix(file.Template, "runtime/")
	}
	sink = generator.ArtifactSinkFunc(func(artifact generator.Artifact) error {
		directory := path.Dir(artifact.Path)
		if directory != "internal/schema" {
			var err error
			artifact, err = formatter.bindImports(artifact, prepared.ImportPath+"/internal/schema", schemaBindings)
			if err != nil {
				return err
			}
		}
		if directory != "models" {
			var err error
			artifact, err = formatter.bindImports(artifact, prepared.ImportPath+"/models", modelBindings)
			if err != nil {
				return err
			}
		}
		if directory == "models" || directory == "internal/schema" {
			packages[directory] = append(packages[directory], partitionFile{artifact: artifact, shared: shared[artifact.Path]})
			return nil
		}
		return originalSink.WriteArtifact(artifact)
	})
	// Retain one package's rendered text at a time. Large source plans already
	// occupy substantial memory before the compiler is started.
	renderer := fileRenderer{}
	for _, phase := range []string{"internal/schema", "models", ""} {
		for _, file := range prepared.Files {
			directory := path.Dir(file.Path)
			if phase == "" {
				if directory == "models" || directory == "internal/schema" {
					continue
				}
			} else if directory != phase {
				continue
			}
			if file.Source != "" {
				if file.Prepared == "" {
					return fmt.Errorf("missing prepared Go source %s", file.Source)
				}
				// The frozen plan owns immutable formatted text. Each sink receives
				// fresh bytes so a caller cannot mutate a later emission.
				if err := sink.WriteArtifact(generator.Artifact{Path: file.Path, Data: []byte(file.Prepared)}); err != nil {
					return err
				}
				continue
			}

			content, err := renderer.render(file)
			if err != nil {
				return err
			}
			formatted, err := format.Source(content)
			if err != nil {
				return fmt.Errorf("format generated Go file %s: %w", file.Path, err)
			}
			if err := sink.WriteArtifact(generator.Artifact{Path: file.Path, Data: formatted}); err != nil {
				return err
			}
		}
		if phase != "" {
			var bindings map[string]partitionReference
			if phase == "internal/schema" {
				bindings = schemaBindings
			} else if phase == "models" {
				bindings = modelBindings
			}
			if err := emitPartitioned(packages[phase], prepared.ImportPath, phase, originalSink, bindings, &formatter); err != nil {
				return err
			}
			delete(packages, phase)
		}
	}
	return packer.finish()
}

// fileRenderer parses each Go template once and renders unformatted source.
type fileRenderer map[string]*template.Template

func (renderers fileRenderer) render(file filePlan) ([]byte, error) {
	renderer := renderers[file.Template]
	if renderer == nil {
		templateSource, err := sources.ReadFile(file.Template)
		if err != nil {
			return nil, fmt.Errorf("Go template %s: %w", file.Template, err)
		}
		renderer, err = template.New(file.Template).Funcs(template.FuncMap{
			"quote":            strconv.Quote,
			"parameterBatches": operationBatches[parameterPlan],
			"responseBatches":  operationBatches[responsePlan],
		}).Parse(string(templateSource))
		if err != nil {
			return nil, fmt.Errorf("parse Go template %s for %s: %w", file.Template, file.Path, err)
		}
		renderers[file.Template] = renderer
	}
	var content bytes.Buffer
	content.WriteString("// Code generated by openapi-sdkgen. DO NOT EDIT.\n\npackage " + file.Package + "\n")
	if len(file.Imports) != 0 {
		content.WriteString("\nimport (\n")
		for _, imported := range file.Imports {
			fmt.Fprintf(&content, "%s %s\n", imported.Alias, strconv.Quote(imported.Path))
		}
		content.WriteString(")\n")
	}
	if err := renderer.Execute(&content, file); err != nil {
		return nil, fmt.Errorf("render %s: %w", file.Path, err)
	}
	return content.Bytes(), nil
}

// Keep each generated descriptor literal bounded, including unusually wide
// operations. The views retain the planner's canonical contracts and order.
func operationBatches[T any](values []T) [][]T {
	const size = 16
	batches := make([][]T, 0, (len(values)+size-1)/size)
	for len(values) != 0 {
		count := min(size, len(values))
		batches = append(batches, values[:count])
		values = values[count:]
	}
	return batches
}
