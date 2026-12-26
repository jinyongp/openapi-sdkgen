package sdkgen

import (
	"container/heap"
	"maps"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v4"
	"openapi-sdkgen/internal/compiler/ir"
	"openapi-sdkgen/internal/openapiwalk"
)

func attachDocumentProvenanceValue(document *ir.Document, source inputSource, value any, remoteSources map[string][]byte, localSources *decodedSourceCache) {
	if document == nil {
		return
	}
	display := safeInputDisplay(source.display)
	document.Provenance = make(map[string]ir.Provenance)
	document.ProvenanceIndex = newProvenanceIndex(document.Raw, value, display, source.effective, source.fileBase, remoteSources, localSources)
	document.SourceServers = make(map[string][]any)
	rememberServers := func(source string, value any) {
		if object, ok := value.(map[string]any); ok {
			if servers, ok := object["servers"].([]any); ok {
				document.SourceServers[source] = servers
			}
		}
	}
	rememberServers(display, value)
	if localSources != nil {
		localSources.mu.Lock()
		for name, snapshot := range localSources.sources {
			rememberServers(name, snapshot.value)
		}
		localSources.mu.Unlock()
	}
	for name, data := range remoteSources {
		var decoded any
		if yaml.Unmarshal(data, &decoded) == nil {
			rememberServers(name, decoded)
		}
	}
}

func referenceProvenance(data []byte, displaySource, resolutionSource, directory string, remoteSources map[string][]byte) map[string]ir.Provenance {
	var value any
	if yaml.Unmarshal(data, &value) != nil {
		return nil
	}
	raw, _ := value.(map[string]any)
	return newProvenanceIndex(raw, value, displaySource, resolutionSource, directory, remoteSources, nil).ranges
}

// provenanceIndex maps bundled locations back to their source documents.
type provenanceIndex struct {
	raw        map[string]any
	rootSource string
	// ranges holds the source of each location that a reference filled in. It
	// covers every descendant up to the next entry.
	ranges map[string]ir.Provenance
	// redirects holds the component that replaced a reference's content.
	redirects map[string]string
}

// provenanceSource is one physical document in the reference graph.
type provenanceSource struct {
	name      string
	display   string
	directory string
	root      bool
	value     any
}

// provenanceReference is one $ref to follow. Expanded is its pointer as if
// every reference above it were replaced by its target. Bundled is the same
// location in the bundled document.
type provenanceReference struct {
	expanded  []string
	pointer   string
	bundled   string
	source    provenanceSource
	location  string
	reference string
}

// provenanceQueue visits the shortest expanded pointer first, so a shared
// component names its nearest referrer.
type provenanceQueue []provenanceReference

func (queue provenanceQueue) Len() int      { return len(queue) }
func (queue provenanceQueue) Swap(i, j int) { queue[i], queue[j] = queue[j], queue[i] }
func (queue provenanceQueue) Less(i, j int) bool {
	if len(queue[i].pointer) != len(queue[j].pointer) {
		return len(queue[i].pointer) < len(queue[j].pointer)
	}
	return queue[i].pointer < queue[j].pointer
}
func (queue *provenanceQueue) Push(value any) { *queue = append(*queue, value.(provenanceReference)) }
func (queue *provenanceQueue) Pop() any {
	last := len(*queue) - 1
	value := (*queue)[last]
	*queue = (*queue)[:last]
	return value
}

type provenanceBuilder struct {
	index         *provenanceIndex
	remoteSources map[string][]byte
	localSources  *decodedSourceCache
	decoded       map[string]any
	queue         provenanceQueue
	expanded      map[string]bool
}

func newProvenanceIndex(raw map[string]any, value any, displaySource, resolutionSource, directory string, remoteSources map[string][]byte, localSources *decodedSourceCache) *provenanceIndex {
	if resolutionSource == "" {
		resolutionSource = displaySource
	}
	builder := &provenanceBuilder{
		index: &provenanceIndex{
			raw:        raw,
			rootSource: displaySource,
			ranges:     make(map[string]ir.Provenance),
			redirects:  make(map[string]string),
		},
		remoteSources: remoteSources,
		localSources:  localSources,
		decoded:       make(map[string]any),
		expanded:      make(map[string]bool),
	}
	root := provenanceSource{name: resolutionSource, display: displaySource, directory: directory, root: true, value: value}
	builder.collect(value, nil, 0, root, "#", "#")
	for builder.queue.Len() != 0 {
		builder.follow(heap.Pop(&builder.queue).(provenanceReference))
	}
	return builder.index
}

