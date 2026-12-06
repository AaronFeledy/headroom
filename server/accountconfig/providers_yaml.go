package accountconfig

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/config"
	"gopkg.in/yaml.v3"
)

func providerDocument(data []byte) (*yaml.Node, error) {
	if !utf8.Valid(data) {
		return nil, ErrUnsupportedProviderLayout
	}
	decoder := yaml.NewDecoder(bytes.NewReader(bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})))
	var doc, extra yaml.Node
	if err := decoder.Decode(&doc); err != nil && !errors.Is(err, io.EOF) {
		return nil, &ValidationError{cause: err}
	}
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return nil, ErrUnsupportedProviderLayout
	}
	if len(doc.Content) == 0 {
		doc = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}}}
	}
	root := doc.Content[0]
	if root.Kind == yaml.ScalarNode && root.Tag == "!!null" && root.Value == "" {
		root.Kind, root.Tag = yaml.MappingNode, "!!map"
	}
	if editableTree(root) != nil || editableMapping(root) != nil {
		return nil, ErrUnsupportedProviderLayout
	}
	var contents any
	if err := doc.Decode(&contents); err != nil {
		return nil, ErrUnsupportedProviderLayout
	}
	for i := 0; i < len(root.Content); i += 2 {
		if root.Content[i].Value != "providers" {
			continue
		}
		p := root.Content[i+1]
		if editableMapping(p) != nil {
			return nil, ErrUnsupportedProviderLayout
		}
		seen := make(map[string]bool, len(p.Content)/2)
		for j := 0; j < len(p.Content); j += 2 {
			id := strings.ToLower(p.Content[j].Value)
			if seen[id] {
				return nil, ErrUnsupportedProviderLayout
			}
			seen[id] = true
		}
	}
	return &doc, nil
}

func editProviderDocument(doc *yaml.Node, data []byte, target Target, cfg config.Config, request ProviderRequest) ([]byte, error) {
	providers, _, err := mappingChild(doc.Content[0], "providers", false)
	if err != nil {
		return nil, err
	}
	provider, key, err := mappingChild(providers, request.ID, true)
	if err != nil {
		return nil, err
	}
	for i := 0; i < len(provider.Content); i += 2 {
		if provider.Content[i].Value == "enabled" {
			scalar := provider.Content[i+1]
			if scalar.Kind != yaml.ScalarNode {
				return nil, ErrUnsupportedProviderLayout
			}
			scalar.Tag, scalar.Value, scalar.Style = "!!bool", strconv.FormatBool(request.Enabled), 0
			return encodeProviderEdit(doc, data, target, cfg, request, key)
		}
	}
	provider.Content = append(provider.Content, strNode("enabled"), &yaml.Node{
		Kind: yaml.ScalarNode, Tag: "!!bool", Value: strconv.FormatBool(request.Enabled),
	})
	return encodeProviderEdit(doc, data, target, cfg, request, key)
}

func encodeProviderEdit(doc *yaml.Node, data []byte, target Target, cfg config.Config, req ProviderRequest, key string) ([]byte, error) {
	want := cfg.Providers[req.ID]
	want.Enabled = req.Enabled
	cfg.Providers[req.ID] = want
	return encodeVerified(doc, data, func(candidate []byte) error {
		if err := verifyProviderYAML(data, candidate, key, req.Enabled); err != nil {
			return err
		}
		effective, err := config.Check(candidate, target.options())
		if err != nil {
			return validationError(err)
		}
		if !reflect.DeepEqual(effective, cfg) {
			return ErrUnsupportedProviderLayout
		}
		return nil
	})
}

func verifyProviderYAML(before, after []byte, key string, enabled bool) error {
	var original, candidate any
	if err := yaml.Unmarshal(before, &original); err != nil {
		return &ValidationError{cause: err}
	}
	if err := yaml.Unmarshal(after, &candidate); err != nil {
		return &ValidationError{cause: err}
	}
	if original == nil {
		original = map[string]any{}
	}
	parent := original
	for _, part := range []string{"providers", key} {
		value, ok := genericGet(parent, part)
		if !ok {
			value = map[string]any{}
			if !genericSet(parent, part, value) {
				return ErrUnsupportedProviderLayout
			}
		}
		parent = value
	}
	if !genericSet(parent, "enabled", enabled) || !reflect.DeepEqual(original, candidate) {
		return ErrUnsupportedProviderLayout
	}
	return nil
}

func providerLayoutError(err error, request ProviderRequest) error {
	if errors.Is(err, ErrUnsupportedLayout) || errors.Is(err, ErrUnsupportedProviderLayout) {
		return fmt.Errorf("%w:\nproviders:\n  %s:\n    enabled: %t", ErrUnsupportedProviderLayout, request.ID, request.Enabled)
	}
	return err
}
