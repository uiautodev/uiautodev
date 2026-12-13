package device

// ScreenElement is a flattened, screen-oriented view of one UI node. It keeps
// only what a client needs to understand the current screen and tap a target,
// hiding the platform differences between Android, iOS and HarmonyOS props.
type ScreenElement struct {
	Index      int    `json:"index"`
	Type       string `json:"type"`
	Text       string `json:"text,omitempty"`
	Label      string `json:"label,omitempty"`
	Name       string `json:"name,omitempty"`
	Value      string `json:"value,omitempty"`
	Identifier string `json:"identifier,omitempty"`
	Rect       Rect   `json:"rect"`
	CenterX    int    `json:"center_x"`
	CenterY    int    `json:"center_y"`
	Focused    bool   `json:"focused,omitempty"`
	Selected   bool   `json:"selected,omitempty"`
	Checked    bool   `json:"checked,omitempty"`
	Disabled   bool   `json:"disabled,omitempty"`
}

// CollectScreenElements flattens a UI tree into the elements currently visible
// on screen, in document order. Nodes without text, a label/value or an
// interaction flag are skipped as layout noise, as are hidden and zero-sized
// nodes, so the result stays readable for an LLM.
//
// screen is the visible screen rect: nodes lying entirely outside it are
// dropped, which removes off-screen pages a platform source still reports
// (e.g. iOS home screen pages). A zero-sized screen disables that check.
func CollectScreenElements(root *Node, screen Rect) []ScreenElement {
	elements := []ScreenElement{}
	if root == nil {
		return elements
	}
	// Platform sources repeat some elements (e.g. iOS status bar overlays and
	// duplicated accessibility nodes), so identical descriptors are kept once.
	seen := map[ScreenElement]bool{}
	var walk func(node *Node)
	walk = func(node *Node) {
		if element, ok := screenElementFromNode(node, screen); ok {
			if !seen[element] {
				seen[element] = true
				element.Index = len(elements) + 1
				elements = append(elements, element)
			}
		}
		for i := range node.Children {
			walk(&node.Children[i])
		}
	}
	for i := range root.Children {
		walk(&root.Children[i])
	}
	return elements
}

// screenElementFromNode converts one node when it is worth reporting.
func screenElementFromNode(node *Node, screen Rect) (ScreenElement, bool) {
	props := node.Props
	rect := node.Rect
	if rect.Width <= 0 || rect.Height <= 0 {
		return ScreenElement{}, false
	}
	if screen.Width > 0 && screen.Height > 0 && !rectsIntersect(rect, screen) {
		return ScreenElement{}, false
	}
	if isFalseProp(props, "visible", "visible-to-user") {
		return ScreenElement{}, false
	}
	element := ScreenElement{
		Type:       node.TagName,
		Text:       props["text"],
		Label:      firstProp(props, "content-desc", "hint", "label", "description"),
		Name:       props["name"],
		Value:      props["value"],
		Identifier: firstProp(props, "resource-id", "rawIdentifier", "accessibilityId", "id", "key"),
		Rect:       rect,
		CenterX:    rect.X + rect.Width/2,
		CenterY:    rect.Y + rect.Height/2,
		Focused:    isTrueProp(props, "focused", "hasFocus"),
		Selected:   isTrueProp(props, "selected"),
		Checked:    isTrueProp(props, "checked"),
		Disabled:   isFalseProp(props, "enabled"),
	}
	interactive := isTrueProp(props, "clickable", "long-clickable", "longClickable", "checkable")
	if !interactive && element.Text == "" && element.Label == "" &&
		element.Name == "" && element.Value == "" {
		return ScreenElement{}, false
	}
	return element, true
}

// rectsIntersect reports whether two rects overlap. Rect edges are exclusive,
// so a node starting exactly at the screen's right/bottom edge does not count.
func rectsIntersect(a, b Rect) bool {
	return a.X < b.X+b.Width && b.X < a.X+a.Width &&
		a.Y < b.Y+b.Height && b.Y < a.Y+a.Height
}

// firstProp returns the first non-empty prop among the given keys.
func firstProp(props map[string]string, keys ...string) string {
	for _, key := range keys {
		if value := props[key]; value != "" {
			return value
		}
	}
	return ""
}

// isTrueProp reports whether any of the given props is "true".
func isTrueProp(props map[string]string, keys ...string) bool {
	for _, key := range keys {
		if props[key] == "true" {
			return true
		}
	}
	return false
}

// isFalseProp reports whether any of the given props is "false".
func isFalseProp(props map[string]string, keys ...string) bool {
	for _, key := range keys {
		if props[key] == "false" {
			return true
		}
	}
	return false
}