// collect queues the references below value. Depth is the number of expanded
// tokens that lead to value. Location and bundled are its pointers in the
// source and in the bundled document.
func (builder *provenanceBuilder) collect(value any, expanded []string, depth int, source provenanceSource, location, bundled string) {
	switch typed := value.(type) {
	case map[string]any:
		if reference := provenanceReferenceValue(typed, source); reference != "" {
			below := strings.TrimPrefix(sourceJSONPointer(expanded[depth:]), "#")
			heap.Push(&builder.queue, provenanceReference{
				expanded:  slices.Clone(expanded),
				pointer:   sourceJSONPointer(expanded),
				bundled:   bundled + below,
				source:    source,
				location:  location + below,
				reference: reference,
			})
		}
		for key, child := range typed {
			if key == "$ref" || openapiwalk.ReferenceChildOpaque(expanded, key, child) {
				continue
			}
			builder.collect(child, append(expanded, key), depth, source, location, bundled)
		}
	case []any:
		for index, child := range typed {
			builder.collect(child, append(expanded, strconv.Itoa(index)), depth, source, location, bundled)
		}
	}
}

// provenanceReferenceValue leaves out local references of the root document.
// Their targets keep their own location in the bundled document.
func provenanceReferenceValue(value any, source provenanceSource) string {
	object, _ := value.(map[string]any)
	reference, _ := object["$ref"].(string)
	if source.root && strings.HasPrefix(reference, "#") {
		return ""
	}
	return reference
}

// follow records where a reference leads. A target that is itself an external
// reference contributes only its siblings, so the final file names every
// location. A local reference stays where its own file wrote it.
func (builder *provenanceBuilder) follow(current provenanceReference) {
	var locations []string
	seen := make(map[string]bool)
	for {
		target, pointer := builder.target(current.source, current.reference)
		provenance := ir.Provenance{
			Primary: ir.SourceLocation{Source: target.name, Pointer: pointer},
			Related: []ir.SourceLocation{{Source: current.source.display, Pointer: current.location + "/$ref"}},
		}
		site := current.bundled
		if node, found := resolveBundledLocation(builder.index.raw, site); found {
			if component := provenanceComponent(node); component != "" {
				if _, found := resolveBundledLocation(builder.index.raw, component); found {
					builder.index.redirects[site] = component
					current.bundled = component
					locations = append(locations, component)
				}
			}
		}
		if current.bundled == site || !strings.HasPrefix(current.reference, "#") {
			locations = append(locations, site)
		}

		identity := target.name + pointer
		value, found := target.value, target.value != nil
		if found && pointer != "#" {
			value, found = resolveLocalReference(target.value, pointer)
		}
		next, first := "", false
		if found && !seen[identity] {
			seen[identity] = true
			next = provenanceReferenceValue(value, target)
			if next != "" {
				siblings := maps.Clone(value.(map[string]any))
				delete(siblings, "$ref")
				value = siblings
			}
			if key := identity + "\x00" + builder.bundledIdentity(current.bundled); !builder.expanded[key] {
				builder.expanded[key] = true
				first = true
				builder.collect(value, current.expanded, len(current.expanded), target, pointer, current.bundled)
			}
		}
		current.source, current.location, current.reference = target, pointer, next
		if next != "" && !strings.HasPrefix(next, "#") {
			continue
		}
		for _, location := range locations {
			if _, exists := builder.index.ranges[location]; !exists {
				builder.index.ranges[location] = provenance
			}
		}
		if next != "" && first {
			builder.follow(current)
		}
		return
	}
}

// bundledIdentity is empty for content that the bundled document leaves out.
// Each target then needs one visit instead of one for every path to it.
func (builder *provenanceBuilder) bundledIdentity(location string) string {
	if _, found := resolveBundledLocation(builder.index.raw, location); found {
		return location
	}
	return ""
}

