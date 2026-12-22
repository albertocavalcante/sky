package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/albertocavalcante/sky/internal/atomicfile"
	builtinspb "github.com/albertocavalcante/sky/internal/starlark/builtins/proto"
	buildpb "github.com/bazel-contrib/buildtools/v10/build_proto"
	"google.golang.org/protobuf/proto"
)

var (
	inputPath = flag.String("input", "", "Path to input build-language.pb file")
	outputDir = flag.String("output", "", "Output directory for generated .pb files")
	basePath  = flag.String("base", "", "existing BUILD Builtins proto")
)

func main() {
	flag.Parse()

	if *inputPath == "" {
		fmt.Fprintln(os.Stderr, "Error: -input flag is required")
		flag.Usage()
		os.Exit(1)
	}

	if *basePath == "" {
		fmt.Fprintln(os.Stderr, "Error: -base flag is required")
		os.Exit(1)
	}

	if *outputDir == "" {
		fmt.Fprintln(os.Stderr, "Error: -output flag is required")
		flag.Usage()
		os.Exit(1)
	}

	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	// Read the input proto file
	data, err := os.ReadFile(*inputPath)
	if err != nil {
		return fmt.Errorf("failed to read input file: %w", err)
	}

	// Parse the BuildLanguage proto
	var buildLang buildpb.BuildLanguage
	if err := proto.Unmarshal(data, &buildLang); err != nil {
		return fmt.Errorf("failed to unmarshal BuildLanguage proto: %w", err)
	}

	fmt.Printf("Loaded %d rules from %s\n", len(buildLang.GetRule()), *inputPath)

	if *basePath == "" {
		return fmt.Errorf("-base is required")
	}
	baseData, err := os.ReadFile(*basePath)
	if err != nil {
		return fmt.Errorf("read base: %w", err)
	}
	var base builtinspb.Builtins
	if err := proto.Unmarshal(baseData, &base); err != nil {
		return fmt.Errorf("decode base: %w", err)
	}
	updated, err := refreshBuild(&base, &buildLang)
	if err != nil {
		return err
	}
	encoded, err := (proto.MarshalOptions{Deterministic: true}).Marshal(updated)
	if err != nil {
		return fmt.Errorf("encode refreshed builtins: %w", err)
	}
	if err := os.MkdirAll(*outputDir, 0755); err != nil {
		return err
	}
	return atomicfile.Write(filepath.Join(*outputDir, "bazel_build.pb"), encoded, 0644)
}

// refreshBuild treats build-language entries as native BUILD rules. Existing
// entries not in the new Bazel version remain for older workspaces. A name
// collision with a non-callable value is ambiguous and rejected.
func refreshBuild(base *builtinspb.Builtins, source *buildpb.BuildLanguage) (*builtinspb.Builtins, error) {
	if base == nil || source == nil {
		return nil, fmt.Errorf("base and source are required")
	}
	if len(source.GetRule()) == 0 {
		return nil, fmt.Errorf("source contains no rules")
	}
	updated := proto.Clone(base).(*builtinspb.Builtins)
	byName := make(map[string]*builtinspb.Value, len(updated.Values))
	for _, value := range updated.Values {
		if value == nil || strings.TrimSpace(value.GetName()) == "" {
			return nil, fmt.Errorf("base contains an empty value name")
		}
		if _, exists := byName[value.GetName()]; exists {
			return nil, fmt.Errorf("duplicate base value %q", value.GetName())
		}
		byName[value.GetName()] = value
	}
	seen := map[string]bool{}
	for _, rule := range source.GetRule() {
		if rule == nil || strings.TrimSpace(rule.GetName()) == "" {
			return nil, fmt.Errorf("source contains an empty rule name")
		}
		name := rule.GetName()
		if seen[name] {
			return nil, fmt.Errorf("duplicate source rule %q", name)
		}
		seen[name] = true
		attributes := map[string]bool{}
		for _, attr := range rule.GetAttribute() {
			if attr == nil || strings.TrimSpace(attr.GetName()) == "" {
				return nil, fmt.Errorf("rule %q contains an empty attribute name", name)
			}
			if attributes[attr.GetName()] {
				return nil, fmt.Errorf("rule %q has duplicate attribute %q", name, attr.GetName())
			}
			attributes[attr.GetName()] = true
		}
		value := byName[name]
		if value != nil && value.Callable == nil {
			return nil, fmt.Errorf("rule %q collides with non-callable base value", name)
		}
		if value == nil {
			value = &builtinspb.Value{Name: name}
			updated.Values = append(updated.Values, value)
			byName[name] = value
		}
		if rule.GetDocumentation() != "" {
			value.Doc = rule.GetDocumentation()
		}
		if value.Callable == nil {
			value.Callable = &builtinspb.Callable{}
		}
		observed := convertAttributesToCallable(rule.GetAttribute())
		byParam := make(map[string]*builtinspb.Param)
		if observed != nil {
			for _, param := range observed.Params {
				byParam[param.Name] = param
			}
		}
		var merged []*builtinspb.Param
		seenParams := make(map[string]bool)
		for _, old := range value.Callable.Params {
			if old == nil || strings.TrimSpace(old.Name) == "" {
				return nil, fmt.Errorf("rule %q has an empty base parameter", name)
			}
			if !publicAttribute(old.Name) {
				continue
			}
			if seenParams[old.Name] {
				return nil, fmt.Errorf("rule %q has duplicate base parameter %q", name, old.Name)
			}
			seenParams[old.Name] = true
			if current, ok := byParam[old.Name]; ok {
				if current.Doc == "" {
					current.Doc = old.Doc
				}
				merged = append(merged, current)
				delete(byParam, old.Name)
			} else {
				merged = append(merged, old)
			}
		}
		// Preserve the existing signature order and append new attributes in
		// stable order, independent of the order supplied by Bazel.
		var newNames []string
		for paramName := range byParam {
			newNames = append(newNames, paramName)
		}
		slices.Sort(newNames)
		for _, paramName := range newNames {
			merged = append(merged, byParam[paramName])
		}
		value.Callable.Params = merged
	}
	slices.SortFunc(updated.Values, func(a, b *builtinspb.Value) int { return strings.Compare(a.GetName(), b.GetName()) })
	return updated, nil
}

