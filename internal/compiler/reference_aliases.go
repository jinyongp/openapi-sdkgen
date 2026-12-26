package sdkgen

import (
	"fmt"
	"maps"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"openapi-sdkgen/internal/diagnostic"
	"openapi-sdkgen/internal/openapiwalk"
)

// referenceAliasView rewrites references whose target is itself a reference.
//
// The bundler composes one component per reference target and copies the
// target's content. A target such as {"$ref": "user.json"} has no content of
// its own, so the bundler drops its name, points it at itself, or recurses
// without end. The view moves these aliases into the root document's
// components, where the bundler keeps the name and follows the reference.
// An alias that cannot live there is skipped in favor of its final target.
type referenceAliasView struct {
	mu       sync.Mutex
	cache    *decodedSourceCache
	session  *compatibilitySession
	remote   *remoteReferenceResolver
	boundary string

	root        *referenceAliasSource
	sources     map[string]*referenceAliasSource
	terminating map[referenceAliasKey]bool
	contexts    map[referenceAliasKey]openapiwalk.ObjectContext
	names       map[referenceAliasKey]string
	added       map[string]map[string]any
	rewritten   map[string]any
}

// referenceAliasSource is one document. A root read from standard input or a
// URL has no name because local documents cannot refer back to it.
type referenceAliasSource struct {
	name      string
	directory string
	base      *url.URL
	context   openapiwalk.ObjectContext
	value     any
}

// referenceAliasKey identifies a location. Scope separates the structural uses
// of one location, such as a components section.
type referenceAliasKey struct {
	source  string
	pointer string
	scope   string
}

type referenceAliasTarget struct {
	source   *referenceAliasSource
	fragment string
	tokens   []string
	node     any
	found    bool
}

func (target referenceAliasTarget) key(scope string) referenceAliasKey {
	return referenceAliasKey{source: target.source.name, pointer: sourceJSONPointer(target.tokens), scope: scope}
}

// referenceAliasSection names the components section that keeps an alias.
// Security schemes are left out because an extra entry would declare another
// scheme, and path items because OpenAPI 3.0 has no section for them.
func referenceAliasSection(object openapiwalk.ObjectContext) string {
	switch object {
	case openapiwalk.ObjectSchema:
		return "schemas"
	case openapiwalk.ObjectParameter:
		return "parameters"
	case openapiwalk.ObjectHeader:
		return "headers"
	case openapiwalk.ObjectRequestBody:
		return "requestBodies"
	case openapiwalk.ObjectResponse:
		return "responses"
	case openapiwalk.ObjectLink:
		return "links"
	case openapiwalk.ObjectCallback:
		return "callbacks"
	case openapiwalk.ObjectExample:
		return "examples"
	default:
		return ""
	}
}

// newReferenceAliasView rewrites the root value and every listed local file.
// Files are relative to the input directory. Remote documents are rewritten
// when the bundler requests them.
func newReferenceAliasView(source inputSource, value any, files []string, cache *decodedSourceCache, session *compatibilitySession, remote *remoteReferenceResolver) (*referenceAliasView, error) {
	view := &referenceAliasView{
		cache:       cache,
		session:     session,
		remote:      remote,
		root:        &referenceAliasSource{context: openapiwalk.ObjectOpenAPI, value: value},
		sources:     make(map[string]*referenceAliasSource),
		terminating: make(map[referenceAliasKey]bool),
		contexts:    make(map[referenceAliasKey]openapiwalk.ObjectContext),
		names:       make(map[referenceAliasKey]string),
		added:       make(map[string]map[string]any),
		rewritten:   make(map[string]any),
	}
	if source.fileBase != "" {
		boundary, err := filepath.EvalSymlinks(source.fileBase)
		if err != nil {
			return nil, fmt.Errorf("resolve OpenAPI input directory: %w", err)
		}
		view.boundary = boundary
		view.root.directory = boundary
	}
	if source.filePath != "" {
		resolved, err := filepath.EvalSymlinks(source.filePath)
		if err != nil {
			return nil, fmt.Errorf("resolve OpenAPI reference file %s: %w", source.filePath, err)
		}
		view.root.name = resolved
		view.root.directory = filepath.Dir(resolved)
		view.sources[resolved] = view.root
	}

	if err := view.inspect(); err != nil {
		return nil, err
	}
	root, rootChanged := view.rewriteDocument(view.root)
	for _, file := range files {
		document := view.localSource(filepath.Join(view.boundary, filepath.FromSlash(file)))
		if document == nil || document == view.root {
			continue
		}
		if rewritten, changed := view.rewriteDocument(document); changed {
			view.rewritten[document.name] = rewritten
		}
	}
	if len(view.added) != 0 {
		root = view.rootWithAliases(root)
		rootChanged = true
	}
	if rootChanged {
		view.rewritten[view.root.name] = root
	}
	return view, nil
}

