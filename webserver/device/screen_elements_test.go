package device

import "testing"

const screenElementsXML = `<?xml version='1.0' encoding='utf-8' standalone='yes' ?>
<hierarchy rotation="0" width="1080" height="1920">
  <node index="0" class="android.widget.FrameLayout" bounds="[0,0][1080,1920]">
    <node index="0" class="android.widget.LinearLayout" resource-id="com.example:id/list" bounds="[0,100][1080,900]" />
    <node index="1" class="android.widget.TextView" text="Hello" resource-id="com.example:id/text" bounds="[10,10][200,50]" />
    <node index="2" class="android.widget.Button" content-desc="Login" clickable="true" bounds="[20,60][220,120]" />
    <node index="3" class="android.widget.TextView" text="Covered" visible-to-user="false" bounds="[0,200][100,240]" />
    <node index="4" class="android.widget.TextView" text="Empty" bounds="[0,0][0,0]" />
    <node index="5" class="android.widget.Switch" text="On" checkable="true" checked="true" enabled="false" focused="true" bounds="[852,430][988,518]" />
    <node index="6" class="ios.widget.Button" label="Save" name="saveButton" value="off" selected="true" bounds="[100,1000][300,1100]" />
    <node index="7" class="android.widget.TextView" text="Offscreen" visible="false" bounds="[0,1900][100,1920]" />
  </node>
</hierarchy>`

func TestCollectScreenElements(t *testing.T) {
	root, err := ParseUIXML(screenElementsXML)
	if err != nil {
		t.Fatalf("ParseUIXML failed: %v", err)
	}
	elements := CollectScreenElements(root, Rect{Width: 1080, Height: 1920})

	// Hidden, zero-sized, identifier-only and invisible nodes are skipped.
	if len(elements) != 4 {
		t.Fatalf("expected 4 elements, got %d: %+v", len(elements), elements)
	}

	text := elements[0]
	if text.Index != 1 || text.Text != "Hello" || text.Type != "android.widget.TextView" {
		t.Errorf("unexpected first element: %+v", text)
	}
	if text.Rect != (Rect{X: 10, Y: 10, Width: 190, Height: 40}) {
		t.Errorf("unexpected rect: %+v", text.Rect)
	}
	if text.CenterX != 105 || text.CenterY != 30 {
		t.Errorf("unexpected center: %d,%d", text.CenterX, text.CenterY)
	}
	if text.Identifier != "com.example:id/text" {
		t.Errorf("unexpected identifier: %q", text.Identifier)
	}

	button := elements[1]
	if button.Label != "Login" || button.Identifier != "" {
		t.Errorf("unexpected button mapping: %+v", button)
	}

	sw := elements[2]
	if !sw.Checked || !sw.Disabled || !sw.Focused || sw.Selected {
		t.Errorf("unexpected switch states: %+v", sw)
	}

	ios := elements[3]
	if ios.Label != "Save" || ios.Name != "saveButton" || ios.Value != "off" || !ios.Selected {
		t.Errorf("unexpected iOS mapping: %+v", ios)
	}
}

func TestCollectScreenElementsNilRoot(t *testing.T) {
	if elements := CollectScreenElements(nil, Rect{}); len(elements) != 0 {
		t.Errorf("expected no elements, got %+v", elements)
	}
}

func TestCollectScreenElementsIdentifierOnlySkipped(t *testing.T) {
	root, err := ParseUIXML(`<hierarchy width="100" height="100">
  <node class="android.widget.FrameLayout" resource-id="com.example:id/root" bounds="[0,0][100,100]" />
</hierarchy>`)
	if err != nil {
		t.Fatalf("ParseUIXML failed: %v", err)
	}
	if elements := CollectScreenElements(root, Rect{Width: 100, Height: 100}); len(elements) != 0 {
		t.Errorf("expected no elements, got %+v", elements)
	}
}

func TestCollectScreenElementsSkipsOffscreenNodes(t *testing.T) {
	root, err := ParseUIXML(`<hierarchy width="393" height="852">
  <node class="XCUIElementTypeIcon" name="Fitness" bounds="[29,78][93,164]" />
  <node class="XCUIElementTypeOther" name="dewey-search-bar" bounds="[393,0][786,152]" />
  <node class="XCUIElementTypeStaticText" text="Below the fold" bounds="[0,900][200,940]" />
</hierarchy>`)
	if err != nil {
		t.Fatalf("ParseUIXML failed: %v", err)
	}
	elements := CollectScreenElements(root, Rect{Width: 393, Height: 852})
	if len(elements) != 1 {
		t.Fatalf("expected only the on-screen element, got %+v", elements)
	}
	if elements[0].Name != "Fitness" {
		t.Errorf("unexpected element: %+v", elements[0])
	}
}

func TestCollectScreenElementsDeduplicates(t *testing.T) {
	root, err := ParseUIXML(`<hierarchy width="393" height="852">
  <node class="XCUIElementTypeButton" label="Dictate" name="Dictate" bounds="[351,157][368,179]" />
  <node class="XCUIElementTypeButton" label="Dictate" name="Dictate" bounds="[351,157][368,179]" />
</hierarchy>`)
	if err != nil {
		t.Fatalf("ParseUIXML failed: %v", err)
	}
	if elements := CollectScreenElements(root, Rect{Width: 393, Height: 852}); len(elements) != 1 {
		t.Errorf("expected identical elements to be reported once, got %+v", elements)
	}
}
