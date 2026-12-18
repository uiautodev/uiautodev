package device

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/danielpaulus/go-ios/ios"
	dtx "github.com/danielpaulus/go-ios/ios/dtx_codec"
	"github.com/danielpaulus/go-ios/ios/nskeyedarchiver"
	"howett.net/plist"
)

const (
	nativeAXServiceName    = "com.apple.accessibility.axAuditDaemon.remoteAXService"
	nativeAXHostAPIVersion = 7
	nativeAXClientType     = 2

	nativeAXRequestSingle       = 2
	nativeAXRequestFrontmostApp = 4
	nativeAXRequestAttributes   = 5
	nativeAXRequestTreeDump     = 11

	nativeAXAttrLabel      = 3
	nativeAXAttrChildren   = 8
	nativeAXAttrFrame      = 21
	nativeAXAttrFrameAlt   = 48
	nativeAXAttrIdentifier = 25
	nativeAXAttrIsElement  = 26
	nativeAXAttrEnabled    = 27
	nativeAXAttrFocused    = 28
	nativeAXAttrSelected   = 30
	nativeAXAttrVisible    = 32
	nativeAXAttrLabelPlain = 33
	nativeAXAttrRole       = 45
	nativeAXAttrValue      = 53
	nativeAXAttrAutoType   = 61
	nativeAXAttrValueDesc  = 64
	nativeAXAttrTraits     = 77
	nativeAXAttrTraitsText = 78
)

type nativeAXKey struct {
	pid int64
	id  uint64
}

type nativeAXRef struct {
	key   nativeAXKey
	isApp bool
}

type nativeAXElement struct {
	key      nativeAXKey
	isApp    bool
	attrs    map[int64]interface{}
	children []nativeAXKey
	hasKids  bool
}

type nativeAXTreeState struct {
	elements map[nativeAXKey]*nativeAXElement
	order    []nativeAXKey
	frontApp *nativeAXRef
	dumpType string
}

func newNativeAXTreeState() *nativeAXTreeState {
	return &nativeAXTreeState{elements: map[nativeAXKey]*nativeAXElement{}}
}

func (s *nativeAXTreeState) touch(key nativeAXKey) *nativeAXElement {
	if el, ok := s.elements[key]; ok {
		return el
	}
	el := &nativeAXElement{key: key, attrs: map[int64]interface{}{}}
	s.elements[key] = el
	s.order = append(s.order, key)
	return el
}

// axKeyedArchive reads the object graph of an NSKeyedArchiver plist. The
// remote accessibility service sends arbitrary AXP* classes that go-ios's
// typed unarchiver rejects, so this decoder walks $objects directly.
type axKeyedArchive struct {
	objects []interface{}
}

func openAXKeyedArchive(raw []byte) (*axKeyedArchive, interface{}, error) {
	var top map[string]interface{}
	if _, err := plist.Unmarshal(raw, &top); err != nil {
		return nil, nil, fmt.Errorf("parse keyed archive: %w", err)
	}
	objects, ok := top["$objects"].([]interface{})
	if !ok {
		return nil, nil, errors.New("keyed archive has no $objects")
	}
	topDict, ok := top["$top"].(map[string]interface{})
	if !ok {
		return nil, nil, errors.New("keyed archive has no $top")
	}
	root, ok := topDict["root"]
	if !ok {
		return nil, nil, errors.New("keyed archive has no root")
	}
	a := &axKeyedArchive{objects: objects}
	return a, a.deref(root), nil
}

func (a *axKeyedArchive) deref(v interface{}) interface{} {
	if uid, ok := v.(plist.UID); ok {
		idx := int(uid)
		if idx >= 0 && idx < len(a.objects) {
			return a.objects[idx]
		}
		return nil
	}
	return v
}

func (a *axKeyedArchive) rawMap(v interface{}) map[string]interface{} {
	m, _ := a.deref(v).(map[string]interface{})
	return m
}

func (a *axKeyedArchive) className(v interface{}) string {
	m := a.rawMap(v)
	if m == nil {
		return ""
	}
	cls := a.rawMap(m["$class"])
	if cls == nil {
		return ""
	}
	name, _ := cls["$classname"].(string)
	return name
}

func (a *axKeyedArchive) field(v interface{}, key string) interface{} {
	m := a.rawMap(v)
	if m == nil {
		return nil
	}
	return a.deref(m[key])
}

func (a *axKeyedArchive) list(v interface{}) []interface{} {
	v = a.deref(v)
	if raw, ok := v.([]interface{}); ok {
		return raw
	}
	m := a.rawMap(v)
	if m == nil {
		return nil
	}
	raw, _ := a.deref(m["NS.objects"]).([]interface{})
	return raw
}