// rootDocument returns the rewritten root value when it differs from the input.
func (view *referenceAliasView) rootDocument() (any, bool) {
	value, changed := view.rewritten[view.root.name]
	return value, changed
}

// localDocument returns the rewritten value of a resolved local file.
func (view *referenceAliasView) localDocument(path string) (any, bool) {
	if view == nil {
		return nil, false
	}
	value, changed := view.rewritten[path]
	return value, changed
}

// remoteDocument rewrites one remote document. The root is already final, so
// aliases are skipped in favor of their final targets.
func (view *referenceAliasView) remoteDocument(source string) (any, bool) {
	if view == nil {
		return nil, false
	}
	view.mu.Lock()
	defer view.mu.Unlock()
	document := view.remoteSource(source)
	if document == nil {
		return nil, false
	}
	return view.rewriteDocument(document)
}

// rejectCycle reports a reference that only leads back to itself. It has no
// content to generate, and the bundler recurses on it without end.
func (view *referenceAliasView) rejectCycle(target referenceAliasTarget) error {
	position := make(map[referenceAliasKey]int)
	var chain []string
	for target.found && !view.terminating[target.key("")] {
		key := target.key("")
		chain = append(chain, safeReferenceDisplay(view.address(view.root, target)))
		if start, repeated := position[key]; repeated {
			return fmt.Errorf("infinite circular reference detected: %s", strings.Join(chain[start:], " -> "))
		}
		position[key] = len(chain) - 1
		alias, _ := target.node.(map[string]any)
		next, _ := alias["$ref"].(string)
		if next == "" {
			break
		}
		target = view.resolve(target.source, next)
	}
	for key := range position {
		view.terminating[key] = true
	}
	return nil
}

// inspect follows references from the root. It rejects those without content
// and records which object each one stands for, because a file that only
// collects components does not reveal this. Unused parts of a file may stay
// invalid.
func (view *referenceAliasView) inspect() error {
	type visit struct {
		source  *referenceAliasSource
		tokens  []string
		context openapiwalk.ObjectContext
		value   any
	}
	queue := []visit{{source: view.root, context: view.root.context, value: view.root.value}}
	visited := make(map[referenceAliasKey]bool)
	var failure error
	for len(queue) != 0 && failure == nil {
		current := queue[0]
		queue = queue[1:]
		rewriteReferenceValues(current.value, current.tokens, len(current.tokens), current.context, func(path []string, reference string, object openapiwalk.ObjectContext) string {
			location := referenceAliasKey{source: current.source.name, pointer: sourceJSONPointer(path)}
			if _, known := view.contexts[location]; !known && object != openapiwalk.ObjectUnknown {
				view.contexts[location] = object
			}
			target := view.resolve(current.source, reference)
			if failure == nil {
				failure = view.rejectCycle(target)
			}
			if current.source == view.root && strings.HasPrefix(reference, "#") {
				return reference
			}
			if !target.found {
				// The bundler reports documents that it cannot load. A mapping
				// value may be a plain schema name instead of a reference.
				if failure == nil && target.source != nil && path[len(path)-1] == "$ref" {
					site := referenceAliasTarget{source: current.source, fragment: strings.TrimPrefix(sourceJSONPointer(path[:len(path)-1]), "#")}
					failure = fmt.Errorf("cannot resolve reference %q at %s", safeReferenceDisplay(reference), safeReferenceDisplay(view.address(view.root, site)))
				}
				return reference
			}
			if target.source == view.root {
				return reference
			}
			key := target.key(string(object))
			if !visited[key] {
				visited[key] = true
				queue = append(queue, visit{source: target.source, tokens: target.tokens, context: object, value: target.node})
			}
			return reference
		})
	}
	return failure
}

