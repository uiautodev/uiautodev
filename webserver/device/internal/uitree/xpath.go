package uitree

import (
	"fmt"
	"strings"

	"github.com/antchfx/xmlquery"
	goxpath "github.com/antchfx/xpath"
	"github.com/pkg/errors"
)

// ErrNoNodesFound is returned by FindElementsByXpath when the XPath matches no nodes.
var ErrNoNodesFound = errors.New("no nodes found for the given xpath")

// ErrInvalidXPath is returned when the XPath expression is invalid.
var ErrInvalidXPath = errors.New("invalid xpath expression")

// FindElementsByXpath returns the XML of the nodes matching the XPath query.
func FindElementsByXpath(xmlContent string, xpath string) ([]string, error) {
	doc, err := xmlquery.Parse(strings.NewReader(xmlContent))
	if err != nil {
		return nil, errors.Wrap(err, "failed to parse XML content")
	}
	_, err = goxpath.Compile(xpath) // Validate XPath
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidXPath, err)
	}
	nodes := xmlquery.Find(doc, xpath)
	if len(nodes) == 0 {
		return nil, ErrNoNodesFound
	}

	var results []string
	for _, node := range nodes {
		results = append(results, node.OutputXML(true))
	}
	return results, nil
}

// FindNodesByXPathInTree finds nodes matching XPath within a Node tree
func FindNodesByXPathInTree(tree *Node, xpath string) ([]Node, error) {
	// Convert tree to XML with ID attributes
	xmlContent, err := tree.ToXML()
	if err != nil {
		return nil, err
	}

	// Query using XPath
	matchedXMLs, err := FindElementsByXpath(xmlContent, xpath)
	if err != nil {
		// If no nodes found, return empty array (not an error)
		if errors.Is(err, ErrNoNodesFound) {
			return []Node{}, nil
		}
		return nil, err
	}

	// Extract IDs from matched XML
	matchedIDSet := make(map[string]bool)
	for _, xmlStr := range matchedXMLs {
		id := extractIDFromXML(xmlStr)
		if id != "" {
			matchedIDSet[id] = true
		}
	}

	if len(matchedIDSet) == 0 {
		return []Node{}, nil
	}

	// Collect matched nodes preserving order from tree
	var matchedNodes []Node
	collectNodesInOrder(tree, matchedIDSet, &matchedNodes)

	// Clear children to avoid returning large subtrees for each match.
	for i := range matchedNodes {
		matchedNodes[i].Children = nil
	}

	return matchedNodes, nil
}

// extractIDFromXML extracts the generated ID attribute (_id) from a node XML string
func extractIDFromXML(xmlStr string) string {
	doc, err := xmlquery.Parse(strings.NewReader(xmlStr))
	if err != nil {
		return ""
	}
	// Find the first element node (skip non-element nodes like XML declaration)
	node := doc.FirstChild
	for node != nil && node.Type != xmlquery.ElementNode {
		node = node.NextSibling
	}
	if node != nil {
		for _, attr := range node.Attr {
			if attr.Name.Local == xmlIDAttr {
				return attr.Value
			}
		}
	}
	return ""
}

// collectNodesInOrder collects nodes in tree traversal order if their ID is in the set
func collectNodesInOrder(node *Node, idSet map[string]bool, result *[]Node) {
	if idSet[node.ID] {
		*result = append(*result, *node)
	}
	for i := range node.Children {
		collectNodesInOrder(&node.Children[i], idSet, result)
	}
}