func (a *axKeyedArchive) dictPairs(v interface{}) (keys, vals []interface{}) {
	m := a.rawMap(v)
	if m == nil {
		return nil, nil
	}
	rawKeys, _ := a.deref(m["NS.keys"]).([]interface{})
	rawVals, _ := a.deref(m["NS.objects"]).([]interface{})
	n := len(rawKeys)
	if len(rawVals) < n {
		n = len(rawVals)
	}
	keys = make([]interface{}, n)
	vals = make([]interface{}, n)
	for i := 0; i < n; i++ {
		keys[i] = a.deref(rawKeys[i])
		vals[i] = a.deref(rawVals[i])
	}
	return keys, vals
}

// decodeValue resolves UIDs and NSKeyedArchiver container classes into plain
// Go values so later tree assembly does not depend on an archive's object table.
func (a *axKeyedArchive) decodeValue(v interface{}) interface{} {
	return a.decodeRec(v, map[int]bool{})
}

func (a *axKeyedArchive) decodeRec(v interface{}, stack map[int]bool) interface{} {
	if uid, ok := v.(plist.UID); ok {
		idx := int(uid)
		if idx <= 0 || idx >= len(a.objects) {
			return nil
		}
		if stack[idx] {
			return nil
		}
		stack[idx] = true
		defer delete(stack, idx)
		return a.decodeRec(a.objects[idx], stack)
	}
	switch t := v.(type) {
	case []interface{}:
		out := make([]interface{}, len(t))
		for i, item := range t {
			out[i] = a.decodeRec(item, stack)
		}
		return out
	case map[string]interface{}:
		class := a.className(t)
		switch class {
		case "NSArray", "NSMutableArray", "NSSet", "NSMutableSet", "NSOrderedSet":
			raw, _ := t["NS.objects"].([]interface{})
			out := make([]interface{}, len(raw))
			for i, item := range raw {
				out[i] = a.decodeRec(item, stack)
			}
			return out
		case "NSDictionary", "NSMutableDictionary":
			rawKeys, _ := t["NS.keys"].([]interface{})
			rawVals, _ := t["NS.objects"].([]interface{})
			out := make(map[string]interface{}, len(rawKeys))
			allStrings := true
			for i := range rawKeys {
				if i >= len(rawVals) {
					break
				}
				k := a.decodeRec(rawKeys[i], stack)
				ks, ok := k.(string)
				if !ok {
					allStrings = false
					break
				}
				out[ks] = a.decodeRec(rawVals[i], stack)
			}
			if allStrings {
				return out
			}
			return a.decodeRawMapFields(t, stack)
		case "NSString", "NSMutableString":
			if s, ok := a.stringValue(a.deref(t["NS.string"])); ok {
				return s
			}
			if s, ok := a.stringValue(t); ok {
				return s
			}
			return nil
		case "NSData", "NSMutableData":
			if b, ok := a.deref(t["NS.data"]).([]byte); ok {
				return b
			}
			return nil
		case "NSNull":
			return nil
		default:
			if ns, ok := a.stringValue(a.deref(t["NS.string"])); ok {
				// NSAttributedString and similar wrappers expose text here.
				if class != "AXPTranslationObject" && class != "AXPTranslatorResponse" {
					return ns
				}
			}
			return a.decodeRawMapFields(t, stack)
		}
	}
	return v
}

func (a *axKeyedArchive) decodeRawMapFields(m map[string]interface{}, stack map[int]bool) map[string]interface{} {
	out := map[string]interface{}{}
	for k, val := range m {
		if k == "$class" {
			continue
		}
		out[k] = a.decodeRec(val, stack)
	}
	if name := a.className(m); name != "" {
		out["$classname"] = name
	}
	return out
}

func (a *axKeyedArchive) stringValue(v interface{}) (string, bool) {
	v = a.deref(v)
	if s, ok := v.(string); ok {
		return s, true
	}
	if m := a.rawMap(v); m != nil {
		if s, ok := a.deref(m["NS.string"]).(string); ok {
			return s, true
		}
		if s, ok := a.deref(m["NSString"]).(string); ok {
			return s, true
		}
	}
	return "", false
}

func (a *axKeyedArchive) bytesValue(v interface{}) ([]byte, bool) {
	v = a.deref(v)
	if b, ok := v.([]byte); ok {
		return b, true
	}
	if m := a.rawMap(v); m != nil {
		b, ok := a.deref(m["NS.data"]).([]byte)
		return b, ok
	}
	return nil, false
}

func axInt(v interface{}) (int64, bool) {
	switch n := v.(type) {
	case int:
		return int64(n), true
	case int8:
		return int64(n), true
	case int16:
		return int64(n), true
	case int32:
		return int64(n), true
	case int64:
		return n, true
	case uint:
		return int64(n), true
	case uint8:
		return int64(n), true
	case uint16:
		return int64(n), true
	case uint32:
		return int64(n), true
	case uint64:
		if n > uint64(^uint64(0)>>1) {
			return 0, false
		}
		return int64(n), true
	}
	return 0, false
}

