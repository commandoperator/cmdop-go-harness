// Package skills loads explicitly selected local Agent Skills documents.
// It never runs scripts, resolves references, installs skills or grants tools.
package skills

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"go.yaml.in/yaml/v4"
)

const (
	maxFileBytes   = 128 << 10
	maxHeaderBytes = 16 << 10
)

var (
	ErrConfig   = errors.New("skills: invalid configuration")
	ErrFormat   = errors.New("skills: invalid skill document")
	ErrLimit    = errors.New("skills: size or count limit exceeded")
	ErrRead     = errors.New("skills: catalog read failed")
	ErrNotFound = errors.New("skills: skill not found")
	ErrRevision = errors.New("skills: reviewed revision does not match")
	skillName   = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
)

// Info is untrusted discovery metadata. Revision hashes the entire raw SKILL.md.
type Info struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Revision    string `json:"revision"`
}

// Document is a parsed, reviewable snapshot. Optional fields are inert metadata;
// in particular AllowedTools never confers execution authority.
type Document struct {
	Info          Info              `json:"info"`
	License       string            `json:"license,omitempty"`
	Compatibility string            `json:"compatibility,omitempty"`
	AllowedTools  string            `json:"allowed_tools,omitempty"`
	Metadata      map[string]string `json:"metadata,omitempty"`
	Body          string            `json:"body"`
}

// Activation identifies the exact reviewed snapshot and its Markdown body.
// The caller, not this package, decides whether and how to use that text.
type Activation struct {
	Info Info   `json:"info"`
	Body string `json:"body"`
}

func validName(s string) bool {
	return len(s) > 0 && len(s) <= 64 && skillName.MatchString(s)
}

func validText(s string) bool {
	return utf8.ValidString(s) && strings.IndexFunc(s, func(r rune) bool {
		return unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t'
	}) < 0
}

func boundedString(s string, max int, nonempty bool) bool {
	return validText(s) && utf8.RuneCountInString(s) <= max &&
		(!nonempty || strings.TrimSpace(s) != "")
}

// Parse reads the strict local SKILL.md subset from caller-provided text.
// dirName is the expected directory identity, not a filesystem path.
// Markdown body bytes and original-document digest are preserved, including
// CRLF line endings. No body instruction is interpreted or executed.
func Parse(dirName, raw string) (Document, error) {
	if !validName(dirName) {
		return Document{}, ErrFormat
	}
	if len(raw) > maxFileBytes {
		return Document{}, ErrLimit
	}
	if !validText(raw) {
		return Document{}, ErrFormat
	}
	header, body, err := splitFrontmatter(raw)
	if err != nil {
		return Document{}, err
	}
	dec := yaml.NewDecoder(strings.NewReader(header))
	var doc, extra yaml.Node
	if dec.Decode(&doc) != nil || dec.Decode(&extra) != io.EOF ||
		doc.Kind != yaml.DocumentNode || len(doc.Content) != 1 {
		return Document{}, ErrFormat
	}
	root := doc.Content[0]
	if !mapping(root, 6) {
		return Document{}, ErrFormat
	}
	out := Document{Body: body}
	seen := make(map[string]bool, 6)
	for i := 0; i < len(root.Content); i += 2 {
		key, value := root.Content[i], root.Content[i+1]
		k, ok := scalar(key)
		if !ok || seen[k] {
			return Document{}, ErrFormat
		}
		seen[k] = true
		if k == "metadata" {
			out.Metadata, err = metadata(value)
			if err != nil {
				return Document{}, err
			}
			continue
		}
		v, ok := scalar(value)
		if !ok {
			return Document{}, ErrFormat
		}
		switch k {
		case "name":
			if v != dirName {
				return Document{}, ErrFormat
			}
			out.Info.Name = v
		case "description":
			if !boundedString(v, 1024, true) {
				return Document{}, ErrFormat
			}
			out.Info.Description = v
		case "license":
			if !boundedString(v, 512, false) {
				return Document{}, ErrFormat
			}
			out.License = v
		case "compatibility":
			if !boundedString(v, 500, true) {
				return Document{}, ErrFormat
			}
			out.Compatibility = v
		case "allowed-tools":
			if !boundedString(v, 2048, false) {
				return Document{}, ErrFormat
			}
			out.AllowedTools = v
		default:
			return Document{}, ErrFormat
		}
	}
	if !seen["name"] || !seen["description"] {
		return Document{}, ErrFormat
	}
	sum := sha256.Sum256([]byte(raw))
	out.Info.Revision = hex.EncodeToString(sum[:])
	return out, nil
}

func splitFrontmatter(raw string) (header, body string, err error) {
	first, rest, ok := strings.Cut(raw, "\n")
	if !ok || strings.TrimSuffix(first, "\r") != "---" {
		return "", "", ErrFormat
	}
	for offset := 0; offset <= len(rest); {
		line, after, hasLF := strings.Cut(rest[offset:], "\n")
		if strings.TrimSuffix(line, "\r") == "---" {
			if offset > maxHeaderBytes {
				return "", "", ErrLimit
			}
			return rest[:offset], after, nil
		}
		if offset+len(line) > maxHeaderBytes {
			return "", "", ErrLimit
		}
		if !hasLF {
			break
		}
		offset += len(line) + 1
	}
	return "", "", ErrFormat
}

func mapping(n *yaml.Node, max int) bool {
	return n != nil && n.Kind == yaml.MappingNode && n.Tag == "!!map" &&
		n.Anchor == "" && n.Alias == nil && len(n.Content)%2 == 0 &&
		len(n.Content)/2 <= max
}

func scalar(n *yaml.Node) (string, bool) {
	if n == nil || n.Kind != yaml.ScalarNode || n.Tag != "!!str" ||
		n.Anchor != "" || n.Alias != nil || !validText(n.Value) {
		return "", false
	}
	return n.Value, true
}

func metadata(n *yaml.Node) (map[string]string, error) {
	if !mapping(n, 32) {
		return nil, ErrFormat
	}
	m := make(map[string]string, len(n.Content)/2)
	for i := 0; i < len(n.Content); i += 2 {
		k, okK := scalar(n.Content[i])
		v, okV := scalar(n.Content[i+1])
		_, duplicate := m[k]
		if !okK || !okV || duplicate || !boundedString(k, 128, true) ||
			!boundedString(v, 1024, false) {
			return nil, ErrFormat
		}
		m[k] = v
	}
	return m, nil
}
