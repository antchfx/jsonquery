package jsonquery

import (
	"encoding/json"
	"fmt"
	"io"
	"io/ioutil"
	"net/http"
	"reflect"
	"sort"
	"strings"
	"unicode"
)

// A NodeType is the type of a Node.
type NodeType uint

const (
	// DocumentNode is a document object that, as the root of the document tree,
	// provides access to the entire XML document.
	DocumentNode NodeType = iota
	// ElementNode is an element.
	ElementNode
	// TextNode is the text content of a node.
	TextNode
)

// A Node consists of a NodeType and some Data (tag name for
// element nodes, content for text) and are part of a tree of Nodes.
type Node struct {
	Parent, PrevSibling, NextSibling, FirstChild, LastChild *Node

	Type NodeType
	Data string

	level int
	value interface{}
}

// Gets the JSON object value.
func (n *Node) Value() interface{} {
	return n.value
}

// ChildNodes gets all child nodes of the node.
func (n *Node) ChildNodes() []*Node {
	var a []*Node
	for nn := n.FirstChild; nn != nil; nn = nn.NextSibling {
		a = append(a, nn)
	}
	return a
}

// formatValue returns the text of a JSON string, number or boolean value.
// Numbers are formatted the way encoding/json writes them, which is also the
// string value that XPath expressions see. %v would write a number such as
// 1000000 as 1e+06.
func formatValue(v interface{}) string {
	if v == nil {
		return "null"
	}
	if f, ok := v.(float64); ok {
		if b, err := json.Marshal(f); err == nil {
			return string(b)
		}
	}
	return fmt.Sprintf("%v", v)
}

// InnerText will gets the value of the node and all its child nodes.
func (n *Node) InnerText() string {
	var output func(*strings.Builder, *Node)
	output = func(b *strings.Builder, n *Node) {
		if n.Type == TextNode {
			b.WriteString(formatValue(n.value))
			return
		}
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			output(b, child)
		}
	}
	var b strings.Builder
	output(&b, n)
	return b.String()
}

// xmlTextEscaper escapes the characters that are not allowed to appear
// literally in XML character data. Carriage returns must be references because
// XML parsers otherwise normalize them to line feeds.
var xmlTextEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "\r", "&#13;")

func escapeXMLText(text string) string {
	text = strings.Map(func(r rune) rune {
		// XML 1.0 excludes these characters even in character references.
		if (r < 0x20 && r != '\t' && r != '\n' && r != '\r') || r == '\uFFFE' || r == '\uFFFF' {
			return '\uFFFD'
		}
		return r
	}, text)
	return xmlTextEscaper.Replace(text)
}

// xmlElementName converts a JSON object key to a valid XML element name.
// Keys that are already valid names are returned unchanged. Any other
// character is replaced with "_", and a name that would not start with a
// letter, "_" or ":" is prefixed with "_", so "@type" becomes "_type" and
// "1abc" becomes "_1abc". An empty key becomes "element".
func xmlElementName(name string) string {
	if name == "" {
		return "element"
	}
	var b strings.Builder
	for i, r := range name {
		switch {
		case r == '_' || r == ':' || unicode.IsLetter(r):
			b.WriteRune(r)
		case i > 0 && (r == '-' || r == '.' || unicode.IsDigit(r) ||
			unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Mc, r)):
			b.WriteRune(r)
		case i == 0:
			// A digit, "-" or "." may not start a name but is kept
			// after the "_" prefix; anything else is replaced.
			b.WriteByte('_')
			if r == '-' || r == '.' || unicode.IsDigit(r) {
				b.WriteRune(r)
			}
		default:
			b.WriteByte('_')
		}
	}
	return b.String()
}

func outputXML(b *strings.Builder, n *Node, level int, skip bool) {
	level++
	if n.Type == TextNode {
		b.WriteString(escapeXMLText(formatValue(n.value)))
		return
	}
	if v := reflect.ValueOf(n.value); v.Kind() == reflect.Slice {
		tag := xmlElementName(n.Data)
		if n.FirstChild == nil && !skip {
			// An empty array still has a key to report; an empty
			// array nested in another array is already wrapped in
			// its parent element's tag.
			b.WriteString("<" + tag + "></" + tag + ">")
			return
		}
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			b.WriteString("<" + tag + ">")
			outputXML(b, child, level, true)
			b.WriteString("</" + tag + ">")
		}
	} else {
		d := xmlElementName(n.Data)
		if !skip {
			b.WriteString("<" + d + ">")
		}
		if reflect.TypeOf(n.value) != nil {
			for child := n.FirstChild; child != nil; child = child.NextSibling {
				outputXML(b, child, level, false)
			}
		}
		if !skip {
			b.WriteString("</" + d + ">")
		}
	}
}

// OutputXML prints the XML string. Characters excluded from XML 1.0 text
// are replaced with U+FFFD, and object keys that are not valid XML element
// names are sanitized as described for xmlElementName.
func (n *Node) OutputXML() string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="utf-8"?>`)
	b.WriteString("<root>")
	level := 0
	for n := n.FirstChild; n != nil; n = n.NextSibling {
		outputXML(&b, n, level, false)
	}
	b.WriteString("</root>")
	return b.String()
}

// SelectElement finds the first of child elements with the
// specified name.
func (n *Node) SelectElement(name string) *Node {
	for nn := n.FirstChild; nn != nil; nn = nn.NextSibling {
		if nn.Data == name {
			return nn
		}
	}
	return nil
}

// LoadURL loads the JSON document from the specified URL.
func LoadURL(url string) (*Node, error) {
	resp, err := http.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return nil, fmt.Errorf("unexpected HTTP status: %s", resp.Status)
	}
	return Parse(resp.Body)
}

func parseValue(x interface{}, top *Node, level int) {
	addNode := func(n *Node) {
		if n.level == top.level {
			top.NextSibling = n
			n.PrevSibling = top
			n.Parent = top.Parent
			if top.Parent != nil {
				top.Parent.LastChild = n
			}
		} else if n.level > top.level {
			n.Parent = top
			if top.FirstChild == nil {
				top.FirstChild = n
				top.LastChild = n
			} else {
				t := top.LastChild
				t.NextSibling = n
				n.PrevSibling = t
				top.LastChild = n
			}
		}
	}
	switch v := x.(type) {
	case []interface{}:
		// JSON array
		for _, vv := range v {
			n := &Node{Type: ElementNode, level: level, value: vv}
			addNode(n)
			parseValue(vv, n, level+1)
		}
	case map[string]interface{}:
		// JSON object
		// The Go’s map iteration order is random.
		// (https://blog.golang.org/go-maps-in-action#Iteration-order)
		var keys []string
		for key := range v {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			n := &Node{Data: key, Type: ElementNode, level: level, value: v[key]}
			addNode(n)
			parseValue(v[key], n, level+1)
		}
	default:
		// JSON types: string, number, boolean
		n := &Node{Data: formatValue(v), Type: TextNode, level: level, value: v}
		addNode(n)
	}
}

func parse(b []byte) (*Node, error) {
	var v interface{}
	if err := json.Unmarshal(b, &v); err != nil {
		return nil, err
	}
	doc := &Node{Type: DocumentNode}
	parseValue(v, doc, 1)
	return doc, nil
}

// Parse JSON document.
func Parse(r io.Reader) (*Node, error) {
	b, err := ioutil.ReadAll(r)
	if err != nil {
		return nil, err
	}
	return parse(b)
}