func axUint(v interface{}) (uint64, bool) {
	switch n := v.(type) {
	case uint64:
		return n, true
	case uint32:
		return uint64(n), true
	case uint16:
		return uint64(n), true
	case uint8:
		return uint64(n), true
	case int64:
		if n < 0 {
			return 0, false
		}
		return uint64(n), true
	case int:
		if n < 0 {
			return 0, false
		}
		return uint64(n), true
	}
	return 0, false
}

func axBool(v interface{}) (bool, bool) {
	if b, ok := v.(bool); ok {
		return b, true
	}
	if n, ok := axInt(v); ok {
		return n != 0, true
	}
	return false, false
}

func axFloat(v interface{}) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int64:
		return float64(n), true
	case int:
		return float64(n), true
	case uint64:
		return float64(n), true
	}
	return 0, false
}

func (a *axKeyedArchive) objectRef(v interface{}) *nativeAXRef {
	v = a.deref(v)
	if m := a.rawMap(v); m != nil {
		id, _ := axUint(a.deref(m["objectID"]))
		pid, _ := axInt(a.deref(m["pid"]))
		if id == 0 {
			return nil
		}
		isApp, _ := axBool(a.deref(m["isApplicationElement"]))
		return &nativeAXRef{key: nativeAXKey{pid: pid, id: id}, isApp: isApp}
	}
	if id, ok := axUint(v); ok && id != 0 {
		return &nativeAXRef{key: nativeAXKey{id: id}}
	}
	return nil
}

func (a *axKeyedArchive) attributes(v interface{}) map[int64]interface{} {
	attrs := map[int64]interface{}{}
	keys, vals := a.dictPairs(v)
	for i, k := range keys {
		code, ok := axInt(k)
		if !ok {
			continue
		}
		attrs[code] = a.decodeValue(vals[i])
	}
	return attrs
}

func (a *axKeyedArchive) childrenRefs(v interface{}) []nativeAXKey {
	items := a.list(v)
	out := make([]nativeAXKey, 0, len(items))
	for _, item := range items {
		ref := a.objectRef(item)
		if ref == nil {
			if id, ok := axUint(a.deref(item)); ok && id != 0 {
				ref = &nativeAXRef{key: nativeAXKey{id: id}}
			}
		}
		if ref != nil {
			out = append(out, ref.key)
		}
	}
	return out
}

// mergeArchive merges one processDataFromRemoteDevice: archive into the
// accumulated tree. It handles both tree-dump pushes and request replies.
func (s *nativeAXTreeState) mergeArchive(raw []byte) error {
	outer, root, err := openAXKeyedArchive(raw)
	if err != nil {
		return err
	}
	// The DTX argument is an archived NSData wrapping the response archive;
	// tolerate either a plain archived data object or an NSData-keyed archive
	// (and the extra argument archive layer from the DTX auxiliary dictionary).
	for depth := 0; depth < 4; depth++ {
		if outer.className(root) == "AXPTranslatorResponse" {
			break
		}
		data, ok := outer.bytesValue(root)
		if !ok {
			break
		}
		if len(data) == 0 {
			return errors.New("accessibility archive has empty NSData")
		}
		outer, root, err = openAXKeyedArchive(data)
		if err != nil {
			return fmt.Errorf("inner accessibility archive: %w", err)
		}
	}
	if outer.rawMap(root) == nil {
		return errors.New("accessibility archive root is not an object")
	}
	if td := outer.field(root, "resultData"); td != nil {
		if dump, dumpType, ok := outer.treeDump(td); ok {
			s.dumpType = dumpType
			for _, entry := range dump {
				s.mergeResponse(outer, entry)
			}
			return nil
		}
	}
	if s.mergeResponse(outer, root) {
		return nil
	}
	return errors.New("archive is neither a tree dump nor a translator response")
}

func (a *axKeyedArchive) treeDump(resultData interface{}) ([]interface{}, string, bool) {
	keys, vals := a.dictPairs(resultData)
	for i, key := range keys {
		if s, _ := a.stringValue(key); s == "treeDump" {
			items := a.list(vals[i])
			dumpType := ""
			for j, k := range keys {
				if ss, _ := a.stringValue(k); ss == "treeDumpType" {
					dumpType, _ = a.stringValue(vals[j])
				}
			}
			return items, dumpType, true
		}
	}
	if raw, ok := a.deref(resultData).([]interface{}); ok {
		return raw, "", true
	}
	return nil, "", false
}