func (view *referenceAliasView) rewriteDocument(document *referenceAliasSource) (any, bool) {
	return view.rewriteFor(document, document, nil, document.context, document.value)
}

func (view *referenceAliasView) rewriteFor(source, destination *referenceAliasSource, tokens []string, context openapiwalk.ObjectContext, value any) (any, bool) {
	return rewriteReferenceValues(value, tokens, len(tokens), context, func(path []string, reference string, object openapiwalk.ObjectContext) string {
		if object == openapiwalk.ObjectUnknown {
			if known, exists := view.contexts[referenceAliasKey{source: source.name, pointer: sourceJSONPointer(path)}]; exists {
				object = known
			}
		}
		return view.reference(source, destination, reference, object)
	})
}

// reference returns the text that addresses the same content from destination.
func (view *referenceAliasView) reference(source, destination *referenceAliasSource, reference string, object openapiwalk.ObjectContext) string {
	if source == view.root && destination == view.root && strings.HasPrefix(reference, "#") {
		return reference
	}
	target := view.resolve(source, reference)
	if target.source == nil {
		return reference
	}
	skipped := false
	seen := make(map[referenceAliasKey]bool)
	for target.found {
		alias, ok := target.node.(map[string]any)
		if !ok {
			break
		}
		next, _ := alias["$ref"].(string)
		if next == "" || target.source == view.root && len(target.tokens) == 3 && target.tokens[0] == "components" {
			break
		}
		following := view.resolve(target.source, next)
		if !following.found {
			// The bundler names the file in its error for the original location.
			break
		}
		if destination == view.root || view.root.name != "" && destination.base == nil {
			if section := referenceAliasSection(object); section != "" && (len(alias) != 1 || target.namesComponent()) {
				if name, moved := view.component(target, section, object); moved {
					return view.address(destination, referenceAliasTarget{source: view.root, fragment: "/components/" + section + "/" + name})
				}
			}
		}
		key := target.key("")
		if len(alias) != 1 || seen[key] {
			break
		}
		seen[key] = true
		target = following
		skipped = true
	}
	if source == destination && !skipped {
		return reference
	}
	return view.address(destination, target)
}

// component moves an alias into the root document and returns its name there.
func (view *referenceAliasView) component(target referenceAliasTarget, section string, object openapiwalk.ObjectContext) (string, bool) {
	key := target.key(section)
	if name, exists := view.names[key]; exists {
		return name, true
	}
	existing, ok := view.rootComponents(section)
	if !ok {
		return "", false
	}
	name := view.availableName(target, section, existing)
	// An alias cycle reaches this location again while its value is rewritten.
	view.names[key] = name
	if view.added[section] == nil {
		view.added[section] = make(map[string]any)
	}
	view.added[section][name] = target.node
	value, _ := view.rewriteFor(target.source, view.root, target.tokens, object, target.node)
	view.added[section][name] = value
	return name, true
}

func (view *referenceAliasView) rootComponents(section string) (map[string]any, bool) {
	document, ok := view.root.value.(map[string]any)
	if !ok {
		return nil, false
	}
	value, exists := document["components"]
	if !exists {
		return nil, true
	}
	components, ok := value.(map[string]any)
	if !ok {
		return nil, false
	}
	value, exists = components[section]
	if !exists {
		return nil, true
	}
	entries, ok := value.(map[string]any)
	return entries, ok
}

// namesComponent reports whether the bundler would name a component after this
// location. It inlines content at any other location, such as a property.
func (target referenceAliasTarget) namesComponent() bool {
	switch len(target.tokens) {
	case 0, 1:
		return true
	default:
		return target.tokens[0] == "$defs" || target.tokens[0] == "components" && len(target.tokens) == 3
	}
}

// availableName follows the bundler: names from $defs start with the file name,
// and a taken name gains the file name, then a number.
func (view *referenceAliasView) availableName(target referenceAliasTarget, section string, components map[string]any) string {
	file := filepath.Base(target.source.name)
	file = referenceComponentName(strings.TrimSuffix(file, filepath.Ext(file)))
	name := file
	if len(target.tokens) != 0 {
		name = referenceComponentName(target.tokens[len(target.tokens)-1])
		if len(target.tokens) > 1 && target.tokens[0] == "$defs" && name != file {
			name = file + "__" + name
		}
	}
	available := func(candidate string) bool {
		_, declared := components[candidate]
		_, added := view.added[section][candidate]
		return !declared && !added
	}
	if available(name) {
		return name
	}
	name += "__" + file
	candidate := name
	for suffix := 1; !available(candidate); suffix++ {
		candidate = name + "__" + strconv.Itoa(suffix)
	}
	return candidate
}

