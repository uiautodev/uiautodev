package core

import "github.com/uiautodev/uiautodev/webserver/device/internal/uitree"

// Rect represents a rectangle on screen.
type Rect = uitree.Rect

// Node represents a UI node returned by uiautomator dump
type Node = uitree.Node

// DefaultRootTagName is the tag name of a UI hierarchy root.
const DefaultRootTagName = uitree.DefaultRootTagName

// ParseUIXML parses a uiautomator window_dump XML and returns the root Node.
func ParseUIXML(xmlContent string) (*Node, error) {
	return uitree.ParseUIXML(xmlContent)
}

// FindNodesByXPathInTree finds nodes matching XPath within a Node tree.
func FindNodesByXPathInTree(tree *Node, xpath string) ([]Node, error) {
	return uitree.FindNodesByXPathInTree(tree, xpath)
}