func (s *nativeAXTreeState) mergeResponse(a *axKeyedArchive, entry interface{}) bool {
	reqType, _ := axInt(a.field(entry, "associatedRequestType"))
	if reqType == 0 {
		return false
	}
	ref := a.objectRef(a.field(entry, "associatedTranslationObject"))
	resultData := a.field(entry, "resultData")
	switch reqType {
	case nativeAXRequestFrontmostApp:
		app := a.objectRef(resultData)
		if app == nil {
			return false
		}
		s.frontApp = app
		el := s.touch(app.key)
		el.isApp = true
		return true
	case nativeAXRequestAttributes:
		if ref == nil {
			return false
		}
		el := s.touch(ref.key)
		for code, val := range a.attributes(resultData) {
			el.attrs[code] = val
		}
		if kids, ok := el.attrs[nativeAXAttrChildren]; ok {
			el.children = childrenFromPlain(a, kids)
			el.hasKids = true
		}
		return true
	case nativeAXRequestSingle:
		if ref == nil {
			return false
		}
		attr, _ := axInt(a.field(entry, "attribute"))
		if attr == 0 {
			attr, _ = axInt(a.field(entry, "attributeType"))
		}
		if attr == 0 {
			return false
		}
		el := s.touch(ref.key)
		el.attrs[attr] = a.decodeValue(resultData)
		return true
	case nativeAXRequestTreeDump:
		return false
	}
	return false
}

func childrenFromPlain(a *axKeyedArchive, v interface{}) []nativeAXKey {
	items, ok := v.([]interface{})
	if !ok {
		if a == nil {
			return nil
		}
		items = a.list(v)
	}
	out := make([]nativeAXKey, 0, len(items))
	for _, item := range items {
		var key nativeAXKey
		if m, ok := item.(map[string]interface{}); ok {
			key.id, _ = axUint(m["objectID"])
			key.pid, _ = axInt(m["pid"])
		} else if id, ok := axUint(item); ok {
			key.id = id
		}
		if key.id != 0 {
			out = append(out, key)
		}
	}
	return out
}

func parseAXRect(s string) (Rect, bool) {
	replacer := strings.NewReplacer("{", " ", "}", " ", ",", " ", "\t", " ", "\n", " ")
	fields := strings.Fields(replacer.Replace(s))
	if len(fields) != 4 {
		return Rect{}, false
	}
	var nums [4]float64
	for i, field := range fields {
		v, err := strconv.ParseFloat(field, 64)
		if err != nil {
			return Rect{}, false
		}
		nums[i] = v
	}
	return Rect{
		X:      int(nums[0]),
		Y:      int(nums[1]),
		Width:  int(nums[2]),
		Height: int(nums[3]),
	}, true
}

func plainString(v interface{}) (string, bool) {
	switch t := v.(type) {
	case string:
		return t, true
	case map[string]interface{}:
		if s, ok := t["NS.string"].(string); ok {
			return s, true
		}
		if s, ok := t["NSString"].(string); ok {
			return s, true
		}
	}
	return "", false
}

func plainRect(v interface{}) (Rect, bool) {
	if s, ok := plainString(v); ok {
		return parseAXRect(s)
	}
	switch t := v.(type) {
	case map[string]interface{}:
		if s, ok := plainString(t["NS.rectval"]); ok {
			return parseAXRect(s)
		}
		if s, ok := plainString(t["rectval"]); ok {
			return parseAXRect(s)
		}
		x, ok1 := axFloat(t["x"])
		y, ok2 := axFloat(t["y"])
		w, ok3 := axFloat(t["width"])
		h, ok4 := axFloat(t["height"])
		if ok1 && ok2 && ok3 && ok4 {
			return Rect{X: int(x), Y: int(y), Width: int(w), Height: int(h)}, true
		}
	}
	return Rect{}, false
}

func nativeAXNodeType(el *nativeAXElement) string {
	if el.isApp {
		return "Application"
	}
	if v, ok := el.attrs[nativeAXAttrAutoType]; ok {
		if s, ok := plainString(v); ok && strings.TrimSpace(s) != "" {
			return normalizeAXRole(s)
		}
	}
	if v, ok := el.attrs[nativeAXAttrTraitsText]; ok {
		if role := roleFromTraits(v); role != "" {
			return normalizeAXRole(role)
		}
	}
	if v, ok := el.attrs[nativeAXAttrRole]; ok {
		if s, ok := plainString(v); ok && strings.TrimSpace(s) != "" {
			return normalizeAXRole(s)
		}
		if n, ok := axInt(v); ok && n != 0 {
			return "Other"
		}
	}
	if v, ok := el.attrs[nativeAXAttrTraits]; ok {
		if role := roleFromTraits(v); role != "" {
			return normalizeAXRole(role)
		}
	}
	return "Other"
}

