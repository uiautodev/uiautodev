package uitree

import (
	"encoding/xml"
	"fmt"
	"regexp"
	"strings"

	"github.com/pkg/errors"
)

// xmlIDAttr is the attribute name used to carry the generated node ID when
// serializing a Node tree to XML. It is prefixed with "_" to distinguish it
// from data attributes coming from the source (Android/WDA/Harmony).
const xmlIDAttr = "_id"

// isValidXMLName checks if the name matches XML name regex: ^(?![Xx][Mm][Ll])[A-Za-z_][A-Za-z0-9_.-]*$
func isValidXMLName(name string) bool {
	if name == "" {
		return false
	}
	// Check if starts with XML (case insensitive)
	if strings.HasPrefix(strings.ToUpper(name), "XML") {
		return false
	}
	// XML name regex
	reg := regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]*$`)
	return reg.MatchString(name)
}

// xmlNode is a helper type for XML marshaling with dynamic tag names
type xmlNode struct {
	Attrs    []xml.Attr
	Children []xmlNode
}

// MarshalXML implements xml.Marshaler interface for xmlNode
func (xn xmlNode) MarshalXML(e *xml.Encoder, start xml.StartElement) error {
	// Determine tag name from class attribute or use "node"
	tagName := DefaultNodeTagName
	for _, attr := range xn.Attrs {
		if attr.Name.Local == "class" && isValidXMLName(attr.Value) {
			tagName = attr.Value
			break
		}
	}
	if tagName != DefaultNodeTagName {
		// Remove class attribute to avoid duplication
		var filteredAttrs []xml.Attr
		for _, attr := range xn.Attrs {
			if attr.Name.Local != "class" {
				filteredAttrs = append(filteredAttrs, attr)
			}
		}
		xn.Attrs = filteredAttrs
	}

	// Create start element with dynamic tag name
	start.Name.Local = tagName
	start.Attr = xn.Attrs

	if err := e.EncodeToken(start); err != nil {
		return err
	}

	// Encode children
	for _, child := range xn.Children {
		if err := e.Encode(child); err != nil {
			return err
		}
	}

	// End element
	if err := e.EncodeToken(start.End()); err != nil {
		return err
	}

	return nil
}

// NodeToXML converts a Node tree back to XML format (uiautomator dump compatible).
func NodeToXML(node *Node) (string, error) {
	if node == nil {
		return "", errors.New("node is nil")
	}

	var convertToXML func(n Node, isRoot bool) xmlNode
	convertToXML = func(n Node, isRoot bool) xmlNode {
		xn := xmlNode{
			Attrs:    []xml.Attr{},
			Children: []xmlNode{},
		}

		// Add generated ID attribute first
		xn.Attrs = append(xn.Attrs, xml.Attr{Name: xml.Name{Local: xmlIDAttr}, Value: n.ID})

		// Add the rect for non-root nodes to ease XML -> Node conversion
		if !isRoot {
			xn.Attrs = append(xn.Attrs, xml.Attr{Name: xml.Name{Local: "_rect"}, Value: rectToStr(n.Rect)})
		}

		// Add all props as attributes (Props are strings)
		for k, v := range n.Props {
			xn.Attrs = append(xn.Attrs, xml.Attr{Name: xml.Name{Local: k}, Value: v})
		}
		// Convert children
		for _, child := range n.Children {
			xn.Children = append(xn.Children, convertToXML(child, false))
		}
		return xn
	}

	var root xmlNode
	if node.TagName == DefaultRootTagName {
		// Hierarchy root. The "class" attribute is consumed by MarshalXML to
		// emit the <hierarchy> tag.
		root = xmlNode{
			Attrs:    []xml.Attr{{Name: xml.Name{Local: "class"}, Value: DefaultRootTagName}},
			Children: []xmlNode{},
		}
		for _, child := range node.Children {
			root.Children = append(root.Children, convertToXML(child, false))
		}
	} else {
		// Non-hierarchy roots (e.g. iOS Application) are serialized as-is,
		// preserving their tag name and attributes.
		root = convertToXML(*node, true)
	}

	// Generated size attribute on the root element, prefixed with "_" to
	// distinguish it from data attributes coming from the source.
	root.Attrs = ensureAttr(root.Attrs, "_size", fmt.Sprintf("%dx%d", node.Rect.Width, node.Rect.Height))

	// Marshal to XML with indentation
	output, err := xml.MarshalIndent(root, "", "  ")
	if err != nil {
		return "", errors.Wrap(err, "failed to marshal XML")
	}

	// Add XML declaration
	xmlStr := xml.Header + string(output)
	return xmlStr, nil
}

// ensureAttr appends the attribute name=value to attrs unless an attribute with
// the same name already exists.
func ensureAttr(attrs []xml.Attr, name, value string) []xml.Attr {
	for _, a := range attrs {
		if a.Name.Local == name {
			return attrs
		}
	}
	return append(attrs, xml.Attr{Name: xml.Name{Local: name}, Value: value})
}

// rectToStr formats a Rect as "x,y,width,height".
func rectToStr(r Rect) string {
	return fmt.Sprintf("%d,%d,%d,%d", r.X, r.Y, r.Width, r.Height)
}
