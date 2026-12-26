package isapi

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strings"
)

// XMLMaxBytes is the maximum accepted XML body size, mirroring the Python
// client's _XML_MAX_BYTES (8 MiB).
const XMLMaxBytes = 8 * 1024 * 1024

var (
	// ErrDTD is returned when a document contains a DOCTYPE or ENTITY
	// declaration. Device XML never legitimately needs either, and rejecting
	// them prevents entity-expansion attacks.
	ErrDTD = errors.New("XML contains DOCTYPE/ENTITY")
	// ErrXMLTooLarge is returned for documents larger than XMLMaxBytes.
	ErrXMLTooLarge = errors.New("XML response exceeds 8 MiB")
)

// Node is one element of a small read-only XML DOM. It mirrors the subset of
// Python's ElementTree used by the original client: direct-child and
// descendant search plus findtext. Tag holds the local name, so XML namespace
// declarations and prefixes are stripped by encoding/xml automatically.
type Node struct {
	Tag      string
	Children []*Node

	// text is the element's direct character data (not descendants').
	text string
}

// Text returns the element's own character data with surrounding whitespace
// trimmed. It never includes text belonging to child elements.
func (n *Node) Text() string {
	if n == nil {
		return ""
	}
	return strings.TrimSpace(n.text)
}

// FindText returns the text of the first node matching path, or def when no
// node matches. A matching but empty element yields "" (like ElementTree's
// findtext).
func (n *Node) FindText(path, def string) string {
	if n == nil {
		return def
	}
	hit := n.findFirst(path)
	if hit == nil {
		return def
	}
	return hit.Text()
}

// findFirst returns the first node matching path without allocating a slice of
// all matches.
func (n *Node) findFirst(path string) *Node {
	if n == nil {
		return nil
	}
	path = strings.TrimSpace(path)
	if path == "" || path == "." {
		return n
	}
	if rest, ok := strings.CutPrefix(path, ".//"); ok {
		parts := strings.Split(rest, "/")
		if len(parts) == 1 {
			return n.firstDescendant(parts[0])
		}
		for _, a := range n.descendants(parts[0]) {
			if hit := firstChildPath(a, parts[1:]); hit != nil {
				return hit
			}
		}
		return nil
	}
	path = strings.TrimPrefix(path, "./")
	return firstChildPath(n, strings.Split(path, "/"))
}

func firstChildPath(n *Node, parts []string) *Node {
	cur := n
	for _, part := range parts {
		if part == "" || part == "." {
			continue
		}
		var next *Node
		for _, child := range cur.Children {
			if child.Tag == part {
				next = child
				break
			}
		}
		if next == nil {
			return nil
		}
		cur = next
	}
	return cur
}

func (n *Node) firstDescendant(tag string) *Node {
	if n == nil {
		return nil
	}
	stack := make([]*Node, 0, len(n.Children))
	for i := len(n.Children) - 1; i >= 0; i-- {
		stack = append(stack, n.Children[i])
	}
	for len(stack) > 0 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if cur.Tag == tag {
			return cur
		}
		for i := len(cur.Children) - 1; i >= 0; i-- {
			stack = append(stack, cur.Children[i])
		}
	}
	return nil
}

// FindAll returns every node matching path. "tag" selects direct children,
// ".//tag" selects descendants at any depth, and "a/b" walks a chain of
// direct children. A path of "." (or "") returns the receiver.
func (n *Node) FindAll(path string) []*Node {
	if n == nil {
		return nil
	}
	path = strings.TrimSpace(path)
	if path == "" || path == "." {
		return []*Node{n}
	}
	if strings.HasPrefix(path, ".//") {
		rest := strings.TrimPrefix(path, ".//")
		parts := strings.Split(rest, "/")
		cur := n.descendants(parts[0])
		for _, part := range parts[1:] {
			if part == "" {
				continue
			}
			cur = childrenNamed(cur, part)
		}
		return cur
	}
	if strings.HasPrefix(path, "./") {
		path = strings.TrimPrefix(path, "./")
	}
	parts := strings.Split(path, "/")
	cur := []*Node{n}
	for _, part := range parts {
		if part == "" || part == "." {
			continue
		}
		cur = childrenNamed(cur, part)
	}
	return cur
}