func roleFromTraits(v interface{}) string {
	if s, ok := plainString(v); ok {
		s = strings.TrimSpace(s)
		if s != "" {
			return strings.Split(s, ",")[0]
		}
	}
	if items, ok := v.([]interface{}); ok && len(items) > 0 {
		if s, ok := plainString(items[0]); ok {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func normalizeAXRole(role string) string {
	role = strings.TrimPrefix(role, "XCUIElementType")
	key := strings.ToLower(strings.ReplaceAll(strings.ReplaceAll(role, " ", ""), "_", ""))
	switch key {
	case "application":
		return "Application"
	case "window":
		return "Window"
	case "button":
		return "Button"
	case "statictext", "text":
		return "StaticText"
	case "textfield":
		return "TextField"
	case "textview", "textarea":
		return "TextView"
	case "securetextfield":
		return "SecureTextField"
	case "searchfield":
		return "SearchField"
	case "image":
		return "Image"
	case "icon":
		return "Icon"
	case "switch", "toggle":
		return "Switch"
	case "slider":
		return "Slider"
	case "progressindicator":
		return "ProgressIndicator"
	case "activityindicator":
		return "ActivityIndicator"
	case "navigationbar":
		return "NavigationBar"
	case "tabbar":
		return "TabBar"
	case "toolbar":
		return "Toolbar"
	case "table":
		return "Table"
	case "cell":
		return "Cell"
	case "collectionview":
		return "CollectionView"
	case "scrollview":
		return "ScrollView"
	case "alert":
		return "Alert"
	case "sheet":
		return "Sheet"
	case "link":
		return "Link"
	case "checkbox":
		return "CheckBox"
	case "segmentedcontrol":
		return "SegmentedControl"
	case "pickerwheel":
		return "PickerWheel"
	case "datepicker":
		return "DatePicker"
	case "group":
		return "Group"
	case "other":
		return "Other"
	}
	if role == "" {
		return "Other"
	}
	return role
}

func axStateProp(el *nativeAXElement, code int64) (string, bool) {
	v, ok := el.attrs[code]
	if !ok {
		return "", false
	}
	if b, ok := axBool(v); ok {
		if b {
			return "1", true
		}
		return "0", true
	}
	return "", false
}

func (s *nativeAXTreeState) toNode() (*Node, int64, error) {
	if len(s.elements) == 0 {
		return nil, 0, errors.New("accessibility dump has no elements")
	}
	keys := append([]nativeAXKey(nil), s.order...)
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].pid != keys[j].pid {
			return keys[i].pid < keys[j].pid
		}
		return keys[i].id < keys[j].id
	})
	appKey := keys[0]
	if s.frontApp != nil {
		if _, ok := s.elements[s.frontApp.key]; ok {
			appKey = s.frontApp.key
		} else {
			for _, key := range keys {
				if el := s.elements[key]; el != nil && el.isApp && el.key.pid == s.frontApp.key.pid {
					appKey = key
					break
				}
			}
		}
	} else {
		for _, key := range keys {
			if el := s.elements[key]; el != nil && el.isApp {
				appKey = key
				break
			}
		}
	}

	idCounter := 0
	visited := map[nativeAXKey]bool{}
	stack := map[nativeAXKey]bool{}

	var build func(key nativeAXKey) *Node
	build = func(key nativeAXKey) *Node {
		if stack[key] || visited[key] {
			return nil
		}
		el, ok := s.elements[key]
		if !ok {
			return nil
		}
		stack[key] = true
		defer delete(stack, key)
		visited[key] = true
		idCounter++
		tag := nativeAXNodeType(el)
		node := &Node{
			ID:       fmt.Sprintf("n-%d", idCounter),
			TagName:  tag,
			Props:    map[string]string{},
			Children: []Node{},
		}
		node.Props["class"] = tag
		node.Props["type"] = tag
		if el.key.pid != 0 {
			node.Props["pid"] = strconv.FormatInt(el.key.pid, 10)
		}

		if v, ok := el.attrs[nativeAXAttrFrame]; ok {
			if rect, ok := plainRect(v); ok {
				node.Rect = rect
			}
		} else if v, ok := el.attrs[nativeAXAttrFrameAlt]; ok {
			if rect, ok := plainRect(v); ok {
				node.Rect = rect
			}
		}
		if v, ok := el.attrs[nativeAXAttrLabelPlain]; ok {
			if s, ok := plainString(v); ok && s != "" {
				node.Props["label"] = s
			}
		}
		if v, ok := el.attrs[nativeAXAttrLabel]; ok {
			if s, ok := plainString(v); ok && s != "" {
				node.Props["label"] = s
			}
		}
		if v, ok := el.attrs[nativeAXAttrValue]; ok {
			if s, ok := plainString(v); ok && s != "" {
				node.Props["value"] = s
			}
		}
		if v, ok := el.attrs[nativeAXAttrValueDesc]; ok {
			if s, ok := plainString(v); ok && s != "" {
				if _, exists := node.Props["value"]; !exists {
					node.Props["value"] = s
				}
			}
		}
		if v, ok := el.attrs[nativeAXAttrIdentifier]; ok {
			if s, ok := plainString(v); ok && s != "" {
				node.Props["identifier"] = s
				node.Props["name"] = s
			}
		}
		if v, ok := el.attrs[nativeAXAttrTraitsText]; ok {
			if s, ok := plainString(v); ok && s != "" {
				node.Props["traits"] = s
			}
		}
		for code, prop := range map[int64]string{
			nativeAXAttrIsElement: "isAccessible",
			nativeAXAttrEnabled:   "isEnabled",
			nativeAXAttrFocused:   "isFocused",
			nativeAXAttrSelected:  "isSelected",
			nativeAXAttrVisible:   "isVisible",
		} {
			if val, ok := axStateProp(el, code); ok {
				node.Props[prop] = val
			}
		}

		childKeys := el.children
		if !el.hasKids {
			if kids, ok := el.attrs[nativeAXAttrChildren]; ok {
				childKeys = childrenFromPlain(nil, kids)
			}
		}
		for _, childKey := range childKeys {
			if child := build(childKey); child != nil {
				node.Children = append(node.Children, *child)
			}
		}
		return node
	}

	root := build(appKey)
	if root == nil {
		idCounter++
		root = &Node{
			ID:       fmt.Sprintf("n-%d", idCounter),
			TagName:  "Application",
			Props:    map[string]string{"class": "Application", "type": "Application"},
			Children: []Node{},
		}
	}
	if root.TagName == "Other" {
		root.TagName = "Application"
		root.Props["class"] = "Application"
		root.Props["type"] = "Application"
	}

	// SpringBoard alerts and system overlays are not always descendants of the
	// foreground app's element. Attach every remaining top-level element so
	// action handling (such as Allow Paste) still sees them.
	for _, key := range keys {
		if visited[key] {
			continue
		}
		if child := build(key); child != nil {
			root.Children = append(root.Children, *child)
		}
	}
	appPID := appKey.pid
	if s.frontApp != nil && s.frontApp.key.pid != 0 {
		appPID = s.frontApp.key.pid
	}
	return root, appPID, nil
}