func referenceComponentName(value string) string {
	return strings.Map(func(character rune) rune {
		switch {
		case character >= 'a' && character <= 'z', character >= 'A' && character <= 'Z',
			character >= '0' && character <= '9', strings.ContainsRune("._-", character):
			return character
		default:
			return '_'
		}
	}, value)
}

func (view *referenceAliasView) rootWithAliases(value any) any {
	root := maps.Clone(value.(map[string]any))
	components, _ := root["components"].(map[string]any)
	components = maps.Clone(components)
	if components == nil {
		components = make(map[string]any)
	}
	for section, added := range view.added {
		entries, _ := components[section].(map[string]any)
		entries = maps.Clone(entries)
		if entries == nil {
			entries = make(map[string]any)
		}
		maps.Copy(entries, added)
		components[section] = entries
	}
	root["components"] = components
	return root
}

// address writes a reference to target from destination.
func (view *referenceAliasView) address(destination *referenceAliasSource, target referenceAliasTarget) string {
	fragment := ""
	if target.fragment != "" {
		fragment = "#" + target.fragment
	}
	if target.source == destination && fragment != "" {
		return fragment
	}
	if target.source.base != nil || target.source.name == "" {
		return target.source.name + fragment
	}
	relative, err := filepath.Rel(destination.directory, target.source.name)
	if err != nil {
		return target.source.name + fragment
	}
	return filepath.ToSlash(relative) + fragment
}

// safeReferenceDisplay leaves out the user information and query of a remote
// document, which can hold credentials.
func safeReferenceDisplay(reference string) string {
	location, fragment, found := strings.Cut(reference, "#")
	location, _, _ = strings.Cut(location, "?")
	location = safeInputDisplay(location)
	if found {
		location += "#" + fragment
	}
	return location
}

// resolve leaves source empty when the document is unavailable. The bundler
// then reports the original reference.
func (view *referenceAliasView) resolve(source *referenceAliasSource, reference string) referenceAliasTarget {
	file, fragment, _ := strings.Cut(reference, "#")
	target := referenceAliasTarget{source: source, fragment: fragment}
	if file != "" {
		target.source = view.load(source, reference)
		if target.source == nil {
			return target
		}
	}
	if fragment == "" {
		target.node = target.source.value
		target.found = true
		return target
	}
	pointer, err := url.PathUnescape(fragment)
	if err != nil || !strings.HasPrefix(pointer, "/") {
		return target
	}
	target.tokens, err = schemaPointerTokens(pointer)
	if err != nil {
		return target
	}
	target.node, target.found = resolveLocalReference(target.source.value, "#"+fragment)
	return target
}

func (view *referenceAliasView) load(source *referenceAliasSource, reference string) *referenceAliasSource {
	name, _, remote, err := resolveRemoteReferenceSource(reference, source.base)
	if err != nil {
		return nil
	}
	if remote {
		return view.remoteSource(name)
	}
	if view.boundary == "" || source.base != nil {
		return nil
	}
	path, err := resolveContainedReference(reference, source.directory, view.boundary, false)
	if err != nil || path == "" {
		return nil
	}
	return view.localSource(path)
}

func (view *referenceAliasView) localSource(path string) *referenceAliasSource {
	if document, exists := view.sources[path]; exists {
		return document
	}
	view.sources[path] = nil
	input, err := view.cache.load(path)
	if err != nil {
		return nil
	}
	context := view.session.sourceContext(path)
	effective, err := view.session.effectiveSource(path, input, context)
	if err != nil {
		return nil
	}
	value, err := schemaReferenceView(effective.value, context)
	if err != nil {
		return nil
	}
	document := &referenceAliasSource{name: path, directory: filepath.Dir(path), context: context, value: value}
	view.sources[path] = document
	return document
}