func (n *Node) descendants(tag string) []*Node {
	if n == nil {
		return nil
	}
	var out []*Node
	stack := make([]*Node, 0, len(n.Children))
	for i := len(n.Children) - 1; i >= 0; i-- {
		stack = append(stack, n.Children[i])
	}
	for len(stack) > 0 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if cur.Tag == tag {
			out = append(out, cur)
		}
		for i := len(cur.Children) - 1; i >= 0; i-- {
			stack = append(stack, cur.Children[i])
		}
	}
	return out
}

func childrenNamed(parents []*Node, tag string) []*Node {
	var out []*Node
	for _, parent := range parents {
		for _, child := range parent.Children {
			if child.Tag == tag {
				out = append(out, child)
			}
		}
	}
	return out
}

// ParseXML decodes an XML document into a Node tree. Like the Python client it
// refuses DOCTYPE/ENTITY declarations and documents larger than 8 MiB.
func ParseXML(data []byte, tag string) (*Node, error) {
	label := strings.TrimSpace(tag)
	if label == "" {
		label = "XML"
	}
	if err := checkXMLSafety(data, label); err != nil {
		return nil, err
	}
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})

	dec := xml.NewDecoder(bytes.NewReader(data))
	dec.Strict = true
	root, err := decodeNode(dec)
	if err != nil {
		return nil, fmt.Errorf("%s解析失败: %w", label, err)
	}
	return root, nil
}

func checkXMLSafety(data []byte, label string) error {
	if len(data) > XMLMaxBytes {
		return fmt.Errorf("%s响应过大, 已拒绝解析: %w", label, ErrXMLTooLarge)
	}
	if containsDTDOrEntity(data) {
		return fmt.Errorf("%s含 DOCTYPE/ENTITY, 已拒绝解析: %w", label, ErrDTD)
	}
	return nil
}

// containsDTDOrEntity scans the entire document for "<!doctype" or "<!entity"
// case-insensitively without allocating a lowercased copy.
func containsDTDOrEntity(data []byte) bool {
	offset := 0
	for {
		idx := bytes.Index(data[offset:], []byte("<!"))
		if idx < 0 {
			return false
		}
		pos := offset + idx + 2
		rest := data[pos:]
		if hasFoldPrefixASCII(rest, "doctype") || hasFoldPrefixASCII(rest, "entity") {
			return true
		}
		offset = pos
	}
}

func hasFoldPrefixASCII(data []byte, lowerPrefix string) bool {
	if len(data) < len(lowerPrefix) {
		return false
	}
	for i := 0; i < len(lowerPrefix); i++ {
		b := data[i]
		if b >= 'A' && b <= 'Z' {
			b += 'a' - 'A'
		}
		if b != lowerPrefix[i] {
			return false
		}
	}
	return true
}

func decodeNode(dec *xml.Decoder) (*Node, error) {
	type frame struct {
		node  *Node
		first string
		more  *strings.Builder
	}
	var root *Node
	var stack []frame
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			node := &Node{Tag: t.Name.Local}
			if len(stack) == 0 {
				if root != nil {
					return nil, errors.New("multiple root elements")
				}
				root = node
			} else {
				parent := stack[len(stack)-1].node
				parent.Children = append(parent.Children, node)
			}
			stack = append(stack, frame{node: node})
		case xml.CharData:
			if len(stack) > 0 && len(t) > 0 {
				top := &stack[len(stack)-1]
				if top.more != nil {
					top.more.Write(t)
				} else if top.first == "" {
					top.first = string(t)
				} else {
					var sb strings.Builder
					sb.Grow(len(top.first) + len(t))
					sb.WriteString(top.first)
					sb.Write(t)
					top.more = &sb
				}
			}
		case xml.EndElement:
			if len(stack) == 0 {
				return nil, errors.New("unexpected end element")
			}
			top := &stack[len(stack)-1]
			if top.more != nil {
				top.node.text = top.more.String()
			} else if top.first != "" {
				top.node.text = top.first
			}
			stack = stack[:len(stack)-1]
		}
	}
	if root == nil {
		return nil, errors.New("empty XML document")
	}
	return root, nil
}