// decodeNativeAXTreeDump parses one processDataFromRemoteDevice: archive into
// the same Node shape produced by parseWDASourceToNode.
func decodeNativeAXTreeDump(raw []byte) (*Node, int64, error) {
	state := newNativeAXTreeState()
	if err := state.mergeArchive(raw); err != nil {
		return nil, 0, err
	}
	return state.toNode()
}

// nativeAXSession speaks the DTX handshake that Xcode 27's Device Hub uses
// against remoteAXService.
type nativeAXSession struct {
	conn      ios.DeviceConnectionInterface
	reader    *bufio.Reader
	writeMu   sync.Mutex
	id        int
	pendingMu sync.Mutex
	pending   map[int]chan dtx.Message
	pushCh    chan []byte
	fragments map[int]*dtx.FragmentDecoder
	done      chan struct{}
	doneOnce  sync.Once
	closeOnce sync.Once
	closeErr  error
}

func newNativeAXSession(device ios.DeviceEntry) (*nativeAXSession, error) {
	conn, err := ios.ConnectToServiceTunnelIface(device, nativeAXServiceName)
	if err != nil {
		return nil, fmt.Errorf("connect %s: %w", nativeAXServiceName, err)
	}
	s := &nativeAXSession{
		conn:      conn,
		reader:    bufio.NewReader(conn.Reader()),
		pending:   map[int]chan dtx.Message{},
		pushCh:    make(chan []byte, 16),
		fragments: map[int]*dtx.FragmentDecoder{},
		done:      make(chan struct{}),
	}
	go s.readLoop()
	return s, nil
}

func (s *nativeAXSession) closeDone() {
	s.doneOnce.Do(func() { close(s.done) })
}

func (s *nativeAXSession) Close() error {
	s.closeOnce.Do(func() {
		s.closeDone()
		s.closeErr = s.conn.Close()
	})
	return s.closeErr
}

func (s *nativeAXSession) write(data []byte) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.conn.Write(data)
	return err
}

func (s *nativeAXSession) nextID() int {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.id++
	return s.id
}

func (s *nativeAXSession) readLoop() {
	for {
		msg, err := dtx.ReadMessage(s.reader)
		if err != nil {
			if !errors.Is(err, io.EOF) {
				select {
				case <-s.done:
				default:
				}
			}
			s.closeDone()
			return
		}
		s.processMessage(msg)
	}
}

