package uitree

const (
	// DefaultNodeTagName is the tag name used for nodes without a class name.
	DefaultNodeTagName = "node"
	// DefaultRootTagName is the tag name of a UI hierarchy root.
	DefaultRootTagName = "hierarchy"
)

// Rect represents a rectangle on screen.
type Rect struct {
	X      int `json:"x"`
	Y      int `json:"y"`
	Width  int `json:"width"`
	Height int `json:"height"`
}

// Node represents a UI node returned by uiautomator dump
type Node struct {
	ID       string            `json:"id" example:"n-1"`
	TagName  string            `json:"tagName" example:"android.widget.TextView"`
	Rect     Rect              `json:"rect" example:"{\"x\":100,\"y\":200,\"width\":400,\"height\":100}"`
	Props    map[string]string `json:"props" example:"{\"class\":\"android.widget.TextView\",\"text\":\"Sign in\",\"bounds\":\"[100,200][500,300]\"}"`
	Children []Node            `json:"children,omitempty"`
}

// ToXML converts the node tree to XML.
func (node Node) ToXML() (string, error) {
	return NodeToXML(&node)
}