func (view *referenceAliasView) remoteSource(name string) *referenceAliasSource {
	if view.remote == nil {
		return nil
	}
	if document, exists := view.sources[name]; exists {
		return document
	}
	view.sources[name] = nil
	canonical, err := view.remote.ensureSource(name)
	if err != nil {
		return nil
	}
	data, exists := view.remote.source(canonical)
	if !exists {
		return nil
	}
	effective, err := view.remote.effectiveRemoteSource(data, canonical)
	if err != nil {
		return nil
	}
	// The resolver reports a rejected document when the bundler requests it.
	// Nothing that this document refers to may be fetched before that.
	if len(reservedExtensionDiagnosticsValue(effective.value, canonical)) != 0 ||
		view.remote.diagnosticMode == diagnostic.ModeFailFast && compatibilityBlockingError(view.session) != nil {
		return nil
	}
	base, err := url.Parse(canonical)
	if err != nil {
		return nil
	}
	context := view.session.sourceContext(canonical)
	value, err := schemaReferenceView(effective.value, context, canonical)
	if err != nil {
		return nil
	}
	document := &referenceAliasSource{name: canonical, base: base, context: context, value: value}
	view.sources[name] = document
	view.sources[canonical] = document
	return document
}

// rewriteReferenceValues replaces active references and discriminator mapping
// targets. Changed objects are copied because source snapshots are shared.
// Depth is the number of path tokens that lead to the object named by context.
func rewriteReferenceValues(value any, path []string, depth int, context openapiwalk.ObjectContext, replace func([]string, string, openapiwalk.ObjectContext) string) (any, bool) {
	switch typed := value.(type) {
	case map[string]any:
		result := typed
		changed := false
		set := func(key string, child any) {
			if !changed {
				result = maps.Clone(typed)
				changed = true
			}
			result[key] = child
		}
		for _, key := range sortedOpaqueMapKeys(typed) {
			child := typed[key]
			childPath := append(path[:len(path):len(path)], key)
			if key == "$ref" {
				if reference, ok := child.(string); ok && reference != "" {
					object := openapiwalk.StructuralPositionAtRoot(context, path[depth:]).Object
					if replaced := replace(childPath, reference, object); replaced != reference {
						set(key, replaced)
					}
				}
				continue
			}
			if openapiwalk.ReferenceChildOpaque(path, key, child) {
				continue
			}
			if key == "discriminator" && !openapiwalk.IsNamedMap(path) {
				if rewritten, childChanged := rewriteDiscriminatorReferences(child, childPath, replace); childChanged {
					set(key, rewritten)
				}
				continue
			}
			if rewritten, childChanged := rewriteReferenceValues(child, childPath, depth, context, replace); childChanged {
				set(key, rewritten)
			}
		}
		return result, changed
	case []any:
		result := typed
		changed := false
		for index, child := range typed {
			childPath := append(path[:len(path):len(path)], strconv.Itoa(index))
			if rewritten, childChanged := rewriteReferenceValues(child, childPath, depth, context, replace); childChanged {
				if !changed {
					result = slices.Clone(typed)
					changed = true
				}
				result[index] = rewritten
			}
		}
		return result, changed
	default:
		return value, false
	}
}

func rewriteDiscriminatorReferences(value any, path []string, replace func([]string, string, openapiwalk.ObjectContext) string) (any, bool) {
	discriminator, ok := value.(map[string]any)
	if !ok {
		return value, false
	}
	result := maps.Clone(discriminator)
	changed := false
	if reference, _ := discriminator["defaultMapping"].(string); reference != "" {
		if replaced := replace(append(path[:len(path):len(path)], "defaultMapping"), reference, openapiwalk.ObjectSchema); replaced != reference {
			result["defaultMapping"] = replaced
			changed = true
		}
	}
	mapping, _ := discriminator["mapping"].(map[string]any)
	rewritten := maps.Clone(mapping)
	mappingChanged := false
	for _, name := range sortedOpaqueMapKeys(mapping) {
		reference, _ := mapping[name].(string)
		if reference == "" {
			continue
		}
		location := append(path[:len(path):len(path)], "mapping", name)
		if replaced := replace(location, reference, openapiwalk.ObjectSchema); replaced != reference {
			rewritten[name] = replaced
			mappingChanged = true
		}
	}
	if mappingChanged {
		result["mapping"] = rewritten
		changed = true
	}
	return result, changed
}