// processMessage reassembles fragmented DTX frames before dispatching them.
// dtx.ReadMessage returns fragment pieces as-is; large accessibility dumps
// exceed one frame and must go through FragmentDecoder/DecodeNonBlocking.
func (s *nativeAXSession) processMessage(msg dtx.Message) {
	if msg.IsFragment() {
		if msg.IsFirstFragment() {
			if s.fragments == nil {
				s.fragments = map[int]*dtx.FragmentDecoder{}
			}
			if msg.ExpectsReply {
				_ = s.write(dtx.BuildAckMessage(msg))
			}
			s.fragments[msg.Identifier] = dtx.NewFragmentDecoder(msg)
			return
		}
		decoder := s.fragments[msg.Identifier]
		if decoder == nil {
			return
		}
		if !decoder.AddFragment(msg) {
			delete(s.fragments, msg.Identifier)
			return
		}
		if !decoder.HasFinished() {
			return
		}
		assembled := decoder.Extract()
		delete(s.fragments, msg.Identifier)
		full, leftover, err := dtx.DecodeNonBlocking(assembled)
		if err != nil || len(leftover) != 0 {
			return
		}
		s.processMessage(full)
		return
	}
	selector := ""
	if len(msg.Payload) > 0 {
		selector, _ = msg.Payload[0].(string)
	}
	if msg.ExpectsReply {
		if selector == "hostAPIVersion" {
			_ = s.sendReply(msg, uint64(nativeAXHostAPIVersion))
		} else {
			_ = s.write(dtx.BuildAckMessage(msg))
		}
	}
	if msg.PayloadHeader.MessageType == dtx.Methodinvocation {
		if selector == "processDataFromRemoteDevice:" {
			args := msg.Auxiliary.GetArguments()
			if len(args) > 0 {
				if raw, ok := args[0].([]byte); ok {
					select {
					case s.pushCh <- raw:
					case <-s.done:
					}
				}
			}
		}
		return
	}
	if msg.PayloadHeader.MessageType == dtx.ResponseWithReturnValueInPayload || msg.PayloadHeader.MessageType == dtx.UnknownTypeOne {
		s.pendingMu.Lock()
		ch := s.pending[msg.Identifier]
		delete(s.pending, msg.Identifier)
		s.pendingMu.Unlock()
		if ch != nil {
			select {
			case ch <- msg:
			default:
			}
		}
	}
}

func (s *nativeAXSession) sendReply(call dtx.Message, value interface{}) error {
	payload, err := nskeyedarchiver.ArchiveBin(value)
	if err != nil {
		return err
	}
	aux := dtx.NewPrimitiveDictionary()
	raw, err := dtx.Encode(call.Identifier, call.ConversationIndex+1, call.ChannelCode, false, dtx.ResponseWithReturnValueInPayload, payload, aux)
	if err != nil {
		return err
	}
	return s.write(raw)
}

func (s *nativeAXSession) sendMethod(ctx context.Context, selector string, args ...interface{}) (dtx.Message, error) {
	id := s.nextID()
	aux := dtx.NewPrimitiveDictionary()
	for _, arg := range args {
		aux.AddNsKeyedArchivedObject(arg)
	}
	payload, err := nskeyedarchiver.ArchiveBin(selector)
	if err != nil {
		return dtx.Message{}, err
	}
	raw, err := dtx.Encode(id, 0, 0, true, dtx.Methodinvocation, payload, aux)
	if err != nil {
		return dtx.Message{}, err
	}
	ch := make(chan dtx.Message, 1)
	s.pendingMu.Lock()
	s.pending[id] = ch
	s.pendingMu.Unlock()
	if err := s.write(raw); err != nil {
		s.pendingMu.Lock()
		delete(s.pending, id)
		s.pendingMu.Unlock()
		return dtx.Message{}, err
	}
	select {
	case msg := <-ch:
		return msg, nil
	case <-ctx.Done():
		s.pendingMu.Lock()
		delete(s.pending, id)
		s.pendingMu.Unlock()
		return dtx.Message{}, ctx.Err()
	case <-s.done:
		return dtx.Message{}, errors.New("remoteAXService session closed")
	}
}

func (s *nativeAXSession) sendAsync(selector string, args ...interface{}) error {
	id := s.nextID()
	aux := dtx.NewPrimitiveDictionary()
	for _, arg := range args {
		aux.AddNsKeyedArchivedObject(arg)
	}
	payload, err := nskeyedarchiver.ArchiveBin(selector)
	if err != nil {
		return err
	}
	raw, err := dtx.Encode(id, 0, 0, false, dtx.Methodinvocation, payload, aux)
	if err != nil {
		return err
	}
	return s.write(raw)
}

func (s *nativeAXSession) handshake(ctx context.Context) error {
	capabilities := map[string]interface{}{
		"com.apple.private.DTXBlockCompression": uint64(0),
		"com.apple.private.DTXConnection":       uint64(1),
	}
	if err := s.sendAsync("_notifyOfPublishedCapabilities:", capabilities); err != nil {
		return err
	}
	if _, err := s.sendMethod(ctx, "deviceAPIVersion"); err != nil {
		return fmt.Errorf("deviceAPIVersion: %w", err)
	}
	if err := s.sendAsync("clientNeedsAccessibility:", true); err != nil {
		return err
	}
	return s.requestTreeDump()
}

func (s *nativeAXSession) requestTreeDump() error {
	raw, err := buildAXRequestArchive(nativeAXRequestTreeDump, nil, 0, 0)
	if err != nil {
		return err
	}
	return s.sendAsync("processDataFromHost:", raw)
}

const (
	nativeAXSnapshotTimeout = 6 * time.Second
	nativeAXIdleTimeout     = 900 * time.Millisecond
)