func (builder *provenanceBuilder) target(source provenanceSource, reference string) (provenanceSource, string) {
	name, fragment, _ := strings.Cut(reference, "#")
	pointer := "#"
	if decoded, err := url.PathUnescape(fragment); err == nil {
		pointer += decoded
	}
	if name == "" {
		source.display = source.name
		return source, pointer
	}
	target := provenanceSource{name: name}
	if parsed, err := url.Parse(name); err == nil && parsed.IsAbs() {
		target.name = parsed.String()
	} else if base, baseErr := url.Parse(source.name); err == nil && baseErr == nil && (strings.EqualFold(base.Scheme, "http") || strings.EqualFold(base.Scheme, "https")) {
		target.name = base.ResolveReference(parsed).String()
	} else if source.directory != "" {
		if absolute, err := filepath.Abs(filepath.Join(source.directory, filepath.FromSlash(name))); err == nil {
			if resolved, resolveErr := filepath.EvalSymlinks(absolute); resolveErr == nil {
				absolute = resolved
			}
			target.name = absolute
			target.directory = filepath.Dir(absolute)
		}
	}
	target.display = target.name
	target.value = builder.load(target)
	return target, pointer
}

func (builder *provenanceBuilder) load(source provenanceSource) any {
	if source.directory != "" {
		snapshot, err := builder.localSources.load(source.name)
		if err != nil {
			return nil
		}
		return snapshot.value
	}
	if value, exists := builder.decoded[source.name]; exists {
		return value
	}
	var value any
	if data := builder.remoteSources[source.name]; len(data) == 0 || yaml.Unmarshal(data, &value) != nil {
		value = nil
	}
	builder.decoded[source.name] = value
	return value
}

func resolveBundledLocation(raw map[string]any, pointer string) (any, bool) {
	if pointer == "#" {
		return raw, true
	}
	return resolveLocalReference(raw, pointer)
}

// provenanceComponent returns the decoded pointer of a local reference.
func provenanceComponent(value any) string {
	object, _ := value.(map[string]any)
	reference, _ := object["$ref"].(string)
	if !strings.HasPrefix(reference, "#/") {
		return ""
	}
	pointer, err := url.PathUnescape(reference)
	if err != nil {
		return ""
	}
	return pointer
}

func (index *provenanceIndex) LookupProvenance(pointer string) (ir.Provenance, bool) {
	if index == nil {
		return ir.Provenance{}, false
	}
	value, below, found := index.nearest(pointer)
	// A pointer that crosses a reference addresses the component behind it. Use
	// that component only for a closer reference, because the pointer's own
	// match names the right referrer.
	if component := index.component(pointer); component != pointer {
		if closer, closerBelow, exists := index.nearest(component); exists && (!found || len(closerBelow) < len(below)) {
			value, below, found = closer, closerBelow, true
		}
	}
	if !found {
		return ir.Provenance{Primary: ir.SourceLocation{Source: index.rootSource, Pointer: pointer}}, true
	}
	value.Related = slices.Clone(value.Related)
	value.Primary.Pointer += below
	return value, true
}

// nearest returns the closest recorded location and the rest of the pointer.
func (index *provenanceIndex) nearest(pointer string) (ir.Provenance, string, bool) {
	for end := len(pointer); end > 0; end = strings.LastIndexByte(pointer[:end], '/') {
		if value, exists := index.ranges[pointer[:end]]; exists {
			return value, pointer[end:], true
		}
	}
	return ir.Provenance{}, "", false
}

func (index *provenanceIndex) component(pointer string) string {
	// Reference cycles make the number of steps the only reliable bound.
	for range strings.Count(pointer, "/") {
		if _, found := resolveBundledLocation(index.raw, pointer); found {
			return pointer
		}
		replaced := false
		for end := 1; end < len(pointer); end++ {
			if pointer[end] != '/' {
				continue
			}
			if component, exists := index.redirects[pointer[:end]]; exists {
				pointer = component + pointer[end:]
				replaced = true
				break
			}
		}
		if !replaced {
			return pointer
		}
	}
	return pointer
}
