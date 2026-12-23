package wizard

import (
	"bytes"
	"fmt"
	"slices"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"
)

// SetMongoTag changes the image tag of the MongoDB container in compose.yaml and
// leaves everything else as it is.
func SetMongoTag(compose []byte, tag string) ([]byte, error) {
	old, ok := MongoImageTag(compose)
	if !ok {
		return nil, fmt.Errorf("mongo image tag not found")
	}

	var root yaml.Node
	if err := yaml.Unmarshal(compose, &root); err != nil {
		return nil, err
	}
	if len(root.Content) == 0 {
		return nil, fmt.Errorf("empty YAML document")
	}

	services := mappingValue(root.Content[0], "services")
	mongo := mappingValue(services, "mongo")
	image := mappingValue(mongo, "image")
	if image == nil {
		return nil, fmt.Errorf("mongo image not found")
	}
	if image.Kind != yaml.ScalarNode || image.Style == yaml.LiteralStyle || image.Style == yaml.FoldedStyle {
		return nil, fmt.Errorf("unsupported mongo image value")
	}
	if len(old) > len(image.Value) || !bytes.HasSuffix([]byte(image.Value), []byte(old)) {
		return nil, fmt.Errorf("mongo image tag not found")
	}

	lineStart := 0
	for line := 1; line < image.Line; line++ {
		next := bytes.IndexByte(compose[lineStart:], '\n')
		if next < 0 {
			return nil, fmt.Errorf("invalid mongo image position")
		}
		lineStart += next + 1
	}

	offset := lineStart
	for column := 1; column < image.Column; column++ {
		if offset >= len(compose) {
			return nil, fmt.Errorf("invalid mongo image position")
		}
		_, size := utf8.DecodeRune(compose[offset:])
		offset += size
	}
	if offset >= len(compose) {
		return nil, fmt.Errorf("invalid mongo image position")
	}

	valueStart := offset
	if compose[valueStart] == '\'' || compose[valueStart] == '"' {
		valueStart++
	}
	if valueStart > len(compose) || !bytes.HasPrefix(compose[valueStart:], []byte(image.Value)) {
		return nil, fmt.Errorf("mongo image value does not match YAML node")
	}

	tagStart := valueStart + len(image.Value) - len(old)
	result := slices.Concat(compose[:tagStart], []byte(tag), compose[tagStart+len(old):])
	got, ok := MongoImageTag(result)
	if !ok || got != tag {
		return nil, fmt.Errorf("failed to set mongo image tag")
	}
	return result, nil
}

func mappingValue(node *yaml.Node, key string) *yaml.Node {
	if node == nil || node.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == key {
			return node.Content[i+1]
		}
	}
	return nil
}