func (s *nativeAXSession) collectTree(ctx context.Context, state *nativeAXTreeState) (*Node, int64, error) {
	if err := s.handshake(ctx); err != nil {
		return nil, 0, err
	}
	deadline := time.Now().Add(nativeAXSnapshotTimeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	gotAny := false
	idleTimer := time.NewTimer(nativeAXIdleTimeout)
	defer idleTimer.Stop()
	resetTimer := func(d time.Duration) {
		if !idleTimer.Stop() {
			select {
			case <-idleTimer.C:
			default:
			}
		}
		idleTimer.Reset(d)
	}
	for {
		if time.Now().After(deadline) {
			if gotAny {
				break
			}
			return nil, 0, context.DeadlineExceeded
		}
		select {
		case raw := <-s.pushCh:
			if state.mergeArchive(raw) == nil {
				gotAny = true
				if state.dumpType == "AXPTreeDumpTypeAdditionalData" {
					resetTimer(150 * time.Millisecond)
				} else {
					resetTimer(nativeAXIdleTimeout)
				}
			}
		case <-idleTimer.C:
			if !gotAny {
				idleTimer.Reset(nativeAXIdleTimeout)
				continue
			}
			return state.toNode()
		case <-s.done:
			if gotAny {
				return state.toNode()
			}
			return nil, 0, errors.New("remoteAXService closed during snapshot")
		case <-ctx.Done():
			if gotAny {
				return state.toNode()
			}
			return nil, 0, ctx.Err()
		}
	}
	return state.toNode()
}

// nativeAXSnapshot captures one fresh accessibility tree from a connected
// device. The service pushes InitialDump and AdditionalData after the
// accessibility subscription is enabled.
func nativeAXSnapshot(ctx context.Context, device ios.DeviceEntry) (*Node, int64, error) {
	session, err := newNativeAXSession(device)
	if err != nil {
		return nil, 0, err
	}
	defer session.Close()
	if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > nativeAXSnapshotTimeout {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, nativeAXSnapshotTimeout+time.Second)
		defer cancel()
	}
	state := newNativeAXTreeState()
	return session.collectTree(ctx, state)
}

// buildAXRequestArchive builds the archived AXPTranslatorRequest sent as the
// processDataFromHost: NSData argument.
func buildAXRequestArchive(requestType int64, attributes []int64, pid int64, objectID uint64) ([]byte, error) {
	const (
		nullIndex      = 0
		requestIndex   = 1
		transIndex     = 2
		reqClassIndex  = 3
		transClassIdx  = 4
		dictClassIndex = 5
		arrClassIndex  = 6
	)
	var objects []interface{}
	objects = append(objects, "$null", nil, nil, nil, nil, nil, nil)
	objects[nullIndex] = "$null"
	objects[requestIndex] = nil
	objects[transIndex] = map[string]interface{}{
		"$class":               plist.UID(transClassIdx),
		"pid":                  pid,
		"objectID":             objectID,
		"isApplicationElement": false,
		"bridgeDelegateToken":  plist.UID(nullIndex),
	}
	objects[reqClassIndex] = map[string]interface{}{
		"$classname": "AXPTranslatorRequest",
		"$classes":   []interface{}{"AXPTranslatorRequest", "NSObject"},
	}
	objects[transClassIdx] = map[string]interface{}{
		"$classname": "AXPTranslationObject",
		"$classes":   []interface{}{"AXPTranslationObject", "NSObject"},
	}
	objects[dictClassIndex] = map[string]interface{}{
		"$classname": "NSDictionary",
		"$classes":   []interface{}{"NSDictionary", "NSObject"},
	}
	objects[arrClassIndex] = map[string]interface{}{
		"$classname": "NSArray",
		"$classes":   []interface{}{"NSArray", "NSObject"},
	}
	add := func(v interface{}) plist.UID {
		objects = append(objects, v)
		return plist.UID(len(objects) - 1)
	}
	req := map[string]interface{}{
		"$class":        plist.UID(reqClassIndex),
		"requestType":   requestType,
		"attributeType": int64(0),
		"actionType":    int64(0),
		"clientType":    int64(nativeAXClientType),
		"translation":   plist.UID(transIndex),
	}
	if len(attributes) == 1 {
		req["attributeType"] = attributes[0]
	}
	if len(attributes) > 0 {
		attrRefs := make([]interface{}, len(attributes))
		for i, a := range attributes {
			attrRefs[i] = add(a)
		}
		attrArray := add(map[string]interface{}{
			"$class":     plist.UID(arrClassIndex),
			"NS.objects": attrRefs,
		})
		keyRef := add("attributes")
		params := add(map[string]interface{}{
			"$class":     plist.UID(dictClassIndex),
			"NS.keys":    []interface{}{keyRef},
			"NS.objects": []interface{}{attrArray},
		})
		req["parameters"] = params
	}
	objects[requestIndex] = req
	archive := map[string]interface{}{
		"$version":  uint64(100000),
		"$archiver": "NSKeyedArchiver",
		"$top":      map[string]interface{}{"root": plist.UID(requestIndex)},
		"$objects":  objects,
	}
	return plist.Marshal(archive, plist.BinaryFormat)
}
