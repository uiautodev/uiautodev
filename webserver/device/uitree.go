package device

import "github.com/uiautodev/uiautodev/webserver/device/internal/uitree"

// Rect represents a rectangle on screen.
type Rect = uitree.Rect

// Node represents a UI node returned by uiautomator dump
type Node = uitree.Node

// ErrNoNodesFound is returned by FindElementsByXpath when the XPath matches no nodes.
var ErrNoNodesFound = uitree.ErrNoNodesFound

// ErrInvalidXPath is returned when the XPath expression is invalid.
var ErrInvalidXPath = uitree.ErrInvalidXPath

var (
	ParseUIXML             = uitree.ParseUIXML
	NodeToXML              = uitree.NodeToXML
	FindElementsByXpath    = uitree.FindElementsByXpath
	FindNodesByXPathInTree = uitree.FindNodesByXPathInTree
)