// convertAttributesToCallable converts AttributeDefinitions to our Callable schema
func convertAttributesToCallable(attrs []*buildpb.AttributeDefinition) *builtinspb.Callable {
	if len(attrs) == 0 {
		return nil
	}

	callable := &builtinspb.Callable{
		Params: make([]*builtinspb.Param, 0, len(attrs)),
	}

	for _, attr := range attrs {
		// Bazel includes implicit/internal attributes that users cannot pass.
		if !publicAttribute(attr.GetName()) {
			continue
		}
		param := convertAttributeToParam(attr)
		callable.Params = append(callable.Params, param)
	}

	return callable
}

func publicAttribute(name string) bool {
	return !strings.HasPrefix(name, "$") && !strings.HasPrefix(name, ":") && !strings.HasPrefix(name, "_")
}

// convertAttributeToParam converts an AttributeDefinition to a Param
func convertAttributeToParam(attr *buildpb.AttributeDefinition) *builtinspb.Param {
	param := &builtinspb.Param{
		Name:        attr.GetName(),
		Type:        attributeTypeToString(attr.GetType()),
		Doc:         attr.GetDocumentation(),
		IsMandatory: attr.GetMandatory(),
	}

	// Try to extract default value if present
	if defaultVal := attr.GetDefault(); defaultVal != nil {
		param.DefaultValue = defaultValueToString(defaultVal)
	}

	return param
}

// attributeTypeToString converts Bazel attribute type to string representation
func attributeTypeToString(t buildpb.Attribute_Discriminator) string {
	switch t {
	case buildpb.Attribute_INTEGER:
		return "int"
	case buildpb.Attribute_STRING:
		return "str"
	case buildpb.Attribute_LABEL:
		return "Label"
	case buildpb.Attribute_OUTPUT:
		return "str"
	case buildpb.Attribute_STRING_LIST:
		return "list[str]"
	case buildpb.Attribute_LABEL_LIST:
		return "list[Label]"
	case buildpb.Attribute_OUTPUT_LIST:
		return "list[str]"
	case buildpb.Attribute_DISTRIBUTION_SET:
		return "list[str]"
	case buildpb.Attribute_LICENSE:
		return "License"
	case buildpb.Attribute_STRING_DICT:
		return "dict[str, str]"
	case buildpb.Attribute_FILESET_ENTRY_LIST:
		return "list[FilesetEntry]"
	case buildpb.Attribute_LABEL_LIST_DICT:
		return "dict[str, list[Label]]"
	case buildpb.Attribute_STRING_LIST_DICT:
		return "dict[str, list[str]]"
	case buildpb.Attribute_BOOLEAN:
		return "bool"
	case buildpb.Attribute_TRISTATE:
		return "int"
	case buildpb.Attribute_INTEGER_LIST:
		return "list[int]"
	case buildpb.Attribute_LABEL_DICT_UNARY:
		return "dict[str, Label]"
	case buildpb.Attribute_SELECTOR_LIST:
		return "select"
	case buildpb.Attribute_LABEL_KEYED_STRING_DICT:
		return "dict[Label, str]"
	default:
		return "unknown"
	}
}

// defaultValueToString converts an AttributeValue to a string representation
func defaultValueToString(val *buildpb.AttributeValue) string {
	if val.Int != nil {
		return fmt.Sprintf("%d", val.GetInt())
	}
	if val.String_ != nil {
		return fmt.Sprintf("%q", val.GetString_())
	}
	if val.Bool != nil {
		if val.GetBool() {
			return "True"
		}
		return "False"
	}
	if len(val.List) > 0 {
		var parts []string
		for _, item := range val.List {
			parts = append(parts, defaultValueToString(item))
		}
		return fmt.Sprintf("[%s]", strings.Join(parts, ", "))
	}
	if len(val.Dict) > 0 {
		var parts []string
		for _, kv := range val.Dict {
			parts = append(parts, fmt.Sprintf("%q: %s", kv.GetKey(), defaultValueToString(kv.GetValue())))
		}
		return fmt.Sprintf("{%s}", strings.Join(parts, ", "))
	}
	return ""
}
